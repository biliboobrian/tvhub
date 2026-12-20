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
