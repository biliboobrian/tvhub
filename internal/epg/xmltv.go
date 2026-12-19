// Package epg reads XMLTV programme guides.
package epg

import (
	"bufio"
	"compress/gzip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Channel is a channel declared by a guide.
type Channel struct {
	ID    string
	Names []string
	Icon  string
}

// Programme is one broadcast. Times are Unix seconds.
type Programme struct {
	Channel  string
	Start    int64
	Stop     int64
	Title    string
	SubTitle string
	Desc     string
	Category string
	Icon     string
	Season   int // counted from 1, 0 when unknown
	Episode  int // counted from 1, 0 when unknown
	Year     int
}

type xmlChannel struct {
	ID    string   `xml:"id,attr"`
	Names []string `xml:"display-name"`
	Icon  struct {
		Src string `xml:"src,attr"`
	} `xml:"icon"`
}

type xmlProgramme struct {
	Titles     []string `xml:"title"`
	SubTitles  []string `xml:"sub-title"`
	Descs      []string `xml:"desc"`
	Categories []string `xml:"category"`
	Date       string   `xml:"date"`
	Icons      []struct {
		Src string `xml:"src,attr"`
	} `xml:"icon"`
	Episodes []struct {
		System string `xml:"system,attr"`
		Value  string `xml:",chardata"`
	} `xml:"episode-num"`
}

// Handler receives the content of a guide while it is read. Any field may be
// nil. Want is asked before a programme is decoded, which makes skipping the
// (many) programmes of unwanted channels cheap.
type Handler struct {
	Channel   func(Channel)
	Want      func(channelID string, start, stop int64) bool
	Programme func(Programme)
}

// Parse reads an XMLTV document, gzip-compressed or not.
func Parse(r io.Reader, h Handler) error {
	br := bufio.NewReaderSize(r, 256*1024)
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return err
		}
		defer gz.Close()
		return parse(gz, h)
	}
	return parse(br, h)
}

func parse(r io.Reader, h Handler) error {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.CharsetReader = charsetReader
	seen := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if seen { // truncated or slightly broken file: keep what was read
				break
			}
			return fmt.Errorf("XMLTV illisible: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "tv":
			seen = true
		case "channel":
			var c xmlChannel
			if err := dec.DecodeElement(&c, &se); err != nil {
				continue
			}
			if id := strings.TrimSpace(c.ID); id != "" && h.Channel != nil {
				h.Channel(Channel{ID: id, Names: c.Names, Icon: c.Icon.Src})
			}
		case "programme":
			p := Programme{}
			for _, a := range se.Attr {
				switch a.Name.Local {
				case "channel":
					p.Channel = strings.TrimSpace(a.Value)
				case "start":
					p.Start = parseTime(a.Value)
				case "stop":
					p.Stop = parseTime(a.Value)
				}
			}
			if p.Stop <= p.Start {
				p.Stop = p.Start + 1800
			}
			if p.Channel == "" || p.Start == 0 || h.Programme == nil ||
				(h.Want != nil && !h.Want(p.Channel, p.Start, p.Stop)) {
				dec.Skip()
				continue
			}
			var x xmlProgramme
			if err := dec.DecodeElement(&x, &se); err != nil {
				continue
			}
			p.Title, p.SubTitle, p.Desc = first(x.Titles), first(x.SubTitles), first(x.Descs)
			p.Category = first(x.Categories)
			for _, ic := range x.Icons {
				if src := strings.TrimSpace(ic.Src); strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
					p.Icon = src
					break
				}
			}
			for _, e := range x.Episodes {
				season, episode := ParseEpisode(e.System, e.Value)
				if p.Season == 0 {
					p.Season = season
				}
				if p.Episode == 0 {
					p.Episode = episode
				}
			}
			if d := strings.TrimSpace(x.Date); len(d) >= 4 {
				if y, err := strconv.Atoi(d[:4]); err == nil && y > 1880 && y < 2200 {
					p.Year = y
				}
			}
			if p.Title != "" {
				h.Programme(p)
			}
		}
	}
	if !seen {
		return errors.New("ce n'est pas un fichier XMLTV (balise <tv> absente)")
	}
	return nil
}

func first(values []string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// parseTime reads an XMLTV date such as "20261218203000 +0100".
func parseTime(s string) int64 {
	s = strings.TrimSpace(s)
	for _, layout := range []string{"20060102150405 -0700", "20060102150405-0700", "20060102150405", "200601021504 -0700", "200601021504"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// FormatTime writes a Unix time the way XMLTV expects it.
func FormatTime(unix int64) string {
	return time.Unix(unix, 0).UTC().Format("20060102150405 -0700")
}

// charsetReader supports the single-byte Latin encodings still found in guides.
func charsetReader(label string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "utf-8", "utf8", "":
		return input, nil
	case "iso-8859-1", "iso-8859-15", "latin1", "latin-1", "windows-1252", "cp1252":
		return &latin1Reader{r: bufio.NewReader(input)}, nil
	}
	return nil, fmt.Errorf("encodage non supporté: %s", label)
}

type latin1Reader struct {
	r       *bufio.Reader
	pending []byte
}

func (l *latin1Reader) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		if len(l.pending) > 0 {
			p[n] = l.pending[0]
			l.pending = l.pending[1:]
			n++
			continue
		}
		b, err := l.r.ReadByte()
		if err != nil {
			if n > 0 {
				return n, nil
			}
			return 0, err
		}
		if b < 0x80 {
			p[n] = b
			n++
		} else {
			l.pending = []byte(string(rune(b)))
		}
	}
	return n, nil
}

var accents = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "á", "a", "ã", "a", "ç", "c",
	"é", "e", "è", "e", "ê", "e", "ë", "e", "î", "i", "ï", "i", "í", "i",
	"ô", "o", "ö", "o", "ó", "o", "ù", "u", "û", "u", "ü", "u", "ú", "u", "ñ", "n",
	"œ", "oe", "+", " plus ", "&", " et ",
)

// Words that describe the quality or the origin of a stream, not the channel.
var noise = map[string]bool{
	"hd": true, "fhd": true, "uhd": true, "sd": true, "4k": true, "8k": true, "hevc": true,
	"h264": true, "h265": true, "1080p": true, "1080": true, "720p": true, "720": true,
	"qhd": true, "avc": true, "mpeg2": true, "av1": true, "vp9": true, "2160p": true, "1440p": true,
	"576p": true, "480p": true, "1080i": true,
	"fr": true, "backup": true, "vip": true, "raw": true, "50fps": true, "60fps": true,
}

// Normalize reduces a channel name to a comparison key, so that
// "FR: TF1 FHD" and "TF1" are recognised as the same channel.
func Normalize(name string) string {
	s := accents.Replace(strings.ToLower(name))
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	var b strings.Builder
	for i, w := range words {
		// "fr" is noise as a prefix ("FR: TF1") but not inside "France 2".
		if noise[w] && !(w == "fr" && i > 0 && i < len(words)-1) {
			continue
		}
		b.WriteString(w)
	}
	return b.String()
}
