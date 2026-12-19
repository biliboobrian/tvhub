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
		"TF1 FHD":          "TF1",
		"FR: TF1 HD":       "FR: TF1",
		"Canal+ 4K (HEVC)": "Canal+",
		"M6 1080p H.265":   "M6",
		"France 2":         "France 2",
		"HD":               "HD", // nothing would be left
	}
	for in, want := range names {
		if got := BaseName(in); got != want {
			t.Errorf("BaseName(%q) = %q, want %q", in, got, want)
		}
	}
	p, ok := ProfileOf(Result{OK: true, Height: 1080, VideoCodec: "h264"})
	if !ok || p.Name("TF1") != "TF1 FHD" || p.String() != "FHD H264" {
		t.Errorf("1080p h264: %+v %q", p, p.Name("TF1"))
	}
	p, _ = ProfileOf(Result{OK: true, Height: 2160, VideoCodec: "h265"})
	if p.Name("TF1") != "TF1 4K HEVC" {
		t.Errorf("4k hevc: %q", p.Name("TF1"))
	}
	p, _ = ProfileOf(Result{OK: true, AudioCodec: "aac"})
	if p.Name("FIP") != "FIP" || !p.Locked() {
		t.Errorf("radio: %+v", p)
	}
	if _, ok := ProfileOf(Result{}); ok {
		t.Error("a failed test has no profile")
	}
}
