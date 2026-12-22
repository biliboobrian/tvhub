package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"tvhub/internal/epg"
	"tvhub/internal/journal"
	"tvhub/internal/probe"
)

// Channel logos come first from a public catalogue of TV logos (the
// tv-logo/tv-logos repository on GitHub), which is consistent and complete
// for the usual channels, then from the programme guides. The catalogue is
// a list of files named after the channels, by country:
// countries/france/bein-sports-1-fr.png.
const (
	logoTreeURL = "https://api.github.com/repos/tv-logo/tv-logos/git/trees/main?recursive=1"
	logoRawURL  = "https://raw.githubusercontent.com/tv-logo/tv-logos/main/"
	logoMaxAge  = 7 * 24 * time.Hour
)

// Folders of the catalogue to look into first, by language of the channel.
var logoCountries = map[string][]string{
	"FR": {"france"}, "EN": {"united-kingdom", "united-states"}, "DE": {"germany", "austria"},
	"ES": {"spain"}, "IT": {"italy"}, "PT": {"portugal", "brazil"}, "NL": {"netherlands"},
	"TR": {"turkey"}, "PL": {"poland"}, "RO": {"romania"}, "EL": {"greece"}, "SQ": {"albania"},
	"SR": {"serbia"}, "HR": {"croatia"}, "HU": {"hungary"}, "BG": {"bulgaria"}, "CS": {"czech-republic"},
	"SV": {"nordic"}, "DA": {"nordic"}, "NO": {"nordic"}, "FI": {"nordic"},
}

// Words of the file names that are not part of the name of the channel.
var logoNoise = map[string]bool{
	"french": true, "german": true, "english": true, "spanish": true, "italian": true,
	"portuguese": true, "dutch": true, "turkish": true, "arabic": true, "polish": true,
}

type logoCatalog struct {
	mu        sync.RWMutex
	countries map[string]map[string]string // folder -> name key -> file path
}

// logoKey is what the name of a channel and the name of its logo file have
// in common.
func logoKey(name string) string {
	return strings.ReplaceAll(epg.Normalize(name), "sports", "sport")
}

// build indexes the file paths of the catalogue.
func (c *logoCatalog) build(paths []string) {
	sort.Strings(paths)
	countries := map[string]map[string]string{}
	for _, p := range paths {
		parts := strings.Split(p, "/")
		if len(parts) != 3 || parts[0] != "countries" || !strings.HasSuffix(parts[2], ".png") {
			continue // variants (hd/, mosaics…) are left out
		}
		words := strings.Split(strings.TrimSuffix(parts[2], ".png"), "-")
		if n := len(words); n > 1 && len(words[n-1]) == 2 {
			words = words[:n-1] // country code
		}
		var bare []string
		for _, w := range words {
			if !logoNoise[w] {
				bare = append(bare, w)
			}
		}
		keys := countries[parts[1]]
		if keys == nil {
			keys = map[string]string{}
			countries[parts[1]] = keys
		}
		for _, k := range []string{logoKey(strings.Join(words, " ")), logoKey(strings.Join(bare, " "))} {
			if _, dup := keys[k]; k != "" && !dup {
				keys[k] = p
			}
		}
	}
	c.mu.Lock()
	c.countries = countries
	c.mu.Unlock()
}

var (
	parensRe  = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
	trailerRe = regexp.MustCompile(`(?i)[\s\-]+(\d+|max|ppv|event)$`)
)

// find returns the logo of a channel. exact is false when only the logo of
// the brand was found ("beIN Sports Max 10" -> beIN Sports).
func (c *logoCatalog) find(name, lang, defaultLang string) (url string, exact bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.countries) == 0 {
		return "", false
	}
	var folders []string
	folders = append(folders, logoCountries[lang]...)
	if lang == "" {
		folders = append(folders, logoCountries[defaultLang]...)
	}
	folders = append(folders, "international")
	lookup := func(key string) string {
		if key == "" {
			return ""
		}
		for _, f := range folders {
			if p, ok := c.countries[f][key]; ok {
				return p
			}
		}
		if lang != "" {
			return "" // a French channel does not take the logo of a foreign namesake
		}
		var hits []string
		for _, keys := range c.countries {
			if p, ok := keys[key]; ok {
				hits = append(hits, p)
			}
		}
		if len(hits) == 1 {
			return hits[0]
		}
		return ""
	}
	base := strings.TrimSpace(parensRe.ReplaceAllString(probe.BaseName(name), " "))
	for cand, first := base, true; cand != ""; first = false {
		if p := lookup(logoKey(cand)); p != "" {
			return logoRawURL + path.Clean(p), first
		}
		shorter := trailerRe.ReplaceAllString(cand, "")
		if shorter == cand {
			break
		}
		cand = shorter
	}
	return "", false
}

func (s *Server) logoCachePath() string { return filepath.Join(s.cfg.DataDir, "logos.json") }

// loadLogos fills the catalogue: from the copy kept in the data directory
// when it is recent, else from GitHub. It reports whether it changed.
func (s *Server) loadLogos(ctx context.Context) bool {
	if s.cfg.LogoCatalog == "off" {
		return false
	}
	cache := s.logoCachePath()
	info, statErr := os.Stat(cache)
	fresh := statErr == nil && time.Since(info.ModTime()) < logoMaxAge
	s.logos.mu.RLock()
	loaded := len(s.logos.countries) > 0
	s.logos.mu.RUnlock()
	if loaded && fresh {
		return false
	}
	if fresh || (statErr == nil && !loaded) { // a stale copy is better than none while GitHub is asked
		if raw, err := os.ReadFile(cache); err == nil {
			var paths []string
			if json.Unmarshal(raw, &paths) == nil && len(paths) > 0 {
				s.logos.build(paths)
				if fresh {
					return true
				}
			}
		}
	}
	paths, err := fetchLogoPaths(ctx, s.http, s.cfg.UserAgent)
	if err != nil {
		journal.Errorf("logos: catalogue indisponible: %v", err)
		return !loaded && statErr == nil
	}
	s.logos.build(paths)
	if raw, err := json.Marshal(paths); err == nil {
		if err := os.WriteFile(cache, raw, 0o644); err != nil {
			journal.Errorf("logos: %v", err)
		}
	}
	journal.Infof("logos: catalogue chargé (%d logos)", len(paths))
	return true
}

func fetchLogoPaths(ctx context.Context, client *http.Client, userAgent string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, logoTreeURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", resp.Status)
	}
	var tree struct {
		Tree []struct {
			Path string `json:"path"`
		} `json:"tree"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tree); err != nil {
		return nil, err
	}
	var paths []string
	for _, f := range tree.Tree {
		if strings.HasPrefix(f.Path, "countries/") && strings.HasSuffix(f.Path, ".png") {
			paths = append(paths, f.Path)
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("catalogue vide")
	}
	return paths, nil
}

// syncLogos gives the channels their logo (see store.SyncLogos).
func (s *Server) syncLogos() {
	n, err := s.store.SyncLogos(s.logos.find)
	if err != nil {
		journal.Errorf("logos: %v", err)
	} else if n > 0 {
		journal.Infof("logos: %d logo(s) de chaîne mis à jour", n)
	}
}
