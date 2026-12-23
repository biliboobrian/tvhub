// Package api exposes the management REST API, the generated M3U playlist
// and the stream endpoints.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tvhub/internal/config"
	"tvhub/internal/journal"
	"tvhub/internal/m3u"
	"tvhub/internal/probe"
	"tvhub/internal/stalker"
	"tvhub/internal/store"
	"tvhub/internal/stream"
)

const (
	maxBodyBytes     = 128 << 20 // uploaded playlists can be large
	maxPlaylistBytes = 256 << 20
)

type Server struct {
	cfg   config.Config
	store *store.Store
	mgr   *stream.Manager
	conns *stream.Limiter   // connections open on each playlist
	links *stalker.Resolver // sessions on the Stalker portals
	http  *http.Client

	epgHTTP *http.Client // no overall timeout: guides can be very large
	epgMu   sync.Mutex   // one guide download at a time
	epgKick chan struct{}

	logos logoCatalog // public catalogue of channel logos

	imgMu       sync.Mutex // one search of programme images at a time
	imageSearch string     // catalogue asked for the images the guides lack

	retest retestState // periodic test of the sources of the channels

	scrapeMu sync.Mutex
	scraped  scrapeSession // last page read by the Scraper tab, and its import
	watch    watchState    // periodic check of the pages it watches

	testMu sync.Mutex
	tests  map[int64]*testJob // playlist id -> last test run
}

// New makes the server. conns is the limiter the opener of mgr goes through
// (see stream.Limited); nil when connections are not counted.
func New(cfg config.Config, st *store.Store, mgr *stream.Manager, links *stalker.Resolver, conns *stream.Limiter) *Server {
	if conns == nil {
		conns = stream.NewLimiter()
	}
	return &Server{
		cfg: cfg, store: st, mgr: mgr, links: links, conns: conns,
		http:        &http.Client{Timeout: 2 * time.Minute},
		epgHTTP:     &http.Client{},
		epgKick:     make(chan struct{}, 1),
		imageSearch: imageSearchURL,
		tests:       map[int64]*testJob{},
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Public (optionally token protected) endpoints, used by players.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /playlist.m3u", s.handleOutputM3U)
	mux.HandleFunc("GET /epg.xml", s.handleOutputEPG)
	mux.HandleFunc("GET /stream/{id}", s.handleStream)

	// Management endpoints.
	admin := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.auth(h)) }
	admin("GET /api/info", s.handleInfo)
	admin("PUT /api/settings", s.handleSettings)
	admin("GET /api/status", s.handleStatus)
	admin("GET /api/activity", s.handleActivity)
	admin("GET /api/stats", s.handleStats)
	admin("DELETE /api/status/{key}", s.handleStopHub)
	admin("GET /api/journal", s.handleJournal)
	admin("DELETE /api/journal", s.handleClearJournal)

	admin("GET /api/playlists", s.handleListPlaylists)
	admin("POST /api/playlists", s.handleCreatePlaylist)
	admin("PUT /api/playlists/{id}", s.handleUpdatePlaylist)
	admin("DELETE /api/playlists/{id}", s.handleDeletePlaylist)
	admin("POST /api/playlists/{id}/refresh", s.handleRefreshPlaylist)
	admin("GET /api/playlists/{id}/entries", s.handleListEntries)
	admin("GET /api/playlists/{id}/entry-ids", s.handleEntryIDs)
	admin("GET /api/playlists/{id}/groups", s.handleListGroups)
	admin("GET /api/playlists/{id}/languages", s.handleListLanguages)
	admin("GET /api/preview/{id}", s.handlePreview)
	admin("POST /api/playlists/{id}/test", s.handleStartTest)
	admin("GET /api/playlists/{id}/test", s.handleTestStatus)
	admin("DELETE /api/playlists/{id}/test", s.handleCancelTest)
	admin("POST /api/playlists/{id}/add-matching", s.handleAddMatching)
	admin("GET /api/entries/{id}/tests", s.handleTestHistory)
	admin("POST /api/channels/{id}/sources/sort", s.handleSortSources)

	admin("GET /api/search", s.handleListEntries)
	admin("GET /api/search/ids", s.handleEntryIDs)
	admin("GET /api/search/languages", s.handleListLanguages)
	admin("POST /api/search/test", s.handleSearchTest)

	admin("GET /api/import", s.handleGeneralImport)
	admin("POST /api/import/test", s.handleGeneralTest)
	admin("DELETE /api/import/test", s.handleGeneralCancel)
	admin("POST /api/import/add", s.handleGeneralAdd)

	admin("GET /api/scrape", s.handleScrapeState)
	admin("POST /api/scrape", s.handleScrape)
	admin("POST /api/scrape/import", s.handleScrapeImport)
	admin("DELETE /api/scrape/import", s.handleScrapeCancel)
	admin("GET /api/scrape/watches", s.handleListWatches)
	admin("POST /api/scrape/watches", s.handleSaveWatch)
	admin("DELETE /api/scrape/watches/{id}", s.handleDeleteWatch)
	admin("POST /api/scrape/watches/{id}/check", s.handleCheckWatch)

	admin("GET /api/epg/sources", s.handleListGuides)
	admin("POST /api/epg/sources", s.handleAddGuide)
	admin("DELETE /api/epg/sources/{id}", s.handleDeleteGuide)
	admin("POST /api/epg/sources/{id}/refresh", s.handleRefreshGuide)
	admin("GET /api/epg/channels", s.handleSearchGuideChannels)
	admin("GET /api/epg/now", s.handleNowNext)

	admin("GET /api/channels", s.handleListChannels)
	admin("POST /api/channels", s.handleCreateChannel)
	admin("POST /api/channels/import", s.handleImport)
	admin("GET /api/channels/{id}", s.handleGetChannel)
	admin("PUT /api/channels/{id}", s.handleUpdateChannel)
	admin("DELETE /api/channels/{id}", s.handleDeleteChannel)
	admin("POST /api/channels/{id}/sources", s.handleAddSource)
	admin("PUT /api/channels/{id}/sources/order", s.handleReorderSources)
	admin("PUT /api/sources/{id}", s.handleUpdateSource)
	admin("DELETE /api/sources/{id}", s.handleDeleteSource)

	mux.Handle("/api/", s.auth(func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, errors.New("route inconnue"))
	}))
	mux.Handle("/", s.auth(s.handleWeb()))
	return journal.Handler(mux)
}

// handleWeb serves the management interface. Its screens have addresses of
// their own (/chaines/12, /playlists/3…) that only the interface knows how
// to read: they all get its page, which shows the right screen. A missing
// file, recognised by its extension, stays a 404.
func (s *Server) handleWeb() http.HandlerFunc {
	files := http.FileServer(http.Dir(s.cfg.WebDir))
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			files.ServeHTTP(w, r)
			return
		}
		name := path.Clean("/" + r.URL.Path)
		if st, err := os.Stat(filepath.Join(s.cfg.WebDir, filepath.FromSlash(name))); (err != nil || st.IsDir()) && path.Ext(name) == "" {
			w.Header().Set("Cache-Control", "no-cache")
			http.ServeFile(w, r, filepath.Join(s.cfg.WebDir, "index.html"))
			return
		}
		files.ServeHTTP(w, r)
	}
}

// ---------------------------------------------------------------- helpers

func (s *Server) auth(next http.HandlerFunc) http.Handler {
	if s.cfg.AdminPassword == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || !equal(user, s.cfg.AdminUser) || !equal(pass, s.cfg.AdminPassword) {
			w.Header().Set("WWW-Authenticate", `Basic realm="tvhub", charset="UTF-8"`)
			http.Error(w, "authentification requise", http.StatusUnauthorized)
			return
		}
		next(w, r)
	})
}

func equal(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Server) tokenOK(r *http.Request) bool {
	return s.cfg.StreamToken == "" || equal(r.URL.Query().Get("token"), s.cfg.StreamToken)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// fail maps store errors to HTTP statuses.
// failStatus is the HTTP status of an error of the store.
func failStatus(err error) int {
	if errors.Is(err, store.ErrNotFound) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func fail(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	journal.Errorf("api: %v", err)
	writeErr(w, http.StatusInternalServerError, err)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("JSON invalide: %w", err))
		return false
	}
	return true
}

func pathID(r *http.Request) int64 {
	id, err := strconv.ParseInt(strings.TrimSuffix(r.PathValue("id"), ".ts"), 10, 64)
	if err != nil {
		return -1 // never matches a row: handlers answer 404
	}
	return id
}

func hubKey(channelID int64) string { return "ch:" + strconv.FormatInt(channelID, 10) }

func (s *Server) baseURL(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		return s.cfg.BaseURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		scheme = strings.TrimSpace(strings.Split(p, ",")[0])
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" {
		host = strings.TrimSpace(strings.Split(h, ",")[0])
	}
	return scheme + "://" + host
}

func (s *Server) tokenQuery() string {
	if s.cfg.StreamToken == "" {
		return ""
	}
	return "?token=" + url.QueryEscape(s.cfg.StreamToken)
}

// ------------------------------------------------------- info and status

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"playlist_url": s.baseURL(r) + "/playlist.m3u" + s.tokenQuery(),
		"token_query":  s.tokenQuery(),
		"default_lang": s.store.DefaultLang(),
	})
}

// handleSettings changes the default language: once one is set, nothing
// lists, tests or imports a stream announced in another language.
func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DefaultLang string `json:"default_lang"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.store.SetDefaultLang(in.DefaultLang); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"default_lang": s.store.DefaultLang()})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.mgr.Status())
}

func (s *Server) handleStopHub(w http.ResponseWriter, r *http.Request) {
	s.mgr.Close(r.PathValue("key"))
	w.WriteHeader(http.StatusNoContent)
}

// -------------------------------------------------------------- playlists

type playlistInput struct {
	Kind         string `json:"kind"` // "m3u" (default) or "stalker"
	Name         string `json:"name"`
	URL          string `json:"url"` // of the M3U, or of the Stalker portal
	MAC          string `json:"mac"` // Stalker only
	RefreshHours int    `json:"refresh_hours"`
	Content      string `json:"content"` // M3U text, instead of a URL
	// OnlyKnown keeps only the streams of the channels that already exist.
	OnlyKnown bool `json:"only_known"`
	// KeepVOD stores the films and episodes too, not only the live channels.
	KeepVOD bool `json:"keep_vod"`
	// MaxConns: connections the provider accepts at once, 0 = no limit.
	MaxConns int `json:"max_conns"`

	// Test, when set, starts a test of every stream right after the import.
	Test *testRequest `json:"test"`
}

func (in *playlistInput) validate() error {
	in.Name, in.URL = strings.TrimSpace(in.Name), strings.TrimSpace(in.URL)
	if in.Name == "" {
		return errors.New("le nom est obligatoire")
	}
	if in.URL != "" {
		if u, err := url.Parse(in.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("l'URL doit commencer par http:// ou https://")
		}
	}
	in.MaxConns = min(max(in.MaxConns, 0), 100)
	if in.RefreshHours < 0 || in.URL == "" {
		in.RefreshHours = 0
	}
	switch in.Kind {
	case "", store.KindM3U:
		in.Kind, in.MAC = store.KindM3U, ""
	case store.KindStalker:
		if in.URL == "" {
			return errors.New("l'URL du portail est obligatoire")
		}
		mac, err := stalker.NormalizeMAC(in.MAC)
		if err != nil {
			return err
		}
		in.MAC, in.Content = mac, ""
	default:
		return fmt.Errorf("type de playlist inconnu: %q", in.Kind)
	}
	return nil
}

func (in playlistInput) playlist(id int64) store.Playlist {
	return store.Playlist{ID: id, Kind: in.Kind, Name: in.Name, URL: in.URL, MAC: in.MAC, OnlyKnown: in.OnlyKnown, KeepVOD: in.KeepVOD, MaxConns: in.MaxConns, RefreshHours: in.RefreshHours}
}

// stalkerEntries turns the channels of a portal into playlist entries. Their
// URL is a pseudo URL, resolved into a fresh link each time it is played.
func stalkerEntries(playlistID int64, chans []stalker.Channel) []m3u.Entry {
	entries := make([]m3u.Entry, len(chans))
	for i, c := range chans {
		entries[i] = m3u.Entry{
			Name: c.Name, URL: stalker.URL(playlistID, c.Cmd), TvgID: c.XMLTVID,
			Logo: c.Logo, Group: c.Genre, Key: "ch:" + c.ID,
		}
	}
	return entries
}

func (s *Server) handleListPlaylists(w http.ResponseWriter, r *http.Request) {
	ps, err := s.store.ListPlaylists()
	if err != nil {
		fail(w, err)
		return
	}
	sums, err := s.store.TestSummaries()
	if err != nil {
		fail(w, err)
		return
	}
	for i := range ps {
		ps[i].Tests = sums[ps[i].ID]
	}
	writeJSON(w, http.StatusOK, ps)
}

func (s *Server) handleCreatePlaylist(w http.ResponseWriter, r *http.Request) {
	var in playlistInput
	if !readJSON(w, r, &in) {
		return
	}
	p, status, err := s.createPlaylist(r.Context(), in)
	if err != nil {
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

// createPlaylist loads a playlist or a portal and stores it with its
// streams. On failure nothing is left behind, and the HTTP status that
// describes the error is returned with it.
func (s *Server) createPlaylist(ctx context.Context, in playlistInput) (store.Playlist, int, error) {
	none := store.Playlist{}
	if err := in.validate(); err != nil {
		return none, http.StatusBadRequest, err
	}
	if in.URL == "" && in.Content == "" {
		return none, http.StatusBadRequest, errors.New("indiquez une URL ou un fichier M3U")
	}
	// Load before creating anything, so a bad playlist leaves no trace.
	var (
		entries []m3u.Entry
		guides  []string
		chans   []stalker.Channel
		err     error
	)
	if in.Kind == store.KindStalker {
		chans, err = stalker.New(in.URL, in.MAC).Channels(ctx)
	} else {
		entries, guides, err = s.loadEntries(ctx, in.URL, in.Content)
	}
	if err != nil {
		return none, http.StatusBadGateway, err
	}
	p, err := s.store.CreatePlaylist(in.playlist(0))
	if err != nil {
		return none, failStatus(err), err
	}
	if in.Kind == store.KindStalker {
		entries = stalkerEntries(p.ID, chans)
	}
	if entries, err = s.keepKnown(p, entries); err == nil && p.OnlyKnown && len(entries) == 0 {
		s.store.DeletePlaylist(p.ID)
		return none, http.StatusBadRequest, errors.New("aucun flux de cette source ne correspond à une chaîne existante")
	}
	if err != nil {
		s.store.DeletePlaylist(p.ID)
		return none, failStatus(err), err
	}
	if _, err := s.store.ReplaceEntries(p.ID, entries); err != nil {
		s.store.DeletePlaylist(p.ID)
		return none, failStatus(err), err
	}
	s.syncGuides(p, guides)
	if in.Test != nil {
		if _, err := s.startTest(p.ID, testRequest{Parallel: in.Test.Parallel, Seconds: in.Test.Seconds, AutoAdd: in.Test.AutoAdd}); err != nil {
			journal.Errorf("test: %v", err)
		}
	}
	p, _ = s.store.GetPlaylist(p.ID)
	return p, http.StatusCreated, nil
}

func (s *Server) handleUpdatePlaylist(w http.ResponseWriter, r *http.Request) {
	var in playlistInput
	if !readJSON(w, r, &in) {
		return
	}
	id := pathID(r)
	old, err := s.store.GetPlaylist(id)
	if err != nil {
		fail(w, err)
		return
	}
	in.Kind = old.Kind
	if err := in.validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.store.UpdatePlaylist(in.playlist(id)); err != nil {
		fail(w, err)
		return
	}
	if in.Content != "" { // new file uploaded
		entries, guides, err := s.loadEntries(r.Context(), "", in.Content)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if entries, err = s.keepKnown(in.playlist(id), entries); err != nil {
			fail(w, err)
			return
		}
		if err := s.replaceEntries(id, entries); err != nil {
			fail(w, err)
			return
		}
		s.syncGuides(store.Playlist{ID: id, Name: in.Name, URL: in.URL}, guides)
	}
	p, err := s.store.GetPlaylist(id)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeletePlaylist(w http.ResponseWriter, r *http.Request) {
	if job := s.testJob(pathID(r)); job != nil {
		job.cancel()
	}
	p, _ := s.store.GetPlaylist(pathID(r))
	channels, err := s.store.DeletePlaylist(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	// The channels being played start again on the sources they have left.
	for _, id := range channels {
		s.mgr.Close(hubKey(id))
	}
	journal.Infof("playlist %q supprimée, avec ses sources dans %d chaîne(s)", p.Name, len(channels))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRefreshPlaylist(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetPlaylist(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	if p.URL == "" {
		writeErr(w, http.StatusBadRequest, errors.New("cette playlist vient d'un fichier: importez-le à nouveau pour la mettre à jour"))
		return
	}
	if err := s.refresh(r.Context(), p); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	p, _ = s.store.GetPlaylist(p.ID)
	writeJSON(w, http.StatusOK, p)
}

// loadEntries parses the given M3U text, or downloads and parses the URL.
func (s *Server) loadEntries(ctx context.Context, rawURL, content string) ([]m3u.Entry, []string, error) {
	if content != "" {
		return m3u.ParseWithGuides(strings.NewReader(content))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", s.cfg.UserAgent)
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("téléchargement impossible: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("téléchargement impossible: %w", &stalker.StatusError{Code: resp.StatusCode, Status: resp.Status})
	}
	return m3u.ParseWithGuides(io.LimitReader(resp.Body, maxPlaylistBytes))
}

func (s *Server) refresh(ctx context.Context, p store.Playlist) error {
	var (
		entries []m3u.Entry
		guides  []string
		err     error
	)
	if p.Kind == store.KindStalker {
		var c *stalker.Client
		if c, err = s.links.Client(p.ID); err == nil {
			var chans []stalker.Channel
			chans, err = c.Channels(ctx)
			entries = stalkerEntries(p.ID, chans)
		}
	} else {
		entries, guides, err = s.loadEntries(ctx, p.URL, "")
	}
	if err == nil {
		entries, err = s.keepKnown(p, entries)
	}
	if err == nil {
		err = s.replaceEntries(p.ID, entries)
	}
	if err != nil {
		s.store.SetPlaylistError(p.ID, err.Error())
		return err
	}
	s.syncGuides(p, guides)
	return nil
}

// keepKnown drops, for a playlist that asks for it, the streams whose name
// is not the one of an existing channel ("TF1 FHD" is a stream of "TF1").
func (s *Server) keepKnown(p store.Playlist, entries []m3u.Entry) ([]m3u.Entry, error) {
	// Films and episodes first: they are most of what a provider lists,
	// and tvhub only makes channels.
	if !p.KeepVOD {
		entries = slices.DeleteFunc(entries, func(e m3u.Entry) bool { return m3u.IsVOD(e.URL) })
	}
	if !p.OnlyKnown {
		return entries, nil
	}
	chans, err := s.store.ListChannels()
	if err != nil {
		return nil, err
	}
	known := make(map[string]bool, len(chans))
	for _, c := range chans {
		known[nameKey(c.Name)] = true
	}
	kept := make([]m3u.Entry, 0, len(entries))
	for _, e := range entries {
		if known[nameKey(e.Name)] {
			kept = append(kept, e)
		}
	}
	return kept, nil
}

// syncGuides registers the programme guides that come with a playlist.
func (s *Server) syncGuides(p store.Playlist, announced []string) {
	if err := s.store.SyncPlaylistEPG(p.ID, p.Name, guideURLs(p.URL, announced)); err != nil {
		journal.Errorf("guide: %v", err)
	}
	s.guidesChanged()
}

// replaceEntries stores the new content of a playlist and restarts the live
// channels whose source URLs changed with it.
func (s *Server) replaceEntries(playlistID int64, entries []m3u.Entry) error {
	changed, err := s.store.ReplaceEntries(playlistID, entries)
	for _, id := range changed {
		s.mgr.Close(hubKey(id))
	}
	return err
}

// RefreshDue refreshes the playlists whose automatic refresh interval elapsed.
func (s *Server) RefreshDue(ctx context.Context) {
	ps, err := s.store.ListPlaylists()
	if err != nil {
		journal.Errorf("refresh: %v", err)
		return
	}
	now := time.Now().Unix()
	for _, p := range ps {
		if p.URL == "" || p.RefreshHours <= 0 || now-p.LastAttempt < int64(p.RefreshHours)*3600 {
			continue
		}
		if err := s.refresh(ctx, p); err != nil {
			journal.Errorf("refresh %q: %v", p.Name, err)
		} else {
			journal.Infof("refresh %q: ok", p.Name)
		}
	}
}

// ---------------------------------------------------------------- entries

// scopeID is the playlist a request is about, 0 for the routes that cover
// every playlist and Stalker box (/api/search).
func scopeID(r *http.Request) int64 {
	if r.PathValue("id") == "" {
		return 0
	}
	return pathID(r)
}

func entryFilter(r *http.Request) store.EntryFilter {
	q := r.URL.Query()
	return store.EntryFilter{
		PlaylistID: scopeID(r),
		Query:      strings.TrimSpace(q.Get("q")),
		Group:      q.Get("group"),
		HasGroup:   q.Has("group"),
		Lang:       q.Get("lang"),
		HasLang:    q.Has("lang"),
		Verdict:    q.Get("verdict"),
		Quality:    q.Get("quality"),
		Codec:      strings.ToLower(q.Get("codec")),
		Bitrate:    q.Get("bitrate"),
		Stability:  q.Get("stability"),
		Imported:   q.Get("imported"),
	}
}

func (s *Server) handleListEntries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	items, total, err := s.store.ListEntries(entryFilter(r), limit, offset)
	if err != nil {
		fail(w, err)
		return
	}
	// Tell which existing channel each stream could be a source of.
	matcher, err := s.newChannelMatcher()
	if err != nil {
		fail(w, err)
		return
	}
	type entryView struct {
		store.Entry
		Match        *entryMatch `json:"match"`
		PlaylistName string      `json:"playlist_name"`
		PlaylistKind string      `json:"playlist_kind"`
	}
	sources := map[int64]store.Playlist{}
	views := make([]entryView, len(items))
	for i, e := range items {
		p, ok := sources[e.PlaylistID]
		if !ok {
			p, _ = s.store.GetPlaylist(e.PlaylistID)
			sources[e.PlaylistID] = p
		}
		views[i] = entryView{Entry: e, Match: matcher.match(e, false), PlaylistName: p.Name, PlaylistKind: p.Kind}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views, "total": total})
}

func (s *Server) handleEntryIDs(w http.ResponseWriter, r *http.Request) {
	ids, err := s.store.EntryIDs(entryFilter(r))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ids)
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	gs, err := s.store.ListGroups(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, gs)
}

func (s *Server) handleListLanguages(w http.ResponseWriter, r *http.Request) {
	ls, err := s.store.ListLanguages(scopeID(r))
	if err != nil {
		fail(w, err)
		return
	}
	type langCount struct {
		Lang  string `json:"lang"`
		Count int    `json:"count"`
	}
	out := make([]langCount, len(ls))
	for i, l := range ls {
		out[i] = langCount{Lang: l.Group, Count: l.Count}
	}
	writeJSON(w, http.StatusOK, out)
}

// --------------------------------------------------------------- channels

func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.ListChannels()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cs)
}

func (s *Server) handleGetChannel(w http.ResponseWriter, r *http.Request) {
	c, err := s.store.GetChannel(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func readChannel(w http.ResponseWriter, r *http.Request) (store.Channel, bool) {
	c := store.Channel{Enabled: true}
	if !readJSON(w, r, &c) {
		return c, false
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		writeErr(w, http.StatusBadRequest, errors.New("le nom est obligatoire"))
		return c, false
	}
	return c, true
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := readChannel(w, r)
	if !ok {
		return
	}
	c.LogoManual = c.Logo != ""
	c, err := s.store.CreateChannel(c)
	if err != nil {
		fail(w, err)
		return
	}
	s.guidesChanged()
	c, _ = s.store.GetChannel(c.ID)
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := readChannel(w, r)
	if !ok {
		return
	}
	c.ID = pathID(r)
	old, err := s.store.GetChannel(c.ID)
	if err != nil {
		fail(w, err)
		return
	}
	c.Lang = strings.ToUpper(strings.TrimSpace(c.Lang))
	// A logo typed by hand is kept; emptied, it follows the guide again.
	c.Logo = strings.TrimSpace(c.Logo)
	c.LogoManual = c.Logo != "" && (old.LogoManual || c.Logo != old.Logo)
	if c.Quality == "" {
		c.SetProfile(probe.Profile{}) // not locked: set by the first test of a source
	} else if c.Codec == "" {
		c.Codec = "h264"
	}
	if c.Profile() != old.Profile() {
		s.mgr.Close(hubKey(c.ID)) // the sources allowed to play change
	}
	if err := s.store.UpdateChannel(c); err != nil {
		fail(w, err)
		return
	}
	// The place in the list belongs to the name: every channel called
	// like this one moves with it.
	if c.Position > 0 && (c.Position != old.Position || store.GroupKey(c.Name) != store.GroupKey(old.Name)) {
		if err := s.store.MoveGroup(c.Name, c.Position); err != nil {
			fail(w, err)
			return
		}
	}
	if !c.Enabled {
		s.mgr.Close(hubKey(c.ID))
	}
	s.guidesChanged()
	c, err = s.store.GetChannel(c.ID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	if err := s.store.DeleteChannel(id); err != nil {
		fail(w, err)
		return
	}
	s.mgr.Close(hubKey(id))
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	var req store.ImportRequest
	if !readJSON(w, r, &req) {
		return
	}
	// Only measured streams become sources: their characteristics decide
	// which channel they belong to.
	if n, err := s.store.Untested(req.EntryIDs); err != nil {
		fail(w, err)
		return
	} else if n == 1 && len(req.EntryIDs) == 1 {
		writeErr(w, http.StatusConflict, errors.New("ce flux n'a pas été testé : testez-le avant de l'ajouter à une chaîne"))
		return
	} else if n > 0 {
		writeErr(w, http.StatusConflict, fmt.Errorf("%d flux sur %d n'ont pas été testés : testez-les avant de les ajouter à une chaîne", n, len(req.EntryIDs)))
		return
	}
	ids, err := s.store.ImportEntries(req)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	} else if errors.Is(err, store.ErrProfile) || errors.Is(err, store.ErrLanguage) {
		writeErr(w, http.StatusConflict, err)
		return
	} else if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.guidesChanged()
	if req.Mode == store.ImportAppend {
		s.mgr.Close(hubKey(req.ChannelID)) // pick up the new sources
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel_ids": ids})
}

// ---------------------------------------------------------------- sources

func readSource(w http.ResponseWriter, r *http.Request) (store.Source, bool) {
	src := store.Source{Enabled: true}
	if !readJSON(w, r, &src) {
		return src, false
	}
	src.URL, src.Label = strings.TrimSpace(src.URL), strings.TrimSpace(src.Label)
	if err := stream.CheckURL(src.URL); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return src, false
	}
	return src, true
}

// sourcesChanged restarts the channel so viewers get the new source list.
func (s *Server) sourcesChanged(w http.ResponseWriter, channelID int64) {
	s.mgr.Close(hubKey(channelID))
	c, err := s.store.GetChannel(channelID)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleAddSource(w http.ResponseWriter, r *http.Request) {
	src, ok := readSource(w, r)
	if !ok {
		return
	}
	src.ChannelID = pathID(r)
	if _, err := s.store.GetChannel(src.ChannelID); err != nil {
		fail(w, err)
		return
	}
	if _, err := s.store.AddSource(src); err != nil {
		fail(w, err)
		return
	}
	s.sourcesChanged(w, src.ChannelID)
}

func (s *Server) handleUpdateSource(w http.ResponseWriter, r *http.Request) {
	src, ok := readSource(w, r)
	if !ok {
		return
	}
	old, err := s.store.GetSource(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	src.ID = old.ID
	if err := s.store.UpdateSource(src); err != nil {
		fail(w, err)
		return
	}
	s.sourcesChanged(w, old.ChannelID)
}

func (s *Server) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	old, err := s.store.GetSource(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	if err := s.store.DeleteSource(old.ID); err != nil {
		fail(w, err)
		return
	}
	s.sourcesChanged(w, old.ChannelID)
}

func (s *Server) handleReorderSources(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id := pathID(r)
	if err := s.store.ReorderSources(id, in.IDs); err != nil {
		fail(w, err)
		return
	}
	s.sourcesChanged(w, id)
}

// ---------------------------------------------------- output for players

func attr(v string) string {
	return strings.NewReplacer(`"`, `'`, "\r", " ", "\n", " ").Replace(v)
}

func (s *Server) handleOutputM3U(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r) {
		http.Error(w, "token invalide", http.StatusForbidden)
		return
	}
	chans, err := s.store.ListChannels()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	base, token := s.baseURL(r), s.tokenQuery()
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U url-tvg=\"%[1]s\" x-tvg-url=\"%[1]s\"\n", base+"/epg.xml"+token)
	names := outputNames(chans)
	for _, c := range chans {
		if !c.Published() {
			continue
		}
		name := strings.NewReplacer("\r", " ", "\n", " ").Replace(names[c.ID])
		fmt.Fprintf(&b, "#EXTINF:-1 tvg-id=\"%s\" tvg-chno=\"%d\" tvg-name=\"%s\" tvg-logo=\"%s\" group-title=\"%s\",%s\n",
			attr(c.TvgID), c.Number, attr(c.Name), attr(c.Logo), attr(c.Group), name)
		fmt.Fprintf(&b, "%s/stream/%d.ts%s\n", base, c.ID, token)
	}
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, b.String())
}

// outputNames names the published channels for the players: the bare name
// when it is the only one, otherwise followed by what tells it apart from
// the others of that name, and no more ("TF1 FHD 50ips", "TF1 FHD 25ips",
// "TF1 HD").
func outputNames(chans []store.Channel) map[int64]string {
	parts := func(c store.Channel) []string {
		fps, rate := "", ""
		if c.FPS > 0 {
			fps = fmt.Sprintf("%dips", c.FPS)
		}
		if c.Bitrate != "" {
			rate = c.Bitrate + "Mb/s"
		}
		return []string{c.Quality, fps, c.Lang, rate, strings.ToUpper(c.Codec)}
	}
	groups := map[string][]store.Channel{}
	for _, c := range chans {
		if c.Published() {
			k := store.GroupKey(c.Name)
			groups[k] = append(groups[k], c)
		}
	}
	names := map[int64]string{}
	for _, g := range groups {
		for _, c := range g {
			mine, others := parts(c), g
			label := []string{c.Name}
			for i := 0; i < len(mine) && len(others) > 1; i++ {
				var same []store.Channel
				for _, o := range others {
					if parts(o)[i] == mine[i] {
						same = append(same, o)
					}
				}
				if len(same) == len(others) && i > 0 {
					continue // tells nothing apart
				}
				if mine[i] != "" {
					label = append(label, mine[i])
				}
				others = same
			}
			names[c.ID] = strings.Join(label, " ")
		}
	}
	return names
}

func (s *Server) activeSources(c store.Channel) []stream.Source {
	var out []stream.Source
	limits := map[int64]int{}
	if ps, err := s.store.ListPlaylists(); err == nil {
		for _, p := range ps {
			limits[p.ID] = p.MaxConns
		}
	}
	for _, src := range c.Sources {
		// A source of another quality, codec or frame rate than the channel is never played.
		if src.Enabled && !src.Mismatch {
			label := src.Label
			if label == "" {
				label = fmt.Sprintf("source %d", len(out)+1)
			}
			out = append(out, stream.Source{ID: src.ID, Label: label, URL: src.URL, UserAgent: src.UserAgent,
				PlaylistID: src.PlaylistID, MaxConns: limits[src.PlaylistID]})
		}
	}
	return out
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r) {
		refused(r, "", "token invalide")
		http.Error(w, "token invalide", http.StatusForbidden)
		return
	}
	c, err := s.store.GetChannel(pathID(r))
	if err != nil || !c.Enabled {
		refused(r, c.Name, "chaîne introuvable ou non publiée ("+r.URL.Path+")")
		http.Error(w, "chaîne introuvable", http.StatusNotFound)
		return
	}
	s.serve(w, r, hubKey(c.ID), c.Name, s.activeSources(c))
}

// handlePreview plays a playlist entry directly, before it belongs to a channel.
func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	e, err := s.store.GetEntry(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	src := stream.Source{Label: "aperçu", URL: e.URL, UserAgent: e.UserAgent, PlaylistID: e.PlaylistID}
	if p, err := s.store.GetPlaylist(e.PlaylistID); err == nil {
		src.MaxConns = p.MaxConns
	}
	s.serve(w, r, "entry:"+strconv.FormatInt(e.ID, 10), "Aperçu: "+e.Name, []stream.Source{src})
}

// remoteOf is the address of the player, the one a reverse proxy gives first.
func remoteOf(r *http.Request) string {
	remote := r.RemoteAddr
	if host, _, err := net.SplitHostPort(remote); err == nil {
		remote = host
	}
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		remote = strings.TrimSpace(strings.Split(fwd, ",")[0])
	}
	return remote
}

// playerOf is what the player says it is.
func playerOf(r *http.Request) string {
	ua := strings.TrimSpace(r.UserAgent())
	if ua == "" {
		return "lecteur non précisé"
	}
	if len(ua) > 120 {
		ua = ua[:120] + "…"
	}
	return ua
}

// refused records in the journal a player that was not given its stream.
func refused(r *http.Request, channel, why string) {
	journal.Add(journal.Event{Level: journal.Warn, Kind: journal.Access, Channel: channel,
		Message: fmt.Sprintf("Lecteur %s refusé (%s) : %s", remoteOf(r), playerOf(r), why)})
}

// handleJournal lists the events of the journal, the most recent first.
// With `after`, only the ones recorded since: what the screen asks while it
// stays open.
func (s *Server) handleJournal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	num := func(name string) int64 { n, _ := strconv.ParseInt(q.Get(name), 10, 64); return n }
	f := store.JournalFilter{Level: q.Get("level"), Kind: q.Get("kind"), Query: q.Get("q"),
		Before: num("before"), After: num("after"), Limit: int(num("limit"))}
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	journal.Flush() // what just happened is listed too
	events, err := s.store.Journal(f)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "more": len(events) == f.Limit, "days": store.JournalDays})
}

func (s *Server) handleClearJournal(w http.ResponseWriter, r *http.Request) {
	journal.Flush()
	if err := s.store.ClearJournal(); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// serve attaches the HTTP client to the hub of the stream and copies data to
// it until one side goes away.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, key, name string, sources []stream.Source) {
	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead { // some players probe before playing
		return
	}
	remote := remoteOf(r)
	client, err := s.mgr.Subscribe(key, name, sources, remote)
	if err != nil {
		refused(r, name, err.Error())
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer client.Close()

	access := func(level, format string, args ...any) {
		journal.Add(journal.Event{Level: level, Kind: journal.Access, Channel: name, Message: fmt.Sprintf(format, args...)})
	}
	access(journal.Info, "Lecteur %s connecté (%s)", remote, playerOf(r))
	began, sent := time.Now(), int64(0)
	left := func(why string) {
		access(journal.Info, "Lecteur %s déconnecté après %s, %.1f Mo envoyés : %s", remote, time.Since(began).Round(time.Second), float64(sent)/(1<<20), why)
	}

	rc := http.NewResponseController(w)
	started := false
	for {
		select {
		case <-r.Context().Done():
			left("il a fermé la connexion")
			return
		case chunk, ok := <-client.C():
			if !ok {
				if !started {
					access(journal.Warn, "Lecteur %s : aucune source n’a répondu en %s", remote, time.Since(began).Round(100*time.Millisecond))
					http.Error(w, "aucune source ne répond pour cette chaîne", http.StatusBadGateway)
					return
				}
				left("le flux s’est arrêté")
				return
			}
			started = true
			rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := w.Write(chunk); err != nil {
				left("envoi impossible (" + err.Error() + ")")
				return
			}
			sent += int64(len(chunk))
			if len(client.C()) == 0 {
				rc.Flush()
			}
		}
	}
}
