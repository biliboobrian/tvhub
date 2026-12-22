package store

import (
	"strings"
	"time"

	"tvhub/internal/journal"
)

// The journal shown by the Journal tab: see the journal package.
const journalSchema = `
CREATE TABLE IF NOT EXISTS journal (
	id      INTEGER PRIMARY KEY AUTOINCREMENT,
	at      INTEGER NOT NULL, -- Unix milliseconds
	level   TEXT NOT NULL,
	kind    TEXT NOT NULL,
	channel TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL,
	detail  TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS journal_at ON journal(at);
`

const (
	// JournalDays is how long the events of the journal are kept, and
	// JournalMax how many of them at most.
	JournalDays = 14
	JournalMax  = 100000
)

// AddJournal stores events, in the order given.
func (s *Store) AddJournal(events []journal.Event) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range events {
		if _, err := tx.Exec(`INSERT INTO journal (at, level, kind, channel, message, detail) VALUES (?, ?, ?, ?, ?, ?)`,
			e.At, e.Level, e.Kind, e.Channel, e.Message, e.Detail); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// JournalFilter selects events of the journal.
type JournalFilter struct {
	Level  string // "warn": warnings and errors; "error": errors only
	Kind   string // one of the kinds of the journal package
	Query  string // words looked for in the message, the channel and the detail
	Before int64  // only the events older than this id…
	After  int64  // …or the ones recorded after this id
	Limit  int
}

// Journal lists events, the most recent first.
func (s *Store) Journal(f JournalFilter) ([]journal.Event, error) {
	where, args := []string{"1"}, []any{}
	switch f.Level {
	case journal.Warn:
		where = append(where, "level IN ('warn', 'error')")
	case journal.Error:
		where = append(where, "level = 'error'")
	}
	if f.Kind != "" {
		where, args = append(where, "kind = ?"), append(args, f.Kind)
	}
	for _, word := range strings.Fields(f.Query) {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(word) + "%"
		where = append(where, `(message LIKE ? ESCAPE '\' OR channel LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like)
	}
	if f.Before > 0 {
		where, args = append(where, "id < ?"), append(args, f.Before)
	}
	if f.After > 0 {
		where, args = append(where, "id > ?"), append(args, f.After)
	}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	args = append(args, f.Limit)
	rows, err := s.db.Query(`SELECT id, at, level, kind, channel, message, detail FROM journal
		WHERE `+strings.Join(where, " AND ")+` ORDER BY id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []journal.Event{}
	for rows.Next() {
		var e journal.Event
		if err := rows.Scan(&e.ID, &e.At, &e.Level, &e.Kind, &e.Channel, &e.Message, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClearJournal forgets every event.
func (s *Store) ClearJournal() error {
	_, err := s.db.Exec(`DELETE FROM journal`)
	return err
}

// PruneJournal forgets the events older than JournalDays, and the oldest
// ones beyond JournalMax.
func (s *Store) PruneJournal() error {
	_, err := s.db.Exec(`DELETE FROM journal WHERE at < ? OR id <= (SELECT MAX(id) FROM journal) - ?`,
		time.Now().AddDate(0, 0, -JournalDays).UnixMilli(), JournalMax)
	return err
}
