package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"tvhub/internal/journal"
	"tvhub/internal/scrape"
	"tvhub/internal/store"
)

const (
	// watchEvery is how often a watched page is read again.
	watchEvery = 24 * time.Hour
	// watchMaxPages bounds the pages of a thread read by one check: the
	// next check carries on from the last one.
	watchMaxPages = 25
	watchTimeout  = 3 * time.Hour
)

// watchState is the check of a watched page in progress: one at a time.
type watchState struct {
	mu      sync.Mutex
	running bool
	id      int64
	name    string
	pages   int
	tried   int // sources met for the first time, so far
	added   int
	cancel  context.CancelFunc
}

func (s *Server) watchActivity() (activity, bool) {
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	if !s.watch.running {
		return activity{}, false
	}
	return activity{Kind: "watch", Name: s.watch.name, Done: s.watch.pages, Tried: s.watch.tried, Added: s.watch.added}, true
}

// watchList is what the Scraper tab shows of the watched pages.
type watchList struct {
	Watches []store.Watch `json:"watches"`
	Running int64         `json:"running"` // id of the watch being checked, 0 for none
	Pages   int           `json:"pages"`   // pages it read so far
	Tried   int           `json:"tried"`   // sources it met for the first time
	Added   int           `json:"added"`   // of which added
	Hours   int           `json:"hours"`   // time between two checks
}

func (s *Server) watchList() (watchList, error) {
	list, err := s.store.ListWatches()
	if err != nil {
		return watchList{}, err
	}
	out := watchList{Watches: list, Hours: int(watchEvery / time.Hour)}
	s.watch.mu.Lock()
	if s.watch.running {
		out.Running, out.Pages, out.Tried, out.Added = s.watch.id, s.watch.pages, s.watch.tried, s.watch.added
	}
	s.watch.mu.Unlock()
	return out, nil
}

func (s *Server) writeWatches(w http.ResponseWriter, status int) {
	list, err := s.watchList()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, status, list)
}

func (s *Server) handleListWatches(w http.ResponseWriter, r *http.Request) {
	s.writeWatches(w, http.StatusOK)
}

// handleSaveWatch starts watching a page: it is read again every day with
// the pages that follow it, and what they give that was not met before is
// added. The account of the forum, when one is given, has to be kept for
// that. What the Scraper tab currently lists for that page is taken as
// met: adding it stays a choice made by hand.
func (s *Server) handleSaveWatch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL          string        `json:"url"`
		Login        *scrape.Login `json:"login"`
		OnlyKnown    bool          `json:"only_known"`
		RefreshHours int           `json:"refresh_hours"`
		Test         *testRequest  `json:"test"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.URL = strings.TrimSpace(in.URL)
	if u, err := url.Parse(in.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, errors.New("indiquez l'adresse (http:// ou https://) de la page à surveiller"))
		return
	}
	watch := store.Watch{URL: in.URL, OnlyKnown: in.OnlyKnown, RefreshHours: max(in.RefreshHours, 0)}
	if in.Login != nil && strings.TrimSpace(in.Login.Username) != "" {
		watch.Username, watch.Password = strings.TrimSpace(in.Login.Username), in.Login.Password
	}
	if in.Test != nil {
		watch.TestParallel, watch.TestSeconds = min(max(in.Test.Parallel, 1), 16), min(max(in.Test.Seconds, 4), 120)
	}
	saved, err := s.store.SaveWatch(watch)
	if err != nil {
		fail(w, err)
		return
	}
	s.scrapeMu.Lock()
	var listed []string
	if s.scraped.Scanned && s.scraped.Source == in.URL {
		for _, row := range s.scraped.Rows {
			listed = append(listed, row.Key)
		}
	}
	s.scrapeMu.Unlock()
	for _, key := range listed {
		if _, err := s.store.WatchSeen(saved.ID, key); err != nil {
			fail(w, err)
			return
		}
	}
	journal.Infof("scraper: surveillance de %s (%d source(s) déjà listée(s))", in.URL, len(listed))
	s.writeWatches(w, http.StatusOK)
}

func (s *Server) handleDeleteWatch(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	s.watch.mu.Lock()
	if s.watch.running && s.watch.id == id && s.watch.cancel != nil {
		s.watch.cancel()
	}
	s.watch.mu.Unlock()
	if err := s.store.DeleteWatch(id); err != nil {
		fail(w, err)
		return
	}
	s.writeWatches(w, http.StatusOK)
}

// handleCheckWatch reads a watched page now, without waiting for its day.
func (s *Server) handleCheckWatch(w http.ResponseWriter, r *http.Request) {
	watch, err := s.store.GetWatch(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	if !s.watchStart(watch) {
		writeErr(w, http.StatusConflict, errors.New("une page surveillée est déjà en cours de lecture, ou un import du Scraper tourne : réessayez ensuite"))
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), watchTimeout)
		defer cancel()
		s.watchRun(ctx, watch)
	}()
	s.writeWatches(w, http.StatusAccepted)
}

// checkWatches reads again the watched pages whose day has come, one after
// the other. It does nothing while another check, or an import of the
// Scraper tab, is running: the next call will.
func (s *Server) checkWatches(ctx context.Context) {
	list, err := s.store.ListWatches()
	if err != nil {
		journal.Errorf("scraper: %v", err)
		return
	}
	for _, watch := range list {
		if ctx.Err() != nil || time.Since(time.Unix(watch.LastCheck, 0)) < watchEvery {
			continue
		}
		if !s.watchStart(watch) {
			return
		}
		run, cancel := context.WithTimeout(ctx, watchTimeout)
		s.watchRun(run, watch)
		cancel()
	}
}

// watchStart takes the turn of a check; watchRun gives it back.
func (s *Server) watchStart(watch store.Watch) bool {
	if s.scrapeState().Running {
		return false
	}
	s.watch.mu.Lock()
	defer s.watch.mu.Unlock()
	if s.watch.running {
		return false
	}
	name := watch.URL
	if u, err := url.Parse(name); err == nil && u.Host != "" {
		name = u.Host
	}
	s.watch.running, s.watch.id, s.watch.name, s.watch.pages, s.watch.tried, s.watch.added, s.watch.cancel = true, watch.ID, name, 0, 0, 0, nil
	return true
}

// watchRun reads the page the watch stopped on and the ones that follow,
// and adds the playlists and portals it meets for the first time. The turn
// must have been taken with watchStart.
func (s *Server) watchRun(ctx context.Context, watch store.Watch) {
	ctx, cancel := context.WithCancel(ctx)
	s.watch.mu.Lock()
	s.watch.cancel = cancel
	s.watch.mu.Unlock()
	defer func() {
		cancel()
		s.watch.mu.Lock()
		s.watch.running, s.watch.cancel = false, nil
		s.watch.mu.Unlock()
	}()

	start := watch.LastPage
	if start == "" {
		start = watch.URL
	}
	var login *scrape.Login
	if watch.Username != "" {
		login = &scrape.Login{Username: watch.Username, Password: watch.Password}
	}
	var test *testRequest
	if watch.TestParallel > 0 {
		test = &testRequest{Parallel: watch.TestParallel, Seconds: watch.TestSeconds}
	}
	pages, found, added, failed := 0, 0, 0, 0
	var banned []string // servers that did not answer: see handleScrapeImport

	err := scrape.Walk(ctx, start, login, watchMaxPages, s.cfg.SolverURL, func(page scrape.Page) error {
		rows, err := s.scrapedRows(scrape.Find(page.Text, page.Host))
		if err != nil {
			return err
		}
		for _, row := range rows {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			server := serverOf(row.URL)
			if row.Known || slices.Contains(banned, server) {
				continue
			}
			seen, err := s.store.WatchSeen(watch.ID, row.Key)
			if err != nil {
				return err
			}
			if seen {
				continue
			}
			found++
			_, status, err := s.createPlaylist(ctx, playlistInput{
				Kind: row.Kind, Name: s.scrapedName(row), URL: row.URL, MAC: row.MAC,
				OnlyKnown: watch.OnlyKnown, RefreshHours: watch.RefreshHours, Test: test,
			})
			switch {
			case err == nil:
				added++
			case ctx.Err() != nil:
				s.store.WatchForget(watch.ID, row.Key) // not tried for good
				return ctx.Err()
			default:
				failed++
				if status == http.StatusBadGateway && !accountRefused(err) {
					banned = append(banned, server)
				}
			}
			s.watch.mu.Lock()
			s.watch.tried, s.watch.added = found, added
			s.watch.mu.Unlock()
		}
		pages++
		s.watch.mu.Lock()
		s.watch.pages = pages
		s.watch.mu.Unlock()
		return s.store.WatchReached(watch.ID, page.URL)
	})

	failure := ""
	if err != nil {
		failure = err.Error()
		if errors.Is(err, context.Canceled) {
			failure = "lecture interrompue"
		}
	}
	if err := s.store.WatchChecked(watch.ID, failure, pages, found, added); err != nil && !errors.Is(err, store.ErrNotFound) {
		journal.Errorf("scraper: %v", err)
	}
	if failure != "" {
		journal.Warnf("scraper: %s : %d page(s) lue(s), %d source(s) ajoutée(s), puis : %s", start, pages, added, failure)
		return
	}
	journal.Infof("scraper: %s : %d page(s) lue(s), %d nouvelle(s) source(s), %d ajoutée(s), %d en échec", start, pages, found, added, failed)
}
