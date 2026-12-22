package journal

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Events reach the sink in order, whatever recorded them: the package, the
// standard logger or a handler that panicked.
func TestJournal(t *testing.T) {
	var printed bytes.Buffer
	out = &printed
	var (
		mu  sync.Mutex
		got []Event
	)
	Infof("avant %d", 1) // recorded before the sink exists
	Start(func(batch []Event) error {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, batch...)
		return nil
	})
	Add(Event{Level: Warn, Kind: Stream, Channel: "France 2", Message: "tampon vide"})
	Errorf("guide: %v", errors.New("boom"))
	log.New(LogWriter(), "", log.LstdFlags).Print("http: panic serving 1.2.3.4: oups\nligne de pile")

	h := Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("aïe") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/x", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("a handler that panics answered %d", rec.Code)
	}
	Flush()

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 5 {
		t.Fatalf("%d events: %+v", len(got), got)
	}
	if e := got[0]; e.Message != "avant 1" || e.Level != Info || e.Kind != System || e.At == 0 {
		t.Errorf("event recorded before Start: %+v", e)
	}
	if e := got[1]; e.Channel != "France 2" || e.Level != Warn || e.Kind != Stream {
		t.Errorf("stream event: %+v", e)
	}
	if e := got[2]; e.Level != Error || e.Message != "guide: boom" || !strings.HasPrefix(e.Detail, "tvhub/internal/journal.TestJournal\n") {
		t.Errorf("error without the stack of its caller: %+v", e)
	}
	if e := got[3]; e.Level != Error || e.Message != "http: panic serving 1.2.3.4: oups" || e.Detail != "ligne de pile" {
		t.Errorf("line of the standard logger: %+v", e)
	}
	if e := got[4]; e.Level != Error || e.Message != "panique dans GET /api/x : aïe" || !strings.Contains(e.Detail, "TestJournal") {
		t.Errorf("panic: %+v", e)
	}
	if s := printed.String(); !strings.Contains(s, `WARN "France 2": tampon vide`) || !strings.Contains(s, "ligne de pile") {
		t.Errorf("printed:\n%s", s)
	}
}
