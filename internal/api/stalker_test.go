package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"tvhub/internal/config"
	"tvhub/internal/stalker"
	"tvhub/internal/store"
	"tvhub/internal/stream"
)

// fakePortal answers like a Stalker portal with two channels; renamed makes
// the first one change name, as after an update on the provider's side.
func fakePortal(renamed *bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/portal.php" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Query().Get("action") {
		case "handshake":
			fmt.Fprint(w, `{"js":{"token":"t"}}`)
		case "get_genres":
			fmt.Fprint(w, `{"js":[{"id":"1","title":"Sport"}]}`)
		case "get_all_channels":
			name := "Sport 1"
			if *renamed {
				name = "Sport 1 HD"
			}
			fmt.Fprintf(w, `{"js":{"data":[{"id":"10","name":%q,"cmd":"ffmpeg http://localhost/ch/10_","tv_genre_id":"1","xmltv_id":"sport1.fr"},
				{"id":"11","name":"Infos","cmd":"ffmpeg http://localhost/ch/11_","tv_genre_id":"1"}]}}`, name)
		case "create_link":
			fmt.Fprint(w, `{"js":{"cmd":"ffmpeg http://cdn.example/live/10.ts?play_token=abc"}}`)
		default:
			fmt.Fprint(w, `{"js":{}}`)
		}
	})
}

func TestStalkerPlaylist(t *testing.T) {
	renamed := false
	portal := httptest.NewServer(fakePortal(&renamed))
	defer portal.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	links := stalker.NewResolver(func(id int64) (string, string, error) {
		p, err := st.GetPlaylist(id)
		return p.URL, p.MAC, err
	})
	mgr := stream.NewManager(func(context.Context, stream.Source) (io.ReadCloser, error) {
		return nil, errors.New("not played in this test")
	}, stream.Options{})
	api := httptest.NewServer(New(config.Config{}, st, mgr, links, nil).Handler())
	defer api.Close()

	call := func(method, path, body string, out any) int {
		t.Helper()
		req, _ := http.NewRequest(method, api.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if out != nil {
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatalf("%s %s: %v: %s", method, path, err, raw)
			}
		}
		return resp.StatusCode
	}

	if code := call("POST", "/api/playlists", `{"kind":"stalker","name":"P","url":"`+portal.URL+`/c/","mac":"bad"}`, nil); code != http.StatusBadRequest {
		t.Fatalf("invalid MAC: HTTP %d", code)
	}

	var p store.Playlist
	body := `{"kind":"stalker","name":"Portail","url":"` + portal.URL + `/c/","mac":"00-1a-79-00-00-01","refresh_hours":6}`
	if code := call("POST", "/api/playlists", body, &p); code != http.StatusCreated {
		t.Fatalf("create: HTTP %d", code)
	}
	if p.Kind != store.KindStalker || p.MAC != "00:1A:79:00:00:01" || p.EntryCount != 2 || p.RefreshHours != 6 {
		t.Fatalf("playlist: %+v", p)
	}

	var list struct {
		Items []store.Entry `json:"items"`
	}
	entries := func() []store.Entry {
		t.Helper()
		if code := call("GET", fmt.Sprintf("/api/playlists/%d/entries", p.ID), "", &list); code != http.StatusOK {
			t.Fatalf("entries: HTTP %d", code)
		}
		return list.Items
	}
	es := entries()
	if len(es) != 2 || es[0].Name != "Sport 1" || es[0].Group != "Sport" || es[0].TvgID != "sport1.fr" {
		t.Fatalf("entries: %+v", es)
	}
	if id, cmd, ok := stalker.Parse(es[0].URL); !ok || id != p.ID || cmd != "ffmpeg http://localhost/ch/10_" {
		t.Fatalf("entry URL: %q", es[0].URL)
	}
	link, err := links.Resolve(context.Background(), es[0].URL)
	if err != nil || link != "http://cdn.example/live/10.ts?play_token=abc" {
		t.Fatalf("resolve: %q, %v", link, err)
	}

	// A channel made from the portal keeps its source across a refresh.
	var imported struct {
		IDs []int64 `json:"channel_ids"`
	}
	importBody := fmt.Sprintf(`{"mode":"separate","entry_ids":[%d]}`, es[0].ID)
	if code := call("POST", "/api/channels/import", importBody, nil); code != http.StatusConflict {
		t.Fatalf("import of an untested stream: HTTP %d", code)
	}
	stored, err := st.GetEntry(es[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveTest(stored, "good", 90, []byte(`{"ok":true,"verdict":"good","score":90}`)); err != nil {
		t.Fatal(err)
	}
	if code := call("POST", "/api/channels/import", importBody, &imported); code != http.StatusOK || len(imported.IDs) != 1 {
		t.Fatalf("import: HTTP %d, %+v", code, imported)
	}
	renamed = true
	if code := call("POST", fmt.Sprintf("/api/playlists/%d/refresh", p.ID), "", &p); code != http.StatusOK {
		t.Fatalf("refresh: HTTP %d", code)
	}
	if es = entries(); len(es) != 2 || es[0].Name != "Sport 1 HD" {
		t.Fatalf("entries after refresh: %+v", es)
	}
	c, err := st.GetChannel(imported.IDs[0])
	if err != nil || len(c.Sources) != 1 || c.Sources[0].URL != es[0].URL || c.Sources[0].PlaylistID != p.ID {
		t.Fatalf("channel after refresh: %+v, %v", c, err)
	}

	// The MAC can be changed; the kind cannot.
	body = `{"kind":"m3u","name":"Portail","url":"` + portal.URL + `/c/","mac":"00:1A:79:00:00:02"}`
	if code := call("PUT", fmt.Sprintf("/api/playlists/%d", p.ID), body, &p); code != http.StatusOK || p.Kind != store.KindStalker || p.MAC != "00:1A:79:00:00:02" {
		t.Fatalf("update: HTTP %d, %+v", code, p)
	}
}
