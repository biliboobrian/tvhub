package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A watched page is read again with the pages that follow it: what they
// give for the first time is added, once, and the next check starts from
// the last page read.
func TestScrapeWatch(t *testing.T) {
	srv, st := newTestServer(t)
	posts := map[string]string{} // page -> what it lists
	var site *httptest.Server
	site = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, ".m3u"):
			if strings.Contains(r.URL.Path, "dead") {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, "#EXTM3U\n#EXTINF:-1,TF1\nhttp://s.example"+r.URL.Path+".ts\n")
		case r.URL.Path == "/t/page-1":
			fmt.Fprint(w, posts["1"], ` <a rel="next" href="/t/page-2">›</a>`)
		case r.URL.Path == "/t/page-2":
			fmt.Fprint(w, posts["2"])
			if posts["3"] != "" {
				fmt.Fprint(w, ` <a rel="next" href="/t/page-3">›</a>`)
			}
		case r.URL.Path == "/t/page-3":
			fmt.Fprint(w, posts["3"])
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()
	list := func(names ...string) string {
		out := ""
		for _, n := range names {
			out += site.URL + "/" + n + ".m3u "
		}
		return out
	}
	posts["1"], posts["2"] = list("a", "b"), list("c", "dead")

	h := srv.Handler()
	call := func(method, path string, body any) (int, watchList) {
		t.Helper()
		buf, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(buf))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		var out watchList
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	playlists := func() int {
		t.Helper()
		ps, err := st.ListPlaylists()
		if err != nil {
			t.Fatal(err)
		}
		return len(ps)
	}
	page1 := site.URL + "/t/page-1"

	// The page was read by hand first: what it lists is left to the hand.
	if code, _ := call("POST", "/api/scrape", map[string]string{"url": page1}); code != http.StatusOK {
		t.Fatalf("scan: %d", code)
	}
	code, state := call("POST", "/api/scrape/watches", map[string]any{"url": page1, "login": map[string]string{"username": "moi", "password": "s3cret"}, "only_known": false})
	if code != http.StatusOK || len(state.Watches) != 1 || state.Watches[0].Username != "moi" || state.Hours != 24 {
		t.Fatalf("watch: %d %+v", code, state)
	}
	if raw, _ := json.Marshal(state); strings.Contains(string(raw), "s3cret") {
		t.Fatalf("the password of the forum is sent back: %s", raw)
	}
	if w, _ := st.GetWatch(state.Watches[0].ID); w.Password != "s3cret" {
		t.Fatalf("password not kept for the checks: %+v", w)
	}
	// Saved again without the account (this site has no login form): the
	// watch is the same one, and reads as a visitor.
	if code, state = call("POST", "/api/scrape/watches", map[string]any{"url": page1}); code != http.StatusOK || len(state.Watches) != 1 || state.Watches[0].Username != "" {
		t.Fatalf("watch again: %d %+v", code, state)
	}

	srv.checkWatches(context.Background())
	_, state = call("GET", "/api/scrape/watches", nil)
	w := state.Watches[0]
	if playlists() != 1 || w.LastPages != 2 || w.LastFound != 2 || w.LastAdded != 1 || w.LastError != "" || w.LastPage != site.URL+"/t/page-2" || w.LastCheck == 0 {
		t.Fatalf("first check: %d playlists, %+v", playlists(), w)
	}

	// Not due yet: nothing is read.
	posts["2"] += list("d")
	srv.checkWatches(context.Background())
	if playlists() != 1 {
		t.Fatalf("checked again before its day: %d playlists", playlists())
	}

	// Asked by hand: starts from the last page, finds the new post and the
	// new page, and does not try the dead playlist again.
	posts["3"] = list("e")
	if code, _ := call("POST", fmt.Sprintf("/api/scrape/watches/%d/check", w.ID), nil); code != http.StatusAccepted {
		t.Fatalf("check now: %d", code)
	}
	waitFor(t, func() bool {
		_, state = call("GET", "/api/scrape/watches", nil)
		return state.Running == 0 && state.Watches[0].AddedTotal == 3
	})
	w = state.Watches[0]
	if playlists() != 3 || w.LastPages != 2 || w.LastFound != 2 || w.LastAdded != 2 || w.LastPage != site.URL+"/t/page-3" {
		t.Fatalf("second check: %d playlists, %+v", playlists(), w)
	}

	if code, state = call("DELETE", fmt.Sprintf("/api/scrape/watches/%d", w.ID), nil); code != http.StatusOK || len(state.Watches) != 0 {
		t.Fatalf("delete: %d %+v", code, state)
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still waiting after 10 s")
		}
	}
}
