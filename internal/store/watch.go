package store

import (
	"database/sql"
	"errors"
	"time"
)

// Pages the Scraper reads again by itself. A watch remembers the page it
// reached in its thread, and the sources it already tried: one that failed
// is not tried again each day.
const watchSchema = `
CREATE TABLE IF NOT EXISTS scrape_watches (
	id            INTEGER PRIMARY KEY AUTOINCREMENT,
	url           TEXT NOT NULL UNIQUE,    -- the page the watch started on
	last_page     TEXT NOT NULL DEFAULT '', -- the last page read: where the next check starts
	username      TEXT NOT NULL DEFAULT '', -- account of the forum, if it asks for one
	password      TEXT NOT NULL DEFAULT '',
	only_known    INTEGER NOT NULL DEFAULT 0,
	refresh_hours INTEGER NOT NULL DEFAULT 0,
	test_parallel INTEGER NOT NULL DEFAULT 0, -- 0: what is added is not tested
	test_seconds  INTEGER NOT NULL DEFAULT 0,
	created_at    INTEGER NOT NULL,
	last_check    INTEGER NOT NULL DEFAULT 0,
	last_error    TEXT NOT NULL DEFAULT '',
	last_pages    INTEGER NOT NULL DEFAULT 0, -- pages read by the last check
	last_found    INTEGER NOT NULL DEFAULT 0, -- sources it met for the first time
	last_added    INTEGER NOT NULL DEFAULT 0, -- of which added
	added_total   INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS scrape_seen (
	watch_id INTEGER NOT NULL REFERENCES scrape_watches(id) ON DELETE CASCADE,
	key      TEXT NOT NULL,
	PRIMARY KEY (watch_id, key)
) WITHOUT ROWID;
`

// Watch is a page the Scraper checks periodically, with the pages that
// follow it, adding the playlists and portals it has not met yet.
type Watch struct {
	ID       int64  `json:"id"`
	URL      string `json:"url"`
	LastPage string `json:"last_page"`
	Username string `json:"username"`
	Password string `json:"-"` // never sent back
	// How what is found is added: see the options of a playlist.
	OnlyKnown    bool `json:"only_known"`
	RefreshHours int  `json:"refresh_hours"`
	TestParallel int  `json:"test_parallel"`
	TestSeconds  int  `json:"test_seconds"`

	CreatedAt  int64  `json:"created_at"`
	LastCheck  int64  `json:"last_check"`
	LastError  string `json:"last_error"`
	LastPages  int    `json:"last_pages"`
	LastFound  int    `json:"last_found"`
	LastAdded  int    `json:"last_added"`
	AddedTotal int    `json:"added_total"`
}

const watchCols = `id, url, last_page, username, password, only_known, refresh_hours, test_parallel, test_seconds,
	created_at, last_check, last_error, last_pages, last_found, last_added, added_total`

func scanWatch(sc interface{ Scan(...any) error }) (Watch, error) {
	var w Watch
	err := sc.Scan(&w.ID, &w.URL, &w.LastPage, &w.Username, &w.Password, &w.OnlyKnown, &w.RefreshHours, &w.TestParallel, &w.TestSeconds,
		&w.CreatedAt, &w.LastCheck, &w.LastError, &w.LastPages, &w.LastFound, &w.LastAdded, &w.AddedTotal)
	return w, err
}

func (s *Store) ListWatches() ([]Watch, error) {
	rows, err := s.db.Query(`SELECT ` + watchCols + ` FROM scrape_watches ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Watch{}
	for rows.Next() {
		w, err := scanWatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) GetWatch(id int64) (Watch, error) {
	w, err := scanWatch(s.db.QueryRow(`SELECT `+watchCols+` FROM scrape_watches WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, err
}

// SaveWatch starts watching a page, or changes the account and the options
// of the watch of that page: what it already read and tried is kept.
func (s *Store) SaveWatch(w Watch) (Watch, error) {
	var id int64
	err := s.db.QueryRow(`INSERT INTO scrape_watches (url, username, password, only_known, refresh_hours, test_parallel, test_seconds, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET username = excluded.username, password = excluded.password, only_known = excluded.only_known,
			refresh_hours = excluded.refresh_hours, test_parallel = excluded.test_parallel, test_seconds = excluded.test_seconds
		RETURNING id`,
		w.URL, w.Username, w.Password, w.OnlyKnown, w.RefreshHours, w.TestParallel, w.TestSeconds, time.Now().Unix()).Scan(&id)
	if err != nil {
		return Watch{}, err
	}
	return s.GetWatch(id)
}

func (s *Store) DeleteWatch(id int64) error {
	res, err := s.db.Exec(`DELETE FROM scrape_watches WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// WatchReached remembers the last page a watch read.
func (s *Store) WatchReached(id int64, page string) error {
	_, err := s.db.Exec(`UPDATE scrape_watches SET last_page = ? WHERE id = ?`, page, id)
	return err
}

// WatchChecked records the outcome of a check; failure is "" when it went
// to its end.
func (s *Store) WatchChecked(id int64, failure string, pages, found, added int) error {
	_, err := s.db.Exec(`UPDATE scrape_watches SET last_check = ?, last_error = ?, last_pages = ?, last_found = ?, last_added = ?,
		added_total = added_total + ? WHERE id = ?`, time.Now().Unix(), failure, pages, found, added, added, id)
	return err
}

// WatchSeen tells whether the watch already met a source, and remembers it.
func (s *Store) WatchSeen(id int64, key string) (bool, error) {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO scrape_seen (watch_id, key) VALUES (?, ?)`, id, key)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 0, err
}

// WatchForget lets the watch try a source again.
func (s *Store) WatchForget(id int64, key string) error {
	_, err := s.db.Exec(`DELETE FROM scrape_seen WHERE watch_id = ? AND key = ?`, id, key)
	return err
}
