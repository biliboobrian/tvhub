package store

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"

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
	} {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			return err
		}
	}
	_, err := db.Exec(copyTestsToSources)
	return err
}

// SaveTest records the result (JSON) of testing an entry: as its latest
// result, in its history, and on the channel sources that use this stream.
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
	return nil
}

// lockChannels gives a profile to the channels that have none yet, from
// their first tested source in priority order, and names them after it:
// "TF1" becomes "TF1 FHD" once its stream was measured at 1080p.
func (s *Store) lockChannels(ids []int64) {
	for _, id := range ids {
		c, err := s.GetChannel(id)
		if err != nil || c.Profile().Locked() {
			continue
		}
		for _, src := range c.Sources {
			if p, ok := probe.ProfileFromJSON(src.Test); ok {
				s.db.Exec(`UPDATE channels SET quality = ?, codec = ?, name = ? WHERE id = ?`,
					p.Quality, p.Codec, p.Name(probe.BaseName(c.Name)), id)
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
	rows, err := s.db.Query(`SELECT COALESCE(t.verdict, 'untested'), COUNT(*) FROM `+entriesWithTests+`
		WHERE e.playlist_id = ? GROUP BY 1`, playlistID)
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
	}
	return out, rows.Err()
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
	rows, err := s.db.Query(`SELECT e.playlist_id, COALESCE(t.verdict, ''),
			COALESCE(json_extract(t.result, '$.stable'), 0), COUNT(*), COALESCE(MAX(t.tested_at), 0),
			EXISTS (SELECT 1 FROM sources s WHERE s.playlist_id = e.playlist_id AND s.entry_key = e.key)
		FROM ` + entriesWithTests + ` GROUP BY 1, 2, 3, 6`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]*TestSummary{}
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
			sum = &TestSummary{}
			out[id] = sum
		}
		sum.LastTest = max(sum.LastTest, last)
		if imported {
			sum.Imported += n
			continue
		}
		switch verdict {
		case "":
			sum.Untested += n
			continue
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
	return out, rows.Err()
}

// SortSourcesByPerformance orders the sources of a channel from the best
// tested stream to the worst: working streams by decreasing score, then the
// streams never tested (in their current order), then those that failed,
// then those of another profile than the channel (never played).
// It reports whether the order changed.
func (s *Store) SortSourcesByPerformance(channelID int64) (bool, error) {
	c, err := s.GetChannel(channelID)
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
