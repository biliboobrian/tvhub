package probe

import "testing"

func TestRate(t *testing.T) {
	cases := []struct {
		name    string
		r       Result
		early   bool
		verdict string
		level   string
		stable  bool
	}{
		{"healthy 1080p", Result{Height: 1080, VideoCodec: "h264", BitrateKbps: 6000, Speed: 1.2}, false, Good, "ok", true},
		{"healthy hevc 4k", Result{Height: 2160, VideoCodec: "hevc", BitrateKbps: 9000, Speed: 1}, false, Good, "ok", true},
		{"slightly thin 1080p", Result{Height: 1080, VideoCodec: "h264", BitrateKbps: 3200, Speed: 1}, false, Good, "low", true},
		{"starved 1080p", Result{Height: 1080, VideoCodec: "h264", BitrateKbps: 900, Speed: 1}, false, Poor, "very_low", true},
		{"slower than live", Result{Height: 720, VideoCodec: "h264", BitrateKbps: 3000, Speed: 0.7}, false, Fair, "ok", false},
		{"cut by the source", Result{Height: 720, VideoCodec: "h264", BitrateKbps: 3000, Speed: 1, Stalls: 1}, true, Poor, "ok", false},
		{"radio", Result{AudioCodec: "aac", BitrateKbps: 128, Speed: 1}, false, Good, "", true},
	}
	for _, c := range cases {
		r := c.r
		rate(&r, c.early)
		if r.Verdict != c.verdict || r.BitrateLevel != c.level || r.Stable != c.stable {
			t.Errorf("%s: verdict=%s level=%q stable=%v score=%d notes=%v", c.name, r.Verdict, r.BitrateLevel, r.Stable, r.Score, r.Notes)
		}
	}
}

func TestProfileNaming(t *testing.T) {
	names := map[string]string{
		"TF1 FHD":               "TF1",
		"FR: TF1 HD":            "TF1",
		"|FR| TF1 ᴴᴰ ✔️":        "TF1",
		"Canal+ 4K (HEVC)":      "Canal+",
		"M6 1080p H.265":        "M6",
		"France 2":              "France 2",
		"UK | Sky News [50FPS]": "Sky News",
		"Canal+ Sport FR HD":    "Canal+ Sport",
		"B3in Sports 2":         "beIN Sports 2",
		"AL JAZEERA":            "AL JAZEERA",
		"HD":                    "HD", // nothing would be left
	}
	for in, want := range names {
		if got := BaseName(in); got != want {
			t.Errorf("BaseName(%q) = %q, want %q", in, got, want)
		}
	}
	p, ok := ProfileOf(Result{OK: true, Height: 1080, VideoCodec: "h264", FPS: 49.97, BitrateKbps: 6200, Languages: []string{"EN"}})
	want := Profile{Quality: "FHD", Codec: "h264", FPS: 50, Bitrate: "4-8", Lang: "EN"}
	if !ok || p != want || p.String() != "FHD H264 · 50 i/s · 4-8 Mb/s · EN" {
		t.Errorf("1080p h264: %+v %q", p, p.String())
	}
	if fr := p.WithLang("FR"); fr.Lang != "FR" || p.WithLang("").Lang != "EN" {
		t.Errorf("WithLang: %+v", fr)
	}
	low := want
	low.Bitrate, low.Lang = "2-4", "FR"
	if !want.Playable(low) || want == low {
		t.Error("bitrate and language separate channels but do not prevent playing")
	}
	hevc := want
	hevc.Codec = "hevc"
	if want.Playable(hevc) {
		t.Error("another codec cannot be played on the channel")
	}
	p, _ = ProfileOf(Result{OK: true, Height: 2160, VideoCodec: "h265", FPS: 29.97, BitrateKbps: 22000})
	if p != (Profile{Quality: "4K", Codec: "hevc", FPS: 30, Bitrate: "15+"}) {
		t.Errorf("4k hevc: %+v", p)
	}
	p, _ = ProfileOf(Result{OK: true, AudioCodec: "aac", BitrateKbps: 128})
	if p.Quality != "Audio" || !p.Locked() || p.FPS != 0 {
		t.Errorf("radio: %+v", p)
	}
	if _, ok := ProfileOf(Result{}); ok {
		t.Error("a failed test has no profile")
	}
}
