// Package probe measures a live stream: it plays it for a few seconds with
// ffmpeg and reports its real bitrate, its quality and whether it is stable.
package probe

import (
	"bufio"
	"context"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"tvhub/internal/lang"
)

const (
	startupTimeout = 15 * time.Second // max wait for the first byte
	stallGap       = 8 * time.Second  // silence counted as a freeze (HLS delivers in bursts)
)

// Verdicts, from best to worst.
const (
	Good = "good" // worth adding to a channel
	Fair = "fair" // usable, with reservations
	Poor = "poor" // plays but badly
	Dead = "dead" // does not play
)

// Result is the outcome of a test.
type Result struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Verdict string `json:"verdict"`
	Score   int    `json:"score"` // 0-100

	BitrateKbps  int     `json:"bitrate_kbps"`  // measured, video + audio
	ExpectedKbps int     `json:"expected_kbps"` // minimum for a decent picture at this quality
	BitrateLevel string  `json:"bitrate_level"` // "ok", "low", "very_low" or "" (audio only)
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	FPS          float64 `json:"fps"`
	VideoCodec   string  `json:"video_codec"`
	AudioCodec   string  `json:"audio_codec"`
	// Languages of the audio tracks, when the stream tags them ("FR", "EN").
	Languages []string `json:"languages,omitempty"`

	Stable    bool     `json:"stable"`
	Speed     float64  `json:"speed"`      // media seconds received per second; < 1 means buffering
	StartupMs int      `json:"startup_ms"` // delay before the first byte
	Stalls    int      `json:"stalls"`     // freezes during the test
	Errors    int      `json:"errors"`     // corruption / discontinuity messages
	Seconds   float64  `json:"seconds"`    // how long the stream was observed
	Notes     []string `json:"notes"`      // human readable reasons, in French
	Cut       bool     `json:"cut"`        // the source closed the stream during the test
}

var refusedRe = regexp.MustCompile(`(?i)\b4(03|29|58|XX)\b|forbidden|too many|509`)

// Suspect reports whether the result looks like the provider enforcing its
// connection limit (stream cut, or connection refused) rather than like a
// property of the stream itself.
func (r Result) Suspect() bool {
	return r.Cut || (!r.OK && refusedRe.MatchString(r.Error))
}

var (
	videoRe     = regexp.MustCompile(`Stream #\d+:\d+.*?: Video: (\w+)`)
	audioRe     = regexp.MustCompile(`Stream #\d+:\d+.*?: Audio: (\w+)`)
	trackLangRe = regexp.MustCompile(`^Stream #\d+:\d+(?:\[[^\]]*\])?\((\w+)\)`)
	sizeRe      = regexp.MustCompile(`, (\d{2,5})x(\d{2,5})[\s,\[]`)
	fpsRe       = regexp.MustCompile(`([\d.]+) (?:fps|tbr)`)
	outTimeRe   = regexp.MustCompile(`^out_time_(?:us|ms)=(\d+)`)
	progressRe  = regexp.MustCompile(`^[a-z_0-9]+=`)
	glitchRe    = regexp.MustCompile(`(?i)corrupt|mismatch|discontinuity|non-monoton|timed out|connection reset|i/o error`)
	failureRe   = regexp.MustCompile(`(?i)error|refused|returned|invalid|timed out|unauthorized|forbidden|not found`)
	prefixRe    = regexp.MustCompile(`^\[[^\]]*\]\s*`)
)

type stream struct {
	video, audio  string
	width, height int
	fps           float64
	langs         []string // language tags of the audio tracks
}

// Run plays the stream for `measure` after its first byte and rates it.
func Run(ctx context.Context, ffmpegPath, url, userAgent string, measure time.Duration) Result {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	args := []string{"-hide_banner", "-nostdin", "-loglevel", "info", "-nostats", "-progress", "pipe:2"}
	if strings.HasPrefix(strings.ToLower(url), "http") && userAgent != "" {
		args = append(args, "-user_agent", userAgent)
	}
	// No reconnection options here: a source that drops must be seen dropping.
	args = append(args, "-i", url, "-c", "copy", "-f", "mpegts", "pipe:1")
	cmd := exec.CommandContext(ctx, ffmpegPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return dead(err.Error())
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return dead(err.Error())
	}
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return dead("ffmpeg: " + err.Error())
	}

	var (
		mu        sync.Mutex
		in, out   stream
		inOutput  bool
		mediaUs   int64
		glitches  int
		lastError string

		bytes     int64
		firstByte time.Time
		lastByte  time.Time
		stalls    int
	)
	first, eof, logsDone := make(chan struct{}), make(chan struct{}), make(chan struct{})

	go func() { // ffmpeg messages and progress
		defer close(logsDone)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			mu.Lock()
			switch {
			case outTimeRe.MatchString(line):
				if v, err := strconv.ParseInt(outTimeRe.FindStringSubmatch(line)[1], 10, 64); err == nil {
					mediaUs = v
				}
			case progressRe.MatchString(line):
			case strings.HasPrefix(line, "Output #"):
				inOutput = true
			case strings.HasPrefix(line, "Stream #"):
				// The output section lists the streams actually relayed, which
				// matters for multi-quality HLS; the input section is a fallback.
				s := &in
				if inOutput {
					s = &out
				}
				if m := videoRe.FindStringSubmatch(line); m != nil && s.video == "" {
					s.video = m[1]
					if d := sizeRe.FindStringSubmatch(line); d != nil {
						s.width, _ = strconv.Atoi(d[1])
						s.height, _ = strconv.Atoi(d[2])
					}
					if f := fpsRe.FindStringSubmatch(line); f != nil {
						s.fps, _ = strconv.ParseFloat(f[1], 64)
					}
				} else if m := audioRe.FindStringSubmatch(line); m != nil {
					if s.audio == "" {
						s.audio = m[1]
					}
					if l := trackLangRe.FindStringSubmatch(line); l != nil {
						s.langs = append(s.langs, l[1])
					}
				}
			default:
				if glitchRe.MatchString(line) && !firstByte.IsZero() {
					glitches++
				}
				if failureRe.MatchString(line) {
					lastError = prefixRe.ReplaceAllString(line, "")
				}
			}
			mu.Unlock()
		}
	}()

	go func() { // the stream itself
		defer close(eof)
		buf := make([]byte, 64*1024)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				now := time.Now()
				mu.Lock()
				if firstByte.IsZero() {
					firstByte = now
					close(first)
				} else if now.Sub(lastByte) > stallGap {
					stalls++
				}
				lastByte = now
				bytes += int64(n)
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()

	early := false
	select {
	case <-first:
		select {
		case <-eof:
			early = true
		case <-time.After(measure):
		case <-ctx.Done():
		}
	case <-eof:
	case <-time.After(startupTimeout):
	case <-ctx.Done():
	}
	stopped := time.Now()
	cancel()
	<-eof
	<-logsDone
	cmd.Wait()

	mu.Lock()
	defer mu.Unlock()
	if firstByte.IsZero() {
		if lastError == "" {
			lastError = fmt.Sprintf("aucune donnée reçue en %d s", int(startupTimeout.Seconds()))
		}
		if len(lastError) > 200 {
			lastError = lastError[:200]
		}
		return dead(lastError)
	}

	s := out
	if s.video == "" && s.audio == "" {
		s = in
	}
	wall := stopped.Sub(firstByte).Seconds()
	if stopped.Sub(lastByte) > stallGap { // frozen when the test ended
		stalls++
	}
	r := Result{
		OK: true, Width: s.width, Height: s.height, FPS: s.fps, VideoCodec: s.video, AudioCodec: s.audio,
		StartupMs: int(firstByte.Sub(started).Milliseconds()), Stalls: stalls, Errors: glitches,
		Seconds: math.Round(wall*10) / 10,
	}
	// Every track the source offers, not only the one relayed.
	if r.Languages = lang.Normalize(in.langs); len(r.Languages) == 0 {
		r.Languages = lang.Normalize(out.langs)
	}
	media := float64(mediaUs) / 1e6
	if media > 1 {
		r.BitrateKbps = int(float64(bytes) * 8 / media / 1000)
		if wall > 0 {
			r.Speed = math.Round(media/wall*100) / 100
		}
	} else if wall > 0 {
		r.BitrateKbps = int(float64(bytes) * 8 / wall / 1000)
	}
	rate(&r, early)
	return r
}

// Failed is the result of a stream that could not even be opened.
func Failed(msg string) Result { return dead(msg) }

func dead(msg string) Result {
	return Result{Error: msg, Verdict: Dead, Notes: []string{msg}}
}

// minimumKbps is the bitrate under which a picture of this height looks bad.
func minimumKbps(height int, codec string) int {
	var k int
	switch {
	case height <= 0:
		return 0
	case height <= 480:
		k = 700
	case height <= 576:
		k = 1000
	case height <= 720:
		k = 2200
	case height <= 1080:
		k = 4000
	case height <= 1440:
		k = 7000
	default:
		k = 12000
	}
	switch strings.ToLower(codec) {
	case "hevc", "h265", "av1", "vp9": // roughly 40 % more efficient than H.264
		k = k * 6 / 10
	}
	return k
}

// rate turns the measurements into a score, a verdict and its reasons.
func rate(r *Result, endedEarly bool) {
	score := 100.0
	mbps := func(kbps int) string { return strconv.FormatFloat(float64(kbps)/1000, 'f', 1, 64) }

	r.ExpectedKbps = minimumKbps(r.Height, r.VideoCodec)
	if r.ExpectedKbps > 0 {
		ratio := float64(r.BitrateKbps) / float64(r.ExpectedKbps)
		switch {
		case ratio >= 1:
			r.BitrateLevel = "ok"
		case ratio >= 0.6:
			r.BitrateLevel = "low"
			score -= (1 - ratio) * 50
			r.Notes = append(r.Notes, fmt.Sprintf("débit un peu faible pour du %dp (%s Mb/s, au moins %s attendus)", r.Height, mbps(r.BitrateKbps), mbps(r.ExpectedKbps)))
		default:
			r.BitrateLevel = "very_low"
			score -= (1 - ratio) * 70
			r.Notes = append(r.Notes, fmt.Sprintf("débit trop faible pour du %dp (%s Mb/s, au moins %s attendus) : image dégradée", r.Height, mbps(r.BitrateKbps), mbps(r.ExpectedKbps)))
		}
	} else if r.VideoCodec == "" {
		r.Notes = append(r.Notes, "pas de vidéo (radio ou flux audio)")
	}

	r.Stable = true
	if endedEarly {
		r.Cut = true
		r.Stable = false
		score -= 40
		r.Notes = append(r.Notes, fmt.Sprintf("flux coupé par la source après %.0f s", r.Seconds))
	}
	if r.Speed > 0 && r.Speed < 0.95 {
		r.Stable = false
		score -= math.Min(40, (0.95-r.Speed)*200)
		r.Notes = append(r.Notes, fmt.Sprintf("arrive plus lentement que le direct (×%.2f) : lecture saccadée", r.Speed))
	}
	if r.Stalls > 0 {
		r.Stable = false
		score -= math.Min(30, float64(r.Stalls)*15)
		r.Notes = append(r.Notes, fmt.Sprintf("%d gel(s) de plus de %d s", r.Stalls, int(stallGap.Seconds())))
	}
	if r.Errors > 0 {
		score -= math.Min(20, float64(r.Errors)*2)
		r.Notes = append(r.Notes, fmt.Sprintf("%d erreur(s) dans le flux (paquets corrompus ou discontinuités)", r.Errors))
		if r.Errors >= 5 {
			r.Stable = false
		}
	}

	r.Score = int(math.Max(0, math.Round(score)))
	switch {
	case r.Score >= 80:
		r.Verdict = Good
	case r.Score >= 55:
		r.Verdict = Fair
	default:
		r.Verdict = Poor
	}
	if r.Notes == nil {
		r.Notes = []string{}
	}
}
