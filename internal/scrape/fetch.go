package scrape

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	maxPageBytes = 16 << 20
	maxFileBytes = 4 << 20 // of one attached file
	maxFiles     = 60      // attached files read for one page
	pageTimeout  = 2 * time.Minute
	// Pages are written for browsers, and often refuse anything else.
	browserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// formDelay is how long the login form is kept before it is sent: phpBB
// refuses a form filled within the second it was served.
var formDelay = 1500 * time.Millisecond

// errStatus marks an answer that is not a 200: its text is still returned.
var errStatus = errors.New("HTTP")

// ErrBotCheck is returned when the site only answers to real browsers.
var ErrBotCheck = errors.New("ce site est protégé contre les robots (vérification Cloudflare) : tvhub ne peut pas lire la page, même avec un compte. Ouvrez-la dans votre navigateur, sélectionnez tout (Ctrl+A), copiez et collez le texte ici")

// Login is an account of the forum (phpBB or XenForo) the page belongs to.
type Login struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Page is what a web page gave to read.
type Page struct {
	Text string // the page, followed by the text files attached to its posts
	Host string
	// Attached files (forum attachments) that were read, and those the
	// forum refused: these usually ask for a member account.
	Files, Denied int
}

// Fetch downloads a page as a browser would, with the text files attached
// to it by a forum. With a login, it first signs in to the forum of the
// page, so that what is kept for its members is part of the text.
func Fetch(ctx context.Context, pageURL string, login *Login) (Page, error) {
	u, err := url.Parse(pageURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Page{}, errors.New("l'URL doit commencer par http:// ou https://")
	}
	jar, _ := cookiejar.New(nil)
	f := &fetcher{ctx: ctx, http: &http.Client{Timeout: pageTimeout, Jar: jar}}
	text, at, err := f.get(u.String(), "")
	if err != nil {
		return Page{}, err
	}
	if login != nil && login.Username != "" {
		if err := f.signIn(at, text, *login); err != nil {
			return Page{}, err
		}
		if text, at, err = f.get(u.String(), ""); err != nil {
			return Page{}, err
		}
	}
	page := Page{Host: u.Hostname()}
	var all strings.Builder
	all.WriteString(text)
	for _, link := range attachments(at, text) {
		file, err := f.file(link, at.String())
		if err != nil {
			page.Denied++
			continue
		}
		if file != "" {
			page.Files++
			all.WriteString("\n\n")
			all.WriteString(file)
		}
	}
	page.Text = all.String()
	return page, nil
}

var (
	// Attachments of XenForo (/attachments/name-txt.12/) and of phpBB
	// (download/file.php?id=12).
	attachmentRe = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']*(?:/attachments/[^"'/]+\.\d+/?|download/file\.php\?[^"']*\bid=\d+[^"']*))["']`)
	notTextRe    = regexp.MustCompile(`(?i)-(png|jpe?g|gif|webp|bmp|zip|rar|7z|pdf|mp4|mkv|apk|exe)\.\d+/?$`)
	// "portal.example_8080.txt": a list of MAC addresses named after its portal.
	portalFileRe = regexp.MustCompile(`(?i)^_*((?:[a-z0-9-]+\.)+[a-z0-9-]{2,})_(\d{2,5})\.txt$`)
)

// attachments lists the files attached to the posts of a forum page, on
// the server of the page only.
func attachments(at *url.URL, page string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range attachmentRe.FindAllStringSubmatch(page, -1) {
		rel, err := url.Parse(html.UnescapeString(m[1]))
		if err != nil {
			continue
		}
		link := at.ResolveReference(rel)
		link.Fragment = ""
		if link.Host != at.Host || notTextRe.MatchString(link.Path) || seen[link.String()] {
			continue
		}
		seen[link.String()] = true
		if out = append(out, link.String()); len(out) == maxFiles {
			break
		}
	}
	return out
}

// file downloads an attached file and returns its text, or nothing when
// it is not a text. A list of MAC addresses named after a portal starts
// with the address of that portal.
func (f *fetcher) file(link, referer string) (string, error) {
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", browserAgent)
	req.Header.Set("Referer", referer)
	resp, err := f.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %s", resp.Status)
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	_, disp, _ := mime.ParseMediaType(resp.Header.Get("Content-Disposition"))
	name := disp["filename"]
	if strings.HasPrefix(kind, "text/html") && name == "" {
		return "", errors.New("page de connexion") // the forum answers with a page, not with the file
	}
	if !strings.HasPrefix(kind, "text/") && kind != "application/octet-stream" && kind != "" {
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFileBytes))
	if err != nil {
		return "", err
	}
	if strings.IndexByte(string(body[:min(len(body), 2048)]), 0) >= 0 {
		return "", nil // binary
	}
	if m := portalFileRe.FindStringSubmatch(name); m != nil {
		return "http://" + m[1] + ":" + m[2] + "/c/\n" + string(body), nil
	}
	return string(body), nil
}

type fetcher struct {
	ctx  context.Context
	http *http.Client
}

func (f *fetcher) do(req *http.Request, referer string) (string, *url.URL, error) {
	req.Header.Set("User-Agent", browserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "fr,en;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := f.http.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("page inaccessible: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// An anti-bot check only a real browser passes: no account helps.
		head, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if resp.Header.Get("Cf-Mitigated") == "challenge" || strings.Contains(string(head), "Just a moment...") {
			return "", nil, ErrBotCheck
		}
		return string(head), nil, fmt.Errorf("page inaccessible: %w %s", errStatus, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPageBytes))
	if err != nil {
		return "", nil, fmt.Errorf("page inaccessible: %w", err)
	}
	return string(body), resp.Request.URL, nil // the address after the redirections
}

func (f *fetcher) get(rawURL, referer string) (string, *url.URL, error) {
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", nil, err
	}
	return f.do(req, referer)
}

var (
	// The login page of phpBB (ucp.php?mode=login) or of XenForo (/login/).
	loginLinkRe = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']*(?:ucp\.php\?[^"']*mode=login[^"']*|/login/?))["']`)
	forumErrRe  = regexp.MustCompile(`(?is)<div class="(?:blockMessage blockMessage--error[^"]*|error)"[^>]*>(.*?)</div>`)
	tagRe       = regexp.MustCompile(`(?s)<[^>]*>`)
	formRe      = regexp.MustCompile(`(?is)<form\b[^>]*>.*?</form>`)
	formTagRe   = regexp.MustCompile(`(?is)^<form\b[^>]*>`)
	inputRe     = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	attrRe      = regexp.MustCompile(`(?is)\b(name|value|type|action)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
)

// attrs reads the attributes of a tag that matter to a form.
func attrs(tag string) map[string]string {
	out := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(tag, -1) {
		out[strings.ToLower(m[1])] = html.UnescapeString(m[2] + m[3])
	}
	return out
}

// signIn opens a member session on the forum (phpBB or XenForo) that served page at
// the address `at`. The session lives in the cookies of the fetcher.
func (f *fetcher) signIn(at *url.URL, page string, login Login) error {
	// The forum says where its login form is; by default it sits next to
	// the page (viewtopic.php and ucp.php share a directory).
	target, _ := url.Parse("./ucp.php?mode=login")
	if m := loginLinkRe.FindStringSubmatch(page); m != nil {
		if link, err := url.Parse(html.UnescapeString(m[1])); err == nil {
			target = link
		}
	}
	formURL := at.ResolveReference(target)
	formURL.Fragment = ""
	// The password only ever goes to the server the page came from.
	if formURL.Host != at.Host {
		return errors.New("le formulaire de connexion du forum est sur un autre serveur : connexion abandonnée")
	}
	formPage, formAt, err := f.get(formURL.String(), at.String())
	if err != nil {
		return fmt.Errorf("formulaire de connexion du forum : %w", err)
	}
	form := ""
	for _, candidate := range formRe.FindAllString(formPage, -1) {
		if strings.Contains(strings.ToLower(candidate), `name="password"`) || strings.Contains(strings.ToLower(candidate), `name='password'`) {
			form = candidate
			break
		}
	}
	if form == "" {
		return errors.New("formulaire de connexion introuvable : cette page n'est pas celle d'un forum phpBB ou XenForo")
	}
	action := formAt
	if a := attrs(formTagRe.FindString(form))["action"]; a != "" {
		if rel, err := url.Parse(a); err == nil {
			action = formAt.ResolveReference(rel)
		}
	}
	if action.Host != at.Host {
		return errors.New("le formulaire de connexion du forum envoie le mot de passe à un autre serveur : connexion abandonnée")
	}
	// The hidden fields carry the token of the form. The field of the
	// name is "username" for phpBB, "login" for XenForo: the first one typed in.
	values := url.Values{}
	userField := ""
	for _, tag := range inputRe.FindAllString(form, -1) {
		a := attrs(tag)
		switch kind := strings.ToLower(a["type"]); {
		case a["name"] == "":
		case kind == "hidden":
			values.Set(a["name"], a["value"])
		case userField == "" && (kind == "" || kind == "text" || kind == "email"):
			userField = a["name"]
		}
	}
	if userField == "" {
		userField = "username"
	}
	values.Set(userField, login.Username)
	values.Set("password", login.Password)
	if _, xenforo := values["_xfToken"]; xenforo {
		values.Set("remember", "1") // the member then gets a cookie that names them
		values.Set("_xfRedirect", at.String())
	} else if userField != "login" {
		values.Set("login", "Login") // the button of phpBB
	}

	select {
	case <-f.ctx.Done():
		return f.ctx.Err()
	case <-time.After(formDelay):
	}
	req, err := http.NewRequestWithContext(f.ctx, http.MethodPost, action.String(), strings.NewReader(values.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	answer, _, err := f.do(req, formAt.String())
	if err != nil && !errors.Is(err, errStatus) {
		return fmt.Errorf("connexion au forum : %w", err)
	}
	// phpBB names the member in its "…_u" cookie (1 is the anonymous
	// visitor), XenForo in its "…_user" cookie.
	for _, c := range f.http.Jar.Cookies(action) {
		if (strings.HasSuffix(c.Name, "_u") && c.Value != "" && c.Value != "1") || (strings.HasSuffix(c.Name, "_user") && c.Value != "") {
			return nil
		}
	}
	if strings.Contains(answer, `data-logged-in="true"`) {
		return nil
	}
	if m := forumErrRe.FindStringSubmatch(answer); m != nil {
		if said := strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(m[1], ""))), " "); said != "" {
			return fmt.Errorf("le forum a refusé la connexion : « %s »", said)
		}
	}
	return errors.New("le forum a refusé la connexion : identifiant ou mot de passe incorrect, ou le forum exige une vérification (captcha, double authentification)")
}
