package store

import (
	"path/filepath"
	"testing"
	"time"

	"tvhub/internal/journal"
)

func TestJournal(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Now().UnixMilli()
	old := time.Now().AddDate(0, 0, -JournalDays-1).UnixMilli()
	if err := s.AddJournal([]journal.Event{
		{At: old, Level: journal.Info, Kind: journal.System, Message: "vieux"},
		{At: now, Level: journal.Info, Kind: journal.Access, Channel: "France 2", Message: "Lecteur 10.0.0.2 connecté"},
		{At: now, Level: journal.Warn, Kind: journal.Stream, Channel: "France 2", Message: "Tampon vide"},
		{At: now, Level: journal.Error, Kind: journal.System, Message: "api: boom", Detail: "tvhub/internal/api.fail\n\tapi.go:1"},
		{At: now, Level: journal.Info, Kind: journal.Stream, Channel: "100% Sport", Message: "Flux démarré"},
	}); err != nil {
		t.Fatal(err)
	}
	list := func(f JournalFilter) []string {
		t.Helper()
		events, err := s.Journal(f)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, e := range events {
			out = append(out, e.Message)
		}
		return out
	}
	same := func(what string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: %q, want %q", what, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%s: %q, want %q", what, got, want)
			}
		}
	}
	same("all, most recent first", list(JournalFilter{}), "Flux démarré", "api: boom", "Tampon vide", "Lecteur 10.0.0.2 connecté", "vieux")
	same("warnings and errors", list(JournalFilter{Level: journal.Warn}), "api: boom", "Tampon vide")
	same("errors", list(JournalFilter{Level: journal.Error}), "api: boom")
	same("kind", list(JournalFilter{Kind: journal.Stream}), "Flux démarré", "Tampon vide")
	same("channel", list(JournalFilter{Query: "france tampon"}), "Tampon vide")
	same("detail", list(JournalFilter{Query: "api.fail"}), "api: boom")
	same("literal %", list(JournalFilter{Query: "100%"}), "Flux démarré")
	same("page", list(JournalFilter{Limit: 2}), "Flux démarré", "api: boom")
	same("older", list(JournalFilter{Before: 4, Limit: 2}), "Tampon vide", "Lecteur 10.0.0.2 connecté")
	same("newer", list(JournalFilter{After: 4}), "Flux démarré")

	if err := s.PruneJournal(); err != nil {
		t.Fatal(err)
	}
	if got := list(JournalFilter{}); len(got) != 4 {
		t.Fatalf("after pruning: %q", got)
	}
	if err := s.ClearJournal(); err != nil {
		t.Fatal(err)
	}
	if got := list(JournalFilter{}); len(got) != 0 {
		t.Fatalf("after clearing: %q", got)
	}
}
