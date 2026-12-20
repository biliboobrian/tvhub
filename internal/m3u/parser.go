// Package m3u parses extended M3U playlists as used by IPTV providers.
package m3u

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// Entry is one stream described in a playlist.
type Entry struct {
	Name      string
	URL       string
	TvgID     string
	Logo      string
	Group     string
	UserAgent string
	// Key identifies the entry inside its playlist across refreshes (the URL
	// itself may change, e.g. rotating tokens).
	Key string
}

// vodExts are the files of films and episodes: a live stream has no
// extension, or the one of a transport stream or of an HLS playlist.
var vodExts = map[string]bool{"mp4": true, "mkv": true, "avi": true, "mov": true, "wmv": true, "flv": true, "m4v": true, "webm": true, "divx": true}

// IsVOD tells whether the address is the one of a film or of an episode
// (video on demand) rather than of a live channel: the /movie/ and
// /series/ paths of Xtream providers, or a video file.
func IsVOD(rawURL string) bool {
	u := strings.ToLower(rawURL)
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if strings.Contains(u, "/movie/") || strings.Contains(u, "/series/") {
		return true
	}
	slash := strings.LastIndexByte(u, '/')
	dot := strings.LastIndexByte(u, '.')
	return dot > slash && slash > strings.Index(u, "//")+1 && vodExts[u[dot+1:]]
}

var attrRe = regexp.MustCompile(`([A-Za-z0-9_-]+)="([^"]*)"`)

// Parse reads an M3U playlist. Plain lists of URLs (no #EXTINF) are accepted.
func Parse(r io.Reader) ([]Entry, error) {
	entries, _, err := ParseWithGuides(r)
	return entries, err
}

// ParseWithGuides also returns the programme guide (XMLTV) URLs announced by
// the playlist header, e.g. #EXTM3U url-tvg="http://host/epg.xml".
func ParseWithGuides(r io.Reader) ([]Entry, []string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var (
		entries []Entry
		guides  []string
		cur     Entry
		seen    = map[string]int{}
		first   = true
	)
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		line = strings.TrimSpace(line)
		upper := strings.ToUpper(line)
		switch {
		case line == "":
		case strings.HasPrefix(upper, "#EXTM3U"):
			for _, m := range attrRe.FindAllStringSubmatch(line, -1) {
				if k := strings.ToLower(m[1]); k == "url-tvg" || k == "x-tvg-url" {
					for _, u := range strings.Split(m[2], ",") {
						if u = strings.TrimSpace(u); strings.HasPrefix(u, "http") && !slices.Contains(guides, u) {
							guides = append(guides, u)
						}
					}
				}
			}
		case strings.HasPrefix(upper, "#EXTINF:"):
			cur = parseExtinf(line[len("#EXTINF:"):])
		case strings.HasPrefix(upper, "#EXTGRP:"):
			if cur.Group == "" {
				cur.Group = strings.TrimSpace(line[len("#EXTGRP:"):])
			}
		case strings.HasPrefix(upper, "#EXTVLCOPT:"):
			opt := strings.TrimSpace(line[len("#EXTVLCOPT:"):])
			if k, v, ok := strings.Cut(opt, "="); ok && strings.EqualFold(strings.TrimSpace(k), "http-user-agent") {
				cur.UserAgent = strings.TrimSpace(v)
			}
		case strings.HasPrefix(line, "#"):
		default:
			cur.URL = line
			// Kodi style: http://host/stream|User-Agent=Foo&Referer=...
			if u, opts, ok := strings.Cut(line, "|"); ok && strings.Contains(u, "://") {
				cur.URL = u
				for _, kv := range strings.Split(opts, "&") {
					if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "user-agent") && cur.UserAgent == "" {
						cur.UserAgent = v
					}
				}
			}
			if cur.Name == "" {
				cur.Name = cur.URL
			}
			base := cur.Name + "|" + cur.Group + "|" + cur.TvgID
			cur.Key = fmt.Sprintf("%s#%d", base, seen[base])
			seen[base]++
			entries = append(entries, cur)
			cur = Entry{}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, nil, err
	}
	if len(entries) == 0 {
		return nil, nil, errors.New("aucune entrée trouvée dans le M3U")
	}
	return entries, guides, nil
}

// parseExtinf parses what follows "#EXTINF:", e.g.
// `-1 tvg-id="x" tvg-logo="http://..." group-title="News",Channel name`.
func parseExtinf(s string) Entry {
	attrs, name := s, ""
	inQuote, found := false, false
	for i, c := range s {
		if c == '"' {
			inQuote = !inQuote
		} else if c == ',' && !inQuote {
			attrs, name, found = s[:i], s[i+1:], true
			break
		}
	}
	if !found {
		// Unbalanced quotes: fall back to the last comma.
		if i := strings.LastIndex(s, ","); i >= 0 {
			attrs, name = s[:i], s[i+1:]
		}
	}
	e := Entry{Name: strings.TrimSpace(name)}
	var tvgName string
	for _, m := range attrRe.FindAllStringSubmatch(attrs, -1) {
		v := strings.TrimSpace(m[2])
		switch strings.ToLower(m[1]) {
		case "tvg-id":
			e.TvgID = v
		case "tvg-name":
			tvgName = v
		case "tvg-logo":
			e.Logo = v
		case "group-title":
			e.Group = v
		case "user-agent", "http-user-agent":
			e.UserAgent = v
		}
	}
	if e.Name == "" {
		e.Name = tvgName
	}
	return e
}
