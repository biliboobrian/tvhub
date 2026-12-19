package store

import (
	"path/filepath"
	"testing"
	"time"

	"tvhub/internal/epg"
)

// A channel tied to a guide channel that never has programmes moves to a
// filled guide channel of the same name; a filled one is left alone.
func TestAutoMatchPrefersFilledGuide(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	provider, _, _ := s.AddEPGSource("fournisseur", "http://p/xmltv.php", 0)
	public, _, _ := s.AddEPGSource("public", "http://g/fr.xml", 0)
	if err := s.ReplaceEPGChannels(provider.ID, []epg.Channel{
		{ID: "dazn1.de", Names: []string{"DAZN 1"}}, {ID: "tf1.prov", Names: []string{"TF1"}}, {ID: "arte.prov", Names: []string{"Arte"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceEPGChannels(public.ID, []epg.Channel{
		{ID: "DAZN1.fr", Names: []string{"DAZN 1"}}, {ID: "TF1.fr", Names: []string{"TF1"}},
	}); err != nil {
		t.Fatal(err)
	}
	dazn, _ := s.CreateChannel(Channel{Name: "DAZN 1", TvgID: "dazn1.de", Enabled: true})
	tf1, _ := s.CreateChannel(Channel{Name: "TF1", TvgID: "tf1.prov", Enabled: true})
	arte, _ := s.CreateChannel(Channel{Name: "Arte", TvgID: "arte.prov", Enabled: true})
	fresh, _ := s.CreateChannel(Channel{Name: "DAZN 1", Enabled: true})

	// Guides whose programmes were never counted are read again.
	s.db.Exec(`UPDATE epg_sources SET last_attempt = ?, last_refresh = ?`, time.Now().Unix(), time.Now().Unix())
	if due, err := s.EPGSourcesDue(24 * time.Hour); err != nil || len(due) != 2 {
		t.Fatalf("due before counting: %d, %v", len(due), err)
	}

	// Nothing counted yet: ids known to a guide are trusted.
	if n, err := s.AutoMatchEPG(); err != nil || n != 1 {
		t.Fatalf("before counting: %d matched, %v", n, err)
	}
	if err := s.SetEPGProgrammeCounts(provider.ID, map[string]int{"tf1.prov": 12}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetEPGProgrammeCounts(public.ID, map[string]int{"dazn1.fr": 40, "tf1.fr": 30}); err != nil {
		t.Fatal(err)
	}
	if n, err := s.AutoMatchEPG(); err != nil || n != 2 {
		t.Fatalf("after counting: %d matched, %v", n, err)
	}
	want := map[int64]string{dazn.ID: "DAZN1.fr", tf1.ID: "tf1.prov", arte.ID: "arte.prov", fresh.ID: "DAZN1.fr"}
	for id, tvg := range want {
		if c, _ := s.GetChannel(id); c.TvgID != tvg {
			t.Errorf("%s: guide %q, want %q", c.Name, c.TvgID, tvg)
		}
	}
	if n, _ := s.AutoMatchEPG(); n != 0 {
		t.Errorf("stable state matched %d again", n)
	}
	// Reading the channels again keeps what was counted.
	if err := s.ReplaceEPGChannels(provider.ID, []epg.Channel{{ID: "dazn1.de", Names: []string{"DAZN 1"}}}); err != nil {
		t.Fatal(err)
	}
	var count int
	s.db.QueryRow(`SELECT programmes FROM epg_channels WHERE xmltv_id = 'dazn1.de'`).Scan(&count)
	if count != 0 {
		t.Errorf("count after re-read = %d", count)
	}
}
