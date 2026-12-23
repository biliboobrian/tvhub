// Package store persists playlists, their entries, channels and sources in SQLite.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"tvhub/internal/lang"
	"tvhub/internal/m3u"
	"tvhub/internal/probe"
)

var (
	ErrNotFound = errors.New("introuvable")
	// ErrProfile: a stream does not have the profile a channel is locked to.
	ErrProfile = errors.New("profil différent")
)

// Kinds of playlists.
const (
	KindM3U     = "m3u"
	KindStalker = "stalker" // a Stalker portal: URL is the portal, MAC the box it is opened as
)

type Playlist struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	URL  string `json:"url"`
	MAC  string `json:"mac"`
	// OnlyKnown: only the streams of channels that already exist are kept
	// when the playlist is loaded or refreshed.
	OnlyKnown bool `json:"only_known"`
	// KeepVOD: films and episodes are stored too. By default only the live
	// channels are: providers list several times more films than channels.
	KeepVOD bool `json:"keep_vod"`
	// MaxConns is the number of connections the provider accepts at once
	// on this account; 0 when it is not known, or not limited.
	MaxConns     int    `json:"max_conns"`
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
	// Language announced by the name or the group, else the one of the
	// first audio track seen by the last test ("FR", "EN"…); "" if unknown.
	Lang string `json:"lang"`

	// Last stream test, if the entry was tested since its URL last changed.
	Test     json.RawMessage `json:"test"`
	TestedAt int64           `json:"tested_at"`
	Score    int             `json:"-"`
}

type Channel struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Number is worked out, never stored: see numberChannels. 0 for a
	// channel that is not published.
	Number int `json:"number"`
	// Position is the rank of the channel's name among the channel names.
	Position int      `json:"position"`
	pos      int      // stored sort key of the name
	Logo     string   `json:"logo"`
	Group    string   `json:"group"`
	TvgID    string   `json:"tvg_id"`
	Enabled  bool     `json:"enabled"`
	Sources  []Source `json:"sources"`
	// LogoManual: the logo was typed by hand, and is not replaced by the
	// one of the programme guide (see SyncLogos).
	LogoManual bool `json:"logo_manual"`

	// Profile the channel is locked to; empty until one of its sources has
	// been tested. The name of a channel is bare ("TF1"): what tells two
	// channels of the same name apart is their profile, and a stream only
	// joins the channel that has exactly its profile.
	Quality string `json:"quality"`
	Codec   string `json:"codec"`
	FPS     int    `json:"fps"`
	Bitrate string `json:"bitrate"` // class, in Mb/s: "4-8"
	Lang    string `json:"lang"`
}

func (c Channel) Profile() probe.Profile {
	return probe.Profile{Quality: c.Quality, Codec: c.Codec, FPS: c.FPS, Bitrate: c.Bitrate, Lang: c.Lang}
}

func (c *Channel) SetProfile(p probe.Profile) {
	c.Quality, c.Codec, c.FPS, c.Bitrate, c.Lang = p.Quality, p.Codec, p.FPS, p.Bitrate, p.Lang
}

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
	Lang       string `json:"lang"` // language the stream was announced in, "" if unknown
	// Fails counts the times in a row the source gave nothing when it was
	// played while another one did: past MaxSourceFails it is removed.
	Fails int `json:"fails"`

	// Last test of this source's stream, kept with the source so that it
	// outlives the playlist it came from.
	Test     json.RawMessage `json:"test"`
	TestedAt int64           `json:"tested_at"`
	Score    int             `json:"-"` // -1 = never tested

	Profile  string `json:"profile"`  // measured profile, "" if unknown
	Mismatch bool   `json:"mismatch"` // another quality, codec or frame rate than the channel: not played
	Differs  bool   `json:"differs"`  // not exactly the profile of the channel (bitrate or language included)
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

type Store struct {
	db   *sql.DB
	lang atomic.Pointer[string] // default language, see settings.go
}

func Open(path string) (*Store, error) {
	// The playlists hold hundreds of thousands of streams: a 64 MB page
	// cache instead of the default 2 MB, sorts in memory, and one disk
	// sync per checkpoint rather than per transaction (safe with the WAL:
	// a power cut may lose the last transactions, never corrupt the file).
	// The WAL file is cut back to 64 MB after a large import.
	dsn := "file:" + path + "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)" +
		"&_pragma=synchronous(NORMAL)&_pragma=cache_size(-65536)&_pragma=temp_store(MEMORY)&_pragma=journal_size_limit(67108864)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// A single connection keeps SQLite locking trivial. Consequence: never run
	// a query while a *sql.Rows from another one is still open.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + epgSchema + testSchema + settingsSchema + historySchema + journalSchema + watchSchema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.loadSettings(); err != nil {
		db.Close()
		return nil, err
	}
	if err := fillNameKeys(s.db); err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(adoptTestLanguages); err != nil {
		return nil, err
	}
	if err := s.harmonize(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.purgeVOD(); err != nil {
		db.Close()
		return nil, err
	}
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

const playlistCols = `id, kind, name, url, mac, only_known, keep_vod, max_conns, refresh_hours, last_refresh, last_attempt, last_error, entry_count`

func scanPlaylist(sc interface{ Scan(...any) error }) (Playlist, error) {
	var p Playlist
	err := sc.Scan(&p.ID, &p.Kind, &p.Name, &p.URL, &p.MAC, &p.OnlyKnown, &p.KeepVOD, &p.MaxConns, &p.RefreshHours, &p.LastRefresh, &p.LastAttempt, &p.LastError, &p.EntryCount)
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

// CreatePlaylist stores a new, empty playlist. An empty Kind means M3U.
func (s *Store) CreatePlaylist(p Playlist) (Playlist, error) {
	if p.Kind == "" {
		p.Kind = KindM3U
	}
	res, err := s.db.Exec(`INSERT INTO playlists (kind, name, url, mac, only_known, keep_vod, max_conns, refresh_hours) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Kind, p.Name, p.URL, p.MAC, p.OnlyKnown, p.KeepVOD, p.MaxConns, p.RefreshHours)
	if err != nil {
		return Playlist{}, err
	}
	id, _ := res.LastInsertId()
	return s.GetPlaylist(id)
}

// UpdatePlaylist saves the editable fields; the kind of a playlist never changes.
func (s *Store) UpdatePlaylist(p Playlist) error {
	return affected(s.db.Exec(`UPDATE playlists SET name = ?, url = ?, mac = ?, only_known = ?, keep_vod = ?, max_conns = ?, refresh_hours = ? WHERE id = ?`,
		p.Name, p.URL, p.MAC, p.OnlyKnown, p.KeepVOD, p.MaxConns, p.RefreshHours, p.ID))
}

// DeletePlaylist removes a playlist (or a portal) with its streams, and the
// sources the channels took from it: without it they could not be refreshed
// and, for a portal, not even played. It returns the channels that lost
// sources; one left with none is kept, empty.
func (s *Store) DeletePlaylist(id int64) (channels []int64, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT DISTINCT channel_id FROM sources WHERE playlist_id = ?`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var c int64
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return nil, err
		}
		channels = append(channels, c)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM sources WHERE playlist_id = ?`, id); err != nil {
		return nil, err
	}
	if err := affected(tx.Exec(`DELETE FROM playlists WHERE id = ?`, id)); err != nil {
		return nil, err
	}
	return channels, tx.Commit()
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
	stmt, err := tx.Prepare(`INSERT INTO entries (playlist_id, key, name, url, tvg_id, logo, grp, user_agent, lang, name_key) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	for _, e := range entries {
		if _, err := stmt.Exec(playlistID, e.Key, e.Name, e.URL, e.TvgID, e.Logo, e.Group, e.UserAgent, lang.Guess(e.Name, e.Group), NameKey(e.Name)); err != nil {
			return nil, err
		}
	}

	if _, err := tx.Exec(adoptTestLanguages); err != nil {
		return nil, err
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
	if _, err := tx.Exec(`UPDATE sources SET test_result = '', test_score = -1, tested_at = 0, fail_count = 0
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

const entryCols = `id, playlist_id, key, name, url, tvg_id, logo, grp, user_agent, lang`

func scanEntries(rows *sql.Rows) ([]Entry, error) {
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.PlaylistID, &e.Key, &e.Name, &e.URL, &e.TvgID, &e.Logo, &e.Group, &e.UserAgent, &e.Lang); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// EntryFilter selects entries of one playlist. Group and Lang are only
// applied when HasGroup / HasLang is set, so that the empty value can be
// selected too. The filters on measures only keep streams that were tested
// and played.
type EntryFilter struct {
	PlaylistID int64 // 0: every playlist and Stalker box
	Query      string
	Group      string
	HasGroup   bool
	Lang       string
	HasLang    bool
	Verdict    string // a probe verdict, or "untested"
	Quality    string // "SD", "HD", "FHD", "QHD", "4K" or "Audio"
	Codec      string // video codec: "h264", "hevc", "mpeg2"…
	Bitrate    string // bitrate level: "ok", "low" or "very_low"
	Stability  string // "stable" or "unstable"
	// Imported: "yes": used by a channel, "no": not yet, "known": its
	// name is the one of an existing channel, "unknown": it is not.
	Imported string
	known    []string // name keys of the channels, for "known" and "unknown"
	forced   string   // default language: every other one is left out
}

// SQL over entriesWithTests.
const (
	langExpr   = `e.lang` // from the name, else from the test: see adoptTestLanguages
	playedExpr = `COALESCE(json_extract(t.result, '$.ok'), 0) = 1`
	heightExpr = `COALESCE(json_extract(t.result, '$.height'), 0)`
	usedExpr   = `EXISTS (SELECT 1 FROM sources s WHERE s.playlist_id = e.playlist_id AND s.entry_key = e.key)`
)

// adoptTestLanguages gives the entries whose name tells no language the
// one their test saw, so that the language is a plain, indexed column.
const adoptTestLanguages = `UPDATE entries SET lang = COALESCE((SELECT json_extract(t.result, '$.languages[0]') FROM entry_tests t
		WHERE t.playlist_id = entries.playlist_id AND t.key = entries.key AND t.url = entries.url), '')
	WHERE lang = '' AND (playlist_id, key) IN (SELECT playlist_id, key FROM entry_tests)`

// What a filter asks of the test of an entry. Playlists hold hundreds of
// thousands of entries and only a few thousand tests, so the queries are
// built to never join the two unless they must:
//   - testAny: nothing asked, the tests are only read for the entries shown;
//   - testNone: only untested entries, counted as "all minus the tested";
//   - testOnly: a test is required, the query starts from the tests.
const (
	testAny = iota
	testNone
	testOnly
)

func (f EntryFilter) testMode() int {
	switch {
	case f.Quality != "" || f.Codec != "" || f.Bitrate != "" || f.Stability != "" || (f.Verdict != "" && f.Verdict != "untested"):
		return testOnly
	case f.Verdict == "untested":
		return testNone
	}
	return testAny
}

const (
	testJoin = ` ON t.playlist_id = e.playlist_id AND t.key = e.key AND t.url = e.url`
	// testedEntries starts from the tests (CROSS JOIN fixes the order).
	testedEntries = `entry_tests t CROSS JOIN entries e` + testJoin
	entryCols2    = `e.id, e.playlist_id, e.key, e.name, e.url, e.tvg_id, e.logo, e.grp, e.user_agent, ` + langExpr + `,
		t.result, COALESCE(t.tested_at, 0), COALESCE(t.score, 0)`
)

// entries is the entries table read in id order through the index of the
// playlist, so that a page is found without sorting the whole playlist.
// Narrow filters (a group, the channels that exist) have a better index.
func (f EntryFilter) entries() string {
	if f.PlaylistID == 0 {
		if f.Query != "" && !f.HasLang && f.Imported != "known" {
			return `entries e INDEXED BY entries_playlist_names`
		}
		return `entries e`
	}
	if f.HasGroup || f.HasLang || f.forced != "" || f.Imported == "known" {
		return `entries e`
	}
	if f.Query != "" { // a search reads the names in their index, not the table
		return `entries e INDEXED BY entries_playlist_names`
	}
	return `entries e INDEXED BY entries_playlist`
}

var codecAliases = map[string][]string{
	"h264":  {"h264", "avc", "avc1"},
	"hevc":  {"hevc", "h265"},
	"mpeg2": {"mpeg2", "mpeg2video"},
}

func (f EntryFilter) where() (string, []any) {
	where, args := `e.playlist_id = ?`, []any{f.PlaylistID}
	if f.PlaylistID == 0 {
		where, args = `1`, nil
	}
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
	case "untested": // see testMode: said by the query around this filter
		if f.testMode() == testOnly {
			where += ` AND 0` // untested, and measured: nothing
		}
	default:
		where += ` AND t.verdict = ?`
		args = append(args, f.Verdict)
	}
	if f.HasLang {
		where += ` AND e.lang = ?`
		args = append(args, f.Lang)
	}
	if f.forced != "" {
		where += ` AND e.lang = ?`
		args = append(args, f.forced)
	}
	switch f.Quality {
	case "":
	case "Audio":
		where += ` AND ` + playedExpr + ` AND ` + heightExpr + ` = 0`
	default:
		lo, hi := 1, 1<<30
		switch f.Quality {
		case "SD":
			hi = 700
		case "HD":
			lo, hi = 700, 1000
		case "FHD":
			lo, hi = 1000, 1400
		case "QHD":
			lo, hi = 1400, 2000
		case "4K":
			lo = 2000
		default:
			lo, hi = 0, 0 // unknown quality: nothing matches
		}
		where += ` AND ` + playedExpr + ` AND ` + heightExpr + ` >= ? AND ` + heightExpr + ` < ?`
		args = append(args, lo, hi)
	}
	if f.Codec != "" {
		names := codecAliases[f.Codec]
		if names == nil {
			names = []string{f.Codec}
		}
		where += ` AND ` + playedExpr + ` AND LOWER(COALESCE(json_extract(t.result, '$.video_codec'), '')) IN (?` + strings.Repeat(`,?`, len(names)-1) + `)`
		for _, n := range names {
			args = append(args, n)
		}
	}
	if f.Bitrate != "" {
		where += ` AND ` + playedExpr + ` AND json_extract(t.result, '$.bitrate_level') = ?`
		args = append(args, f.Bitrate)
	}
	switch f.Stability {
	case "stable":
		where += ` AND ` + playedExpr + ` AND json_extract(t.result, '$.stable') = 1`
	case "unstable":
		where += ` AND ` + playedExpr + ` AND json_extract(t.result, '$.stable') = 0`
	}
	switch f.Imported {
	case "yes":
		where += ` AND ` + usedExpr
	case "no":
		where += ` AND NOT ` + usedExpr
	case "known", "unknown":
		if f.Imported == "unknown" {
			where += ` AND NOT`
		} else {
			where += ` AND`
		}
		where += ` e.name_key IN (''` + strings.Repeat(`,?`, len(f.known)) + `)`
		for _, k := range f.known {
			args = append(args, k)
		}
	}
	return where, args
}

// KnownCounts counts, for each playlist and each verdict ("" for the streams
// never tested), the entries named like an existing channel.
func (s *Store) KnownCounts() (map[int64]map[string]int, error) {
	f, err := s.withKnown(EntryFilter{Imported: "known"})
	if err != nil {
		return nil, err
	}
	args := make([]any, len(f.known))
	for i, k := range f.known {
		args[i] = k
	}
	forced := s.DefaultLang()
	args = append(args, forced, forced)
	rows, err := s.db.Query(`SELECT e.playlist_id, COALESCE(t.verdict, ''), COUNT(*) FROM `+entriesWithTests+`
		WHERE e.name_key IN (''`+strings.Repeat(`,?`, len(args)-2)+`) AND (e.lang = ? OR ? = '') GROUP BY 1, 2`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[string]int{}
	for rows.Next() {
		var id int64
		var verdict string
		var n int
		if err := rows.Scan(&id, &verdict, &n); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]int{}
		}
		out[id][verdict] = n
	}
	return out, rows.Err()
}

// CountEntries counts the entries matching the filter.
func (s *Store) CountEntries(f EntryFilter) (int, error) {
	f, err := s.withKnown(f)
	if err != nil {
		return 0, err
	}
	return s.countEntries(f)
}

func (s *Store) countEntries(f EntryFilter) (int, error) {
	if f.Imported == "unknown" { // all but the few that are known
		known, rest := f, f
		known.Imported, rest.Imported = "known", ""
		n, err := s.countEntries(rest)
		if err != nil {
			return 0, err
		}
		k, err := s.countEntries(known)
		return max(n-k, 0), err
	}
	where, args := f.where()
	var n, tested int
	if f.testMode() != testOnly {
		// Counting needs no order: the planner picks the index that holds
		// the columns of the filter, and does not read the table.
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM entries e WHERE `+where, args...).Scan(&n); err != nil {
			return 0, err
		}
	}
	if f.testMode() != testAny {
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM `+testedEntries+` WHERE `+where, args...).Scan(&tested); err != nil {
			return 0, err
		}
	}
	if f.testMode() == testOnly {
		return tested, nil
	}
	return max(n-tested, 0), nil
}

// entryIDs returns the ids of the entries matching the filter, in order.
// A negative limit means all of them.
func (s *Store) entryIDs(f EntryFilter, limit, offset int) ([]int64, error) {
	where, args := f.where()
	from := f.entries()
	switch f.testMode() {
	case testOnly:
		from = testedEntries
	case testNone:
		from += ` LEFT JOIN entry_tests t` + testJoin
		where += ` AND t.key IS NULL`
	}
	rows, err := s.db.Query(`SELECT e.id FROM `+from+` WHERE `+where+` ORDER BY e.id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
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

// withKnown loads what the filter needs to know about the channels, and
// applies the default language.
func (s *Store) withKnown(f EntryFilter) (EntryFilter, error) {
	f.forced = s.DefaultLang()
	if f.Imported != "known" && f.Imported != "unknown" {
		return f, nil
	}
	rows, err := s.db.Query(`SELECT DISTINCT name FROM channels`)
	if err != nil {
		return f, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return f, err
		}
		if k := NameKey(name); !seen[k] {
			seen[k] = true
			f.known = append(f.known, k)
		}
	}
	return f, rows.Err()
}

func (s *Store) ListEntries(f EntryFilter, limit, offset int) ([]Entry, int, error) {
	f, err := s.withKnown(f)
	if err != nil {
		return nil, 0, err
	}
	var total int
	var ids []int64
	if f.PlaylistID == 0 && f.Query != "" && f.Imported != "unknown" && limit >= 0 {
		// A search through every playlist reads all the names: once, for
		// both the count and the page.
		all, err := s.entryIDs(f, -1, 0)
		if err != nil {
			return nil, 0, err
		}
		total = len(all)
		ids = all[min(offset, total):min(offset+limit, total)]
	} else {
		if total, err = s.countEntries(f); err != nil {
			return nil, 0, err
		}
		if ids, err = s.entryIDs(f, limit, offset); err != nil {
			return nil, 0, err
		}
	}
	items, err := s.EntriesByID(ids)
	return items, total, err
}

// EntriesByID returns the entries of the given ids, with their test, in id order.
func (s *Store) EntriesByID(ids []int64) ([]Entry, error) {
	items := make([]Entry, 0, len(ids))
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT `+entryCols2+` FROM `+entriesWithTests+`
			WHERE e.id IN (?`+strings.Repeat(`,?`, len(chunk)-1)+`) ORDER BY e.id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var e Entry
			var result sql.NullString
			if err := rows.Scan(&e.ID, &e.PlaylistID, &e.Key, &e.Name, &e.URL, &e.TvgID, &e.Logo, &e.Group, &e.UserAgent, &e.Lang,
				&result, &e.TestedAt, &e.Score); err != nil {
				rows.Close()
				return nil, err
			}
			if result.Valid {
				e.Test = json.RawMessage(result.String)
			}
			items = append(items, e)
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// AllEntries returns every entry matching the filter.
func (s *Store) AllEntries(f EntryFilter) ([]Entry, error) {
	items, _, err := s.ListEntries(f, -1, 0)
	return items, err
}

// EntryIDs returns the ids of every entry matching the filter.
func (s *Store) EntryIDs(f EntryFilter) ([]int64, error) {
	f, err := s.withKnown(f)
	if err != nil {
		return nil, err
	}
	return s.entryIDs(f, -1, 0)
}

type GroupCount struct {
	Group string `json:"group"`
	Count int    `json:"count"`
}

func (s *Store) ListGroups(playlistID int64) ([]GroupCount, error) {
	forced := s.DefaultLang()
	rows, err := s.db.Query(`SELECT grp, COUNT(*) FROM entries WHERE playlist_id = ? AND (lang = ? OR ? = '')
		GROUP BY grp ORDER BY grp COLLATE NOCASE`, playlistID, forced, forced)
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

// ListLanguages counts the entries of a playlist by language, most common
// first; the empty language stands for the entries whose language is unknown.
func (s *Store) ListLanguages(playlistID int64) ([]GroupCount, error) {
	forced := s.DefaultLang()
	rows, err := s.db.Query(`SELECT lang, COUNT(*) FROM entries INDEXED BY entries_playlist_lang
		WHERE (playlist_id = ? OR ? = 0) AND (lang = ? OR ? = '') GROUP BY 1 ORDER BY 2 DESC, 1`, playlistID, playlistID, forced, forced)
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

const sourceCols = `id, channel_id, label, url, user_agent, priority, enabled, COALESCE(playlist_id, 0), entry_key, test_result, test_score, tested_at, lang, fail_count`

func scanSource(sc interface{ Scan(...any) error }) (Source, error) {
	var src Source
	var result string
	err := sc.Scan(&src.ID, &src.ChannelID, &src.Label, &src.URL, &src.UserAgent, &src.Priority, &src.Enabled,
		&src.PlaylistID, &src.EntryKey, &result, &src.Score, &src.TestedAt, &src.Lang, &src.Fails)
	if result != "" {
		src.Test = json.RawMessage(result)
	}
	return src, err
}

func (s *Store) loadChannels(where string, args ...any) ([]Channel, error) {
	rows, err := s.db.Query(`SELECT id, name, number, logo, grp, tvg_id, enabled, quality, codec, fps, bitrate, lang, logo_manual FROM channels `+where+
		` ORDER BY number, name COLLATE NOCASE, id`, args...)
	if err != nil {
		return nil, err
	}
	chans := []Channel{}
	for rows.Next() {
		c := Channel{Sources: []Source{}}
		if err := rows.Scan(&c.ID, &c.Name, &c.pos, &c.Logo, &c.Group, &c.TvgID, &c.Enabled, &c.Quality, &c.Codec, &c.FPS, &c.Bitrate, &c.Lang, &c.LogoManual); err != nil {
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
			if p, kbps, ok := probe.MeasureFromJSON(src.Test); ok {
				p = p.WithLang(src.Lang)
				src.Profile = p.String()
				src.Mismatch = c.Profile().Locked() && !c.Profile().Playable(p)
				src.Differs = c.Profile().Locked() && !c.Profile().Keeps(p, kbps)
			}
			c.Sources = append(c.Sources, src)
		}
	}
	return chans, rows.Err()
}

// ListChannels returns the channels grouped by name, best quality first,
// with their numbers.
func (s *Store) ListChannels() ([]Channel, error) {
	cs, err := s.loadChannels(``)
	if err != nil {
		return nil, err
	}
	return numberChannels(cs), nil
}

// GetChannel returns a channel with its number, which depends on the others.
func (s *Store) GetChannel(id int64) (Channel, error) {
	cs, err := s.ListChannels()
	if err != nil {
		return Channel{}, err
	}
	for _, c := range cs {
		if c.ID == id {
			return c, nil
		}
	}
	return Channel{}, ErrNotFound
}

// getChannel loads one channel without numbering it.
func (s *Store) getChannel(id int64) (Channel, error) {
	cs, err := s.loadChannels(`WHERE id = ?`, id)
	if err != nil {
		return Channel{}, err
	}
	if len(cs) == 0 {
		return Channel{}, ErrNotFound
	}
	return cs[0], nil
}

// CreateChannel inserts a channel, last of the list unless it has a
// Position or shares the name of another.
func (s *Store) CreateChannel(c Channel) (Channel, error) {
	res, err := s.db.Exec(`INSERT INTO channels (name, number, logo, grp, tvg_id, enabled, quality, codec, fps, bitrate, lang, logo_manual)
		VALUES (?, (SELECT COALESCE(MAX(number), 0) + 1 FROM channels), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.Name, c.Logo, c.Group, c.TvgID, c.Enabled, c.Quality, c.Codec, c.FPS, c.Bitrate, c.Lang, c.LogoManual)
	if err != nil {
		return Channel{}, err
	}
	id, _ := res.LastInsertId()
	if c.Position > 0 {
		if err := s.MoveGroup(c.Name, c.Position); err != nil {
			return Channel{}, err
		}
	}
	return s.GetChannel(id)
}

// UpdateChannel saves a channel; its place in the list is changed by MoveGroup.
func (s *Store) UpdateChannel(c Channel) error {
	return affected(s.db.Exec(`UPDATE channels SET name = ?, logo = ?, grp = ?, tvg_id = ?, enabled = ?,
		quality = ?, codec = ?, fps = ?, bitrate = ?, lang = ?, logo_manual = ? WHERE id = ?`,
		c.Name, c.Logo, c.Group, c.TvgID, c.Enabled, c.Quality, c.Codec, c.FPS, c.Bitrate, c.Lang, c.LogoManual, c.ID))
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
		fail_count = CASE WHEN url = ? THEN fail_count ELSE 0 END,
		url = ? WHERE id = ?`,
		src.Label, src.UserAgent, src.Enabled, src.URL, src.URL, src.URL, src.URL, src.URL, src.URL, src.URL, src.ID))
}

func (s *Store) DeleteSource(id int64) error {
	return affected(s.db.Exec(`DELETE FROM sources WHERE id = ?`, id))
}

// MaxSourceFails is how many times in a row a source may fail to play
// before it is removed from its channel.
const MaxSourceFails = 3

// SourceFailed records that a source gave nothing when it was played,
// while another source of its channel did. The source goes to the end of
// the list of its channel, so that it is no longer tried first; past
// MaxSourceFails failures in a row, it is removed. It returns the source
// as it was, and whether it was removed.
func (s *Store) SourceFailed(id int64) (src Source, removed bool, err error) {
	tx, err := s.db.Begin()
	if err != nil {
		return src, false, err
	}
	defer tx.Rollback()
	src, err = scanSource(tx.QueryRow(`SELECT `+sourceCols+` FROM sources WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return src, false, ErrNotFound
	} else if err != nil {
		return src, false, err
	}
	src.Fails++
	if removed = src.Fails > MaxSourceFails; removed {
		_, err = tx.Exec(`DELETE FROM sources WHERE id = ?`, id)
	} else {
		_, err = tx.Exec(`UPDATE sources SET fail_count = ?,
			priority = (SELECT MAX(priority) + 1 FROM sources WHERE channel_id = ?) WHERE id = ?`, src.Fails, src.ChannelID, id)
	}
	if err != nil {
		return src, false, err
	}
	return src, removed, tx.Commit()
}

// SourceWorked forgets the failures of a source that plays again.
func (s *Store) SourceWorked(id int64) error {
	_, err := s.db.Exec(`UPDATE sources SET fail_count = 0 WHERE id = ? AND fail_count > 0`, id)
	return err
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
	for _, e := range entries {
		if !s.allowed(e.Lang) {
			return nil, fmt.Errorf("%w : « %s » n'est pas en %s, seule langue qui peut être importée", ErrLanguage, e.Name, s.DefaultLang())
		}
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
		res, err := tx.Exec(`INSERT INTO channels (name, number, logo, grp, tvg_id, quality, codec, fps, bitrate, lang) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			name, nextNumber, e.Logo, e.Group, e.TvgID, p.Quality, p.Codec, p.FPS, p.Bitrate, p.Lang)
		if err != nil {
			return 0, err
		}
		nextNumber++
		return res.LastInsertId()
	}
	addSource := func(channelID int64, e Entry, priority int) error {
		_, err := tx.Exec(`INSERT INTO sources (channel_id, label, url, user_agent, priority, playlist_id, entry_key, lang) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			channelID, labels[e.PlaylistID], e.URL, e.UserAgent, priority, e.PlaylistID, e.Key, e.Lang)
		return err
	}

	// Profile measured for an entry, if it was tested since its URL changed.
	profileOf := func(e Entry) (probe.Profile, bool) {
		var raw string
		if err := tx.QueryRow(`SELECT result FROM entry_tests WHERE playlist_id = ? AND key = ? AND url = ?`,
			e.PlaylistID, e.Key, e.URL).Scan(&raw); err != nil {
			return probe.Profile{}, false
		}
		p, ok := probe.ProfileFromJSON([]byte(raw))
		return p.WithLang(e.Lang), ok
	}

	var touched []int64
	switch req.Mode {
	case ImportSeparate:
		for _, e := range entries {
			profile, _ := profileOf(e)
			id, err := newChannel(e, probe.BaseName(e.Name), profile)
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
			lock     probe.Profile // profile of the channel receiving the entries
			name     = strings.TrimSpace(req.Name)
			model    = entries[0] // where new channels take their logo, group and guide id from
		)
		if req.Mode == ImportAppend {
			id = req.ChannelID
			err := tx.QueryRow(`SELECT c.name, c.logo, c.grp, c.tvg_id, c.quality, c.codec, c.fps, c.bitrate, c.lang, COALESCE(MAX(s.priority), -1) + 1
				FROM channels c LEFT JOIN sources s ON s.channel_id = c.id WHERE c.id = ? GROUP BY c.id`, id).
				Scan(&name, &model.Logo, &model.Group, &model.TvgID, &lock.Quality, &lock.Codec, &lock.FPS, &lock.Bitrate, &lock.Lang, &priority)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("chaîne %d: %w", id, ErrNotFound)
			} else if err != nil {
				return nil, err
			}
		} else if name == "" {
			name = probe.BaseName(entries[0].Name)
		}
		// A channel only holds streams of its own profile. The tested entries
		// of another one are not refused: each profile gets its own channel,
		// of the same name.
		type variant struct {
			profile probe.Profile
			entries []Entry
		}
		var (
			mine   []Entry
			others []*variant
		)
		for _, e := range entries {
			p, ok := profileOf(e)
			switch {
			case !ok:
				mine = append(mine, e) // never tested: nothing says it differs
			case !lock.Locked():
				lock = p
				mine = append(mine, e)
			case p == lock:
				mine = append(mine, e)
			default:
				var v *variant
				for _, o := range others {
					if o.profile == p {
						v = o
					}
				}
				if v == nil {
					v = &variant{profile: p}
					others = append(others, v)
				}
				v.entries = append(v.entries, e)
			}
		}
		if req.Mode == ImportMerge {
			if id, err = newChannel(model, name, lock); err != nil {
				return nil, err
			}
		}
		for i, e := range mine {
			if err := addSource(id, e, priority+i); err != nil {
				return nil, err
			}
		}
		touched = []int64{id}
		for _, v := range others {
			var vid int64
			var vprio int
			p := v.profile
			err := tx.QueryRow(`SELECT c.id, COALESCE(MAX(s.priority), -1) + 1 FROM channels c LEFT JOIN sources s ON s.channel_id = c.id
				WHERE c.id != ? AND c.name = ? COLLATE NOCASE AND c.quality = ? AND c.codec = ? AND c.fps = ? AND c.bitrate = ? AND c.lang = ?
				GROUP BY c.id ORDER BY c.id LIMIT 1`, id, name, p.Quality, p.Codec, p.FPS, p.Bitrate, p.Lang).Scan(&vid, &vprio)
			if errors.Is(err, sql.ErrNoRows) {
				vid, err = newChannel(model, name, p)
			}
			if err != nil {
				return nil, err
			}
			for i, e := range v.entries {
				if err := addSource(vid, e, vprio+i); err != nil {
					return nil, err
				}
			}
			touched = append(touched, vid)
		}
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
