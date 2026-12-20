package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"tvhub/internal/epg"
)

// Programme guide. A channel is tied to a guide by its tvg_id, which must be
// the id of a channel of one of the guides (compared without case).
//
// Guides can describe tens of thousands of channels, so only the programmes
// of the channels tvhub actually has are stored. epg_channels.loaded tells
// whether a guide channel was part of that set the last time its guide was read.
const epgSchema = `
CREATE TABLE IF NOT EXISTS epg_sources (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	name            TEXT NOT NULL,
	url             TEXT NOT NULL,
	playlist_id     INTEGER REFERENCES playlists(id) ON DELETE CASCADE,
	last_refresh    INTEGER NOT NULL DEFAULT 0,
	last_attempt    INTEGER NOT NULL DEFAULT 0,
	last_error      TEXT NOT NULL DEFAULT '',
	channel_count   INTEGER NOT NULL DEFAULT 0,
	programme_count INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS epg_channels (
	source_id INTEGER NOT NULL REFERENCES epg_sources(id) ON DELETE CASCADE,
	xmltv_id  TEXT NOT NULL COLLATE NOCASE,
	name      TEXT NOT NULL DEFAULT '',
	norm      TEXT NOT NULL DEFAULT '',
	icon      TEXT NOT NULL DEFAULT '',
	loaded    INTEGER NOT NULL DEFAULT 0,
	programmes INTEGER NOT NULL DEFAULT -1, -- programmes the guide has for it, -1 = not counted yet
	PRIMARY KEY (source_id, xmltv_id)
);
CREATE INDEX IF NOT EXISTS epg_channels_id ON epg_channels(xmltv_id);
CREATE TABLE IF NOT EXISTS epg_programmes (
	source_id INTEGER NOT NULL REFERENCES epg_sources(id) ON DELETE CASCADE,
	xmltv_id  TEXT NOT NULL COLLATE NOCASE,
	start     INTEGER NOT NULL,
	stop      INTEGER NOT NULL,
	title     TEXT NOT NULL,
	subtitle  TEXT NOT NULL DEFAULT '',
	descr     TEXT NOT NULL DEFAULT '',
	category  TEXT NOT NULL DEFAULT '',
	icon      TEXT NOT NULL DEFAULT '',
	season    INTEGER NOT NULL DEFAULT 0,
	episode   INTEGER NOT NULL DEFAULT 0,
	year      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS epg_programmes_idx ON epg_programmes(xmltv_id, start);
CREATE INDEX IF NOT EXISTS epg_programmes_source ON epg_programmes(source_id);
CREATE TABLE IF NOT EXISTS epg_images (
	title_key  TEXT PRIMARY KEY,
	url        TEXT NOT NULL DEFAULT '',
	checked_at INTEGER NOT NULL DEFAULT 0
);
`

// For each guide channel id, the guide that provides its programmes: the
// oldest one that has any.
const epgPick = `SELECT xmltv_id, MIN(source_id) AS sid FROM epg_programmes GROUP BY xmltv_id`

type EPGSource struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	URL            string `json:"url"`
	PlaylistID     int64  `json:"playlist_id"` // != 0: detected from this playlist
	LastRefresh    int64  `json:"last_refresh"`
	LastAttempt    int64  `json:"-"`
	LastError      string `json:"last_error"`
	ChannelCount   int    `json:"channel_count"`
	ProgrammeCount int    `json:"programme_count"`
}

const epgSourceCols = `id, name, url, COALESCE(playlist_id, 0), last_refresh, last_attempt, last_error, channel_count, programme_count`

func scanEPGSources(rows *sql.Rows, err error) ([]EPGSource, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EPGSource{}
	for rows.Next() {
		var s EPGSource
		if err := rows.Scan(&s.ID, &s.Name, &s.URL, &s.PlaylistID, &s.LastRefresh, &s.LastAttempt, &s.LastError, &s.ChannelCount, &s.ProgrammeCount); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (s *Store) ListEPGSources() ([]EPGSource, error) {
	return scanEPGSources(s.db.Query(`SELECT ` + epgSourceCols + ` FROM epg_sources ORDER BY id`))
}

func (s *Store) GetEPGSource(id int64) (EPGSource, error) {
	list, err := scanEPGSources(s.db.Query(`SELECT `+epgSourceCols+` FROM epg_sources WHERE id = ?`, id))
	if err != nil {
		return EPGSource{}, err
	}
	if len(list) == 0 {
		return EPGSource{}, ErrNotFound
	}
	return list[0], nil
}

// EPGSourcesDue lists the guides to download now: never read, older than
// maxAge, or describing a channel of ours whose programmes were not kept.
func (s *Store) EPGSourcesDue(maxAge time.Duration) ([]EPGSource, error) {
	now := time.Now().Unix()
	return scanEPGSources(s.db.Query(`SELECT `+epgSourceCols+` FROM epg_sources s
		WHERE last_attempt = 0 OR ? - last_attempt >= ?
		   OR ((last_error = '' OR ? - last_attempt >= 600) AND (EXISTS (
				SELECT 1 FROM epg_channels ec JOIN channels c ON ec.xmltv_id = c.tvg_id
				WHERE ec.source_id = s.id AND ec.loaded = 0 AND c.tvg_id != '')
			OR EXISTS (SELECT 1 FROM epg_channels ec WHERE ec.source_id = s.id AND ec.programmes < 0)))
		ORDER BY id`, now, int64(maxAge.Seconds()), now))
}

// AddEPGSource registers a guide. An already known URL is not added twice.
func (s *Store) AddEPGSource(name, url string, playlistID int64) (EPGSource, bool, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM epg_sources WHERE url = ?`, url).Scan(&id)
	if err == nil {
		src, err := s.GetEPGSource(id)
		return src, false, err
	} else if !errors.Is(err, sql.ErrNoRows) {
		return EPGSource{}, false, err
	}
	var pl any
	if playlistID != 0 {
		pl = playlistID
	}
	res, err := s.db.Exec(`INSERT INTO epg_sources (name, url, playlist_id) VALUES (?, ?, ?)`, name, url, pl)
	if err != nil {
		return EPGSource{}, false, err
	}
	id, _ = res.LastInsertId()
	src, err := s.GetEPGSource(id)
	return src, true, err
}

// SyncPlaylistEPG makes the guides detected from a playlist match urls.
func (s *Store) SyncPlaylistEPG(playlistID int64, playlistName string, urls []string) error {
	keep := map[string]bool{}
	for _, u := range urls {
		keep[u] = true
		if _, _, err := s.AddEPGSource("Guide de « "+playlistName+" »", u, playlistID); err != nil {
			return err
		}
	}
	existing, err := s.ListEPGSources()
	if err != nil {
		return err
	}
	for _, src := range existing {
		if src.PlaylistID == playlistID && !keep[src.URL] {
			if err := s.DeleteEPGSource(src.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) DeleteEPGSource(id int64) error {
	return affected(s.db.Exec(`DELETE FROM epg_sources WHERE id = ?`, id))
}

func (s *Store) SetEPGSourceError(id int64, msg string) error {
	_, err := s.db.Exec(`UPDATE epg_sources SET last_error = ?, last_attempt = ? WHERE id = ?`, msg, time.Now().Unix(), id)
	return err
}

// ReplaceEPGChannels stores the channels a guide declares.
func (s *Store) ReplaceEPGChannels(sourceID int64, chans []epg.Channel) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The programme counts of the previous read stay valid until the next one.
	counts := map[string]int{}
	rows, err := tx.Query(`SELECT LOWER(xmltv_id), programmes FROM epg_channels WHERE source_id = ?`, sourceID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return err
		}
		counts[id] = n
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM epg_channels WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO epg_channels (source_id, xmltv_id, name, norm, icon, programmes) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range chans {
		name := c.ID
		var norms []string
		for i, n := range c.Names {
			if n = strings.TrimSpace(n); n == "" {
				continue
			}
			if i == 0 || name == c.ID {
				name = n
			}
			if k := epg.Normalize(n); k != "" {
				norms = append(norms, k)
			}
		}
		count, ok := counts[strings.ToLower(c.ID)]
		if !ok {
			count = -1
		}
		if _, err := stmt.Exec(sourceID, c.ID, name, strings.Join(norms, "|"), c.Icon, count); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE epg_sources SET channel_count = (SELECT COUNT(*) FROM epg_channels WHERE source_id = ?) WHERE id = ?`, sourceID, sourceID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetEPGProgrammeCounts records how many programmes a guide has for each of
// its channels (ids lower-cased), whether tvhub keeps them or not.
func (s *Store) SetEPGProgrammeCounts(sourceID int64, counts map[string]int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE epg_channels SET programmes = 0 WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`UPDATE epg_channels SET programmes = ? WHERE source_id = ? AND xmltv_id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, n := range counts {
		if _, err := stmt.Exec(n, sourceID, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AutoMatchEPG gives a guide id, by comparing names, to the channels that
// have none, one that no guide knows, or one for which no guide has any
// programme while a guide channel of the same name has some. Many providers
// declare channels in their guide without ever filling them. It returns how
// many channels were matched.
func (s *Store) AutoMatchEPG() (int, error) {
	rows, err := s.db.Query(`SELECT xmltv_id, norm, programmes FROM epg_channels ORDER BY source_id, rowid`)
	if err != nil {
		return 0, err
	}
	known := map[string]bool{}
	filled := map[string]bool{}  // lower-cased ids with programmes (or not counted yet)
	norms := map[string]string{} // lower-cased id -> names of the guide channels that have it
	byName := map[string]string{}
	byNameFilled := map[string]string{}
	for rows.Next() {
		var id, norm string
		var count int
		if err := rows.Scan(&id, &norm, &count); err != nil {
			rows.Close()
			return 0, err
		}
		known[strings.ToLower(id)] = true
		if count != 0 {
			filled[strings.ToLower(id)] = true
		}
		norms[strings.ToLower(id)] += "|" + norm + "|"
		for _, k := range strings.Split(norm, "|") {
			if k == "" {
				continue
			}
			if _, dup := byName[k]; !dup {
				byName[k] = id
			}
			if _, dup := byNameFilled[k]; !dup && count > 0 {
				byNameFilled[k] = id
			}
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if len(known) == 0 {
		return 0, nil
	}

	rows, err = s.db.Query(`SELECT id, name, tvg_id FROM channels`)
	if err != nil {
		return 0, err
	}
	updates := map[int64]string{}
	for rows.Next() {
		var id int64
		var name, tvgID string
		if err := rows.Scan(&id, &name, &tvgID); err != nil {
			rows.Close()
			return 0, err
		}
		if k := strings.ToLower(tvgID); tvgID != "" && known[k] {
			// Portals and some guides both number their channels: "2885" may
			// be another channel altogether in the guide. Such an id is only
			// trusted when the names agree.
			if strings.Trim(tvgID, "0123456789") != "" || strings.Contains(norms[k], "|"+epg.Normalize(name)+"|") {
				if match, ok := byNameFilled[epg.Normalize(name)]; ok && !filled[k] && !strings.EqualFold(match, tvgID) {
					updates[id] = match
				}
				continue
			}
		}
		key := epg.Normalize(name)
		if match, ok := byNameFilled[key]; ok {
			updates[id] = match
		} else if match, ok := byName[key]; ok {
			updates[id] = match
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	for id, tvgID := range updates {
		if _, err := s.db.Exec(`UPDATE channels SET tvg_id = ? WHERE id = ?`, tvgID, id); err != nil {
			return 0, err
		}
	}
	return len(updates), nil
}

// WantedEPGIDs returns the lower-cased guide ids our channels refer to.
func (s *Store) WantedEPGIDs() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT DISTINCT LOWER(tvg_id) FROM channels WHERE tvg_id != ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ReplaceEPGProgrammes stores the programmes kept from a guide and marks the
// read as successful. wanted is the set the programmes were filtered with.
func (s *Store) ReplaceEPGProgrammes(sourceID int64, progs []epg.Programme, wanted map[string]bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM epg_programmes WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO epg_programmes (source_id, xmltv_id, start, stop, title, subtitle, descr, category, icon, season, episode, year) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, p := range progs {
		if _, err := stmt.Exec(sourceID, p.Channel, p.Start, p.Stop, p.Title, p.SubTitle, p.Desc, p.Category, p.Icon, p.Season, p.Episode, p.Year); err != nil {
			return err
		}
	}

	rows, err := tx.Query(`SELECT xmltv_id FROM epg_channels WHERE source_id = ?`, sourceID)
	if err != nil {
		return err
	}
	var loaded []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		if wanted[strings.ToLower(id)] {
			loaded = append(loaded, id)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE epg_channels SET loaded = 0 WHERE source_id = ?`, sourceID); err != nil {
		return err
	}
	for _, id := range loaded {
		if _, err := tx.Exec(`UPDATE epg_channels SET loaded = 1 WHERE source_id = ? AND xmltv_id = ?`, sourceID, id); err != nil {
			return err
		}
	}

	now := time.Now().Unix()
	if _, err := tx.Exec(`UPDATE epg_sources SET programme_count = ?, last_refresh = ?, last_attempt = ?, last_error = '' WHERE id = ?`,
		len(progs), now, now, sourceID); err != nil {
		return err
	}
	return tx.Commit()
}

type EPGChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Programmes the guides hold for this channel, at most; negative when
	// they were never counted.
	Programmes int    `json:"programmes"`
	Guides     string `json:"guides"` // names of the guides describing it, comma separated
}

// SearchEPGChannels finds guide channels by name or id, for manual matching.
func (s *Store) SearchEPGChannels(q string, limit int) ([]EPGChannel, error) {
	like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
	// The channels that have programmes first: they are the ones worth picking.
	rows, err := s.db.Query(`SELECT ec.xmltv_id, MIN(ec.name), MAX(ec.programmes), GROUP_CONCAT(DISTINCT g.name)
		FROM epg_channels ec JOIN epg_sources g ON g.id = ec.source_id
		WHERE ec.name LIKE ? ESCAPE '\' OR ec.xmltv_id LIKE ? ESCAPE '\'
		GROUP BY ec.xmltv_id ORDER BY MAX(ec.programmes) > 0 DESC, LENGTH(MIN(ec.name)), ec.xmltv_id LIMIT ?`, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EPGChannel{}
	for rows.Next() {
		var c EPGChannel
		if err := rows.Scan(&c.ID, &c.Name, &c.Programmes, &c.Guides); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type EPGProgramme struct {
	Start    int64  `json:"start"`
	Stop     int64  `json:"stop"`
	Title    string `json:"title"`
	SubTitle string `json:"subtitle,omitempty"`
	Desc     string `json:"desc,omitempty"`
	Category string `json:"category,omitempty"`
	Icon     string `json:"icon,omitempty"`
	Season   int    `json:"season,omitempty"`  // counted from 1
	Episode  int    `json:"episode,omitempty"` // counted from 1
	Year     int    `json:"year,omitempty"`
}

// NowNext returns, per channel id, the programme on air and the following one.
func (s *Store) NowNext() (map[int64][]EPGProgramme, error) {
	now := time.Now().Unix()
	rows, err := s.db.Query(`WITH pick AS (`+epgPick+`)
		SELECT c.id, p.start, p.stop, p.title, p.subtitle, p.descr, p.category
		FROM channels c
		JOIN pick ON pick.xmltv_id = c.tvg_id
		JOIN epg_programmes p ON p.source_id = pick.sid AND p.xmltv_id = pick.xmltv_id
		WHERE c.tvg_id != '' AND p.stop > ? AND p.start < ?
		ORDER BY c.id, p.start`, now, now+12*3600)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]EPGProgramme{}
	for rows.Next() {
		var id int64
		var p EPGProgramme
		if err := rows.Scan(&id, &p.Start, &p.Stop, &p.Title, &p.SubTitle, &p.Desc, &p.Category); err != nil {
			return nil, err
		}
		if len(out[id]) < 2 {
			out[id] = append(out[id], p)
		}
	}
	return out, rows.Err()
}

// EPGCoverage counts the channels that have programmes, and all channels.
func (s *Store) EPGCoverage() (withGuide, total int, err error) {
	err = s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM channels c WHERE c.tvg_id != '' AND EXISTS (SELECT 1 FROM epg_programmes p WHERE p.xmltv_id = c.tvg_id)),
		(SELECT COUNT(*) FROM channels)`).Scan(&withGuide, &total)
	return
}

// EPGExport feeds the guide of the published channels to the callbacks:
// first every channel, then every programme ending after `since`.
// Channels are identified by their tvg_id, exactly as in the generated M3U.
func (s *Store) EPGExport(since int64, channel func(id, name, logo string), programme func(id string, p EPGProgramme)) error {
	icons, err := s.EPGIcons()
	if err != nil {
		return err
	}
	rows, err := s.db.Query(`WITH pick AS (` + epgPick + `)
		SELECT c.tvg_id, c.name, c.logo FROM (` + published + `) c JOIN pick ON pick.xmltv_id = c.tvg_id ORDER BY c.name`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, name, logo string
		if err := rows.Scan(&id, &name, &logo); err != nil {
			rows.Close()
			return err
		}
		channel(id, name, logo)
	}
	if err := rows.Close(); err != nil {
		return err
	}

	rows, err = s.db.Query(`WITH pick AS (`+epgPick+`)
		SELECT c.tvg_id, p.start, p.stop, p.title, p.subtitle, p.descr, p.category, p.icon, p.season, p.episode, p.year
		FROM (`+published+`) c
		JOIN pick ON pick.xmltv_id = c.tvg_id
		JOIN epg_programmes p ON p.source_id = pick.sid AND p.xmltv_id = pick.xmltv_id
		WHERE p.stop > ? ORDER BY c.tvg_id, p.start`, since)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var p EPGProgramme
		if err := rows.Scan(&id, &p.Start, &p.Stop, &p.Title, &p.SubTitle, &p.Desc, &p.Category, &p.Icon, &p.Season, &p.Episode, &p.Year); err != nil {
			return err
		}
		if p.Icon == "" {
			p.Icon = icons[epg.TitleKey(p.Title)]
		}
		programme(id, p)
	}
	return rows.Err()
}

// The published channels that have a guide id, one row per id.
const published = `SELECT tvg_id, MIN(name) AS name, MAX(logo) AS logo FROM channels
	WHERE enabled = 1 AND tvg_id != '' GROUP BY tvg_id`

// EPGIcons returns an image per programme title (see epg.TitleKey): the one
// any guide gives to a programme of that title, else the one found on the web.
func (s *Store) EPGIcons() (map[string]string, error) {
	out := map[string]string{}
	for _, q := range []string{
		`SELECT title_key, url FROM epg_images WHERE url != ''`,
		`SELECT title, MAX(icon) FROM epg_programmes WHERE icon != '' GROUP BY title`,
	} {
		rows, err := s.db.Query(q)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var title, icon string
			if err := rows.Scan(&title, &icon); err != nil {
				rows.Close()
				return nil, err
			}
			if key := epg.TitleKey(title); key != "" {
				out[key] = icon
			}
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// EPGImagesChecked returns the title keys already looked up on the web since
// the given time, found or not.
func (s *Store) EPGImagesChecked(since int64) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT title_key FROM epg_images WHERE url != '' OR checked_at > ?`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out[key] = true
	}
	return out, rows.Err()
}

// SaveEPGImage remembers the result of a web lookup; url is empty when
// nothing was found.
func (s *Store) SaveEPGImage(key, url string) error {
	_, err := s.db.Exec(`INSERT INTO epg_images (title_key, url, checked_at) VALUES (?, ?, ?)
		ON CONFLICT(title_key) DO UPDATE SET url = excluded.url, checked_at = excluded.checked_at`,
		key, url, time.Now().Unix())
	return err
}

type EPGTitle struct {
	Title    string
	Category string
}

// EPGWithoutIcon lists the titles of the published programmes ending after
// `since` that their guide gives no image to, the most frequent first.
func (s *Store) EPGWithoutIcon(since int64) ([]EPGTitle, error) {
	rows, err := s.db.Query(`WITH pick AS (`+epgPick+`)
		SELECT p.title, MAX(p.category)
		FROM (`+published+`) c
		JOIN pick ON pick.xmltv_id = c.tvg_id
		JOIN epg_programmes p ON p.source_id = pick.sid AND p.xmltv_id = pick.xmltv_id
		WHERE p.stop > ? AND p.icon = '' GROUP BY p.title ORDER BY COUNT(*) DESC, p.title`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EPGTitle
	for rows.Next() {
		var t EPGTitle
		if err := rows.Scan(&t.Title, &t.Category); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ------------------------------------------------------------------- logos

// validLogo reports whether a logo can be displayed by a player: an absolute
// http(s) URL. Playlists and guides also carry relative paths and broken
// concatenations ("https://a.frhttps://b.fr/x.png").
func validLogo(u string) bool {
	rest, ok := strings.CutPrefix(u, "https://")
	if !ok {
		if rest, ok = strings.CutPrefix(u, "http://"); !ok {
			return false
		}
	}
	host, _, _ := strings.Cut(rest, "/")
	return host != "" && !strings.ContainsAny(u, " \t\r\n\"<>") && !strings.Contains(rest, "://")
}

// SyncLogos gives every channel a logo that works and does not depend on
// the playlists its streams came from. In order: the logo the catalogue has
// for exactly this channel, the icon of its guide channel (the one most
// guides agree on), the logo of its brand in the catalogue, the logo of its
// stream when it is usable, or else the logo of a channel of the same name.
// A logo typed by hand is never replaced. catalogue may be nil.
// It returns how many channels changed.
func (s *Store) SyncLogos(catalogue func(name, lang, defaultLang string) (url string, exact bool)) (int, error) {
	rows, err := s.db.Query(`SELECT LOWER(xmltv_id), icon, COUNT(*) FROM epg_channels WHERE icon != '' GROUP BY 1, 2`)
	if err != nil {
		return 0, err
	}
	type pick struct {
		icon  string
		votes int
	}
	icons := map[string]pick{}
	for rows.Next() {
		var id, icon string
		var votes int
		if err := rows.Scan(&id, &icon, &votes); err != nil {
			rows.Close()
			return 0, err
		}
		if !validLogo(icon) {
			continue
		}
		best := icons[id]
		secure, bestSecure := strings.HasPrefix(icon, "https://"), strings.HasPrefix(best.icon, "https://")
		if votes > best.votes || (votes == best.votes && (secure && !bestSecure || secure == bestSecure && icon < best.icon)) {
			icons[id] = pick{icon, votes}
		}
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}

	// Channels whose language is unknown are looked up as the others.
	var defaultLang string
	s.db.QueryRow(`SELECT lang FROM channels WHERE lang != '' GROUP BY lang ORDER BY COUNT(*) DESC LIMIT 1`).Scan(&defaultLang)

	rows, err = s.db.Query(`SELECT id, name, tvg_id, logo, lang FROM channels WHERE logo_manual = 0 ORDER BY id`)
	if err != nil {
		return 0, err
	}
	type channel struct {
		id              int64
		name, old, logo string
		fromGuide       bool // from the catalogue or a guide, not from a stream
	}
	var chans []*channel
	for rows.Next() {
		c := &channel{}
		var tvg, lang, brand string
		if err := rows.Scan(&c.id, &c.name, &tvg, &c.old, &lang); err != nil {
			rows.Close()
			return 0, err
		}
		if catalogue != nil {
			if u, exact := catalogue(c.name, lang, defaultLang); exact {
				c.logo, c.fromGuide = u, true
			} else {
				brand = u
			}
		}
		if p, ok := icons[strings.ToLower(tvg)]; c.logo == "" && ok && tvg != "" {
			c.logo, c.fromGuide = p.icon, true
		}
		if c.logo == "" && brand != "" {
			c.logo, c.fromGuide = brand, true
		}
		if c.logo == "" && validLogo(c.old) {
			c.logo = c.old
		}
		chans = append(chans, c)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	// Channels of the same name share a logo: the guide's when one has it.
	byName := map[string]*channel{}
	for _, c := range chans {
		k := strings.ToLower(c.name)
		if cur := byName[k]; c.logo != "" && (cur == nil || (c.fromGuide && !cur.fromGuide)) {
			byName[k] = c
		}
	}
	changed := 0
	for _, c := range chans {
		if ref := byName[strings.ToLower(c.name)]; ref != nil && !c.fromGuide {
			c.logo = ref.logo
		}
		if c.logo == c.old {
			continue
		}
		if _, err := s.db.Exec(`UPDATE channels SET logo = ? WHERE id = ?`, c.logo, c.id); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}
