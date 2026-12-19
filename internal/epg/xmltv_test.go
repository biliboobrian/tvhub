package epg

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

const sample = `<?xml version="1.0" encoding="ISO-8859-1"?>
<tv>
  <channel id="TF1.fr"><display-name>TF1</display-name><icon src="http://l/tf1.png"/></channel>
  <channel id="France2.fr"><display-name>France 2</display-name></channel>
  <programme start="20261218200000 +0100" stop="20261218210000 +0100" channel="TF1.fr">
    <title lang="fr">Le journal</title><desc>Infos du soir &amp; m` + "\xe9" + `t` + "\xe9" + `o</desc><category>Info</category>
    <icon src="http://img/journal.jpg"/><episode-num system="xmltv_ns">2.6.</episode-num><date>20240105</date>
  </programme>
  <programme start="20261218210000 +0100" stop="20261218223000 +0100" channel="France2.fr"><title>Film</title></programme>
</tv>`

func TestParse(t *testing.T) {
	var chans []Channel
	var progs []Programme
	h := Handler{
		Channel:   func(c Channel) { chans = append(chans, c) },
		Want:      func(id string, _, _ int64) bool { return id == "TF1.fr" },
		Programme: func(p Programme) { progs = append(progs, p) },
	}
	// Same document, plain then gzipped.
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	w.Write([]byte(sample))
	w.Close()
	for _, input := range [][]byte{[]byte(sample), gz.Bytes()} {
		chans, progs = nil, nil
		if err := Parse(bytes.NewReader(input), h); err != nil {
			t.Fatal(err)
		}
		if len(chans) != 2 || chans[0].ID != "TF1.fr" || chans[0].Icon != "http://l/tf1.png" || chans[1].Names[0] != "France 2" {
			t.Fatalf("channels: %+v", chans)
		}
		if len(progs) != 1 {
			t.Fatalf("got %d programmes, want 1 (the other channel is not wanted)", len(progs))
		}
		p := progs[0]
		if p.Title != "Le journal" || p.Desc != "Infos du soir & météo" || p.Category != "Info" || p.Stop-p.Start != 3600 {
			t.Fatalf("programme: %+v", p)
		}
		if p.Icon != "http://img/journal.jpg" || p.Season != 3 || p.Episode != 7 || p.Year != 2024 {
			t.Fatalf("programme details: %+v", p)
		}
		if FormatTime(p.Start) != "20261218190000 +0000" {
			t.Fatalf("start: %s", FormatTime(p.Start))
		}
	}
}

func TestParseRejectsOtherDocuments(t *testing.T) {
	if err := Parse(strings.NewReader("<html><body>404</body></html>"), Handler{}); err == nil {
		t.Fatal("an HTML page was accepted as a guide")
	}
}

func TestNormalize(t *testing.T) {
	same := [][2]string{
		{"FR: TF1 FHD", "TF1"},
		{"France 2 HD", "france 2"},
		{"Canal+ Sport", "CANAL PLUS SPORT"},
		{"Arte (backup)", "ARTE"},
		{"|FR| M6 4K", "M6"},
		{"Téva", "TEVA HD"},
	}
	for _, pair := range same {
		if a, b := Normalize(pair[0]), Normalize(pair[1]); a != b || a == "" {
			t.Errorf("%q -> %q, %q -> %q", pair[0], a, pair[1], b)
		}
	}
	if Normalize("Canal+") == Normalize("Canal") || Normalize("France 2") == Normalize("France 3") {
		t.Error("distinct channels were merged")
	}
}
