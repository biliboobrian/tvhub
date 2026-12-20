package scrape

import (
	"reflect"
	"testing"
)

func TestFind(t *testing.T) {
	page := `<html><body>
<a href="https://blog.example/">Accueil</a> <a href="https://blog.example/c/">Catégories</a>
<p>M3U : <a href="http://tv.one:8080/get.php?username=bob&amp;password=secret&amp;type=m3u_plus">lien</a>.</p>
<p>http://tv.one:8080/get.php?username=bob&password=secret&type=m3u_plus</p>
<p>Liste libre : https://lists.example/fr.m3u, et un flux seul https://cdn.example/live/tf1.m3u8</p>
<p>API http://tv.two/player_api.php?username=al&password=p%40ss</p>
<script>var u = "http:\/\/tv.three\/get.php?username=x\u0026password=y";</script>
<pre>
Portal : http://portal.one:8080/c/
MAC : 00:1A:79:AA:BB:01 (expire 2027)
MAC : 00-1a-79-aa-bb-02
http://portal.two/stalker_portal/c/?foo=1
00:1A:79:CC:DD:03
00:1A:79:CC:DD:03
</pre></body></html>`
	got := Find(page, "blog.example")
	want := Result{
		M3U: []string{
			"http://tv.one:8080/get.php?username=bob&password=secret&type=m3u_plus",
			"https://lists.example/fr.m3u",
			"http://tv.two/get.php?username=al&password=p%40ss&type=m3u_plus&output=ts",
			"http://tv.three/get.php?username=x&password=y",
		},
		Portals: []Portal{
			{"http://portal.one:8080/c/", "00:1A:79:AA:BB:01"},
			{"http://portal.one:8080/c/", "00:1A:79:AA:BB:02"},
			{"http://portal.two/stalker_portal/c/", "00:1A:79:CC:DD:03"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Find:\n got %+v\nwant %+v", got, want)
	}
}

// A MAC address written before its portal still goes to it.
func TestFindMACFirst(t *testing.T) {
	got := Find("00:1A:79:00:00:01 → http://p.example:80/c", "")
	want := []Portal{{"http://p.example:80/c", "00:1A:79:00:00:01"}}
	if !reflect.DeepEqual(got.Portals, want) {
		t.Errorf("got %+v, want %+v", got.Portals, want)
	}
}

func TestFindNothing(t *testing.T) {
	got := Find("<p>Rien ici, voir https://example.org/page.html</p>", "example.org")
	if len(got.M3U) != 0 || len(got.Portals) != 0 || got.M3U == nil || got.Portals == nil {
		t.Errorf("got %+v, want two empty lists", got)
	}
}
