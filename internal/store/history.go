package store

import (
	"encoding/json"
	"time"
)

// Playback history: one row per connection to a source, kept HistoryDays.
// It refers to channels, sources and playlists by id without constraint, and
// keeps their names: the history outlives what it is about.
const historySchema = `
CREATE TABLE IF NOT EXISTS play_sessions (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	channel_id  INTEGER NOT NULL DEFAULT 0,
	channel     TEXT NOT NULL DEFAULT '',
	source_id   INTEGER NOT NULL DEFAULT 0,
	source      TEXT NOT NULL DEFAULT '',
	playlist_id INTEGER NOT NULL DEFAULT 0,
	started_at  INTEGER NOT NULL,
	seconds     INTEGER NOT NULL DEFAULT 0,
	bytes       INTEGER NOT NULL DEFAULT 0,
	outcome     TEXT NOT NULL, -- stopped, ended, stalled or failed: see stream.Session
	error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS play_sessions_started ON play_sessions(started_at);
`

// HistoryDays is how long the playback history is kept.
const HistoryDays = 90

// PlaySession is one connection to the source of a channel.
type PlaySession struct {
	ChannelID  int64
	Channel    string
	SourceID   int64
	Source     string
	PlaylistID int64
	StartedAt  int64
	Seconds    int
	Bytes      int64
	Outcome    string
	Error      string
}

func (s *Store) AddPlaySession(p PlaySession) error {
	_, err := s.db.Exec(`INSERT INTO play_sessions (channel_id, channel, source_id, source, playlist_id, started_at, seconds, bytes, outcome, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ChannelID, p.Channel, p.SourceID, p.Source, p.PlaylistID, p.StartedAt, p.Seconds, p.Bytes, p.Outcome, p.Error)
	return err
}

// PrunePlaySessions forgets the history older than HistoryDays.
func (s *Store) PrunePlaySessions() error {
	_, err := s.db.Exec(`DELETE FROM play_sessions WHERE started_at < ?`, time.Now().AddDate(0, 0, -HistoryDays).Unix())
	return err
}

// PlayDay sums up the playback of one day.
type PlayDay struct {
	Day     string `json:"day"` // 2006-01-02, in the time zone of the server
	Seconds int    `json:"seconds"`
	Stalled int    `json:"stalled"`
	Failed  int    `json:"failed"`
}

// PlayChannel sums up the playback of one channel name.
type PlayChannel struct {
	Channel string `json:"channel"`
	Seconds int    `json:"seconds"`
	Stalled int    `json:"stalled"`
	Failed  int    `json:"failed"`
}

// PlaySource sums up how one source behaved when it was played.
type PlaySource struct {
	SourceID int64  `json:"source_id"`
	Channel  string `json:"channel"`
	Source   string `json:"source"`
	Playlist string `json:"playlist"` // "" when it has none, or it is gone
	Exists   bool   `json:"exists"`   // still a source of a channel
	Sessions int    `json:"sessions"`
	Seconds  int    `json:"seconds"`
	Stalled  int    `json:"stalled"` // stopped sending while it was played
	Failed   int    `json:"failed"`  // gave nothing
	Ended    int    `json:"ended"`   // closed the connection by itself
	LastAt   int64  `json:"last_at"`
}

// PlayHistory is the playback history shown by the statistics screen.
type PlayHistory struct {
	Days     []PlayDay     `json:"days"`     // the last HistoryChartDays days that have playback
	Channels []PlayChannel `json:"channels"` // most played over HistoryWindowDays
	Sources  []PlaySource  `json:"sources"`  // least reliable first, over HistoryWindowDays
	Window   int           `json:"window"`   // HistoryWindowDays
	Seconds  int           `json:"seconds"`  // played over the window
	Stalled  int           `json:"stalled"`
	Failed   int           `json:"failed"`
}

const (
	HistoryChartDays  = 14
	HistoryWindowDays = 30
)

func (s *Store) PlayHistory() (PlayHistory, error) {
	h := PlayHistory{Days: []PlayDay{}, Channels: []PlayChannel{}, Sources: []PlaySource{}, Window: HistoryWindowDays}
	now := time.Now()
	const sums = `COALESCE(SUM(seconds), 0), COALESCE(SUM(outcome = 'stalled'), 0), COALESCE(SUM(outcome = 'failed'), 0)`

	rows, err := s.db.Query(`SELECT date(started_at, 'unixepoch', 'localtime'), `+sums+`
		FROM play_sessions WHERE started_at >= ? GROUP BY 1 ORDER BY 1`, now.AddDate(0, 0, -HistoryChartDays+1).Truncate(24*time.Hour).Unix())
	if err != nil {
		return h, err
	}
	for rows.Next() {
		var d PlayDay
		if err := rows.Scan(&d.Day, &d.Seconds, &d.Stalled, &d.Failed); err != nil {
			rows.Close()
			return h, err
		}
		h.Days = append(h.Days, d)
	}
	if err := rows.Close(); err != nil {
		return h, err
	}

	since := now.AddDate(0, 0, -HistoryWindowDays).Unix()
	if err := s.db.QueryRow(`SELECT `+sums+` FROM play_sessions WHERE started_at >= ?`, since).Scan(&h.Seconds, &h.Stalled, &h.Failed); err != nil {
		return h, err
	}
	rows, err = s.db.Query(`SELECT channel, `+sums+` FROM play_sessions WHERE started_at >= ?
		GROUP BY channel ORDER BY 2 DESC, 1 LIMIT 10`, since)
	if err != nil {
		return h, err
	}
	for rows.Next() {
		var c PlayChannel
		if err := rows.Scan(&c.Channel, &c.Seconds, &c.Stalled, &c.Failed); err != nil {
			rows.Close()
			return h, err
		}
		h.Channels = append(h.Channels, c)
	}
	if err := rows.Close(); err != nil {
		return h, err
	}

	// The name of the channel and of the source are those of the last time.
	rows, err = s.db.Query(`SELECT a.source_id, a.last_at, a.n, a.secs, a.stalled, a.failed, a.ended,
		(SELECT l.channel FROM play_sessions l WHERE l.source_id = a.source_id ORDER BY l.id DESC LIMIT 1),
		(SELECT l.source FROM play_sessions l WHERE l.source_id = a.source_id ORDER BY l.id DESC LIMIT 1),
		COALESCE((SELECT p.name FROM playlists p WHERE p.id = a.playlist_id), ''),
		EXISTS (SELECT 1 FROM sources s WHERE s.id = a.source_id)
		FROM (SELECT source_id, MAX(started_at) AS last_at, COUNT(*) AS n, COALESCE(SUM(seconds), 0) AS secs,
			COALESCE(SUM(outcome = 'stalled'), 0) AS stalled, COALESCE(SUM(outcome = 'failed'), 0) AS failed,
			COALESCE(SUM(outcome = 'ended'), 0) AS ended, MAX(playlist_id) AS playlist_id
			FROM play_sessions WHERE started_at >= ? AND source_id != 0 GROUP BY source_id) a
		ORDER BY a.stalled + a.failed DESC, a.secs DESC LIMIT 30`, since)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var p PlaySource
		if err := rows.Scan(&p.SourceID, &p.LastAt, &p.Sessions, &p.Seconds, &p.Stalled, &p.Failed, &p.Ended, &p.Channel, &p.Source, &p.Playlist, &p.Exists); err != nil {
			return h, err
		}
		h.Sources = append(h.Sources, p)
	}
	return h, rows.Err()
}

// ---------------------------------------------------- periodic source test

// DueSource is a source of a channel whose last test is old.
type DueSource struct {
	ID         int64
	ChannelID  int64
	Channel    string
	URL        string
	UserAgent  string
	PlaylistID int64 // 0: added by hand
	EntryKey   string
	MaxConns   int // of its playlist
}

// SourcesDue lists the active sources of the published channels that were
// not tested since before, the oldest test first.
func (s *Store) SourcesDue(before time.Time) ([]DueSource, error) {
	rows, err := s.db.Query(`SELECT s.id, s.channel_id, c.name, s.url, s.user_agent, COALESCE(s.playlist_id, 0), s.entry_key, COALESCE(p.max_conns, 0)
		FROM sources s JOIN channels c ON c.id = s.channel_id LEFT JOIN playlists p ON p.id = s.playlist_id
		WHERE s.enabled AND c.enabled AND s.tested_at < ? ORDER BY s.tested_at, s.id`, before.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueSource
	for rows.Next() {
		var d DueSource
		if err := rows.Scan(&d.ID, &d.ChannelID, &d.Channel, &d.URL, &d.UserAgent, &d.PlaylistID, &d.EntryKey, &d.MaxConns); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SaveSourceTest records the test of the stream of a source. When the source
// comes from a playlist, the result is the one of its playlist entry too.
func (s *Store) SaveSourceTest(d DueSource, verdict string, score int, result []byte) error {
	if d.PlaylistID != 0 && d.EntryKey != "" {
		if err := s.SaveTest(Entry{PlaylistID: d.PlaylistID, Key: d.EntryKey, URL: d.URL}, verdict, score, result); err != nil {
			return err
		}
	}
	// SaveTest reaches the sources by their URL and playlist: this one may
	// have been edited by hand since, so it is written by id as well.
	if _, err := s.db.Exec(`UPDATE sources SET test_result = ?, test_score = ?, tested_at = ? WHERE id = ?`,
		string(result), score, time.Now().Unix(), d.ID); err != nil {
		return err
	}
	var channel int64
	if err := s.db.QueryRow(`SELECT channel_id FROM sources WHERE id = ?`, d.ID).Scan(&channel); err != nil {
		return nil // moved away or removed by the regrouping
	}
	s.lockChannels([]int64{channel})
	return s.regroup([]int64{channel})
}

// DemoteDeadSources moves, in every channel, the sources whose last test did
// not play behind the others, whose order is kept. It returns the number of
// channels changed.
func (s *Store) DemoteDeadSources() (int, error) {
	channels, err := s.ListChannels()
	if err != nil {
		return 0, err
	}
	changed := 0
	for _, c := range channels {
		var alive, dead []int64
		moved := false
		for _, src := range c.Sources {
			var t struct {
				OK bool `json:"ok"`
			}
			if len(src.Test) > 0 && json.Unmarshal(src.Test, &t) == nil && !t.OK {
				dead = append(dead, src.ID)
			} else {
				alive = append(alive, src.ID)
				moved = moved || len(dead) > 0
			}
		}
		if !moved {
			continue
		}
		if err := s.ReorderSources(c.ID, append(alive, dead...)); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}
