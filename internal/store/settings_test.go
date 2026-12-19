package store

import (
	"errors"
	"path/filepath"
	"testing"

	"tvhub/internal/m3u"
)

func TestDefaultLanguage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := s.CreatePlaylist(Playlist{Name: "M3U", URL: "http://a/list.m3u"})
	if _, err := s.ReplaceEntries(p.ID, []m3u.Entry{
		{Name: "FR: TF1 HD", URL: "http://a/1", Group: "France"},
		{Name: "DE: ZDF", URL: "http://a/2", Group: "Germany"},
		{Name: "Arte", URL: "http://a/3", Group: "Divers"},
		{Name: "UK: TF1", URL: "http://a/4", Group: "UK"},
	}); err != nil {
		t.Fatal(err)
	}
	all, _, _ := s.ListEntries(EntryFilter{PlaylistID: p.ID}, 100, 0)
	if len(all) != 4 {
		t.Fatalf("no default language: %d entries", len(all))
	}
	if err := s.SetDefaultLang("français"); err == nil {
		t.Error("invalid language accepted")
	}
	if err := s.SetDefaultLang("fr"); err != nil || s.DefaultLang() != "FR" {
		t.Fatalf("set: %q, %v", s.DefaultLang(), err)
	}

	// Lists, counts, searches, groups and languages only know French.
	list, total, err := s.ListEntries(EntryFilter{PlaylistID: p.ID}, 100, 0)
	if err != nil || total != 1 || len(list) != 1 || list[0].Name != "FR: TF1 HD" {
		t.Fatalf("list: %+v, total %d, %v", list, total, err)
	}
	if found, total, _ := s.ListEntries(EntryFilter{Query: "tf1"}, 100, 0); total != 1 || len(found) != 1 {
		t.Errorf("search: %d of %d", len(found), total)
	}
	if ids, _ := s.EntryIDs(EntryFilter{PlaylistID: p.ID}); len(ids) != 1 {
		t.Errorf("ids: %v", ids)
	}
	if n, _ := s.CountEntries(EntryFilter{PlaylistID: p.ID, Verdict: "untested"}); n != 1 {
		t.Errorf("untested: %d", n)
	}
	// Asking for another language gives nothing.
	if _, total, _ := s.ListEntries(EntryFilter{PlaylistID: p.ID, Lang: "DE", HasLang: true}, 100, 0); total != 0 {
		t.Errorf("german entries listed: %d", total)
	}
	if gs, _ := s.ListGroups(p.ID); len(gs) != 1 {
		t.Errorf("groups: %+v", gs)
	}
	if ls, _ := s.ListLanguages(0); len(ls) != 1 {
		t.Errorf("languages: %+v", ls)
	}
	s.CreateChannel(Channel{Name: "TF1", Enabled: true})
	if counts, _ := s.KnownCounts(); counts[p.ID][""] != 1 {
		t.Errorf("known: %+v", counts)
	}

	// No import brings another language in.
	_, err = s.ImportEntries(ImportRequest{EntryIDs: []int64{all[0].ID, all[1].ID}, Mode: ImportMerge, Name: "Mix"})
	if !errors.Is(err, ErrLanguage) {
		t.Errorf("german stream imported: %v", err)
	}
	if _, err = s.ImportEntries(ImportRequest{EntryIDs: []int64{all[0].ID, all[2].ID}, Mode: ImportMerge, Name: "Mix"}); !errors.Is(err, ErrLanguage) {
		t.Errorf("stream of unknown language imported: %v", err)
	}
	if _, err := s.ImportEntries(ImportRequest{EntryIDs: []int64{all[0].ID}, Mode: ImportMerge, Name: "TF1"}); err != nil {
		t.Errorf("french stream refused: %v", err)
	}
	if kept := s.Allowed(all); len(kept) != 1 {
		t.Errorf("allowed: %d", len(kept))
	}

	// The setting survives a restart, and can be removed.
	s.Close()
	if s, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.DefaultLang() != "FR" {
		t.Errorf("after restart: %q", s.DefaultLang())
	}
	s.SetDefaultLang("")
	if _, total, _ := s.ListEntries(EntryFilter{PlaylistID: p.ID}, 100, 0); total != 4 {
		t.Errorf("after removal: %d", total)
	}
}
