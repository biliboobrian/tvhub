package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

// The import of the Scraper tab runs on the server: its state is read
// again at any time, by a tab that was closed in between.
func TestScrapeImport(t *testing.T) {
	srv, st := newTestServer(t)
	lists := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok.m3u" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, "#EXTM3U\n#EXTINF:-1,TF1\nhttp://s.example/1.ts\n#EXTINF:-1,M6\nhttp://s.example/2.ts\n")
	}))
	defer lists.Close()
	h := srv.Handler()
	call := func(method, path string, body any) (int, scrapeSession) {
		buf, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(buf))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		var out scrapeSession
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	code, state := call("POST", "/api/scrape", map[string]string{"text": lists.URL + "/ok.m3u et " + lists.URL + "/dead.m3u"})
	if code != http.StatusOK || len(state.Rows) != 2 || !state.Scanned {
		t.Fatalf("scan: %d %+v", code, state)
	}
	if code, _ := call("POST", "/api/scrape/import", map[string]any{"keys": []string{state.Rows[0].Key, state.Rows[1].Key}}); code != http.StatusAccepted {
		t.Fatalf("import: %d", code)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, state = call("GET", "/api/scrape", nil); !state.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("import still running")
		}
	}
	ok, dead := state.Rows[0], state.Rows[1]
	if ok.State != "done" || ok.Streams != 2 || ok.PlaylistID == 0 || dead.State != "failed" || dead.Message == "" || state.Done != 2 || state.Total != 2 {
		t.Errorf("after import: %+v", state)
	}
	if list, _ := st.ListPlaylists(); len(list) != 1 {
		t.Errorf("%d playlists, want 1", len(list))
	}
	// Read again, the page knows what was added.
	if _, state = call("POST", "/api/scrape", map[string]string{"text": lists.URL + "/ok.m3u"}); len(state.Rows) != 1 || !state.Rows[0].Known {
		t.Errorf("second scan: %+v", state)
	}
}

// A server that fails once is banned for the rest of the import: what
// else it hosts is skipped, the other servers go on.
func TestScrapeImportBansServer(t *testing.T) {
	srv, st := newTestServer(t)
	asked := 0
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer down.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "#EXTM3U\n#EXTINF:-1,TF1\nhttp://s.example/1.ts\n")
	}))
	defer up.Close()
	h := srv.Handler()
	call := func(method, path string, body any) scrapeSession {
		buf, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewReader(buf))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(rec, req)
		var out scrapeSession
		json.Unmarshal(rec.Body.Bytes(), &out)
		return out
	}
	// A server that refuses an account (403) is not banned: the next
	// account is tried.
	refused := 0
	strict := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refused++
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer strict.Close()
	state := call("POST", "/api/scrape", map[string]string{"text": down.URL + "/a.m3u " + down.URL + "/b.m3u " + up.URL + "/ok.m3u " + down.URL + "/c.m3u " +
		strict.URL + "/get.php?username=a&password=b " + strict.URL + "/get.php?username=c&password=d"})
	keys := []string{}
	for _, r := range state.Rows {
		keys = append(keys, r.Key)
	}
	call("POST", "/api/scrape/import", map[string]any{"keys": keys})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if state = call("GET", "/api/scrape", nil); !state.Running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("import still running")
		}
	}
	got := []string{}
	for _, r := range state.Rows {
		got = append(got, r.State)
	}
	if want := []string{"failed", "skipped", "done", "skipped", "failed", "failed"}; !slices.Equal(got, want) || asked != 1 || refused != 2 || state.Done != 6 {
		t.Errorf("states %v (want %v), %d requests to the dead server, done %d", got, want, asked, state.Done)
	}
	if len(state.Banned) != 1 || "http://"+state.Banned[0] != down.URL {
		t.Errorf("banned %v, want the server of %s", state.Banned, down.URL)
	}
	if list, _ := st.ListPlaylists(); len(list) != 1 {
		t.Errorf("%d playlists, want 1", len(list))
	}
}
