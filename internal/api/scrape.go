package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"tvhub/internal/scrape"
	"tvhub/internal/stalker"
	"tvhub/internal/store"
)

// scrapedRow is a playlist or a portal found on a page, and what became
// of it once the import was asked.
type scrapedRow struct {
	Key   string `json:"key"`
	Kind  string `json:"kind"` // "m3u" or "stalker"
	URL   string `json:"url"`
	MAC   string `json:"mac"`
	Known bool   `json:"known"` // already one of our playlists
	// State of the import: "" (not asked), "queued", "busy", "done",
	// "failed", "skipped" (its server was banned) or "cancelled".
	State      string `json:"state"`
	Message    string `json:"message"`     // why it failed
	PlaylistID int64  `json:"playlist_id"` // once done
	Streams    int    `json:"streams"`
}

// scrapeSession is the page last read by the Scraper tab and the import
// of what it gave. It lives on the server: the import goes on when the
// tab, or the browser, is closed, and is shown again when it is back.
type scrapeSession struct {
	Source  string       `json:"source"` // address of the page, empty for a pasted text
	Scanned bool         `json:"scanned"`
	Rows    []scrapedRow `json:"rows"`
	Files   int          `json:"files"`  // files attached to the page that were read
	Denied  int          `json:"denied"` // and those the forum refused
	Running bool         `json:"running"`
	Done    int          `json:"done"`
	Total   int          `json:"total"`
	// Banned lists the servers (host:port) that did not answer during the
	// import: the rest of what they host is skipped until the import ends.
	Banned []string `json:"banned"`

	cancel context.CancelFunc
}

// scrapeState returns a copy of the session, safe to send.
func (s *Server) scrapeState() scrapeSession {
	s.scrapeMu.Lock()
	defer s.scrapeMu.Unlock()
	out := s.scraped
	out.Rows = append([]scrapedRow{}, s.scraped.Rows...)
	out.Banned = append([]string{}, s.scraped.Banned...)
	return out
}

func (s *Server) scrapeActivity() (activity, bool) {
	s.scrapeMu.Lock()
	defer s.scrapeMu.Unlock()
	if !s.scraped.Running {
		return activity{}, false
	}
	name := s.scraped.Source
	if u, err := url.Parse(name); err == nil && u.Host != "" {
		name = u.Host
	}
	return activity{Kind: "scrape", Name: name, Done: s.scraped.Done, Total: s.scraped.Total}, true
}

func (s *Server) handleScrapeState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.scrapeState())
}

func portalKey(rawURL, mac string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(rawURL), "/")) + "|" + strings.ToUpper(mac)
}

// handleScrape reads a web page (or a text pasted from one), signing in
// first when it belongs to a forum and an account is given, and lists the
// M3U playlists and Stalker portals found in it. Nothing is added yet:
// the list replaces the one of the page read before.
func (s *Server) handleScrape(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL  string `json:"url"`
		Text string `json:"text"`
		// Login, when set, is an account of the forum of the page. It is
		// used for this reading only, and never kept.
		Login *scrape.Login `json:"login"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	busy := errors.New("un import est en cours : attendez sa fin ou arrêtez-le avant de lire une autre page")
	if s.scrapeState().Running {
		writeErr(w, http.StatusConflict, busy)
		return
	}
	page := scrape.Page{Text: in.Text}
	if in.URL = strings.TrimSpace(in.URL); in.URL != "" {
		var err error
		if page, err = scrape.FetchVia(r.Context(), in.URL, in.Login, s.cfg.SolverURL); err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
	} else if strings.TrimSpace(page.Text) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("indiquez l'URL d'une page ou collez son texte"))
		return
	}

	rows, err := s.scrapedRows(scrape.Find(page.Text, page.Host))
	if err != nil {
		fail(w, err)
		return
	}

	s.scrapeMu.Lock()
	if s.scraped.Running { // started while the page was being read
		s.scrapeMu.Unlock()
		writeErr(w, http.StatusConflict, busy)
		return
	}
	s.scraped = scrapeSession{Source: in.URL, Scanned: true, Rows: rows, Files: page.Files, Denied: page.Denied}
	s.scrapeMu.Unlock()
	writeJSON(w, http.StatusOK, s.scrapeState())
}

// scrapedRows lists what a page gave, telling what is already one of our
// playlists.
func (s *Server) scrapedRows(found scrape.Result) ([]scrapedRow, error) {
	playlists, err := s.store.ListPlaylists()
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, p := range playlists {
		if p.Kind == store.KindStalker {
			known[portalKey(p.URL, p.MAC)] = true
		} else if p.URL != "" {
			known[p.URL] = true
		}
	}
	rows := []scrapedRow{}
	for _, u := range found.M3U {
		rows = append(rows, scrapedRow{Key: "m3u|" + u, Kind: store.KindM3U, URL: u, Known: known[u]})
	}
	for _, p := range found.Portals {
		rows = append(rows, scrapedRow{Key: "stalker|" + p.URL + "|" + p.MAC, Kind: store.KindStalker, URL: p.URL, MAC: p.MAC, Known: known[portalKey(p.URL, p.MAC)]})
	}
	return rows, nil
}

// handleScrapeImport adds the chosen rows as playlists, one after the
// other, in the background.
func (s *Server) handleScrapeImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Keys         []string     `json:"keys"`
		OnlyKnown    bool         `json:"only_known"`
		RefreshHours int          `json:"refresh_hours"`
		Test         *testRequest `json:"test"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	chosen := map[string]bool{}
	for _, k := range in.Keys {
		chosen[k] = true
	}
	if _, checking := s.watchActivity(); checking {
		writeErr(w, http.StatusConflict, errors.New("une page surveillée est en cours de lecture : attendez sa fin avant d'ajouter la sélection"))
		return
	}
	s.scrapeMu.Lock()
	if s.scraped.Running {
		s.scrapeMu.Unlock()
		writeErr(w, http.StatusConflict, errors.New("un import est déjà en cours"))
		return
	}
	var todo []int
	for i := range s.scraped.Rows {
		row := &s.scraped.Rows[i]
		if chosen[row.Key] && !row.Known && row.State != "done" {
			row.State, row.Message = "queued", ""
			todo = append(todo, i)
		}
	}
	if len(todo) == 0 {
		s.scrapeMu.Unlock()
		writeErr(w, http.StatusBadRequest, errors.New("rien à ajouter dans la sélection"))
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.scraped.Running, s.scraped.Done, s.scraped.Total, s.scraped.cancel = true, 0, len(todo), cancel
	s.scraped.Banned = nil // each import gives every server its chance again
	s.scrapeMu.Unlock()

	go func() {
		defer cancel()
		for _, i := range todo {
			s.scrapeMu.Lock()
			row := s.scraped.Rows[i]
			if ctx.Err() != nil {
				s.scraped.Rows[i].State = "cancelled"
				s.scrapeMu.Unlock()
				continue
			}
			server := serverOf(row.URL)
			if slices.Contains(s.scraped.Banned, server) {
				s.scraped.Rows[i].State, s.scraped.Rows[i].Message = "skipped", "serveur banni pour cet import : il n'a pas répondu"
				s.scraped.Done++
				s.scrapeMu.Unlock()
				continue
			}
			s.scraped.Rows[i].State = "busy"
			s.scrapeMu.Unlock()

			p, status, err := s.createPlaylist(ctx, playlistInput{
				Kind: row.Kind, Name: s.scrapedName(row), URL: row.URL, MAC: row.MAC,
				OnlyKnown: in.OnlyKnown, RefreshHours: in.RefreshHours, Test: in.Test,
			})

			s.scrapeMu.Lock()
			row = s.scraped.Rows[i]
			switch {
			case err == nil:
				row.State, row.PlaylistID, row.Streams = "done", p.ID, p.EntryCount
			case ctx.Err() != nil:
				row.State = "cancelled"
			default:
				row.State, row.Message = "failed", err.Error()
				// The server itself failed (no answer, HTTP error, not what
				// was expected): what else it hosts is not tried. A server
				// that only refuses this account or this MAC address stays.
				if status == http.StatusBadGateway && !accountRefused(err) && !slices.Contains(s.scraped.Banned, server) {
					s.scraped.Banned = append(s.scraped.Banned, server)
				}
			}
			s.scraped.Rows[i] = row
			s.scraped.Done++
			s.scrapeMu.Unlock()
		}
		s.scrapeMu.Lock()
		s.scraped.Running, s.scraped.cancel = false, nil
		s.scrapeMu.Unlock()
	}()
	writeJSON(w, http.StatusAccepted, s.scrapeState())
}

// accountRefused tells whether the server answered, but turned down the
// login and password of the playlist or the MAC address of the portal
// (401, 403, or a portal with no channel for this MAC): its other
// accounts may still work.
func accountRefused(err error) bool {
	var status *stalker.StatusError
	return errors.Is(err, stalker.ErrNoChannels) || (errors.As(err, &status) && status.Refused())
}

// serverOf is the server (host:port) an address is on.
func serverOf(rawURL string) string {
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		return strings.ToLower(u.Host)
	}
	return strings.ToLower(rawURL)
}

// scrapedName names a playlist after its server, and a portal after its
// server and the end of its MAC address, without taking a name in use.
func (s *Server) scrapedName(row scrapedRow) string {
	name := row.URL
	if u, err := url.Parse(row.URL); err == nil && u.Host != "" {
		name = u.Host
	}
	if row.Kind == store.KindStalker && len(row.MAC) >= 8 {
		name += " " + row.MAC[len(row.MAC)-8:]
	}
	used := map[string]bool{}
	if list, err := s.store.ListPlaylists(); err == nil {
		for _, p := range list {
			used[p.Name] = true
		}
	}
	out := name
	for i := 2; used[out]; i++ {
		out = name + " (" + strconv.Itoa(i) + ")"
	}
	return out
}

// handleScrapeCancel stops the import: the playlist being added is given
// up, the next ones are not tried.
func (s *Server) handleScrapeCancel(w http.ResponseWriter, r *http.Request) {
	s.scrapeMu.Lock()
	if s.scraped.cancel != nil {
		s.scraped.cancel()
	}
	s.scrapeMu.Unlock()
	writeJSON(w, http.StatusOK, s.scrapeState())
}
