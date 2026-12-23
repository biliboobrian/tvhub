package scrape

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// fakeForum behaves like phpBB: the links of a topic are only shown to
// members, who sign in through ucp.php with the token of its form.
func fakeForum(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	member := func(r *http.Request) bool {
		c, err := r.Cookie("phpbb3_x_u")
		return err == nil && c.Value == "42"
	}
	mux.HandleFunc("/forum/viewtopic.php", func(w http.ResponseWriter, r *http.Request) {
		if member(r) {
			fmt.Fprint(w, `<div class="content">http://tv.example/get.php?username=a&amp;password=b&amp;type=m3u_plus</div>`)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "phpbb3_x_u", Value: "1", Path: "/"})
		fmt.Fprint(w, `<a href="./ucp.php?mode=login&amp;redirect=viewtopic.php">Connexion</a> <div class="content">Contenu réservé aux membres.</div>`)
	})
	mux.HandleFunc("/forum/ucp.php", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			fmt.Fprint(w, `<form method="get" action="./search.php"><input type="hidden" name="sid" value="wrong" /></form>
<form action="./ucp.php?mode=login" method="post" id="login">
<input type="text" name="username" /><input type="password" name="password" />
<input type="hidden" name="form_token" value="tok&amp;en" /><input type='hidden' name='sid' value='abc' />
<input type="submit" name="login" value="Connexion" /></form>`)
			return
		}
		r.ParseForm()
		if r.Form.Get("form_token") != "tok&en" || r.Form.Get("sid") != "abc" || r.Form.Get("login") == "" {
			t.Errorf("login form sent without its hidden fields: %v", r.Form)
		}
		if r.Form.Get("username") == "moi" && r.Form.Get("password") == "s3cret" {
			http.SetCookie(w, &http.Cookie{Name: "phpbb3_x_u", Value: "42", Path: "/"})
		}
		fmt.Fprint(w, "ok")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchSignsIn(t *testing.T) {
	formDelay = 0
	forum := fakeForum(t)
	topic := forum.URL + "/forum/viewtopic.php?t=7"

	page, err := Fetch(context.Background(), topic, nil)
	if err != nil || len(Find(page.Text, "").M3U) != 0 {
		t.Fatalf("visitor: err %v, found %v", err, Find(page.Text, "").M3U)
	}

	page, err = Fetch(context.Background(), topic, &Login{"moi", "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	if got := Find(page.Text, "").M3U; len(got) != 1 || got[0] != "http://tv.example/get.php?username=a&password=b&type=m3u_plus" {
		t.Errorf("member: found %v", got)
	}

	if _, err = Fetch(context.Background(), topic, &Login{"moi", "wrong"}); err == nil || !strings.Contains(err.Error(), "refusé") {
		t.Errorf("wrong password: err = %v", err)
	}
}

func TestFetchNotAForum(t *testing.T) {
	formDelay = 0
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<p>bonjour</p>") }))
	defer site.Close()
	if _, err := Fetch(context.Background(), site.URL+"/page", &Login{"moi", "x"}); err == nil || !strings.Contains(err.Error(), "phpBB") {
		t.Errorf("err = %v", err)
	}
}

func TestFetchBotCheck(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cf-Mitigated", "challenge")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "<title>Just a moment...</title>")
	}))
	defer site.Close()
	if _, err := Fetch(context.Background(), site.URL, &Login{"moi", "x"}); err != ErrBotCheck {
		t.Errorf("err = %v, want ErrBotCheck", err)
	}
}

// fakeXenForo keeps its attachments for members, who sign in with the
// "login" field and the token of the form.
func fakeXenForo(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	member := func(r *http.Request) bool {
		c, err := r.Cookie("xf_user")
		return err == nil && c.Value != ""
	}
	mux.HandleFunc("/threads/portals.9/page-3", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<html data-logged-in="%v"><a href="/login/">Вход</a>
<a class="file-preview" href="/attachments/tv-example_8080-txt.11/">tv.example_8080.txt</a>
<a href="/attachments/tv-example_8080-txt.11/">again</a>
<a href="/attachments/mix-mac-txt.12/">Mix Mac.txt</a>
<a href="/attachments/shot-png.13/">shot.png</a></html>`, member(r))
	})
	mux.HandleFunc("/login/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<form action="/login/login" method="post">
<input type="hidden" name="_xfToken" value="1,abc" />
<input type="text" class="input" name="login" /><input type="password" name="password" value="" />
<input type="checkbox" name="remember" value="1" /><input type="hidden" name="_xfRedirect" value="/" /></form>`)
	})
	mux.HandleFunc("/login/login", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("_xfToken") != "1,abc" {
			t.Errorf("login sent without its token: %v", r.Form)
		}
		if r.Form.Get("login") != "moi" || r.Form.Get("password") != "s3cret" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `<div class="blockMessage blockMessage--error blockMessage--iconic">Incorrect <b>password</b>.</div>`)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "xf_user", Value: "7,token", Path: "/"})
		http.Redirect(w, r, r.Form.Get("_xfRedirect"), http.StatusSeeOther)
	})
	mux.HandleFunc("/attachments/", func(w http.ResponseWriter, r *http.Request) {
		if !member(r) {
			http.Error(w, "login required", http.StatusForbidden)
			return
		}
		switch {
		case strings.Contains(r.URL.Path, "8080-txt"):
			w.Header().Set("Content-Disposition", `attachment; filename="tv.example_8080.txt"`)
			fmt.Fprint(w, "00:1A:79:00:00:01\r\n00:1A:79:00:00:02\r\n")
		case strings.Contains(r.URL.Path, "mix-mac"):
			w.Header().Set("Content-Disposition", `attachment; filename="Mix Mac.txt"`)
			fmt.Fprint(w, "http://other.example/c/\n00:1A:79:00:00:03\n")
		default:
			t.Errorf("attachment %s should not be read", r.URL.Path)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchXenForoAttachments(t *testing.T) {
	formDelay = 0
	forum := fakeXenForo(t)
	topic := forum.URL + "/threads/portals.9/page-3"

	page, err := Fetch(context.Background(), topic, nil)
	if err != nil || page.Files != 0 || page.Denied != 2 {
		t.Fatalf("visitor: err %v, %d files, %d denied", err, page.Files, page.Denied)
	}

	page, err = Fetch(context.Background(), topic, &Login{"moi", "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Portal{
		{"http://tv.example:8080/c/", "00:1A:79:00:00:01"},
		{"http://tv.example:8080/c/", "00:1A:79:00:00:02"},
		{"http://other.example/c/", "00:1A:79:00:00:03"},
	}
	if got := Find(page.Text, page.Host).Portals; page.Files != 2 || page.Denied != 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("member: %d files, %d denied, portals %+v", page.Files, page.Denied, got)
	}

	if _, err = Fetch(context.Background(), topic, &Login{"moi", "wrong"}); err == nil || !strings.Contains(err.Error(), "Incorrect password") {
		t.Errorf("wrong password: err = %v", err)
	}
}

// Walk follows the pages of a thread, as phpBB (rel="next") and XenForo
// (the "next" arrow) announce them, without leaving the server.
func TestWalkFollowsPages(t *testing.T) {
	pageDelay = 0
	mux := http.NewServeMux()
	mux.HandleFunc("/threads/x.1/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `un <link rel="prev" href="/threads/x.1/page-0" /> <a href="/threads/x.1/page-2" class="pageNav-jump pageNav-jump--next">Suivant</a>`)
	})
	mux.HandleFunc("/threads/x.1/page-2", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `deux <a rel='next' class="button" href='page-3?a=1&amp;b=2#top'>›</a>`)
	})
	mux.HandleFunc("/threads/x.1/page-3", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "a=1&b=2" {
			t.Errorf("page 3 asked with %q", r.URL.RawQuery)
		}
		fmt.Fprint(w, `trois <a rel="next" href="https://elsewhere.example/page-4">ailleurs</a> <link rel="next" href="/threads/x.1/page-4">`)
	})
	mux.HandleFunc("/threads/x.1/page-4", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `quatre <a rel="next" href="/threads/x.1/page-2">boucle</a>`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	walk := func(max int) (texts []string, last string) {
		t.Helper()
		err := Walk(context.Background(), srv.URL+"/threads/x.1/", nil, max, "", func(p Page) error {
			texts = append(texts, strings.Fields(p.Text)[0])
			last = p.URL
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if texts, last := walk(2); !reflect.DeepEqual(texts, []string{"un", "deux"}) || last != srv.URL+"/threads/x.1/page-2" {
		t.Errorf("two pages at most: %v, stopped on %s", texts, last)
	}
	// The thread loops back to a page already read: the walk ends.
	if texts, _ := walk(50); !reflect.DeepEqual(texts, []string{"un", "deux", "trois", "quatre"}) {
		t.Errorf("whole thread: %v", texts)
	}
	if page, err := Fetch(context.Background(), srv.URL+"/threads/x.1/page-4", nil); err != nil || page.Next != srv.URL+"/threads/x.1/page-2" {
		t.Errorf("Fetch: next %q, %v", page.Next, err)
	}
}

// A Cloudflare-protected site is read through FlareSolverr: the first page
// comes from the solver, and the clearance it returns lets the following
// pages be read directly.
func TestFetchViaSolver(t *testing.T) {
	pageDelay = 0
	var site *httptest.Server
	cleared := func(r *http.Request) bool {
		c, err := r.Cookie("cf_clearance")
		return err == nil && c.Value == "ok"
	}
	page := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("User-Agent") != "FlareBrowser/1.0" || !cleared(r) {
				w.Header().Set("Cf-Mitigated", "challenge")
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, "<html><body>Just a moment...</body></html>")
				return
			}
			fmt.Fprint(w, body)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/t", page(`un http://tv.example/a.m3u <a rel="next" href="/t2">›</a>`))
	mux.HandleFunc("/t2", page(`deux http://tv.example/b.m3u`))
	site = httptest.NewServer(mux)
	defer site.Close()

	solves := 0
	flare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Cmd string `json:"cmd"`
			URL string `json:"url"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		if in.Cmd != "request.get" {
			t.Errorf("FlareSolverr asked %q", in.Cmd)
		}
		solves++
		// The browser passed the challenge and saw the real page.
		cli := &http.Client{}
		req, _ := http.NewRequest("GET", in.URL, nil)
		req.Header.Set("User-Agent", "FlareBrowser/1.0")
		req.AddCookie(&http.Cookie{Name: "cf_clearance", Value: "ok"})
		resp, err := cli.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		out := map[string]any{"status": "ok", "message": "Challenge solved!", "solution": map[string]any{
			"url": in.URL, "status": 200, "userAgent": "FlareBrowser/1.0", "response": string(body),
			"cookies": []map[string]any{{"name": "cf_clearance", "value": "ok", "domain": "", "path": "/"}},
		}}
		json.NewEncoder(w).Encode(out)
	}))
	defer flare.Close()

	// Without a solver, the protected page cannot be read.
	if _, err := Fetch(context.Background(), site.URL+"/t", nil); err != ErrBotCheck {
		t.Fatalf("without solver: %v", err)
	}

	// With one, the first page is solved and the next is read directly.
	var texts []string
	err := Walk(context.Background(), site.URL+"/t", nil, 5, flare.URL, func(p Page) error {
		texts = append(texts, strings.Fields(p.Text)[0])
		return nil
	})
	if err != nil {
		t.Fatalf("via solver: %v", err)
	}
	if len(texts) != 2 || texts[0] != "un" || texts[1] != "deux" {
		t.Fatalf("pages read: %v", texts)
	}
	// Only the first page needed the solver; the second was read directly
	// with the clearance it returned.
	if solves != 1 {
		t.Fatalf("FlareSolverr called %d times, want 1", solves)
	}
}
