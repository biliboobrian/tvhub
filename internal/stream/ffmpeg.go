package stream

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"strings"
	"sync"
)

// Schemes ffmpeg is allowed to open. Notably excludes local files.
var allowedSchemes = map[string]bool{
	"http": true, "https": true, "rtsp": true, "rtsps": true, "rtmp": true,
	"rtmps": true, "udp": true, "rtp": true, "srt": true, "mms": true, "mmsh": true,
}

// CheckURL reports whether a source URL can be relayed.
func CheckURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return fmt.Errorf("URL invalide: %q", raw)
	}
	if !allowedSchemes[strings.ToLower(u.Scheme)] {
		return fmt.Errorf("protocole non supporté: %q", u.Scheme)
	}
	return nil
}

// FFmpegOpener relays sources through ffmpeg, which remuxes whatever the
// source is (HLS, MPEG-TS over HTTP, RTSP, ...) into a continuous MPEG-TS
// stream without re-encoding.
func FFmpegOpener(ffmpegPath, defaultUserAgent string) Opener {
	return func(ctx context.Context, src Source) (io.ReadCloser, error) {
		if err := CheckURL(src.URL); err != nil {
			return nil, err
		}
		args := []string{"-hide_banner", "-nostdin", "-loglevel", "error"}
		if strings.HasPrefix(strings.ToLower(src.URL), "http") {
			ua := src.UserAgent
			if ua == "" {
				ua = defaultUserAgent
			}
			if ua != "" {
				args = append(args, "-user_agent", ua)
			}
			args = append(args, "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "4")
		}
		args = append(args,
			"-fflags", "+genpts+discardcorrupt",
			"-i", strings.TrimSpace(src.URL),
			// Default stream selection: best video + best audio. This matters
			// for multi-variant HLS, where mapping everything would download
			// every quality at once.
			"-c", "copy",
			// Hand every packet over at once: the hub does the buffering and
			// needs to see a stall as soon as it happens.
			"-flush_packets", "1",
			// One audio frame per PES packet (ffmpeg groups them by default):
			// a source can then be joined on the exact audio frame too.
			"-pes_payload_size", "0",
			"-f", "mpegts", "pipe:1",
		)
		cmd := exec.CommandContext(ctx, ffmpegPath, args...)
		stderr := &tail{max: 2048}
		cmd.Stderr = stderr
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, fmt.Errorf("ffmpeg: %w", err)
		}
		return &procReader{cmd: cmd, out: stdout, stderr: stderr}, nil
	}
}

type procReader struct {
	cmd    *exec.Cmd
	out    io.ReadCloser
	stderr *tail
	once   sync.Once
}

func (p *procReader) Read(b []byte) (int, error) {
	n, err := p.out.Read(b)
	if err != nil && n == 0 {
		// The process is gone: explain why with what it printed.
		p.wait()
		if msg := p.stderr.lastLine(); msg != "" {
			return 0, errors.New(msg)
		}
	}
	return n, err
}

func (p *procReader) Close() error {
	if p.cmd.Process != nil {
		p.cmd.Process.Kill()
	}
	p.out.Close()
	p.wait()
	return nil
}

func (p *procReader) wait() { p.once.Do(func() { p.cmd.Wait() }) }

// tail keeps the end of what is written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, b...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(b), nil
}

func (t *tail) lastLine() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := strings.Split(strings.TrimSpace(string(t.buf)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
