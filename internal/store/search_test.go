package store

import (
	"path/filepath"
	"testing"

	"tvhub/internal/m3u"
)

func TestSearchAcrossPlaylists(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a, _ := s.CreatePlaylist(Playlist{Name: "M3U", URL: "http://a/list.m3u"})
	b, _ := s.CreatePlaylist(Playlist{Name: "Box", URL: "http://b/c", Kind: "stalker", MAC: "00:1A:79:00:00:01"})
	if _, err := s.ReplaceEntries(a.ID, []m3u.Entry{
		{Name: "FR: TF1 HD", URL: "http://a/1"}, {Name: "France 2", URL: "http://a/2"}, {Name: "TF1 Séries", URL: "http://a/3"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceEntries(b.ID, []m3u.Entry{{Name: "tf1 fhd", URL: "http://b/1"}, {Name: "Arte", URL: "http://b/2"}}); err != nil {
		t.Fatal(err)
	}

	all, total, err := s.ListEntries(EntryFilter{}, 100, 0)
	if err != nil || total != 5 || len(all) != 5 {
		t.Fatalf("everything: %d entries, total %d, %v", len(all), total, err)
	}
	found, total, err := s.ListEntries(EntryFilter{Query: "tf1"}, 2, 0)
	if err != nil || total != 3 || len(found) != 2 {
		t.Fatalf("search: %d entries, total %d, %v", len(found), total, err)
	}
	rest, _, _ := s.ListEntries(EntryFilter{Query: "tf1"}, 2, 2)
	if len(rest) != 1 || rest[0].PlaylistID != b.ID {
		t.Fatalf("second page: %+v", rest)
	}

	// Filters on the test work across playlists too.
	if err := s.SaveTest(rest[0], "good", 90, []byte(`{"ok":true,"verdict":"good"}`)); err != nil {
		t.Fatal(err)
	}
	good, total, err := s.ListEntries(EntryFilter{Query: "tf1", Verdict: "good"}, 100, 0)
	if err != nil || total != 1 || len(good) != 1 || good[0].ID != rest[0].ID || good[0].Test == nil {
		t.Fatalf("good ones: %+v, total %d, %v", good, total, err)
	}
	if _, total, _ = s.ListEntries(EntryFilter{Verdict: "untested"}, 100, 0); total != 4 {
		t.Fatalf("untested: %d, want 4", total)
	}
	if ids, _ := s.EntryIDs(EntryFilter{Query: "tf1"}); len(ids) != 3 {
		t.Fatalf("ids: %v", ids)
	}
	// One playlist is still one playlist.
	if _, total, _ = s.ListEntries(EntryFilter{PlaylistID: a.ID, Query: "tf1"}, 100, 0); total != 2 {
		t.Fatalf("playlist search: %d, want 2", total)
	}
	if langs, err := s.ListLanguages(0); err != nil || len(langs) == 0 {
		t.Fatalf("languages: %v %v", langs, err)
	}
}
