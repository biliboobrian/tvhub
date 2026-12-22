package store

import (
	"tvhub/internal/journal"
	"tvhub/internal/m3u"
)

// purgeVOD removes, once, the films and episodes stored by the versions
// that kept them: they were most of the database, and are no longer read
// from the playlists (unless a playlist asks to keep them).
func (s *Store) purgeVOD() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil || version >= 7 {
		return err
	}
	rows, err := s.db.Query(`SELECT e.id, e.url FROM entries e JOIN playlists p ON p.id = e.playlist_id WHERE p.keep_vod = 0`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		var url string
		if err := rows.Scan(&id, &url); err != nil {
			rows.Close()
			return err
		}
		if m3u.IsVOD(url) {
			ids = append(ids, id)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(ids) > 0 {
		journal.Infof("store: removing %d films and episodes from the playlists, this may take a few minutes…", len(ids))
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`CREATE TEMP TABLE vod (id INTEGER PRIMARY KEY)`); err != nil {
			return err
		}
		ins, err := tx.Prepare(`INSERT INTO vod (id) VALUES (?)`)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := ins.Exec(id); err != nil {
				ins.Close()
				return err
			}
		}
		ins.Close()
		for _, stmt := range []string{
			`DELETE FROM entries WHERE id IN (SELECT id FROM vod)`,
			`DROP TABLE vod`,
			`DELETE FROM entry_tests WHERE NOT EXISTS (SELECT 1 FROM entries e WHERE e.playlist_id = entry_tests.playlist_id AND e.key = entry_tests.key)`,
			`UPDATE playlists SET entry_count = (SELECT COUNT(*) FROM entries e WHERE e.playlist_id = playlists.id)`,
		} {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`PRAGMA user_version = 7`); err != nil {
		return err
	}
	if len(ids) > 0 {
		// Give the freed space back to the disk.
		if _, err := s.db.Exec(`VACUUM`); err != nil {
			journal.Errorf("store: compacting the database: %v", err)
		} else {
			s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`) // the compaction went through the WAL
			journal.Infof("store: %d films and episodes removed, database compacted", len(ids))
		}
	}
	return nil
}
