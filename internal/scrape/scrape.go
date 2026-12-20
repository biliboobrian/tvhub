// Package scrape finds, in the text of a web page, the M3U playlists and
// the Stalker portals it gives away.
package scrape

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

// Portal is a Stalker portal with the MAC address of one subscription.
type Portal struct {
	URL string `json:"url"`
	MAC string `json:"mac"`
}

// Result is what a page gives: both lists in the order of the page,
// without duplicates.
type Result struct {
	M3U     []string `json:"m3u"`
	Portals []Portal `json:"stalker"`
}

// maxFound bounds each list: a page listing more is not worth reading on.
const maxFound = 1000

// A page is read as a sequence of addresses and MAC addresses, whatever
// markup or text stands between them.
var tokenRe = regexp.MustCompile("(?i)https?://[^\\s\"'<>\\\\`|]+|\\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\\b")

// Find reads the text or the HTML of a page. pageHost, when known, is the
// host the page came from: its own links are never taken for a portal.
func Find(text, pageHost string) Result {
	// Addresses are often escaped: &amp; in HTML, \/ and \u0026 in scripts.
	text = html.UnescapeString(text)
	text = strings.NewReplacer(`\/`, `/`, `\u0026`, `&`, `\u003d`, `=`, `%3A%2F%2F`, `://`).Replace(text)

	res := Result{M3U: []string{}, Portals: []Portal{}}
	seen := map[string]bool{}
	add := func(key string) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	portal := ""       // the last portal met: the MAC addresses that follow are its own
	var early []string // MAC addresses met before any portal: they go to the first one
	pair := func(mac string) {
		if len(res.Portals) < maxFound && add(portal+"|"+mac) {
			res.Portals = append(res.Portals, Portal{URL: portal, MAC: mac})
		}
	}
	for _, tok := range tokenRe.FindAllString(text, -1) {
		if !strings.Contains(tok, "//") {
			mac := strings.ToUpper(strings.ReplaceAll(tok, "-", ":"))
			if portal == "" {
				early = append(early, mac)
			} else {
				pair(mac)
			}
			continue
		}
		u, err := url.Parse(strings.TrimRight(tok, ".,;:!?)]}*"))
		if err != nil || u.Host == "" {
			continue
		}
		if list, ok := playlistURL(u); ok {
			if len(res.M3U) < maxFound && add(list) {
				res.M3U = append(res.M3U, list)
			}
			continue
		}
		if !strings.EqualFold(u.Hostname(), pageHost) && looksLikePortal(u) {
			u.RawQuery, u.Fragment = "", ""
			portal = u.String()
			for _, mac := range early {
				pair(mac)
			}
			early = nil
		}
	}
	return res
}

// playlistURL tells whether the address downloads an M3U playlist, and
// gives the address to keep. The other pages of an Xtream account
// (player_api.php, xmltv.php…) lead to the M3U of that account.
func playlistURL(u *url.URL) (string, bool) {
	p := strings.ToLower(u.Path)
	q := u.Query()
	account := q.Get("username") != "" && q.Get("password") != ""
	switch {
	case strings.HasSuffix(p, ".m3u"),
		strings.HasPrefix(strings.ToLower(q.Get("type")), "m3u"),
		strings.HasSuffix(p, "/get.php") && account:
		u.Fragment = ""
		return u.String(), true
	case account && (strings.HasSuffix(p, "/player_api.php") || strings.HasSuffix(p, "/panel_api.php") || strings.HasSuffix(p, "/xmltv.php")):
		v := *u
		v.Path = u.Path[:strings.LastIndex(u.Path, "/")] + "/get.php"
		v.Fragment = ""
		v.RawQuery = "username=" + url.QueryEscape(q.Get("username")) + "&password=" + url.QueryEscape(q.Get("password")) + "&type=m3u_plus&output=ts"
		return v.String(), true
	}
	return "", false
}

// looksLikePortal tells whether the address may be the one of a Stalker
// portal: a bare server, its /c/ page or its API.
func looksLikePortal(u *url.URL) bool {
	p := strings.TrimRight(strings.ToLower(u.Path), "/")
	return p == "" || strings.HasSuffix(p, "/c") || strings.Contains(p, "stalker_portal") ||
		strings.HasSuffix(p, "/portal.php") || strings.HasSuffix(p, "/load.php")
}
