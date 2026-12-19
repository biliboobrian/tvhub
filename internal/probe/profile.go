package probe

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"tvhub/internal/lang"
)

// Profile is what a channel is locked to: the characteristics every one of
// its sources must share. Two streams of the same channel that differ on any
// of them belong to two different channels (same name, different profile).
type Profile struct {
	Quality string `json:"quality"` // "SD", "HD", "FHD", "QHD", "4K" or "Audio"; "" = none
	Codec   string `json:"codec"`   // "h264", "hevc", "mpeg2", "av1"… (audio codec for "Audio")
	FPS     int    `json:"fps"`     // frames per second, rounded to a standard rate; 0 = unknown
	Bitrate string `json:"bitrate"` // bitrate class in Mb/s: "0-2", "2-4", "4-8", "8-15" or "15+"
	Lang    string `json:"lang"`    // "FR", "EN"…; "" = unknown
}

// Bitrates lists the bitrate classes, lowest first.
var Bitrates = []string{"0-2", "2-4", "4-8", "8-15", "15+"}

func bitrateOf(kbps int) string {
	switch {
	case kbps < 2000:
		return "0-2"
	case kbps < 4000:
		return "2-4"
	case kbps < 8000:
		return "4-8"
	case kbps < 15000:
		return "8-15"
	}
	return "15+"
}

// fpsOf rounds a measured frame rate to the standard one it stands for
// (23.976 -> 24, 29.97 -> 30, 59.94 -> 60).
func fpsOf(fps float64) int {
	if fps <= 0 {
		return 0
	}
	best := 0
	for _, std := range []int{24, 25, 30, 50, 60} {
		if d, b := fps-float64(std), fps-float64(best); d*d < b*b {
			best = std
		}
	}
	if d := fps - float64(best); d > 2 || d < -2 {
		return int(fps + 0.5)
	}
	return best
}

// Qualities lists the quality classes, lowest first.
var Qualities = []string{"Audio", "SD", "HD", "FHD", "QHD", "4K"}

func qualityOf(height int) string {
	switch {
	case height >= 2000:
		return "4K"
	case height >= 1400:
		return "QHD"
	case height >= 1000:
		return "FHD"
	case height >= 700:
		return "HD"
	}
	return "SD"
}

func normalizeCodec(c string) string {
	switch c = strings.ToLower(strings.TrimSpace(c)); c {
	case "h265":
		return "hevc"
	case "avc", "avc1":
		return "h264"
	case "mpeg2video":
		return "mpeg2"
	default:
		return c
	}
}

// ProfileOf returns the profile measured by a test. ok is false when the
// test could not see the stream.
func ProfileOf(r Result) (Profile, bool) {
	switch {
	case !r.OK:
		return Profile{}, false
	case r.Height > 0 && r.VideoCodec != "":
		p := Profile{Quality: qualityOf(r.Height), Codec: normalizeCodec(r.VideoCodec), FPS: fpsOf(r.FPS), Bitrate: bitrateOf(r.BitrateKbps)}
		if len(r.Languages) > 0 {
			p.Lang = r.Languages[0]
		}
		return p, true
	case r.AudioCodec != "":
		p := Profile{Quality: "Audio", Codec: normalizeCodec(r.AudioCodec), Bitrate: bitrateOf(r.BitrateKbps)}
		if len(r.Languages) > 0 {
			p.Lang = r.Languages[0]
		}
		return p, true
	}
	return Profile{}, false
}

// bitrateBounds returns the limits of a bitrate class, in kb/s.
func bitrateBounds(class string) (lo, hi int) {
	switch class {
	case "0-2":
		return 0, 2000
	case "2-4":
		return 2000, 4000
	case "4-8":
		return 4000, 8000
	case "8-15":
		return 8000, 15000
	case "15+":
		return 15000, 1 << 30
	}
	return 0, 1 << 30
}

// Keeps reports whether a stream measured with profile q at kbps still
// belongs to a channel of profile p. It is the same test as p == q, with a
// margin on the bitrate: a stream measured a little outside the class of its
// channel (4.1 Mb/s one day, 3.9 the next) does not change channel.
func (p Profile) Keeps(q Profile, kbps int) bool {
	if p.Bitrate != q.Bitrate {
		if lo, hi := bitrateBounds(p.Bitrate); kbps < lo*3/4 || kbps > hi*5/4 {
			return false
		}
		q.Bitrate = p.Bitrate
	}
	return p == q
}

// WithLang returns the profile with the language the stream is announced
// in, which prevails over the tag of its audio track when it is known.
func (p Profile) WithLang(lang string) Profile {
	if lang != "" {
		p.Lang = lang
	}
	return p
}

// Playable reports whether a stream of profile q can be relayed on a channel
// of profile p without the player noticing a change of nature: same picture
// size class, same codec, same frame rate. (Bitrate and language decide where
// a stream is filed, not whether it can be decoded in sequence.)
func (p Profile) Playable(q Profile) bool {
	return p.Quality == q.Quality && p.Codec == q.Codec && (p.FPS == q.FPS || p.FPS == 0 || q.FPS == 0)
}

// ProfileFromJSON reads the profile out of a stored test result.
func ProfileFromJSON(raw []byte) (Profile, bool) {
	p, _, ok := MeasureFromJSON(raw)
	return p, ok
}

// MeasureFromJSON also returns the bitrate measured, in kb/s.
func MeasureFromJSON(raw []byte) (Profile, int, bool) {
	if len(raw) == 0 {
		return Profile{}, 0, false
	}
	var r Result
	if err := json.Unmarshal(raw, &r); err != nil {
		return Profile{}, 0, false
	}
	p, ok := ProfileOf(r)
	return p, r.BitrateKbps, ok
}

// Locked reports whether the profile constrains anything.
func (p Profile) Locked() bool { return p.Quality != "" }

// String describes the profile in full, e.g. "FHD H264 · 50 i/s · 4-8 Mb/s · FR".
func (p Profile) String() string {
	if !p.Locked() {
		return "non verrouillée"
	}
	parts := []string{strings.TrimSpace(p.Quality + " " + strings.ToUpper(p.Codec))}
	if p.FPS > 0 {
		parts = append(parts, strconv.Itoa(p.FPS)+" i/s")
	}
	if p.Bitrate != "" {
		parts = append(parts, p.Bitrate+" Mb/s")
	}
	if p.Lang != "" {
		parts = append(parts, p.Lang)
	}
	return strings.Join(parts, " · ")
}

// Markers that describe a stream's quality or codec inside a channel name.
var markers = map[string]bool{
	"sd": true, "hd": true, "fhd": true, "uhd": true, "qhd": true, "4k": true, "8k": true,
	"hevc": true, "h265": true, "h.265": true, "h264": true, "h.264": true, "avc": true,
	"mpeg2": true, "av1": true, "vp9": true,
	"25fps": true, "30fps": true, "50fps": true, "60fps": true,
	"2160p": true, "1440p": true, "1080p": true, "1080i": true, "720p": true, "576p": true, "576i": true, "480p": true,
}

// Providers disguise some brand names ("B3in Sports").
var disguiseRe = regexp.MustCompile(`(?i)\bb3in\b`)

// BaseName reduces what a provider calls a stream to the bare name of the
// channel: "FR: TF1 FHD (HEVC) ✔" -> "TF1". Quality, codec and language
// markers go, as well as decorations; they are replaced by what was measured,
// which is kept apart from the name.
func BaseName(name string) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.So, r), unicode.Is(unicode.Sk, r), unicode.Is(unicode.Lm, r),
			unicode.Is(unicode.Mn, r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r):
			return ' ' // symbols, emoji, superscript letters ("ᴴᴰ"), variation selectors
		}
		return r
	}, name)
	clean = disguiseRe.ReplaceAllString(clean, "beIN")
	var kept []string
	for _, w := range strings.Fields(clean) {
		if !markers[strings.ToLower(strings.Trim(w, "()[]{}|-_.,;:*"))] {
			kept = append(kept, w)
		}
	}
	base := lang.Strip(strings.Trim(strings.Join(kept, " "), " -:_.,;*~#"))
	base = strings.Trim(base, " -|:_.,;*~#")
	base = strings.TrimSpace(strings.NewReplacer("()", "", "[]", "", "{}", "").Replace(base))
	if base == "" {
		return strings.TrimSpace(name)
	}
	return base
}
