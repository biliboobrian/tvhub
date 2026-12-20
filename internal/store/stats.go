package store

// Count is one bar of a breakdown: so many rows have this value.
type Count struct {
	Label string `json:"label"`
	N     int    `json:"n"`
}

// PlaylistStats sums up one playlist or portal.
type PlaylistStats struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Entries   int    `json:"entries"`
	Sources   int    `json:"sources"` // channel sources that come from it
	Good      int    `json:"good"`
	Fair      int    `json:"fair"`
	Poor      int    `json:"poor"`
	Dead      int    `json:"dead"`
	LastError string `json:"last_error"`
}

// Stats is everything the statistics screen shows about what is stored. The
// default language is not applied: these are the figures of the whole base.
type Stats struct {
	Playlists      int `json:"playlists"`
	Portals        int `json:"portals"`
	PlaylistErrors int `json:"playlist_errors"` // playlists and portals whose last reading failed
	Entries        int `json:"entries"`
	EntriesTested  int `json:"entries_tested"`

	Channels         int `json:"channels"`
	ChannelNames     int `json:"channel_names"` // a name counts once, whatever its qualities
	ChannelsEnabled  int `json:"channels_enabled"`
	ChannelsGuide    int `json:"channels_guide"`    // tied to a guide channel that has programmes
	ChannelsNoSource int `json:"channels_nosource"` // nothing left to play

	Sources        int `json:"sources"`
	SourcesEnabled int `json:"sources_enabled"`
	SourcesTested  int `json:"sources_tested"`
	SourcesFailing int `json:"sources_failing"` // at least one failed playback in a row
	SourcesManual  int `json:"sources_manual"`  // added by hand, or whose playlist is gone

	Guides          int `json:"guides"`
	GuideChannels   int `json:"guide_channels"`
	GuideProgrammes int `json:"guide_programmes"` // stored: those of the channels tvhub has

	TestsKept int   `json:"tests_kept"` // past results in the history
	DBBytes   int64 `json:"db_bytes"`
	DBFree    int64 `json:"db_free"` // bytes of the file that hold nothing

	EntryVerdicts   []Count         `json:"entry_verdicts"`
	SourceVerdicts  []Count         `json:"source_verdicts"`
	EntryLangs      []Count         `json:"entry_langs"`
	ChannelQuality  []Count         `json:"channel_quality"`
	ChannelCodecs   []Count         `json:"channel_codecs"`
	ChannelLangs    []Count         `json:"channel_langs"`
	ChannelGroups   []Count         `json:"channel_groups"`
	SourcesPerChan  []Count         `json:"sources_per_channel"`
	TopPlaylists    []PlaylistStats `json:"top_playlists"`
	PlaylistsListed int             `json:"playlists_listed"`
}

// topPlaylists is the number of playlists detailed by Stats.
const topPlaylists = 20

// counts runs a query that gives a label and a number per row.
func (s *Store) counts(query string, args ...any) ([]Count, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Count{}
	for rows.Next() {
		var c Count
		if err := rows.Scan(&c.Label, &c.N); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) Stats() (Stats, error) {
	var st Stats
	one := func(query string, dest ...any) error { return s.db.QueryRow(query).Scan(dest...) }

	if err := one(`SELECT COALESCE(SUM(kind != 'stalker'), 0), COALESCE(SUM(kind = 'stalker'), 0),
		COALESCE(SUM(last_error != ''), 0) FROM playlists`, &st.Playlists, &st.Portals, &st.PlaylistErrors); err != nil {
		return st, err
	}
	if err := one(`SELECT COUNT(*) FROM entries`, &st.Entries); err != nil {
		return st, err
	}
	if err := one(`SELECT COUNT(*), COUNT(DISTINCT name), COALESCE(SUM(enabled), 0),
		COALESCE(SUM(tvg_id != '' AND EXISTS (SELECT 1 FROM epg_programmes p WHERE p.xmltv_id = channels.tvg_id)), 0),
		COALESCE(SUM(NOT EXISTS (SELECT 1 FROM sources s WHERE s.channel_id = channels.id AND s.enabled)), 0)
		FROM channels`, &st.Channels, &st.ChannelNames, &st.ChannelsEnabled, &st.ChannelsGuide, &st.ChannelsNoSource); err != nil {
		return st, err
	}
	if err := one(`SELECT COUNT(*), COALESCE(SUM(enabled), 0), COALESCE(SUM(tested_at > 0), 0),
		COALESCE(SUM(fail_count > 0), 0), COALESCE(SUM(playlist_id IS NULL), 0) FROM sources`,
		&st.Sources, &st.SourcesEnabled, &st.SourcesTested, &st.SourcesFailing, &st.SourcesManual); err != nil {
		return st, err
	}
	if err := one(`SELECT COUNT(*), COALESCE(SUM(channel_count), 0) FROM epg_sources`, &st.Guides, &st.GuideChannels); err != nil {
		return st, err
	}
	if err := one(`SELECT COUNT(*) FROM epg_programmes`, &st.GuideProgrammes); err != nil {
		return st, err
	}
	if err := one(`SELECT COUNT(*) FROM entry_test_history`, &st.TestsKept); err != nil {
		return st, err
	}
	var pages, pageSize, free int64
	if err := one(`PRAGMA page_count`, &pages); err != nil {
		return st, err
	}
	if err := one(`PRAGMA page_size`, &pageSize); err != nil {
		return st, err
	}
	if err := one(`PRAGMA freelist_count`, &free); err != nil {
		return st, err
	}
	st.DBBytes, st.DBFree = pages*pageSize, free*pageSize

	// Only the results of the streams as they are now: a result whose
	// stream is gone, or points elsewhere, is left out.
	const liveTests = `FROM entry_tests t WHERE EXISTS
		(SELECT 1 FROM entries e WHERE e.playlist_id = t.playlist_id AND e.key = t.key AND e.url = t.url)`
	var err error
	if st.EntryVerdicts, err = s.counts(`SELECT t.verdict, COUNT(*) ` + liveTests + ` GROUP BY 1`); err != nil {
		return st, err
	}
	for _, c := range st.EntryVerdicts {
		st.EntriesTested += c.N
	}
	if st.SourceVerdicts, err = s.counts(`SELECT COALESCE(json_extract(test_result, '$.verdict'), ''), COUNT(*)
		FROM sources WHERE tested_at > 0 AND test_result != '' GROUP BY 1`); err != nil {
		return st, err
	}
	if st.EntryLangs, err = s.counts(`SELECT lang, COUNT(*) FROM entries GROUP BY 1 ORDER BY 2 DESC, 1`); err != nil {
		return st, err
	}
	for _, b := range []struct {
		dest  *[]Count
		query string
	}{
		{&st.ChannelQuality, `SELECT quality, COUNT(*) FROM channels GROUP BY 1 ORDER BY 2 DESC, 1`},
		{&st.ChannelCodecs, `SELECT codec, COUNT(*) FROM channels GROUP BY 1 ORDER BY 2 DESC, 1`},
		{&st.ChannelLangs, `SELECT lang, COUNT(*) FROM channels GROUP BY 1 ORDER BY 2 DESC, 1`},
		{&st.ChannelGroups, `SELECT grp, COUNT(*) FROM channels GROUP BY 1 ORDER BY 2 DESC, 1`},
		{&st.SourcesPerChan, `SELECT CASE WHEN n >= 5 THEN '5+' ELSE CAST(n AS TEXT) END, COUNT(*) FROM
			(SELECT (SELECT COUNT(*) FROM sources s WHERE s.channel_id = c.id) AS n FROM channels c)
			GROUP BY 1 ORDER BY 1`},
	} {
		if *b.dest, err = s.counts(b.query); err != nil {
			return st, err
		}
	}

	rows, err := s.db.Query(`SELECT id, kind, name, entry_count, last_error,
		(SELECT COUNT(*) FROM sources s WHERE s.playlist_id = playlists.id)
		FROM playlists ORDER BY entry_count DESC, name LIMIT ?`, topPlaylists)
	if err != nil {
		return st, err
	}
	st.TopPlaylists = []PlaylistStats{}
	at := map[int64]int{}
	for rows.Next() {
		var p PlaylistStats
		if err := rows.Scan(&p.ID, &p.Kind, &p.Name, &p.Entries, &p.LastError, &p.Sources); err != nil {
			rows.Close()
			return st, err
		}
		at[p.ID] = len(st.TopPlaylists)
		st.TopPlaylists = append(st.TopPlaylists, p)
	}
	if err := rows.Close(); err != nil {
		return st, err
	}
	st.PlaylistsListed = len(st.TopPlaylists)

	rows, err = s.db.Query(`SELECT t.playlist_id, t.verdict, COUNT(*) ` + liveTests + ` GROUP BY 1, 2`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var verdict string
		var n int
		if err := rows.Scan(&id, &verdict, &n); err != nil {
			return st, err
		}
		i, ok := at[id]
		if !ok {
			continue
		}
		p := &st.TopPlaylists[i]
		switch verdict {
		case "good":
			p.Good = n
		case "fair":
			p.Fair = n
		case "poor":
			p.Poor = n
		case "dead":
			p.Dead = n
		}
	}
	return st, rows.Err()
}
