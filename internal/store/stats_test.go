package store

import (
	"path/filepath"
	"testing"
	"time"

	"tvhub/internal/m3u"
)

// Stats counts what is stored; an empty base gives zeros, not an error.
func TestStats(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if st, err := s.Stats(); err != nil || st.Entries != 0 || st.Channels != 0 || st.DBBytes == 0 {
		t.Fatalf("empty base: %+v, %v", st, err)
	}

	p, err := s.CreatePlaylist(Playlist{Name: "liste", URL: "http://x/list.m3u"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplaceEntries(p.ID, []m3u.Entry{
		{Name: "FR: TF1", URL: "http://x/1"},
		{Name: "FR: M6", URL: "http://x/2"},
		{Name: "Canal", URL: "http://x/3"},
	}); err != nil {
		t.Fatal(err)
	}
	c, err := s.CreateChannel(Channel{Name: "TF1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateChannel(Channel{Name: "M6", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	src, err := s.AddSource(Source{ChannelID: c.ID, URL: "http://x/1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SourceFailed(src.ID); err != nil {
		t.Fatal(err)
	}

	st, err := s.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if st.Playlists != 1 || st.Portals != 0 || st.Entries != 3 {
		t.Errorf("playlists %d, portals %d, entries %d", st.Playlists, st.Portals, st.Entries)
	}
	if st.Channels != 2 || st.ChannelsEnabled != 1 || st.ChannelsNoSource != 1 {
		t.Errorf("channels %d, enabled %d, without source %d", st.Channels, st.ChannelsEnabled, st.ChannelsNoSource)
	}
	if st.Sources != 1 || st.SourcesFailing != 1 || st.SourcesManual != 1 {
		t.Errorf("sources %d, failing %d, manual %d", st.Sources, st.SourcesFailing, st.SourcesManual)
	}
	langs := 0
	for _, c := range st.EntryLangs {
		langs += c.N
	}
	if langs != 3 {
		t.Errorf("languages cover %d entries: %+v", langs, st.EntryLangs)
	}
	if len(st.TopPlaylists) != 1 || st.TopPlaylists[0].Entries != 3 {
		t.Errorf("playlists: %+v", st.TopPlaylists)
	}
}

// The playback history is summed up per day, channel and source; a source
// whose test is old is due, and one that no longer plays goes last.
func TestHistoryAndRetest(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.CreateChannel(Channel{Name: "TF1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := s.AddSource(Source{ChannelID: c.ID, Label: "a", URL: "http://x/a", Enabled: true})
	b, _ := s.AddSource(Source{ChannelID: c.ID, Label: "b", URL: "http://x/b", Enabled: true})

	now := time.Now().Unix()
	for _, p := range []PlaySession{
		{ChannelID: c.ID, Channel: "TF1", SourceID: a.ID, Source: "a", StartedAt: now - 100, Seconds: 60, Outcome: "stalled"},
		{ChannelID: c.ID, Channel: "TF1", SourceID: b.ID, Source: "b", StartedAt: now - 40, Seconds: 40, Outcome: "stopped"},
		{ChannelID: c.ID, Channel: "TF1", SourceID: a.ID, Source: "a", StartedAt: now - 200*86400, Seconds: 999, Outcome: "failed"},
	} {
		if err := s.AddPlaySession(p); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.PrunePlaySessions(); err != nil {
		t.Fatal(err)
	}
	h, err := s.PlayHistory()
	if err != nil {
		t.Fatal(err)
	}
	if h.Seconds != 100 || h.Stalled != 1 || h.Failed != 0 {
		t.Errorf("history: %+v", h)
	}
	if len(h.Channels) != 1 || h.Channels[0].Seconds != 100 {
		t.Errorf("channels: %+v", h.Channels)
	}
	if len(h.Sources) != 2 || h.Sources[0].Source != "a" || h.Sources[0].Stalled != 1 || !h.Sources[0].Exists {
		t.Errorf("sources: %+v", h.Sources)
	}

	due, err := s.SourcesDue(time.Now().Add(-time.Hour))
	if err != nil || len(due) != 2 {
		t.Fatalf("due: %+v, %v", due, err)
	}
	if err := s.SaveSourceTest(due[0], "dead", 0, []byte(`{"ok":false,"verdict":"dead","error":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if due, _ = s.SourcesDue(time.Now().Add(-time.Hour)); len(due) != 1 || due[0].ID != b.ID {
		t.Fatalf("due after a test: %+v", due)
	}
	if n, err := s.DemoteDeadSources(); err != nil || n != 1 {
		t.Fatalf("demoted in %d channels, %v", n, err)
	}
	ch, _ := s.GetChannel(c.ID)
	if len(ch.Sources) != 2 || ch.Sources[0].ID != b.ID {
		t.Errorf("order after the test: %+v", ch.Sources)
	}
	if n, _ := s.DemoteDeadSources(); n != 0 {
		t.Errorf("second pass changed %d channels", n)
	}
}
