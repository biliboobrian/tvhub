package store

import (
	"errors"
	"fmt"
	"strings"
)

const settingsSchema = `
CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL DEFAULT ''
);
`

// ErrLanguage: a stream is not in the default language.
var ErrLanguage = errors.New("langue différente de la langue par défaut")

// DefaultLang is the language tvhub is restricted to, "" for none. When one
// is set, only the streams of that language appear in lists and searches,
// and can be tested or imported. Streams whose language is unknown are left
// out too: in large playlists they are nearly all films and series.
func (s *Store) DefaultLang() string {
	if l := s.lang.Load(); l != nil {
		return *l
	}
	return ""
}

// SetDefaultLang sets the default language: a two-letter code, or "".
func (s *Store) SetDefaultLang(code string) error {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code != "" && (len(code) != 2 || strings.Trim(code, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "") {
		return fmt.Errorf("langue invalide : %q", code)
	}
	if _, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES ('default_lang', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, code); err != nil {
		return err
	}
	s.lang.Store(&code)
	return nil
}

func (s *Store) loadSettings() error {
	var code string
	rows, err := s.db.Query(`SELECT value FROM settings WHERE key = 'default_lang'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&code); err != nil {
			return err
		}
	}
	s.lang.Store(&code)
	return rows.Err()
}

// allowed tells whether a stream of that language passes the default language.
func (s *Store) allowed(lang string) bool {
	l := s.DefaultLang()
	return l == "" || lang == l
}

// Allowed drops the entries the default language leaves out.
func (s *Store) Allowed(entries []Entry) []Entry {
	if s.DefaultLang() == "" {
		return entries
	}
	kept := entries[:0:0]
	for _, e := range entries {
		if s.allowed(e.Lang) {
			kept = append(kept, e)
		}
	}
	return kept
}
