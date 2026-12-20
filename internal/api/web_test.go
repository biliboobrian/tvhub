package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The screens of the interface have their own addresses: the server answers
// them all with the page of the interface, and keeps its 404 for files.
func TestWebAddresses(t *testing.T) {
	srv, _ := newTestServer(t)
	dir := t.TempDir()
	srv.cfg.WebDir = dir
	os.Mkdir(filepath.Join(dir, "assets"), 0o755)
	os.WriteFile(filepath.Join(dir, "index.html"), []byte("<title>tvhub</title>"), 0o644)
	os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log(1)"), 0o644)
	h := srv.Handler()

	for path, want := range map[string]struct {
		status int
		body   string
	}{
		"/":                     {http.StatusOK, "<title>tvhub</title>"},
		"/chaines":              {http.StatusOK, "<title>tvhub</title>"},
		"/chaines/12":           {http.StatusOK, "<title>tvhub</title>"},
		"/playlists/3/modifier": {http.StatusOK, "<title>tvhub</title>"},
		"/assets":               {http.StatusOK, "<title>tvhub</title>"},
		"/assets/app.js":        {http.StatusOK, "console.log(1)"},
		"/assets/missing.js":    {http.StatusNotFound, ""},
		"/api/unknown":          {http.StatusNotFound, "route inconnue"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want.status || !strings.Contains(rec.Body.String(), want.body) {
			t.Errorf("GET %s = %d %q, want %d containing %q", path, rec.Code, rec.Body.String(), want.status, want.body)
		}
	}
}
