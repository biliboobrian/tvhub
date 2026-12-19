package store

import (
	"fmt"
	"path/filepath"
	"testing"

	"tvhub/internal/m3u"
	"tvhub/internal/probe"
)

func result(height int, codec string, fps float64, kbps int) []byte {
	return []byte(fmt.Sprintf(`{"ok":true,"verdict":"good","score":90,"height":%d,"width":%d,"video_codec":%q,"fps":%g,"bitrate_kbps":%d,"stable":true}`,
		height, height*16/9, codec, fps, kbps))
}

// One name, one channel per profile: streams that differ never share a channel.
func TestChannelsHoldOneProfile(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, _ := s.CreatePlaylist(Playlist{Name: "P"})
	names := []string{"FR: TF1 FHD", "TF1 HD [FR]", "FR | TF1 FHD ✔️", "UK: TF1 FHD", "FR - TF1"}
	var in []m3u.Entry
	for i, n := range names {
		in = append(in, m3u.Entry{Name: n, URL: fmt.Sprintf("http://x/%d", i), Key: fmt.Sprint(i)})
	}
	if _, err := s.ReplaceEntries(p.ID, in); err != nil {
		t.Fatal(err)
	}
	es, _ := s.AllEntries(EntryFilter{PlaylistID: p.ID})
	if len(es) != 5 || es[0].Lang != "FR" || es[3].Lang != "EN" {
		t.Fatalf("entries: %+v", es)
	}
	test := func(e Entry, raw []byte) {
		t.Helper()
		if err := s.SaveTest(e, "good", 90, raw); err != nil {
			t.Fatal(err)
		}
	}
	test(es[0], result(1080, "h264", 50, 6000)) // FHD 50 4-8 FR
	test(es[1], result(720, "h264", 50, 3000))  // HD: another channel
	test(es[2], result(1080, "h264", 50, 7000)) // same as the first
	test(es[3], result(1080, "h264", 50, 6000)) // another language
	// es[4] is not tested yet.

	// Everything is added to one channel: only what matches stays in it.
	ids, err := s.ImportEntries(ImportRequest{Mode: ImportMerge, EntryIDs: []int64{es[0].ID, es[1].ID, es[2].ID, es[3].ID, es[4].ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 3 {
		t.Fatalf("channels touched: %v", ids)
	}
	chans, _ := s.ListChannels()
	if len(chans) != 3 {
		t.Fatalf("got %d channels, want 3", len(chans))
	}
	byProfile := map[probe.Profile]Channel{}
	for _, c := range chans {
		if c.Name != "TF1" {
			t.Errorf("channel name %q, want TF1", c.Name)
		}
		byProfile[c.Profile()] = c
	}
	main := byProfile[probe.Profile{Quality: "FHD", Codec: "h264", FPS: 50, Bitrate: "4-8", Lang: "FR"}]
	if len(main.Sources) != 3 { // es[0], es[2] and the untested es[4]
		t.Fatalf("main channel: %+v", main)
	}
	if c := byProfile[probe.Profile{Quality: "HD", Codec: "h264", FPS: 50, Bitrate: "2-4", Lang: "FR"}]; len(c.Sources) != 1 {
		t.Errorf("HD channel: %+v", c)
	}
	if c := byProfile[probe.Profile{Quality: "FHD", Codec: "h264", FPS: 50, Bitrate: "4-8", Lang: "EN"}]; len(c.Sources) != 1 {
		t.Errorf("EN channel: %+v", c)
	}

	// A little outside the bitrate class: the source stays where it is.
	test(es[2], result(1080, "h264", 50, 8500))
	if c, _ := s.GetChannel(main.ID); len(c.Sources) != 3 {
		t.Fatalf("after a small bitrate change: %d sources", len(c.Sources))
	}
	// The untested stream turns out to be 25 i/s: it leaves for its own channel.
	test(es[4], result(1080, "h264", 25, 6000))
	if c, _ := s.GetChannel(main.ID); len(c.Sources) != 2 {
		t.Fatalf("after the test of the last source: %d sources", len(c.Sources))
	}
	chans, _ = s.ListChannels()
	if len(chans) != 4 {
		t.Fatalf("got %d channels, want 4", len(chans))
	}
	// Tested again as HD, it joins the existing HD channel... of its bitrate.
	test(es[4], result(720, "h264", 50, 3100))
	chans, _ = s.ListChannels()
	var hd Channel
	for _, c := range chans {
		if c.Quality == "HD" {
			hd = c
		}
	}
	if len(hd.Sources) != 2 || len(chans) != 3 {
		t.Fatalf("HD channel after regrouping: %+v (channels: %d)", hd, len(chans))
	}
}

func TestSyncLogos(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, g := range []string{"a", "b", "c"} {
		icon := "https://good.example/tf1.png"
		if i == 0 {
			icon = "http://other.example/tf1.png" // outvoted
		}
		if _, err := s.db.Exec(`INSERT INTO epg_sources (name, url) VALUES (?, ?)`, g, "http://"+g); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO epg_channels (source_id, xmltv_id, name, icon) VALUES (?, 'TF1.fr', 'TF1', ?), (?, 'M6.fr', 'M6', 'https://a.frhttps://b.fr/x.png')`, i+1, icon, i+1); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(c Channel) Channel {
		t.Helper()
		c.Enabled = true
		out, err := s.CreateChannel(c)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	guide := mk(Channel{Name: "TF1", TvgID: "tf1.FR", Logo: "/images/relative.png"})
	sibling := mk(Channel{Name: "tf1", Logo: "http://provider.example/tf1.png"})
	manual := mk(Channel{Name: "TF1", TvgID: "TF1.fr", Logo: "https://mine.example/tf1.png", LogoManual: true})
	broken := mk(Channel{Name: "M6", TvgID: "M6.fr", Logo: "/logos/m6.png"})
	own := mk(Channel{Name: "Arte", Logo: "https://provider.example/arte.png"})

	if n, err := s.SyncLogos(nil); err != nil || n != 3 {
		t.Fatalf("SyncLogos = %d, %v", n, err)
	}
	logo := func(c Channel) string {
		t.Helper()
		got, err := s.GetChannel(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Logo
	}
	for name, c := range map[string]struct {
		ch   Channel
		want string
	}{
		"guide icon, most voted":      {guide, "https://good.example/tf1.png"},
		"same name takes the guide's": {sibling, "https://good.example/tf1.png"},
		"typed by hand":               {manual, "https://mine.example/tf1.png"},
		"unusable logo is dropped":    {broken, ""},
		"usable logo is kept":         {own, "https://provider.example/arte.png"},
	} {
		if got := logo(c.ch); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if n, _ := s.SyncLogos(nil); n != 0 {
		t.Errorf("second run changed %d channels", n)
	}
}
