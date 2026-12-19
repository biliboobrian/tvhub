package stalker

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// portal is a minimal fake Stalker portal served at /portal.php.
type portal struct {
	handshakes atomic.Int32
	token      atomic.Value // currently valid token
	paged      bool         // get_all_channels answers nothing: clients must page
}

func (p *portal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/portal.php" {
		http.NotFound(w, r)
		return
	}
	if !strings.Contains(r.Header.Get("Cookie"), "mac=00%3A1A%3A79%3A00%3A00%3A01") {
		http.Error(w, "no mac", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	action := q.Get("action")
	if action == "handshake" {
		tok := fmt.Sprintf("tok%d", p.handshakes.Add(1))
		p.token.Store(tok)
		fmt.Fprintf(w, `{"js":{"token":"%s"}}`, tok)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+p.token.Load().(string) {
		fmt.Fprint(w, `{"js":[]}`)
		return
	}
	switch action {
	case "get_profile":
		fmt.Fprint(w, `{"js":{"id":1}}`)
	case "get_genres":
		fmt.Fprint(w, `{"js":[{"id":"*","title":"All"},{"id":"3","title":"Sport"},{"id":4,"title":"Infos"}]}`)
	case "get_all_channels":
		if p.paged {
			fmt.Fprint(w, `{"js":{"total_items":0,"data":[]}}`)
			return
		}
		fmt.Fprint(w, `{"js":{"total_items":"2","data":[
			{"id":"10","name":"Sport 1","number":"1","cmd":"ffmpeg http://localhost/ch/10_","logo":"/logos/s1.png","tv_genre_id":"3","xmltv_id":"sport1.fr"},
			{"id":11,"name":"Infos","number":2,"cmd":"ffmpeg http://localhost/ch/11_","logo":"","tv_genre_id":4,"xmltv_id":null}]}}`)
	case "get_ordered_list":
		if q.Get("genre") == "3" && q.Get("p") == "1" {
			fmt.Fprint(w, `{"js":{"total_items":1,"max_page_items":14,"data":[{"id":"10","name":"Sport 1","cmd":"ffmpeg http://localhost/ch/10_"}]}}`)
			return
		}
		fmt.Fprint(w, `{"js":{"total_items":0,"data":[]}}`)
	case "create_link":
		if q.Get("cmd") != "ffmpeg http://localhost/ch/10_" {
			fmt.Fprint(w, `{"js":{"cmd":""}}`)
			return
		}
		fmt.Fprint(w, `{"js":{"id":"10","cmd":"ffmpeg http://cdn.example/play/live.php?mac=x&stream=&extension=ts&play_token=abc"}}`)
	default:
		fmt.Fprint(w, `{"js":[]}`)
	}
}

func TestChannelsAndLink(t *testing.T) {
	p := &portal{}
	srv := httptest.NewServer(p)
	defer srv.Close()

	c := New(srv.URL+"/c/", "00:1A:79:00:00:01")
	chans, err := c.Channels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(chans) != 2 {
		t.Fatalf("got %d channels, want 2", len(chans))
	}
	if got := chans[0]; got.ID != "10" || got.Name != "Sport 1" || got.Genre != "Sport" || got.XMLTVID != "sport1.fr" || got.Logo != srv.URL+"/logos/s1.png" || got.Number != 1 {
		t.Errorf("first channel: %+v", got)
	}
	if got := chans[1]; got.ID != "11" || got.Genre != "Infos" || got.Number != 2 {
		t.Errorf("second channel: %+v", got)
	}

	link, err := c.Link(context.Background(), chans[0].Cmd)
	if err != nil {
		t.Fatal(err)
	}
	if want := "http://cdn.example/play/live.php?mac=x&stream=10&extension=ts&play_token=abc"; link != want {
		t.Errorf("link = %q, want %q", link, want)
	}

	// The session expires: the client signs in again by itself.
	before := p.handshakes.Load()
	p.token.Store("expired-elsewhere")
	if _, err := c.Link(context.Background(), chans[0].Cmd); err != nil {
		t.Fatalf("after expiry: %v", err)
	}
	if p.handshakes.Load() != before+1 {
		t.Errorf("handshakes = %d, want %d", p.handshakes.Load(), before+1)
	}

	if _, err := c.Link(context.Background(), chans[1].Cmd); err == nil {
		t.Error("a refused link must be an error")
	}
}

func TestChannelsPaged(t *testing.T) {
	srv := httptest.NewServer(&portal{paged: true})
	defer srv.Close()
	chans, err := New(srv.URL, "00:1A:79:00:00:01").Channels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(chans) != 1 || chans[0].Genre != "Sport" {
		t.Fatalf("channels: %+v", chans)
	}
}

func TestWrongMAC(t *testing.T) {
	srv := httptest.NewServer(&portal{})
	defer srv.Close()
	if _, err := New(srv.URL, "00:1A:79:00:00:02").Channels(context.Background()); err == nil {
		t.Fatal("expected an error")
	}
}

func TestNormalizeMAC(t *testing.T) {
	for in, want := range map[string]string{
		"00:1a:79:ab:cd:ef":  "00:1A:79:AB:CD:EF",
		" 00-1A-79-AB-CD-EF": "00:1A:79:AB:CD:EF",
		"001a79abcdef":       "00:1A:79:AB:CD:EF",
		"00:1A:79":           "",
		"zz:1A:79:AB:CD:EF":  "",
	} {
		got, err := NormalizeMAC(in)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("NormalizeMAC(%q) = %q, %v", in, got, err)
		}
	}
}

func TestPseudoURL(t *testing.T) {
	raw := URL(12, "ffmpeg http://localhost/ch/10_")
	id, cmd, ok := Parse(raw)
	if !ok || id != 12 || cmd != "ffmpeg http://localhost/ch/10_" {
		t.Errorf("Parse(%q) = %d, %q, %v", raw, id, cmd, ok)
	}
	if _, _, ok := Parse("http://example.com/a.ts"); ok {
		t.Error("an http URL is not a pseudo URL")
	}
}

func TestResolver(t *testing.T) {
	srv := httptest.NewServer(&portal{})
	defer srv.Close()
	r := NewResolver(func(id int64) (string, string, error) {
		if id != 7 {
			return "", "", fmt.Errorf("unknown")
		}
		return srv.URL, "00:1A:79:00:00:01", nil
	})
	if got, err := r.Resolve(context.Background(), "http://example.com/a.ts"); err != nil || got != "http://example.com/a.ts" {
		t.Errorf("plain URL: %q, %v", got, err)
	}
	got, err := r.Resolve(context.Background(), URL(7, "ffmpeg http://localhost/ch/10_"))
	if err != nil || !strings.Contains(got, "stream=10") {
		t.Errorf("resolved: %q, %v", got, err)
	}
	if _, err := r.Resolve(context.Background(), URL(8, "ffmpeg http://localhost/ch/10_")); err == nil {
		t.Error("a deleted portal must be an error")
	}
}
