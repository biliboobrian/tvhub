package scrape

import (
	"context"
	"fmt"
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
