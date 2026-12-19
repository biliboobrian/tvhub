// Package store persists playlists, their entries, channels and sources in SQLite.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"tvhub/internal/m3u"
	"tvhub/internal/probe"
)

var (
	ErrNotFound = errors.New("introuvable")
	// ErrProfile: a stream does not have the quality/codec a channel is locked to.
	ErrProfile = errors.New("profil différent")
)

type Playlist struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	URL          string `json:"url"`
	RefreshHours int    `json:"refresh_hours"`
	LastRefresh  int64  `json:"last_refresh"`
	LastAttempt  int64  `json:"-"`
	LastError    string `json:"last_error"`
	EntryCount   int    `json:"entry_count"`

	Tests *TestSummary `json:"tests,omitempty"` // only in the playlist list
}

type Entry struct {
	ID         int64  `json:"id"`
	PlaylistID int64  `json:"playlist_id"`
	Key        string `json:"-"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	TvgID      string `json:"tvg_id"`
	Logo       string `json:"logo"`
	Group      string `json:"group"`
	UserAgent  string `json:"user_agent"`

	// Last stream test, if the entry was tested since its URL last changed.
	Test     json.RawMessage `json:"test"`
	TestedAt int64           `json:"tested_at"`
	Score    int             `json:"-"`
}

type Channel struct {
	ID      int64    `json:"id"`
	Name    string   `json:"name"`
	Number  int      `json:"number"`
	Logo    string   `json:"logo"`
	Group   string   `json:"group"`
	TvgID   string   `json:"tvg_id"`
	Enabled bool     `json:"enabled"`
	Sources []Source `json:"sources"`

	// Profile the channel is locked to; empty until one of its sources has
	// been tested. Sources of another profile are never played.
	Quality string `json:"quality"`
	Codec   string `json:"codec"`
}

func (c Channel) Profile() probe.Profile { return probe.Profile{Quality: c.Quality, Codec: c.Codec} }

type Source struct {
	ID         int64  `json:"id"`
	ChannelID  int64  `json:"channel_id"`
	Label      string `json:"label"`
	URL        string `json:"url"`
	UserAgent  string `json:"user_agent"`
	Priority   int    `json:"priority"`
	Enabled    bool   `json:"enabled"`
	PlaylistID int64  `json:"playlist_id"` // 0 = added by hand
	EntryKey   string `json:"-"`

	// Last test of this source's stream, kept with the source so that it
	// outlives the playlist it came from.
	Test     json.RawMessage `json:"test"`
	TestedAt int64           `json:"tested_at"`
	Score    int             `json:"-"` // -1 = never tested

	Profile  string `json:"profile"`  // measured quality and codec, "" if unknown
	Mismatch bool   `json:"mismatch"` // differs from the channel's profile: not played
}

const schema = `
CREATE TABLE IF NOT EXISTS playlists (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	name          TEXT NOT NULL,
	url           TEXT NOT NULL DEFAULT '',
	refresh_hours INTEGER NOT NULL DEFAULT 0,
	last_refresh  INTEGER NOT NULL DEFAULT 0,
	last_attempt  INTEGER NOT NULL DEFAULT 0,
	last_error    TEXT NOT NULL DEFAULT '',
	entry_count   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS entries (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	playlist_id INTEGER NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
	key         TEXT NOT NULL,
	name        TEXT NOT NULL,
	url         TEXT NOT NULL,
	tvg_id      TEXT NOT NULL DEFAULT '',
	logo        TEXT NOT NULL DEFAULT '',
	grp         TEXT NOT NULL DEFAULT '',
	user_agent  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS entries_playlist_grp ON entries(playlist_id, grp);
CREATE INDEX IF NOT EXISTS entries_playlist_key ON entries(playlist_id, key);
CREATE TABLE IF NOT EXISTS channels (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	name    TEXT NOT NULL,
	number  INTEGER NOT NULL DEFAULT 0,
	logo    TEXT NOT NULL DEFAULT '',
	grp     TEXT NOT NULL DEFAULT '',
	tvg_id  TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS sources (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	channel_id  INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	label       TEXT NOT NULL DEFAULT '',
	url         TEXT NOT NULL,
	user_agent  TEXT NOT NULL DEFAULT '',
	priority    INTEGER NOT NULL DEFAULT 0,
	enabled     INTEGER NOT NULL DEFAULT 1,
	playlist_id INTEGER REFERENCES playlists(id) ON DELETE SET NULL,
	entry_key   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS sources_channel ON sources(channel_id, priority);
`

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// A single connection keeps SQLite locking trivial. Consequence: never run
	// a query while a *sql.Rows from another one is still open.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + epgSchema + testSchema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if chans, err := s.ListChannels(); err == nil { // lock channels tested by an older version
		ids := make([]int64, len(chans))
		for i, c := range chans {
			ids[i] = c.ID
		}
		s.lockChannels(ids)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

// ---------------------------------------------------------------- playlists

const playlistCols = `id, name, url, refresh_hours, last_refresh, last_attempt, last_error, entry_count`

func scanPlaylist(sc interface{ Scan(...any) error }) (Playlist, error) {
	var p Playlist
	err := sc.Scan(&p.ID, &p.Name, &p.URL, &p.RefreshHours, &p.LastRefresh, &p.LastAttempt, &p.LastError, &p.EntryCount)
	return p, err
}

func (s *Store) ListPlaylists() ([]Playlist, error) {
	rows, err := s.db.Query(`SELECT ` + playlistCols + ` FROM playlists ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Playlist{}
	for rows.Next() {
		p, err := scanPlaylist(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetPlaylist(id int64) (Playlist, error) {
	p, err := scanPlaylist(s.db.QueryRow(`SELECT `+playlistCols+` FROM playlists WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

func (s *Store) CreatePlaylist(name, url string, refreshHours int) (Playlist, error) {
	res, err := s.db.Exec(`INSERT INTO playlists (name, url, refresh_hours) VALUES (?, ?, ?)`, name, url, refreshHours)
	if err != nil {
		return Playlist{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetPlaylist(id)
}

func (s *Store) UpdatePlaylist(id int64, name, url string, refreshHours int) error {
	return affected(s.db.Exec(`UPDATE playlists SET name = ?, url = ?, refresh_hours = ? WHERE id = ?`, name, url, refreshHours, id))
}

func (s *Store) DeletePlaylist(id int64) error {
	return affected(s.db.Exec(`DELETE FROM playlists WHERE id = ?`, id))
}

func (s *Store) SetPlaylistError(id int64, msg string) error {
	_, err := s.db.Exec(`UPDATE playlists SET last_error = ?, last_attempt = ? WHERE id = ?`, msg, time.Now().Unix(), id)
	return err
}

// ReplaceEntries swaps the content of a playlist and re-points the channel
// sources that were created from it to the (possibly new) URL of their entry.
// It returns the channels whose sources changed.
func (s *Store) ReplaceEntries(playlistID int64, entries []m3u.Entry) (changed []int64, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`DELETE FROM entries WHERE playlist_id = ?`, playlistID); err != nil {
		return nil, err
	}
	stmt, err := tx.Prepare(`INSERT INTO entries (playlist_id, key, name, url, tvg_id, logo, grp, user_agent) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for _, e := range entries {
		if _, err := stmt.Exec(playlistID, e.Key, e.Name, e.URL, e.TvgID, e.Logo, e.Group, e.UserAgent); err != nil {
			return nil, err
		}
	}

	if _, err := tx.Exec(`DELETE FROM entry_tests WHERE playlist_id = ? AND key NOT IN (SELECT key FROM entries WHERE playlist_id = ?)`, playlistID, playlistID); err != nil {
		return nil, err
	}

	const match = `FROM entries e WHERE e.playlist_id = sources.playlist_id AND e.key = sources.entry_key`
	rows, err := tx.Query(`SELECT DISTINCT channel_id FROM sources
		WHERE playlist_id = ? AND entry_key != '' AND url != (SELECT e.url `+match+` LIMIT 1)`, playlistID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		changed = append(changed, id)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE sources SET test_result = '', test_score = -1, tested_at = 0
		WHERE playlist_id = ? AND entry_key != '' AND url != (SELECT e.url `+match+` LIMIT 1)`, playlistID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE sources SET url = (SELECT e.url `+match+` LIMIT 1)
		WHERE playlist_id = ? AND entry_key != '' AND EXISTS (SELECT 1 `+match+`)`, playlistID); err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	if _, err := tx.Exec(`UPDATE playlists SET entry_count = ?, last_refresh = ?, last_attempt = ?, last_error = '' WHERE id = ?`,
		len(entries), now, now, playlistID); err != nil {
		return nil, err
	}
	return changed, tx.Commit()
}

// ------------------------------------------------------------------ entries

const entryCols = `id, playlist_id, key, name, url, tvg_id, logo, grp, user_agent`

func scanEntries(rows *sql.Rows) ([]Entry, error) {
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.PlaylistID, &e.Key, &e.Name, &e.URL, &e.TvgID, &e.Logo, &e.Group, &e.UserAgent); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EntryFilter selects entries of one playlist. Group is only applied when
// HasGroup is set, so that the empty group can be selected too.
type EntryFilter struct {
	PlaylistID int64
	Query      string
	Group      string
	HasGroup   bool
	Verdict    string // a probe verdict, or "untested"
}

func (f EntryFilter) where() (string, []any) {
	where, args := `e.playlist_id = ?`, []any{f.PlaylistID}
	if f.Query != "" {
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query)
		where += ` AND e.name LIKE ? ESCAPE '\'`
		args = append(args, "%"+esc+"%")
	}
	if f.HasGroup {
		where += ` AND e.grp = ?`
		args = append(args, f.Group)
	}
	switch f.Verdict {
	case "":
	case "untested":
		where += ` AND t.key IS NULL`
	default:
		where += ` AND t.verdict = ?`
		args = append(args, f.Verdict)
	}
	return where, args
}

func (s *Store) ListEntries(f EntryFilter, limit, offset int) ([]Entry, int, error) {
	where, args := f.where()
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+entriesWithTests+` WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.Query(`SELECT e.id, e.playlist_id, e.key, e.name, e.url, e.tvg_id, e.logo, e.grp, e.user_agent,
		t.result, COALESCE(t.tested_at, 0), COALESCE(t.score, 0)
		FROM `+entriesWithTests+` WHERE `+where+` ORDER BY e.id LIMIT ? OFFSET ?`,
		append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []Entry{}
	for rows.Next() {
		var e Entry
		var result sql.NullString
		if err := rows.Scan(&e.ID, &e.PlaylistID, &e.Key, &e.Name, &e.URL, &e.TvgID, &e.Logo, &e.Group, &e.UserAgent,
			&result, &e.TestedAt, &e.Score); err != nil {
			return nil, 0, err
		}
		if result.Valid {
			e.Test = json.RawMessage(result.String)
		}
		items = append(items, e)
	}
	return items, total, rows.Err()
}

// AllEntries returns every entry matching the filter.
func (s *Store) AllEntries(f EntryFilter) ([]Entry, error) {
	items, _, err := s.ListEntries(f, -1, 0)
	return items, err
}

// EntryIDs returns the ids of every entry matching the filter.
func (s *Store) EntryIDs(f EntryFilter) ([]int64, error) {
	where, args := f.where()
	rows, err := s.db.Query(`SELECT e.id FROM `+entriesWithTests+` WHERE `+where+` ORDER BY e.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

type GroupCount struct {
	Group string `json:"group"`
	Count int    `json:"count"`
}

func (s *Store) ListGroups(playlistID int64) ([]GroupCount, error) {
	rows, err := s.db.Query(`SELECT grp, COUNT(*) FROM entries WHERE playlist_id = ? GROUP BY grp ORDER BY grp COLLATE NOCASE`, playlistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroupCount{}
	for rows.Next() {
		var g GroupCount
		if err := rows.Scan(&g.Group, &g.Count); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GetEntry(id int64) (Entry, error) {
	rows, err := s.db.Query(`SELECT `+entryCols+` FROM entries WHERE id = ?`, id)
	if err != nil {
		return Entry{}, err
	}
	es, err := scanEntries(rows)
	if err != nil {
		return Entry{}, err
	}
	if len(es) == 0 {
		return Entry{}, ErrNotFound
	}
	return es[0], nil
}

// ----------------------------------------------------------------- channels

const sourceCols = `id, channel_id, label, url, user_agent, priority, enabled, COALESCE(playlist_id, 0), entry_key, test_result, test_score, tested_at`

func scanSource(sc interface{ Scan(...any) error }) (Source, error) {
	var src Source
	var result string
	err := sc.Scan(&src.ID, &src.ChannelID, &src.Label, &src.URL, &src.UserAgent, &src.Priority, &src.Enabled,
		&src.PlaylistID, &src.EntryKey, &result, &src.Score, &src.TestedAt)
	if result != "" {
		src.Test = json.RawMessage(result)
	}
	return src, err
}

func (s *Store) loadChannels(where string, args ...any) ([]Channel, error) {
	rows, err := s.db.Query(`SELECT id, name, number, logo, grp, tvg_id, enabled, quality, codec FROM channels `+where+
		` ORDER BY number, name COLLATE NOCASE, id`, args...)
	if err != nil {
		return nil, err
	}
	chans := []Channel{}
	for rows.Next() {
		c := Channel{Sources: []Source{}}
		if err := rows.Scan(&c.ID, &c.Name, &c.Number, &c.Logo, &c.Group, &c.TvgID, &c.Enabled, &c.Quality, &c.Codec); err != nil {
			rows.Close()
			return nil, err
		}
		chans = append(chans, c)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	srcWhere := ``
	if where != "" {
		srcWhere = `WHERE channel_id IN (SELECT id FROM channels ` + where + `)`
	}
	rows, err = s.db.Query(`SELECT `+sourceCols+` FROM sources `+srcWhere+` ORDER BY priority, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[int64]*Channel, len(chans))
	for i := range chans {
		byID[chans[i].ID] = &chans[i]
	}
	for rows.Next() {
		src, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		if c := byID[src.ChannelID]; c != nil {
			if p, ok := probe.ProfileFromJSON(src.Test); ok {
				src.Profile = p.String()
				src.Mismatch = c.Profile().Locked() && p != c.Profile()
			}
			c.Sources = append(c.Sources, src)
		}
	}
	return chans, rows.Err()
}

func (s *Store) ListChannels() ([]Channel, error) { return s.loadChannels(``) }

func (s *Store) GetChannel(id int64) (Channel, error) {
	cs, err := s.loadChannels(`WHERE id = ?`, id)
	if err != nil {
		return Channel{}, err
	}
	if len(cs) == 0 {
		return Channel{}, ErrNotFound
	}
	return cs[0], nil
}

// CreateChannel inserts a channel. A Number of 0 means "next free number".
func (s *Store) CreateChannel(c Channel) (Channel, error) {
	res, err := s.db.Exec(`INSERT INTO channels (name, number, logo, grp, tvg_id, enabled, quality, codec)
		VALUES (?, CASE WHEN ? > 0 THEN ? ELSE (SELECT COALESCE(MAX(number), 0) + 1 FROM channels) END, ?, ?, ?, ?, ?, ?)`,
		c.Name, c.Number, c.Number, c.Logo, c.Group, c.TvgID, c.Enabled, c.Quality, c.Codec)
	if err != nil {
		return Channel{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetChannel(id)
}

func (s *Store) UpdateChannel(c Channel) error {
	return affected(s.db.Exec(`UPDATE channels SET name = ?, number = ?, logo = ?, grp = ?, tvg_id = ?, enabled = ?, quality = ?, codec = ? WHERE id = ?`,
		c.Name, c.Number, c.Logo, c.Group, c.TvgID, c.Enabled, c.Quality, c.Codec, c.ID))
}

func (s *Store) DeleteChannel(id int64) error {
	return affected(s.db.Exec(`DELETE FROM channels WHERE id = ?`, id))
}

// ------------------------------------------------------------------ sources

func (s *Store) GetSource(id int64) (Source, error) {
	src, err := scanSource(s.db.QueryRow(`SELECT `+sourceCols+` FROM sources WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return src, ErrNotFound
	}
	return src, err
}

// AddSource appends a hand-written source at the lowest priority.
func (s *Store) AddSource(src Source) (Source, error) {
	res, err := s.db.Exec(`INSERT INTO sources (channel_id, label, url, user_agent, enabled, priority)
		VALUES (?, ?, ?, ?, ?, (SELECT COALESCE(MAX(priority), -1) + 1 FROM sources WHERE channel_id = ?))`,
		src.ChannelID, src.Label, src.URL, src.UserAgent, src.Enabled, src.ChannelID)
	if err != nil {
		return Source{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetSource(id)
}

// UpdateSource saves the editable fields. Changing the URL by hand detaches
// the source from its playlist entry so a refresh will not overwrite it.
func (s *Store) UpdateSource(src Source) error {
	return affected(s.db.Exec(`UPDATE sources SET label = ?, user_agent = ?, enabled = ?,
		playlist_id = CASE WHEN url = ? THEN playlist_id ELSE NULL END,
		entry_key = CASE WHEN url = ? THEN entry_key ELSE '' END,
		test_result = CASE WHEN url = ? THEN test_result ELSE '' END,
		test_score = CASE WHEN url = ? THEN test_score ELSE -1 END,
		tested_at = CASE WHEN url = ? THEN tested_at ELSE 0 END,
		url = ? WHERE id = ?`,
		src.Label, src.UserAgent, src.Enabled, src.URL, src.URL, src.URL, src.URL, src.URL, src.URL, src.ID))
}

func (s *Store) DeleteSource(id int64) error {
	return affected(s.db.Exec(`DELETE FROM sources WHERE id = ?`, id))
}

// ReorderSources sets the priority of the sources of a channel to the order of ids.
func (s *Store) ReorderSources(channelID int64, ids []int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, id := range ids {
		if _, err := tx.Exec(`UPDATE sources SET priority = ? WHERE id = ? AND channel_id = ?`, i, id, channelID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ------------------------------------------------------------------- import

const (
	ImportSeparate = "separate" // one new channel per entry
	ImportMerge    = "merge"    // one new channel, every entry becomes a source
	ImportAppend   = "append"   // every entry becomes a source of an existing channel
)

type ImportRequest struct {
	EntryIDs  []int64 `json:"entry_ids"`
	Mode      string  `json:"mode"`
	ChannelID int64   `json:"channel_id"` // ImportAppend
	Name      string  `json:"name"`       // ImportMerge, optional
}

// ImportEntries turns playlist entries into channels and/or sources and
// returns the ids of the channels that were created or modified.
func (s *Store) ImportEntries(req ImportRequest) ([]int64, error) {
	if len(req.EntryIDs) == 0 {
		return nil, errors.New("aucune entrée sélectionnée")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Load the entries, keeping the order the caller asked for.
	byID := make(map[int64]Entry, len(req.EntryIDs))
	for start := 0; start < len(req.EntryIDs); start += 500 {
		chunk := req.EntryIDs[start:min(start+500, len(req.EntryIDs))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := tx.Query(`SELECT `+entryCols+` FROM entries WHERE id IN (?`+strings.Repeat(`,?`, len(chunk)-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		es, err := scanEntries(rows)
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			byID[e.ID] = e
		}
	}
	var entries []Entry
	for _, id := range req.EntryIDs {
		if e, ok := byID[id]; ok {
			entries = append(entries, e)
			delete(byID, id)
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("les entrées sélectionnées n'existent plus (playlist rafraîchie ?)")
	}

	labels := map[int64]string{}
	rows, err := tx.Query(`SELECT id, name FROM playlists`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return nil, err
		}
		labels[id] = name
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	var nextNumber int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(number), 0) + 1 FROM channels`).Scan(&nextNumber); err != nil {
		return nil, err
	}
	newChannel := func(e Entry, name string, p probe.Profile) (int64, error) {
		res, err := tx.Exec(`INSERT INTO channels (name, number, logo, grp, tvg_id, quality, codec) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			name, nextNumber, e.Logo, e.Group, e.TvgID, p.Quality, p.Codec)
		if err != nil {
			return 0, err
		}
		nextNumber++
		return res.LastInsertId()
	}
	addSource := func(channelID int64, e Entry, priority int) error {
		_, err := tx.Exec(`INSERT INTO sources (channel_id, label, url, user_agent, priority, playlist_id, entry_key) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			channelID, labels[e.PlaylistID], e.URL, e.UserAgent, priority, e.PlaylistID, e.Key)
		return err
	}

	// Profile measured for an entry, if it was tested since its URL changed.
	profileOf := func(e Entry) (probe.Profile, bool) {
		var raw string
		if err := tx.QueryRow(`SELECT result FROM entry_tests WHERE playlist_id = ? AND key = ? AND url = ?`,
			e.PlaylistID, e.Key, e.URL).Scan(&raw); err != nil {
			return probe.Profile{}, false
		}
		return probe.ProfileFromJSON([]byte(raw))
	}

	var touched []int64
	switch req.Mode {
	case ImportSeparate:
		for _, e := range entries {
			name, profile := e.Name, probe.Profile{}
			if p, ok := profileOf(e); ok {
				name, profile = p.Name(probe.BaseName(e.Name)), p
			}
			id, err := newChannel(e, name, profile)
			if err != nil {
				return nil, err
			}
			if err := addSource(id, e, 0); err != nil {
				return nil, err
			}
			touched = append(touched, id)
		}
	case ImportMerge, ImportAppend:
		var (
			id       int64
			priority int
			lock     probe.Profile // profile every tested entry must have
			lockedBy = "la chaîne"
		)
		if req.Mode == ImportAppend {
			id = req.ChannelID
			err := tx.QueryRow(`SELECT c.quality, c.codec, COALESCE(MAX(s.priority), -1) + 1 FROM channels c
				LEFT JOIN sources s ON s.channel_id = c.id WHERE c.id = ? GROUP BY c.id`, id).Scan(&lock.Quality, &lock.Codec, &priority)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("chaîne %d: %w", id, ErrNotFound)
			} else if err != nil {
				return nil, err
			}
		}
		for _, e := range entries {
			p, ok := profileOf(e)
			switch {
			case !ok:
			case !lock.Locked():
				lock, lockedBy = p, "« "+e.Name+" »"
			case p != lock:
				return nil, fmt.Errorf("%w: « %s » est en %s alors que %s est en %s", ErrProfile, e.Name, p, lockedBy, lock)
			}
		}
		if req.Mode == ImportMerge {
			name := strings.TrimSpace(req.Name)
			if name == "" {
				name = entries[0].Name
				if lock.Locked() {
					name = lock.Name(probe.BaseName(name))
				}
			}
			if id, err = newChannel(entries[0], name, lock); err != nil {
				return nil, err
			}
		}
		for i, e := range entries {
			if err := addSource(id, e, priority+i); err != nil {
				return nil, err
			}
		}
		touched = []int64{id}
	default:
		return nil, fmt.Errorf("mode d'import inconnu: %q", req.Mode)
	}
	// The new sources inherit the test results of their entries.
	if _, err := tx.Exec(copyTestsToSources); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.lockChannels(touched)
	return touched, nil
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
