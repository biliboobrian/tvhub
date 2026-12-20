package store

import (
	"path/filepath"
	"testing"

	"tvhub/internal/m3u"
)

// A database of a version that stored films and episodes loses them when
// it is opened, except in the playlists that ask to keep them.
func TestPurgeVOD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	entries := []m3u.Entry{
		{Name: "TF1", URL: "http://p.example/live/u/p/1.ts", Key: "1"},
		{Name: "Film", URL: "http://p.example/movie/u/p/2.mkv", Key: "2"},
		{Name: "Série S01 E01", URL: "http://p.example/series/u/p/3.mp4", Key: "3"},
	}
	live, _ := s.CreatePlaylist(Playlist{Name: "live"})
	all, _ := s.CreatePlaylist(Playlist{Name: "all", KeepVOD: true})
	for _, p := range []Playlist{live, all} {
		if _, err := s.ReplaceEntries(p.ID, entries); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatal(err)
	}
	s.Close()

	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for id, want := range map[int64]int{live.ID: 1, all.ID: 3} {
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM entries WHERE playlist_id = ?`, id).Scan(&n)
		p, _ := s.GetPlaylist(id)
		if n != want || p.EntryCount != want {
			t.Errorf("playlist %d: %d entries, count %d, want %d", id, n, p.EntryCount, want)
		}
	}
}
