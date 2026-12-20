package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tvhub/internal/config"
	"tvhub/internal/epg"
	"tvhub/internal/stalker"
	"tvhub/internal/store"
	"tvhub/internal/stream"
)

func newTestServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	mgr := stream.NewManager(func(context.Context, stream.Source) (io.ReadCloser, error) {
		return nil, errors.New("not played in this test")
	}, stream.Options{})
	links := stalker.NewResolver(func(int64) (string, string, error) { return "", "", errors.New("none") })
	return New(config.Config{}, st, mgr, links, nil), st
}

func TestProgrammeImages(t *testing.T) {
	asked := 0
	catalogue := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		switch r.URL.Query().Get("q") {
		case "Kaeloo":
			w.Write([]byte(`[{"show":{"name":"Kaeloo et ses amis","image":{"original":"https://img/wrong.jpg"}}},
				{"show":{"name":"KAELOO","image":{"medium":"https://img/k-m.jpg","original":"https://img/kaeloo.jpg"}}}]`))
		default:
			w.Write([]byte(`[{"show":{"name":"Autre chose","image":{"original":"https://img/other.jpg"}}}]`))
		}
	}))
	defer catalogue.Close()

	srv, st := newTestServer(t)
	srv.imageSearch = catalogue.URL + "/?q="

	for _, tvg := range []string{"A.fr", "B.fr"} {
		if _, err := st.CreateChannel(store.Channel{Name: tvg, TvgID: tvg, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Unix()
	srcA, _, _ := st.AddEPGSource("a", "http://a", 0)
	srcB, _, _ := st.AddEPGSource("b", "http://b", 0)
	wanted := map[string]bool{"a.fr": true, "b.fr": true}
	if err := st.ReplaceEPGProgrammes(srcA.ID, []epg.Programme{
		{Channel: "A.fr", Start: now, Stop: now + 600, Title: "Les Carnets de Julie", Category: "Magazine culinaire"},
		{Channel: "A.fr", Start: now + 600, Stop: now + 1200, Title: "Kaeloo", Category: "Série d'animation"},
		{Channel: "A.fr", Start: now + 1200, Stop: now + 1800, Title: "Inconnu au bataillon", Category: "Série"},
		{Channel: "A.fr", Start: now + 1800, Stop: now + 2400, Title: "Journal", Category: "Journal"},
		{Channel: "A.fr", Start: now + 2400, Stop: now + 3000, Title: "Carlos", Category: "Film policier"},
	}, wanted); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceEPGProgrammes(srcB.ID, []epg.Programme{
		{Channel: "B.fr", Start: now, Stop: now + 600, Title: "Les carnets de Julie", Icon: "https://img/julie.jpg"},
	}, wanted); err != nil {
		t.Fatal(err)
	}

	srv.findImages(context.Background())
	if asked != 2 { // Kaeloo and the unknown one; not the news, not the film, not the title another guide illustrates
		t.Fatalf("%d titles were looked up, want 2", asked)
	}
	srv.findImages(context.Background())
	if asked != 2 {
		t.Fatalf("titles were looked up again (%d requests)", asked)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/epg.xml", nil))
	body := rec.Body.String()
	for title, icon := range map[string]string{
		"Les Carnets de Julie": "https://img/julie.jpg",
		"Kaeloo":               "https://img/kaeloo.jpg",
	} {
		line := lineWith(body, "<title>"+title+"</title>")
		if !strings.Contains(line, `<icon src="`+icon+`"/>`) {
			t.Errorf("%s: image %s missing in %q", title, icon, line)
		}
	}
	for _, title := range []string{"Inconnu au bataillon", "Journal"} {
		if line := lineWith(body, "<title>"+title+"</title>"); line == "" || strings.Contains(line, "<icon") {
			t.Errorf("%s: unexpected line %q", title, line)
		}
	}
}

func lineWith(body, part string) string {
	for _, l := range strings.Split(body, "\n") {
		if strings.Contains(l, part) {
			return l
		}
	}
	return ""
}
