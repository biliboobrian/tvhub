package api

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"tvhub/internal/epg"
	"tvhub/internal/journal"
	"tvhub/internal/store"
)

const (
	epgKeepPast = 3 * time.Hour  // programmes already finished that are still kept
	maxEPGBytes = int64(4) << 30 // compressed size limit of a guide
)

// Background runs the periodic work until ctx is cancelled: automatic
// playlist refresh and programme guide downloads.
func (s *Server) Background(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	s.loadLogos(ctx)
	s.syncLogos()
	s.refreshGuides(ctx)
	go s.findImages(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.RefreshDue(ctx)
			go s.retestSources(ctx)
			go s.checkWatches(ctx)
			if err := s.store.PrunePlaySessions(); err != nil {
				journal.Errorf("history: %v", err)
			}
			if err := s.store.PruneJournal(); err != nil {
				journal.Errorf("journal: %v", err)
			}
			if s.loadLogos(ctx) { // weekly
				s.syncLogos()
			}
		case <-s.epgKick:
			// Let a burst of changes (e.g. a bulk import) settle first.
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		s.refreshGuides(ctx)
		go s.findImages(ctx)
	}
}

// guidesChanged is called whenever channels or guides change: channels get
// matched to guide channels right away, programmes follow in the background.
func (s *Server) guidesChanged() {
	if _, err := s.store.AutoMatchEPG(); err != nil {
		journal.Errorf("guide: %v", err)
	}
	s.syncLogos()
	select {
	case s.epgKick <- struct{}{}:
	default:
	}
}

func (s *Server) refreshGuides(ctx context.Context) {
	due, err := s.store.EPGSourcesDue(s.cfg.EPGRefresh)
	if err != nil {
		journal.Errorf("guide: %v", err)
		return
	}
	for _, src := range due {
		if ctx.Err() != nil {
			return
		}
		if err := s.refreshGuide(ctx, src); err != nil {
			journal.Errorf("guide %q: %v", src.Name, err)
		}
	}
}

// refreshGuide downloads a guide and stores what our channels need from it.
func (s *Server) refreshGuide(ctx context.Context, src store.EPGSource) (err error) {
	s.epgMu.Lock()
	defer s.epgMu.Unlock()
	guideBusy.Store(&src.Name)
	defer guideBusy.Store(nil)
	defer func() {
		if err != nil {
			s.store.SetEPGSourceError(src.ID, err.Error())
		}
	}()

	// The guide is read twice (channels, then programmes once the channels
	// are matched), so it goes to a temporary file first.
	tmp, err := os.CreateTemp(s.cfg.DataDir, "guide-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", s.cfg.UserAgent)
	resp, err := s.epgHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("téléchargement impossible: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("téléchargement impossible: HTTP %s", resp.Status)
	}
	if _, err := io.Copy(tmp, io.LimitReader(resp.Body, maxEPGBytes)); err != nil {
		return fmt.Errorf("téléchargement interrompu: %w", err)
	}

	var chans []epg.Channel
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := epg.Parse(tmp, epg.Handler{Channel: func(c epg.Channel) { chans = append(chans, c) }}); err != nil {
		return err
	}
	if len(chans) == 0 {
		return errors.New("ce guide ne décrit aucune chaîne")
	}
	if err := s.store.ReplaceEPGChannels(src.ID, chans); err != nil {
		return err
	}
	matched, err := s.store.AutoMatchEPG()
	if err != nil {
		return err
	}
	s.syncLogos()
	wanted, err := s.store.WantedEPGIDs()
	if err != nil {
		return err
	}

	now := time.Now()
	from, to := now.Add(-epgKeepPast).Unix(), now.Add(s.cfg.EPGDays).Unix()
	var progs []epg.Programme
	counts := map[string]int{}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	err = epg.Parse(tmp, epg.Handler{
		Want: func(id string, start, stop int64) bool {
			if stop <= from || start >= to {
				return false
			}
			id = strings.ToLower(id)
			counts[id]++
			return wanted[id]
		},
		Programme: func(p epg.Programme) { progs = append(progs, p) },
	})
	if err != nil {
		return err
	}
	if err := s.store.ReplaceEPGProgrammes(src.ID, progs, wanted); err != nil {
		return err
	}
	if err := s.store.SetEPGProgrammeCounts(src.ID, counts); err != nil {
		return err
	}
	// Now that the empty guide channels are known, the channels tied to one
	// move to a filled channel of the same name, whose guide is read next.
	if moved, err := s.store.AutoMatchEPG(); err != nil {
		return err
	} else if moved > 0 {
		matched += moved
		s.syncLogos()
		select {
		case s.epgKick <- struct{}{}:
		default:
		}
	}
	journal.Infof("guide %q: %d chaînes décrites, %d programmes gardés, %d chaîne(s) associée(s) par leur nom",
		src.Name, len(chans), len(progs), matched)
	return nil
}

// guideURLs lists the guides a playlist comes with: those its header
// announces, and the standard one of Xtream Codes servers.
func guideURLs(playlistURL string, announced []string) []string {
	urls := append([]string{}, announced...)
	if u, err := url.Parse(playlistURL); err == nil && strings.HasSuffix(u.Path, "/get.php") {
		q := u.Query()
		if q.Get("username") != "" && q.Get("password") != "" {
			x := *u
			x.Path = strings.TrimSuffix(u.Path, "get.php") + "xmltv.php"
			x.RawQuery = url.Values{"username": {q.Get("username")}, "password": {q.Get("password")}}.Encode()
			if xs := x.String(); len(urls) == 0 {
				urls = append(urls, xs)
			}
		}
	}
	return urls
}

// ---------------------------------------------------------------- handlers

func (s *Server) handleListGuides(w http.ResponseWriter, r *http.Request) {
	sources, err := s.store.ListEPGSources()
	if err != nil {
		fail(w, err)
		return
	}
	with, total, err := s.store.EPGCoverage()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sources":            sources,
		"channels_with_data": with,
		"channels_total":     total,
		"epg_url":            s.baseURL(r) + "/epg.xml" + s.tokenQuery(),
	})
}

func (s *Server) handleAddGuide(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	in.Name, in.URL = strings.TrimSpace(in.Name), strings.TrimSpace(in.URL)
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, errors.New("l'URL doit commencer par http:// ou https://"))
		return
	}
	if in.Name == "" {
		in.Name = u.Host
	}
	src, created, err := s.store.AddEPGSource(in.Name, in.URL, 0)
	if err != nil {
		fail(w, err)
		return
	}
	if !created {
		writeErr(w, http.StatusConflict, fmt.Errorf("ce guide est déjà enregistré (« %s »)", src.Name))
		return
	}
	s.guidesChanged()
	writeJSON(w, http.StatusCreated, src)
}

func (s *Server) handleDeleteGuide(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteEPGSource(pathID(r)); err != nil {
		fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRefreshGuide(w http.ResponseWriter, r *http.Request) {
	src, err := s.store.GetEPGSource(pathID(r))
	if err != nil {
		fail(w, err)
		return
	}
	// Not tied to the request: a big guide may outlive the browser's patience.
	if err := s.refreshGuide(context.WithoutCancel(r.Context()), src); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	src, _ = s.store.GetEPGSource(src.ID)
	writeJSON(w, http.StatusOK, src)
}

func (s *Server) handleSearchGuideChannels(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.SearchEPGChannels(strings.TrimSpace(r.URL.Query().Get("q")), 60)
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleNowNext(w http.ResponseWriter, r *http.Request) {
	m, err := s.store.NowNext()
	if err != nil {
		fail(w, err)
		return
	}
	out := make(map[string][]store.EPGProgramme, len(m))
	for id, progs := range m {
		out[strconv.FormatInt(id, 10)] = progs
	}
	writeJSON(w, http.StatusOK, out)
}

// handleOutputEPG serves the XMLTV guide of the published channels.
func (s *Server) handleOutputEPG(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r) {
		http.Error(w, "token invalide", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	bw := bufio.NewWriterSize(w, 64*1024)
	defer bw.Flush()

	esc := func(v string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(v))
		return b.String()
	}
	bw.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<tv generator-info-name="tvhub">` + "\n")
	err := s.store.EPGExport(time.Now().Add(-epgKeepPast).Unix(),
		func(id, name, logo string) {
			fmt.Fprintf(bw, "<channel id=\"%s\"><display-name>%s</display-name>", esc(id), esc(name))
			if logo != "" {
				fmt.Fprintf(bw, "<icon src=\"%s\"/>", esc(logo))
			}
			bw.WriteString("</channel>\n")
		},
		func(id string, p store.EPGProgramme) {
			fmt.Fprintf(bw, "<programme start=\"%s\" stop=\"%s\" channel=\"%s\"><title>%s</title>",
				epg.FormatTime(p.Start), epg.FormatTime(p.Stop), esc(id), esc(p.Title))
			if p.SubTitle != "" {
				fmt.Fprintf(bw, "<sub-title>%s</sub-title>", esc(p.SubTitle))
			}
			if p.Desc != "" {
				fmt.Fprintf(bw, "<desc>%s</desc>", esc(p.Desc))
			}
			if p.Year > 0 {
				fmt.Fprintf(bw, "<date>%d</date>", p.Year)
			}
			if p.Category != "" {
				fmt.Fprintf(bw, "<category>%s</category>", esc(p.Category))
			}
			// Jellyfin, Emby and Kodi only tell films, sport, news and
			// children's programmes apart from English categories, and a
			// series from its episode number.
			for _, kind := range epg.Kinds(p.Category) {
				if kind == epg.KindMovie && p.Episode > 0 {
					continue
				}
				fmt.Fprintf(bw, "<category>%s</category>", kind)
			}
			if p.Icon != "" {
				fmt.Fprintf(bw, "<icon src=\"%s\"/>", esc(p.Icon))
			}
			if p.Season > 0 || p.Episode > 0 {
				ns := func(n int) string {
					if n > 0 {
						return strconv.Itoa(n - 1)
					}
					return ""
				}
				fmt.Fprintf(bw, "<episode-num system=\"xmltv_ns\">%s.%s.</episode-num>", ns(p.Season), ns(p.Episode))
			}
			bw.WriteString("</programme>\n")
		})
	if err != nil {
		journal.Errorf("epg.xml: %v", err)
	}
	bw.WriteString("</tv>\n")
}
