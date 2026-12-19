package store

import (
	"path/filepath"
	"testing"
)

func TestNumberChannels(t *testing.T) {
	src := []Source{{Enabled: true}}
	ch := func(id int64, name string, pos int, q string, fps int, on bool) Channel {
		return Channel{ID: id, Name: name, pos: pos, Quality: q, Codec: "h264", FPS: fps, Bitrate: "4-8", Enabled: on, Sources: src}
	}
	got := numberChannels([]Channel{
		ch(1, "TF1", 1, "HD", 25, true),
		ch(2, "France 2", 2, "FHD", 50, false), // off: its name takes no number
		ch(3, "M6", 3, "SD", 25, true),
		ch(4, "tf1", 9, "FHD", 25, true),
		ch(5, "TF1", 9, "FHD", 50, true),
		ch(6, "M6", 9, "HD", 25, false),
	})
	want := []struct {
		id       int64
		number   int
		position int
	}{{5, 1001, 1}, {4, 1002, 1}, {1, 1003, 1}, {2, 0, 2}, {6, 0, 3}, {3, 1011, 3}}
	for i, w := range want {
		if c := got[i]; c.ID != w.id || c.Number != w.number || c.Position != w.position {
			t.Errorf("row %d: channel %d number %d position %d, want %+v", i, c.ID, c.Number, c.Position, w)
		}
	}
}

func TestMoveGroup(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, name := range []string{"TF1", "France 2", "M6", "TF1"} {
		if _, err := s.CreateChannel(Channel{Name: name, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.MoveGroup("m6", 1); err != nil {
		t.Fatal(err)
	}
	chans, err := s.ListChannels()
	if err != nil {
		t.Fatal(err)
	}
	names := ""
	for _, c := range chans {
		names += c.Name + ","
	}
	if names != "M6,TF1,TF1,France 2," {
		t.Fatalf("order: %s", names)
	}
}
