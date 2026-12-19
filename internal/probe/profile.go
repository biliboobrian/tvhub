package probe

import (
	"encoding/json"
	"strings"
)

// Profile is what a channel is locked to: a picture quality and a video
// codec. Every source of a channel must have the profile of the channel, so
// that a player never sees the stream change nature on a failover.
type Profile struct {
	Quality string `json:"quality"` // "SD", "HD", "FHD", "QHD", "4K" or "Audio"; "" = none
	Codec   string `json:"codec"`   // "h264", "hevc", "mpeg2", "av1"… (audio codec for "Audio")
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
		return Profile{Quality: qualityOf(r.Height), Codec: normalizeCodec(r.VideoCodec)}, true
	case r.AudioCodec != "":
		return Profile{Quality: "Audio", Codec: normalizeCodec(r.AudioCodec)}, true
	}
	return Profile{}, false
}

// ProfileFromJSON reads the profile out of a stored test result.
func ProfileFromJSON(raw []byte) (Profile, bool) {
	if len(raw) == 0 {
		return Profile{}, false
	}
	var r Result
	if err := json.Unmarshal(raw, &r); err != nil {
		return Profile{}, false
	}
	return ProfileOf(r)
}

// Locked reports whether the profile constrains anything.
func (p Profile) Locked() bool { return p.Quality != "" }

// String describes the profile in full, e.g. "FHD H264".
func (p Profile) String() string {
	if !p.Locked() {
		return "non verrouillée"
	}
	return strings.TrimSpace(p.Quality + " " + strings.ToUpper(p.Codec))
}

// Label is the suffix a channel name gets: the quality, plus the codec when
// it is not the ubiquitous H.264 ("FHD", "FHD HEVC"). Radios get none.
func (p Profile) Label() string {
	if !p.Locked() || p.Quality == "Audio" {
		return ""
	}
	if p.Codec == "" || p.Codec == "h264" {
		return p.Quality
	}
	return p.Quality + " " + strings.ToUpper(p.Codec)
}

// Name builds the name of a channel of this profile, e.g. "TF1" -> "TF1 FHD".
func (p Profile) Name(base string) string {
	return strings.TrimSpace(base + " " + p.Label())
}

// Markers that describe a stream's quality or codec inside a channel name.
var markers = map[string]bool{
	"sd": true, "hd": true, "fhd": true, "uhd": true, "qhd": true, "4k": true, "8k": true,
	"hevc": true, "h265": true, "h.265": true, "h264": true, "h.264": true, "avc": true,
	"mpeg2": true, "av1": true, "vp9": true,
	"2160p": true, "1440p": true, "1080p": true, "1080i": true, "720p": true, "576p": true, "576i": true, "480p": true,
}

// BaseName removes the quality and codec markers from a channel name:
// "TF1 FHD (HEVC)" -> "TF1". What the provider wrote there is replaced by
// what was measured.
func BaseName(name string) string {
	var kept []string
	for _, w := range strings.Fields(name) {
		if !markers[strings.ToLower(strings.Trim(w, "()[]{}|-_.,;:*"))] {
			kept = append(kept, w)
		}
	}
	base := strings.TrimRight(strings.Join(kept, " "), " -|:_.,;")
	if base == "" {
		return strings.TrimSpace(name)
	}
	return base
}
