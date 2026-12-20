package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
