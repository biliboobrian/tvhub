package store

import (
	"path/filepath"
	"testing"
)

// A source that fails goes to the end of its channel; past MaxSourceFails
// failures in a row it is removed, and playing again clears the count.
func TestSourceFailed(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.CreateChannel(Channel{Name: "TF1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, label := range []string{"a", "b", "c"} {
		src, err := s.AddSource(Source{ChannelID: c.ID, Label: label, URL: "http://x/" + label, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, src.ID)
	}
	order := func() string {
		ch, _ := s.GetChannel(c.ID)
		out := ""
		for _, src := range ch.Sources {
			out += src.Label
		}
		return out
	}
	if _, removed, err := s.SourceFailed(ids[0]); err != nil || removed || order() != "bca" {
		t.Fatalf("first failure: removed %v, err %v, order %s", removed, err, order())
	}
	if err := s.SourceWorked(ids[0]); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= MaxSourceFails; i++ {
		if src, removed, err := s.SourceFailed(ids[0]); err != nil || removed || src.Fails != i {
			t.Fatalf("failure %d after it worked: %+v, removed %v, err %v", i, src, removed, err)
		}
	}
	if _, removed, err := s.SourceFailed(ids[0]); err != nil || !removed || order() != "bc" {
		t.Fatalf("one failure too many: removed %v, err %v, order %s", removed, err, order())
	}
	if _, _, err := s.SourceFailed(ids[0]); err != ErrNotFound {
		t.Errorf("failure of a removed source: %v", err)
	}
}

// Deleting a playlist takes away the sources the channels got from it, and
// only those.
func TestDeletePlaylistRemovesItsSources(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := s.CreatePlaylist(Playlist{Name: "liste", URL: "http://x/list.m3u"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreatePlaylist(Playlist{Name: "autre", URL: "http://y/list.m3u"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateChannel(Channel{Name: "TF1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []Source{
		{ChannelID: c.ID, URL: "http://x/1.ts", PlaylistID: p.ID, EntryKey: "k1", Enabled: true},
		{ChannelID: c.ID, URL: "http://y/1.ts", PlaylistID: other.ID, EntryKey: "k1", Enabled: true},
		{ChannelID: c.ID, URL: "http://z/1.ts", Enabled: true},
	} {
		added, err := s.AddSource(src)
		if err != nil {
			t.Fatal(err)
		}
		if src.PlaylistID != 0 { // as an import from the playlist records it
			if _, err := s.db.Exec(`UPDATE sources SET playlist_id = ?, entry_key = ? WHERE id = ?`, src.PlaylistID, src.EntryKey, added.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	channels, err := s.DeletePlaylist(p.ID)
	if err != nil || len(channels) != 1 || channels[0] != c.ID {
		t.Fatalf("channels touched: %v, %v", channels, err)
	}
	got, err := s.GetChannel(c.ID)
	if err != nil || len(got.Sources) != 2 || got.Sources[0].URL != "http://y/1.ts" || got.Sources[1].URL != "http://z/1.ts" {
		t.Fatalf("sources left: %+v, %v", got.Sources, err)
	}
	if _, err := s.DeletePlaylist(p.ID); err != ErrNotFound {
		t.Fatalf("deleting it twice: %v", err)
	}
}
