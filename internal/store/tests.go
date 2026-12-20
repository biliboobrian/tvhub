package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"tvhub/internal/epg"
	"tvhub/internal/lang"
	"tvhub/internal/probe"
)

// Stream test results are kept in three places:
//   - entry_tests: the latest result of each playlist entry. Keyed by the
//     entry key rather than its row id, so it survives a playlist refresh,
//     and carrying the URL tested: it is ignored once the entry points elsewhere.
//   - entry_test_history: every result, to follow a stream over time.
//   - sources.test_*: the latest result of the stream of a channel source,
//     which outlives the playlist the source came from.
const testSchema = `
CREATE TABLE IF NOT EXISTS entry_tests (
	playlist_id INTEGER NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
	key         TEXT NOT NULL,
	url         TEXT NOT NULL,
	tested_at   INTEGER NOT NULL,
	verdict     TEXT NOT NULL,
	score       INTEGER NOT NULL,
	result      TEXT NOT NULL,
	PRIMARY KEY (playlist_id, key)
);
CREATE TABLE IF NOT EXISTS entry_test_history (
	id          INTEGER PRIMARY KEY AUTOINCREMENT,
	playlist_id INTEGER NOT NULL REFERENCES playlists(id) ON DELETE CASCADE,
	key         TEXT NOT NULL,
	url         TEXT NOT NULL,
	tested_at   INTEGER NOT NULL,
	result      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS entry_test_history_key ON entry_test_history(playlist_id, key, tested_at);
`

// HistoryKept is the number of past results kept per stream.
const HistoryKept = 30

const entriesWithTests = `entries e LEFT JOIN entry_tests t
	ON t.playlist_id = e.playlist_id AND t.key = e.key AND t.url = e.url`

const sourceTest = `FROM entry_tests t WHERE t.playlist_id = sources.playlist_id AND t.key = sources.entry_key AND t.url = sources.url`

// copyTestsToSources gives the sources that have no result yet the one of
// the playlist entry they were created from.
const copyTestsToSources = `UPDATE sources SET
	test_result = (SELECT t.result ` + sourceTest + `),
	test_score  = (SELECT t.score ` + sourceTest + `),
	tested_at   = (SELECT t.tested_at ` + sourceTest + `)
	WHERE tested_at = 0 AND entry_key != '' AND EXISTS (SELECT 1 ` + sourceTest + `)`

// migrate brings a database created by an older version up to date.
func migrate(db *sql.DB) error {
	for _, stmt := range []string{
		`ALTER TABLE sources ADD COLUMN test_result TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sources ADD COLUMN test_score INTEGER NOT NULL DEFAULT -1`,
		`ALTER TABLE sources ADD COLUMN tested_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN quality TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN codec TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE playlists ADD COLUMN kind TEXT NOT NULL DEFAULT 'm3u'`,
		`ALTER TABLE playlists ADD COLUMN mac TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE playlists ADD COLUMN only_known INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE sources ADD COLUMN fail_count INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE playlists ADD COLUMN keep_vod INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE playlists ADD COLUMN max_conns INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE entries ADD COLUMN name_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE entries ADD COLUMN lang TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN fps INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE channels ADD COLUMN bitrate TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN lang TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE sources ADD COLUMN lang TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE channels ADD COLUMN logo_manual INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE epg_programmes ADD COLUMN icon TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE epg_programmes ADD COLUMN season INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE epg_programmes ADD COLUMN episode INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE epg_programmes ADD COLUMN year INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE epg_channels ADD COLUMN programmes INTEGER NOT NULL DEFAULT -1`,
		// Without these, telling whether an entry is used by a channel, or
		// belongs to one, reads a whole table for each entry.
		`CREATE INDEX IF NOT EXISTS sources_entry ON sources(playlist_id, entry_key)`,
		`DROP INDEX IF EXISTS entries_playlist_name`,
		`CREATE INDEX IF NOT EXISTS entries_name ON entries(name_key, playlist_id)`,
		`CREATE INDEX IF NOT EXISTS entries_playlist ON entries(playlist_id)`,
		`CREATE INDEX IF NOT EXISTS entries_playlist_lang ON entries(playlist_id, lang)`,
		`CREATE INDEX IF NOT EXISTS entries_playlist_names ON entries(playlist_id, name)`,
		`CREATE INDEX IF NOT EXISTS entries_url ON entries(url)`,
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	if _, err := db.Exec(copyTestsToSources); err != nil {
		return err
	}
	return nil
}

// NameKey is what two names of the same channel have in common: "FR: TF1
// FHD" and "tf1" give the same key.
func NameKey(name string) string {
	if k := epg.Normalize(probe.BaseName(name)); k != "" {
		return k
	}
	return strings.ToLower(strings.TrimSpace(name)) + " "
}

// fillNameKeys gives their key to the entries stored before it existed.
func fillNameKeys(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, name FROM entries WHERE name_key = ''`)
	if err != nil {
		return err
	}
	keys := map[int64]string{}
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return err
		}
		keys[id] = NameKey(name)
	}
	if err := rows.Close(); err != nil || len(keys) == 0 {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`UPDATE entries SET name_key = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, k := range keys {
		if _, err := stmt.Exec(k, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// fillLanguages gives a language to the entries that have none, with the
// current rules (those stored by an older version were not all recognised).
func fillLanguages(db *sql.DB) error {
	rows, err := db.Query(`SELECT id, name, grp FROM entries WHERE lang = ''`)
	if err != nil {
		return err
	}
	found := map[int64]string{}
	for rows.Next() {
		var id int64
		var name, group string
		if err := rows.Scan(&id, &name, &group); err != nil {
			rows.Close()
			return err
		}
		if l := lang.Guess(name, group); l != "" {
			found[id] = l
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, l := range found {
		if _, err := tx.Exec(`UPDATE entries SET lang = ? WHERE id = ?`, l, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveTest records the result (JSON) of testing an entry: as its latest
// result, in its history, and on the channel sources that use this stream.
// Untested counts the entries among ids that have no test on record: a
// stream nobody measured has no known characteristics to file it under.
func (s *Store) Untested(ids []int64) (int, error) {
	n := 0
	for start := 0; start < len(ids); start += 500 {
		chunk := ids[start:min(start+500, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		var c int
		err := s.db.QueryRow(`SELECT COUNT(*) FROM entries e
			LEFT JOIN entry_tests t ON t.playlist_id = e.playlist_id AND t.key = e.key
			WHERE t.key IS NULL AND e.id IN (?`+strings.Repeat(`,?`, len(chunk)-1)+`)`, args...).Scan(&c)
		if err != nil {
			return 0, err
		}
		n += c
	}
	return n, nil
}

func (s *Store) SaveTest(e Entry, verdict string, score int, result []byte) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO entry_tests (playlist_id, key, url, tested_at, verdict, score, result)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, e.PlaylistID, e.Key, e.URL, now, verdict, score, string(result)); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE entries SET lang = COALESCE(json_extract(?, '$.languages[0]'), '')
		WHERE playlist_id = ? AND key = ? AND lang = ''`, string(result), e.PlaylistID, e.Key); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO entry_test_history (playlist_id, key, url, tested_at, result) VALUES (?, ?, ?, ?, ?)`,
		e.PlaylistID, e.Key, e.URL, now, string(result)); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM entry_test_history WHERE playlist_id = ? AND key = ? AND id NOT IN (
		SELECT id FROM entry_test_history WHERE playlist_id = ? AND key = ? ORDER BY tested_at DESC, id DESC LIMIT ?)`,
		e.PlaylistID, e.Key, e.PlaylistID, e.Key, HistoryKept); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE sources SET test_result = ?, test_score = ?, tested_at = ?
		WHERE url = ? AND (playlist_id = ? OR playlist_id IS NULL)`, string(result), score, now, e.URL, e.PlaylistID); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT DISTINCT channel_id FROM sources WHERE url = ?`, e.URL)
	if err != nil {
		return err
	}
	var channels []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		channels = append(channels, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.lockChannels(channels)
	return s.regroup(channels)
}

// regroup enforces the rule that a channel only holds streams of its own
// profile, once tests have told what the streams really are: a source that
// does not have the profile of its channel moves to the channel of the same
// name that has it, created if needed (same logo, group and guide).
//
// When no tested source of a channel has its profile any more, the channel
// itself follows its first tested source instead of being emptied, unless
// that profile already has its channel: the sources join it, and a channel
// left without any source is removed.
func (s *Store) regroup(ids []int64) error {
	for _, id := range ids {
		c, err := s.getChannel(id)
		if err != nil || !c.Profile().Locked() {
			continue
		}
		var tested, differing []Source
		for _, src := range c.Sources {
			if len(src.Test) == 0 {
				continue
			}
			if _, ok := probe.ProfileFromJSON(src.Test); !ok {
				continue // did not play: says nothing about its profile
			}
			tested = append(tested, src)
			if src.Differs {
				differing = append(differing, src)
			}
		}
		if len(differing) == 0 {
			continue
		}
		sibling := func(p probe.Profile) (int64, error) { // the channel of the same name with this profile
			var target int64
			err := s.db.QueryRow(`SELECT id FROM channels WHERE id != ? AND name = ? COLLATE NOCASE
				AND quality = ? AND codec = ? AND fps = ? AND bitrate = ? AND lang = ? ORDER BY id LIMIT 1`,
				c.ID, c.Name, p.Quality, p.Codec, p.FPS, p.Bitrate, p.Lang).Scan(&target)
			return target, err
		}
		first, _ := probe.ProfileFromJSON(tested[0].Test)
		first = first.WithLang(tested[0].Lang)
		if _, err := sibling(first); len(differing) == len(tested) && errors.Is(err, sql.ErrNoRows) {
			c.SetProfile(first)
			if err := s.UpdateChannel(c); err != nil {
				return err
			}
			if c, err = s.getChannel(id); err != nil {
				return err
			}
			differing = differing[:0]
			for _, src := range c.Sources {
				if src.Differs {
					differing = append(differing, src)
				}
			}
		}
		for _, src := range differing {
			p, _ := probe.ProfileFromJSON(src.Test)
			p = p.WithLang(src.Lang)
			target, err := sibling(p)
			if errors.Is(err, sql.ErrNoRows) {
				n := Channel{Name: c.Name, Logo: c.Logo, Group: c.Group, TvgID: c.TvgID, Enabled: c.Enabled}
				n.SetProfile(p)
				if n, err = s.CreateChannel(n); err == nil {
					target = n.ID
				}
			}
			if err != nil {
				return err
			}
			if _, err := s.db.Exec(`UPDATE sources SET channel_id = ?,
				priority = (SELECT COALESCE(MAX(priority), -1) + 1 FROM sources WHERE channel_id = ?) WHERE id = ?`,
				target, target, src.ID); err != nil {
				return err
			}
		}
		// Every source it had went to the channel of their real profile.
		if len(differing) > 0 && len(differing) == len(c.Sources) {
			if err := s.DeleteChannel(c.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// harmonize brings the channels of an older version to the current model,
// once: bare names ("FR: TF1 FHD" -> "TF1"), and a complete profile (frame
// rate, bitrate class and language were not part of it).
func (s *Store) harmonize() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version >= 6 {
		return err
	}
	if err := fillLanguages(s.db); err != nil {
		return err
	}
	if err := s.cleanChannels(); err != nil {
		return err
	}
	// Then the sources already known not to have the profile of their
	// channel move to the channel that has it.
	chans, err := s.ListChannels()
	if err != nil {
		return err
	}
	ids := make([]int64, len(chans))
	for i, c := range chans {
		ids[i] = c.ID
	}
	if err := s.regroup(ids); err != nil {
		return err
	}
	_, err = s.db.Exec(`PRAGMA user_version = 6`)
	return err
}

func (s *Store) cleanChannels() error {
	if _, err := s.db.Exec(`UPDATE sources SET lang = COALESCE((SELECT e.lang FROM entries e
		WHERE e.playlist_id = sources.playlist_id AND e.key = sources.entry_key LIMIT 1), '')
		WHERE lang = '' AND entry_key != ''`); err != nil {
		return err
	}
	chans, err := s.ListChannels()
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, c := range chans {
		p := c.Profile()
		if p.Locked() {
			for _, src := range c.Sources {
				if sp, ok := probe.ProfileFromJSON(src.Test); ok && sp.Quality == p.Quality && sp.Codec == p.Codec {
					p = sp.WithLang(src.Lang)
					break
				}
			}
		}
		if _, err := tx.Exec(`UPDATE channels SET name = ?, fps = ?, bitrate = ?, lang = ? WHERE id = ?`,
			probe.BaseName(c.Name), p.FPS, p.Bitrate, p.Lang, c.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// lockChannels gives a profile to the channels that have none yet, from
// their first tested source in priority order.
func (s *Store) lockChannels(ids []int64) {
	for _, id := range ids {
		c, err := s.getChannel(id)
		if err != nil || c.Profile().Locked() {
			continue
		}
		for _, src := range c.Sources {
			if p, ok := probe.ProfileFromJSON(src.Test); ok {
				p = p.WithLang(src.Lang)
				s.db.Exec(`UPDATE channels SET quality = ?, codec = ?, fps = ?, bitrate = ?, lang = ? WHERE id = ?`,
					p.Quality, p.Codec, p.FPS, p.Bitrate, p.Lang, id)
				break
			}
		}
	}
}

type TestRecord struct {
	TestedAt int64           `json:"tested_at"`
	URL      string          `json:"url"`
	Result   json.RawMessage `json:"result"`
}

// TestHistory returns the past results of an entry, most recent first.
func (s *Store) TestHistory(entryID int64) ([]TestRecord, error) {
	rows, err := s.db.Query(`SELECT h.tested_at, h.url, h.result FROM entries e
		JOIN entry_test_history h ON h.playlist_id = e.playlist_id AND h.key = e.key
		WHERE e.id = ? ORDER BY h.tested_at DESC, h.id DESC`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TestRecord{}
	for rows.Next() {
		var r TestRecord
		var result string
		if err := rows.Scan(&r.TestedAt, &r.URL, &result); err != nil {
			return nil, err
		}
		r.Result = json.RawMessage(result)
		out = append(out, r)
	}
	return out, rows.Err()
}

// TestCounts returns how many entries of a playlist got each verdict.
func (s *Store) TestCounts(playlistID int64) (map[string]int, error) {
	// From the tests, far fewer than the entries: the untested are the rest.
	var all int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM entries INDEXED BY entries_playlist WHERE playlist_id = ?`, playlistID).Scan(&all); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT t.verdict, COUNT(*) FROM `+testedEntries+` WHERE t.playlist_id = ? GROUP BY 1`, playlistID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var verdict string
		var n int
		if err := rows.Scan(&verdict, &n); err != nil {
			return nil, err
		}
		out[verdict] = n
		all -= n
	}
	if all > 0 {
		out["untested"] = all
	}
	return out, rows.Err()
}

// AdoptTests gives the untested entries the result of the same stream (same
// URL) already tested in another playlist: the same address is not tested
// twice. It returns how many entries received a result.
func (s *Store) AdoptTests() (int, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO entry_tests (playlist_id, key, url, tested_at, verdict, score, result)
		SELECT e.playlist_id, e.key, e.url, t.tested_at, t.verdict, t.score, t.result
		FROM entry_tests t CROSS JOIN entries e INDEXED BY entries_url ON e.url = t.url
		WHERE e.playlist_id != t.playlist_id ORDER BY t.tested_at DESC`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		if _, err := s.db.Exec(adoptTestLanguages); err != nil {
			return int(n), err
		}
	}
	return int(n), nil
}

// TestSummary sums up the last test of the streams of a playlist that are
// not used by a channel yet: what is left to import.
type TestSummary struct {
	Imported int   `json:"imported"` // streams already used as a source, left out of the other counts
	Good     int   `json:"good"`
	Fair     int   `json:"fair"`
	Poor     int   `json:"poor"`
	Dead     int   `json:"dead"`
	Untested int   `json:"untested"`
	Stable   int   `json:"stable"`   // working streams that held for the whole test
	Unstable int   `json:"unstable"` // working streams that froze, lagged or were cut
	LastTest int64 `json:"last_test"`
}

// TestSummaries returns the summary of every playlist, by playlist id.
func (s *Store) TestSummaries() (map[int64]*TestSummary, error) {
	out := map[int64]*TestSummary{}
	// Every entry starts untested; the imported and the tested ones, far
	// fewer, are then taken out of that count.
	rows, err := s.db.Query(`SELECT id, entry_count FROM playlists`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		sum := &TestSummary{}
		if err := rows.Scan(&id, &sum.Untested); err != nil {
			rows.Close()
			return nil, err
		}
		out[id] = sum
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	rows, err = s.db.Query(`SELECT e.playlist_id, COUNT(*) FROM entries e
		WHERE (e.playlist_id, e.key) IN (SELECT playlist_id, entry_key FROM sources) GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if sum := out[id]; sum != nil {
			sum.Imported, sum.Untested = n, sum.Untested-n
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	rows, err = s.db.Query(`SELECT t.playlist_id, t.verdict,
			COALESCE(json_extract(t.result, '$.stable'), 0), COUNT(*), COALESCE(MAX(t.tested_at), 0),
			EXISTS (SELECT 1 FROM sources s WHERE s.playlist_id = t.playlist_id AND s.entry_key = t.key)
		FROM ` + testedEntries + ` GROUP BY 1, 2, 3, 6`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id, last int64
			verdict  string
			stable   bool
			imported bool
			n        int
		)
		if err := rows.Scan(&id, &verdict, &stable, &n, &last, &imported); err != nil {
			return nil, err
		}
		sum := out[id]
		if sum == nil {
			continue
		}
		sum.LastTest = max(sum.LastTest, last)
		if imported {
			continue // already counted, tested or not
		}
		sum.Untested -= n
		switch verdict {
		case "good":
			sum.Good += n
		case "fair":
			sum.Fair += n
		case "poor":
			sum.Poor += n
		default:
			sum.Dead += n
			continue
		}
		if stable {
			sum.Stable += n
		} else {
			sum.Unstable += n
		}
	}
	for _, sum := range out {
		sum.Untested = max(sum.Untested, 0)
	}
	return out, rows.Err()
}

// SortSourcesByPerformance orders the sources of a channel from the best
// tested stream to the worst: working streams by decreasing score, then the
// streams never tested (in their current order), then those that failed,
// then those of another profile than the channel (never played).
// It reports whether the order changed.
func (s *Store) SortSourcesByPerformance(channelID int64) (bool, error) {
	c, err := s.getChannel(channelID)
	if err != nil {
		return false, err
	}
	rank := func(src Source) int {
		switch {
		case src.Mismatch:
			return 3
		case src.Score > 0:
			return 0
		case src.Score < 0:
			return 1
		}
		return 2
	}
	sorted := append([]Source{}, c.Sources...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if ri, rj := rank(sorted[i]), rank(sorted[j]); ri != rj {
			return ri < rj
		}
		return rank(sorted[i]) == 0 && sorted[i].Score > sorted[j].Score
	})
	ids := make([]int64, len(sorted))
	changed := false
	for i, src := range sorted {
		ids[i] = src.ID
		changed = changed || src.ID != c.Sources[i].ID
	}
	if !changed {
		return false, nil
	}
	return true, s.ReorderSources(channelID, ids)
}
