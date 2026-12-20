package m3u

import (
	"strings"
	"testing"
)

const sample = "\ufeff#EXTM3U x-tvg-url=\"http://epg\"\r\n" +
	"#EXTINF:-1 tvg-id=\"tf1.fr\" tvg-logo=\"http://l/tf1.png\" group-title=\"France, TNT\",TF1 HD\r\n" +
	"#EXTVLCOPT:http-user-agent=MyAgent/1.0\r\n" +
	"http://host/tf1.ts\r\n" +
	"#EXTINF:-1,France 2\n" +
	"#EXTGRP:Public\n" +
	"http://host/f2.m3u8|User-Agent=Kodi&Referer=x\n" +
	"#EXTINF:-1,France 2\n" +
	"http://host/f2-backup.ts\n" +
	"http://host/raw.ts\n"

func TestParse(t *testing.T) {
	es, err := Parse(strings.NewReader(sample))
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 4 {
		t.Fatalf("got %d entries, want 4", len(es))
	}
	a := es[0]
	if a.Name != "TF1 HD" || a.TvgID != "tf1.fr" || a.Logo != "http://l/tf1.png" ||
		a.Group != "France, TNT" || a.URL != "http://host/tf1.ts" || a.UserAgent != "MyAgent/1.0" {
		t.Errorf("entry 0: %+v", a)
	}
	b := es[1]
	if b.Name != "France 2" || b.Group != "Public" || b.URL != "http://host/f2.m3u8" || b.UserAgent != "Kodi" {
		t.Errorf("entry 1: %+v", b)
	}
	if es[1].Key == es[2].Key {
		t.Errorf("duplicate names must get distinct keys: %q", es[1].Key)
	}
	if es[2].UserAgent != "" {
		t.Errorf("user agent leaked to the next entry")
	}
	if es[3].Name != "http://host/raw.ts" {
		t.Errorf("entry 3: %+v", es[3])
	}
}

func TestParseEmpty(t *testing.T) {
	if _, err := Parse(strings.NewReader("#EXTM3U\n")); err == nil {
		t.Fatal("expected an error for an empty playlist")
	}
}

func TestGuides(t *testing.T) {
	_, guides, err := ParseWithGuides(strings.NewReader("#EXTM3U url-tvg=\"http://a/epg.xml, http://b/epg.xml.gz\" x-tvg-url=\"http://a/epg.xml\"\nhttp://h/1.ts\n"))
	if err != nil || len(guides) != 2 || guides[1] != "http://b/epg.xml.gz" {
		t.Fatalf("guides: %v (%v)", guides, err)
	}
}

func TestIsVOD(t *testing.T) {
	for url, want := range map[string]bool{
		"http://p.example:8080/user/pass/123":         false,
		"http://p.example:8080/live/user/pass/123.ts": false,
		"http://p.example/live/123.m3u8?token=a.mp4":  false,
		"http://p.example:8080/movie/user/pass/9.mkv": true,
		"http://p.example:8080/series/user/pass/9":    true,
		"https://cdn.example/films/Titre.MP4?x=1":     true,
		"stalker://3/ffmpeg http://localhost/ch/12":   false,
		"http://movie.mp4":                            false,
	} {
		if got := IsVOD(url); got != want {
			t.Errorf("IsVOD(%q) = %v, want %v", url, got, want)
		}
	}
}
