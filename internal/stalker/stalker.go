// Package stalker talks to Stalker / Ministra portals (the middleware of MAG
// set-top boxes): it signs in with a MAC address, lists the live channels
// and asks for the short-lived link a channel is played from.
package stalker

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Scheme of the pseudo URLs stored for the streams of a portal. The real
// link of a channel only lives a few seconds, so it is asked for each time
// the stream is opened: see URL and Resolver.
const Scheme = "stalker"

const (
	userAgent    = "Mozilla/5.0 (QtEmbedded; U; Linux; C) AppleWebKit/533.3 (KHTML, like Gecko) MAG200 stbapp ver: 2 rev: 250 Safari/533.3"
	maxBodyBytes = 128 << 20
	linkTimeout  = 20 * time.Second
	maxPages     = 500 // per genre, when the portal only lists channels page by page
)

// ErrNoChannels is returned by a portal that answers but gives nothing to
// this MAC address: the server works, the subscription does not.
var ErrNoChannels = errors.New("le portail ne propose aucune chaîne à cette adresse MAC (abonnement expiré ou MAC non autorisée ?)")

// StatusError is the answer of a portal that is not a 200.
type StatusError struct {
	Code   int
	Status string
}

func (e *StatusError) Error() string { return "HTTP " + e.Status }

// Refused tells whether the portal turned the MAC address down (401, 403):
// the server works, this subscription does not.
func (e *StatusError) Refused() bool {
	return e.Code == http.StatusUnauthorized || e.Code == http.StatusForbidden
}

var macRe = regexp.MustCompile(`^([0-9A-F]{2}:){5}[0-9A-F]{2}$`)

// NormalizeMAC returns the MAC address as portals expect it (00:1A:79:AB:CD:EF).
func NormalizeMAC(mac string) (string, error) {
	m := strings.ToUpper(strings.TrimSpace(mac))
	m = strings.NewReplacer("-", ":", ".", ":").Replace(m)
	if len(m) == 12 && !strings.Contains(m, ":") {
		parts := make([]string, 6)
		for i := range parts {
			parts[i] = m[2*i : 2*i+2]
		}
		m = strings.Join(parts, ":")
	}
	if !macRe.MatchString(m) {
		return "", errors.New("adresse MAC invalide (format attendu : 00:1A:79:AB:CD:EF)")
	}
	return m, nil
}

// URL builds the pseudo URL of a channel of the portal stored as playlistID.
func URL(playlistID int64, cmd string) string {
	return Scheme + "://" + strconv.FormatInt(playlistID, 10) + "/?cmd=" + url.QueryEscape(cmd)
}

// Parse splits a pseudo URL built by URL.
func Parse(raw string) (playlistID int64, cmd string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, Scheme) {
		return 0, "", false
	}
	id, err := strconv.ParseInt(u.Host, 10, 64)
	cmd = u.Query().Get("cmd")
	if err != nil || cmd == "" {
		return 0, "", false
	}
	return id, cmd, true
}

// Channel is one live channel of a portal.
type Channel struct {
	ID      string
	Name    string
	Number  int
	Cmd     string // what create_link needs to build the playable link
	Logo    string
	Genre   string
	XMLTVID string
}

// Client is a session on one portal for one MAC address. It is safe for
// concurrent use; requests are sent one at a time, like a real box does.
type Client struct {
	portal string
	mac    string
	http   *http.Client

	mu       sync.Mutex
	endpoint string // the API URL that answered, once known
	token    string
}

// New prepares a client. portal is the address typed by the user, e.g.
// http://host:8080/c/ or http://host/stalker_portal/c/.
func New(portal, mac string) *Client {
	return &Client{portal: strings.TrimSpace(portal), mac: mac, http: &http.Client{Timeout: 2 * time.Minute}}
}

// endpoints lists where the API of the portal may be, most likely first.
func endpoints(portal string) ([]string, error) {
	u, err := url.Parse(portal)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("l'URL du portail doit commencer par http:// ou https://")
	}
	u.RawQuery, u.Fragment = "", ""
	if strings.HasSuffix(u.Path, ".php") {
		return []string{u.String()}, nil
	}
	base := strings.TrimRight(u.Path, "/")
	base = strings.TrimSuffix(base, "/c")
	at := func(p string) string {
		x := *u
		x.Path = base + p
		return x.String()
	}
	if strings.Contains(base, "stalker_portal") {
		return []string{at("/server/load.php"), at("/portal.php")}, nil
	}
	return []string{at("/portal.php"), at("/server/load.php"), at("/stalker_portal/server/load.php")}, nil
}

// flex accepts the strings, numbers and booleans portals use interchangeably.
type flex string

func (f *flex) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	switch {
	case s == "" || s == "null" || s[0] == '{' || s[0] == '[':
		*f = ""
	case s[0] == '"':
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = flex(v)
	default:
		*f = flex(s)
	}
	return nil
}

// get sends one API request and returns the "js" member of the answer.
func (c *Client) get(ctx context.Context, endpoint, token string, params url.Values) (json.RawMessage, error) {
	params.Set("JsHttpRequest", "1-xml")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	referer := strings.TrimSuffix(strings.TrimSuffix(endpoint, "portal.php"), "server/load.php") + "c/"
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("X-User-Agent", "Model: MAG250; Link: WiFi")
	req.Header.Set("Referer", referer)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Cookie", "mac="+url.QueryEscape(c.mac)+"; stb_lang=en; timezone=Europe/Paris")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Code: resp.StatusCode, Status: resp.Status}
	}
	var out struct {
		JS json.RawMessage `json:"js"`
	}
	if err := json.Unmarshal(body, &out); err != nil || len(out.JS) == 0 {
		return nil, errors.New("réponse inattendue (ce n'est pas un portail Stalker, ou l'accès est refusé)")
	}
	return out.JS, nil
}

// login opens a session. c.mu must be held.
func (c *Client) login(ctx context.Context) error {
	candidates := []string{c.endpoint}
	if c.endpoint == "" {
		var err error
		if candidates, err = endpoints(c.portal); err != nil {
			return err
		}
	}
	lastErr := errors.New("aucun jeton reçu")
	for _, ep := range candidates {
		js, err := c.get(ctx, ep, "", url.Values{"type": {"stb"}, "action": {"handshake"}, "token": {""}, "prehash": {"0"}})
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		var hs struct {
			Token flex `json:"token"`
		}
		if json.Unmarshal(js, &hs); hs.Token == "" {
			lastErr = errors.New("aucun jeton reçu")
			continue
		}
		c.endpoint, c.token = ep, string(hs.Token)
		c.profile(ctx)
		return nil
	}
	c.token = ""
	return fmt.Errorf("connexion au portail impossible: %w", lastErr)
}

// profile announces the box, which is what activates the session on most
// portals. Its answer is not needed.
func (c *Client) profile(ctx context.Context) {
	sum := md5.Sum([]byte(c.mac))
	sn := strings.ToUpper(hex.EncodeToString(sum[:]))[:13]
	hash := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return strings.ToUpper(hex.EncodeToString(h[:]))
	}
	device := hash(c.mac)
	c.get(ctx, c.endpoint, c.token, url.Values{
		"type": {"stb"}, "action": {"get_profile"}, "hd": {"1"}, "num_banks": {"2"},
		"stb_type": {"MAG250"}, "client_type": {"STB"}, "image_version": {"218"}, "video_out": {"hdmi"},
		"ver":        {"ImageDescription: 0.2.18-r14-pub-250; ImageDate: Fri Jan 15 15:20:44 EET 2016; PORTAL version: 5.1.0; API Version: JS API version: 328; STB API version: 134; Player Engine version: 0x566"},
		"hw_version": {"1.7-BD-00"}, "not_valid_token": {"0"}, "auth_second_step": {"1"},
		"sn": {sn}, "device_id": {device}, "device_id2": {device}, "signature": {hash(sn + c.mac)},
		"timestamp": {strconv.FormatInt(time.Now().Unix(), 10)}, "api_signature": {"262"},
	})
}

// call sends a request in the session, opening it first if needed. When the
// answer is not valid (sessions expire without notice), it signs in again
// and retries once.
func (c *Client) call(ctx context.Context, params url.Values, valid func(json.RawMessage) bool) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fresh := false
	if c.token == "" {
		if err := c.login(ctx); err != nil {
			return nil, err
		}
		fresh = true
	}
	js, err := c.get(ctx, c.endpoint, c.token, params)
	if (err == nil && valid(js)) || fresh || ctx.Err() != nil {
		return js, err
	}
	if err := c.login(ctx); err != nil {
		return nil, err
	}
	return c.get(ctx, c.endpoint, c.token, params)
}

type rawChannel struct {
	ID      flex `json:"id"`
	Name    flex `json:"name"`
	Number  flex `json:"number"`
	Cmd     flex `json:"cmd"`
	Logo    flex `json:"logo"`
	GenreID flex `json:"tv_genre_id"`
	XMLTVID flex `json:"xmltv_id"`
}

type channelPage struct {
	Total flex              `json:"total_items"`
	Data  []json.RawMessage `json:"data"`
}

func parsePage(js json.RawMessage) (channelPage, []rawChannel) {
	var page channelPage
	json.Unmarshal(js, &page)
	out := make([]rawChannel, 0, len(page.Data))
	for _, raw := range page.Data {
		var ch rawChannel
		if json.Unmarshal(raw, &ch) == nil && ch.Cmd != "" {
			out = append(out, ch)
		}
	}
	return page, out
}

// Channels lists the live channels of the portal, with their genre as group.
func (c *Client) Channels(ctx context.Context) ([]Channel, error) {
	always := func(json.RawMessage) bool { return true }
	genres := map[string]string{}
	var genreIDs []string
	if js, err := c.call(ctx, url.Values{"type": {"itv"}, "action": {"get_genres"}}, func(js json.RawMessage) bool {
		return len(js) > 2 && js[0] == '['
	}); err == nil {
		var list []struct {
			ID    flex `json:"id"`
			Title flex `json:"title"`
		}
		json.Unmarshal(js, &list)
		for _, g := range list {
			if g.ID != "" && g.ID != "*" {
				genres[string(g.ID)] = string(g.Title)
				genreIDs = append(genreIDs, string(g.ID))
			}
		}
	} else if c.currentToken() == "" {
		return nil, err // could not even sign in
	}

	js, err := c.call(ctx, url.Values{"type": {"itv"}, "action": {"get_all_channels"}}, func(js json.RawMessage) bool {
		_, list := parsePage(js)
		return len(list) > 0
	})
	var raws []rawChannel
	if err == nil {
		_, raws = parsePage(js)
	}
	// Some portals only give their channels genre by genre, page by page.
	if len(raws) == 0 {
		for _, g := range append(genreIDs, "*") {
			if g == "*" && len(raws) > 0 {
				break
			}
			for p := 1; p <= maxPages; p++ {
				js, perr := c.call(ctx, url.Values{
					"type": {"itv"}, "action": {"get_ordered_list"}, "genre": {g}, "force_ch_link_check": {""},
					"fav": {"0"}, "sortby": {"number"}, "hd": {"0"}, "p": {strconv.Itoa(p)},
				}, always)
				if perr != nil {
					err = perr
					break
				}
				page, list := parsePage(js)
				if len(page.Data) == 0 {
					break
				}
				for i := range list {
					if list[i].GenreID == "" && g != "*" {
						list[i].GenreID = flex(g)
					}
				}
				raws = append(raws, list...)
				if total, _ := strconv.Atoi(string(page.Total)); total > 0 && p*len(page.Data) >= total {
					break
				}
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
	}
	if len(raws) == 0 {
		if err != nil {
			return nil, fmt.Errorf("liste des chaînes indisponible: %w", err)
		}
		return nil, ErrNoChannels
	}

	origin := ""
	if u, perr := url.Parse(c.endpoint); perr == nil {
		origin = u.Scheme + "://" + u.Host
	}
	seen := map[string]bool{}
	out := make([]Channel, 0, len(raws))
	for _, r := range raws {
		id := string(r.ID)
		if id == "" {
			id = string(r.Cmd)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ch := Channel{
			ID: id, Name: strings.TrimSpace(string(r.Name)), Cmd: string(r.Cmd),
			Genre: genres[string(r.GenreID)], XMLTVID: strings.TrimSpace(string(r.XMLTVID)),
		}
		ch.Number, _ = strconv.Atoi(string(r.Number))
		if ch.Name == "" {
			ch.Name = "Chaîne " + id
		}
		switch logo := strings.TrimSpace(string(r.Logo)); {
		case strings.HasPrefix(logo, "http://"), strings.HasPrefix(logo, "https://"):
			ch.Logo = logo
		case strings.HasPrefix(logo, "/") && origin != "":
			ch.Logo = origin + logo
		}
		out = append(out, ch)
	}
	return out, nil
}

func (c *Client) currentToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

var (
	emptyStreamRe = regexp.MustCompile(`([?&]stream=)(&|$)`)
	cmdIDRe       = regexp.MustCompile(`/(\d+)_?$`)
)

// linkOf extracts the URL of a "cmd" such as "ffmpeg http://host/play/…".
func linkOf(cmd string) string {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return ""
	}
	link := fields[len(fields)-1]
	if u, err := url.Parse(link); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "rtmp" && u.Scheme != "rtsp") {
		return ""
	}
	return link
}

// Link asks the portal for the link the channel can be played from right now.
func (c *Client) Link(ctx context.Context, cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, linkTimeout)
	defer cancel()
	extract := func(js json.RawMessage) string {
		var res struct {
			Cmd flex `json:"cmd"`
		}
		json.Unmarshal(js, &res)
		return linkOf(string(res.Cmd))
	}
	js, err := c.call(ctx, url.Values{
		"type": {"itv"}, "action": {"create_link"}, "cmd": {cmd}, "series": {""},
		"forced_storage": {"undefined"}, "disable_ad": {"0"}, "download": {"0"},
	}, func(js json.RawMessage) bool { return extract(js) != "" })
	link := ""
	if err == nil {
		link = extract(js)
	}
	if link == "" {
		// Channels that do not need a temporary link carry their URL already.
		if direct := linkOf(cmd); direct != "" && !strings.Contains(direct, "://localhost") {
			return direct, nil
		}
		if err != nil {
			return "", fmt.Errorf("portail Stalker: %w", err)
		}
		return "", errors.New("portail Stalker: lien de lecture refusé (abonnement expiré, MAC bloquée ou trop de connexions ?)")
	}
	// Known portal bug: the stream id is left out of the link.
	if emptyStreamRe.MatchString(link) {
		if m := cmdIDRe.FindStringSubmatch(strings.TrimSpace(cmd)); m != nil {
			link = emptyStreamRe.ReplaceAllString(link, "${1}"+m[1]+"${2}")
		}
	}
	return link, nil
}

// Lookup returns the portal address and the MAC stored for a playlist.
type Lookup func(playlistID int64) (portal, mac string, err error)

// Resolver turns pseudo URLs into playable links, keeping one session per portal.
type Resolver struct {
	lookup Lookup

	mu      sync.Mutex
	clients map[int64]*Client
}

func NewResolver(lookup Lookup) *Resolver {
	return &Resolver{lookup: lookup, clients: map[int64]*Client{}}
}

// Client returns the session of a stored portal.
func (r *Resolver) Client(playlistID int64) (*Client, error) {
	portal, mac, err := r.lookup(playlistID)
	if err != nil || mac == "" {
		return nil, errors.New("le portail Stalker de ce flux n'existe plus")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.clients[playlistID]
	if c == nil || c.portal != strings.TrimSpace(portal) || c.mac != mac {
		c = New(portal, mac)
		r.clients[playlistID] = c
	}
	return c, nil
}

// Resolve returns the link to play for a pseudo URL; any other URL is
// returned unchanged.
func (r *Resolver) Resolve(ctx context.Context, raw string) (string, error) {
	id, cmd, ok := Parse(raw)
	if !ok {
		if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && strings.EqualFold(u.Scheme, Scheme) {
			return "", errors.New("adresse de flux Stalker invalide")
		}
		return raw, nil
	}
	c, err := r.Client(id)
	if err != nil {
		return "", err
	}
	return c.Link(ctx, cmd)
}
