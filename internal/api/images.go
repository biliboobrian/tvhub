package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"tvhub/internal/epg"
	"tvhub/internal/journal"
)

// Programme images. A guide often has no picture for a channel that another
// guide illustrates: the export borrows them by title (see store.EPGIcons).
// What is still missing is looked up, by exact title, in the public TVmaze
// catalogue of TV shows, and remembered.

const (
	imageSearchURL = "https://api.tvmaze.com/search/shows?q="
	imageRetry     = 30 * 24 * time.Hour // a title that was not found is asked again after this
	imageBatch     = 500                 // lookups per run
	imagePause     = 600 * time.Millisecond
)

// findImages looks the missing programme images up. One run at a time.
func (s *Server) findImages(ctx context.Context) {
	if s.cfg.EPGImages == "off" || !s.imgMu.TryLock() {
		return
	}
	defer s.imgMu.Unlock()

	known, err := s.store.EPGIcons()
	if err != nil {
		journal.Errorf("images: %v", err)
		return
	}
	checked, err := s.store.EPGImagesChecked(time.Now().Add(-imageRetry).Unix())
	if err != nil {
		journal.Errorf("images: %v", err)
		return
	}
	missing, err := s.store.EPGWithoutIcon(time.Now().Add(-epgKeepPast).Unix())
	if err != nil {
		journal.Errorf("images: %v", err)
		return
	}
	asked, found := 0, 0
	for _, m := range missing {
		key := epg.TitleKey(m.Title)
		if len(key) < 3 || known[key] != "" || checked[key] || !worthSearching(m.Category) {
			continue
		}
		checked[key] = true
		if asked++; asked > imageBatch {
			break
		}
		img, err := s.searchImage(ctx, m.Title, key)
		if err != nil {
			journal.Errorf("images: %v", err)
			break // offline or rate limited: try again at the next refresh
		}
		if img != "" {
			found++
		}
		if err := s.store.SaveEPGImage(key, img); err != nil {
			journal.Errorf("images: %v", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(imagePause):
		}
	}
	if asked > 0 {
		journal.Infof("images: %d titre(s) cherché(s), %d image(s) trouvée(s)", min(asked, imageBatch), found)
	}
}

// worthSearching tells whether a programme of this category may be a show
// the catalogue may know under that title: news and sport are not ("Journal",
// "Football"), and neither are films, which the catalogue does not list and
// which often share their title with an unrelated show.
func worthSearching(category string) bool {
	kinds := epg.Kinds(category)
	return (len(kinds) == 0 || (len(kinds) == 1 && kinds[0] == epg.KindKids)) && epg.TitleKey(category) != "fin"
}

// searchImage returns the poster of the show that has exactly this title,
// or "" when the catalogue has none.
func (s *Server) searchImage(ctx context.Context, title, key string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.imageSearch+url.QueryEscape(title), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "tvhub")
	resp, err := s.epgHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", &url.Error{Op: "GET", URL: "recherche d'images", Err: errStatus(resp.Status)}
	}
	var results []struct {
		Show struct {
			Name  string `json:"name"`
			Image *struct {
				Medium   string `json:"medium"`
				Original string `json:"original"`
			} `json:"image"`
		} `json:"show"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&results); err != nil {
		return "", err
	}
	for _, r := range results {
		if r.Show.Image == nil || epg.TitleKey(r.Show.Name) != key {
			continue
		}
		for _, u := range []string{r.Show.Image.Original, r.Show.Image.Medium} {
			if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
				return u, nil
			}
		}
	}
	return "", nil
}

type errStatus string

func (e errStatus) Error() string { return "HTTP " + string(e) }
