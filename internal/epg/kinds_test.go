package epg

import (
	"strings"
	"testing"
)

func TestParseEpisode(t *testing.T) {
	for _, c := range []struct {
		system, value string
		season, ep    int
	}{
		{"xmltv_ns", "2.6.", 3, 7},
		{"xmltv_ns", " 0 . 11/24 . 0/1", 1, 12},
		{"xmltv_ns", ".26/0.", 0, 27},
		{"xmltv_ns", "4..", 5, 0},
		{"", "S3", 3, 0},
		{"", "S25 E7", 25, 7},
		{"SxxExx", "S012E32", 12, 32},
		{"onscreen", "2706", 0, 2706},
		{"onscreen", "Saison 2 Episode 5", 2, 5},
		{"", "E12", 0, 12},
		{"dd_progid", "EP00003026.0666", 0, 0},
	} {
		s, e := ParseEpisode(c.system, c.value)
		if c.system == "dd_progid" {
			continue // only checked not to panic
		}
		if s != c.season || e != c.ep {
			t.Errorf("ParseEpisode(%q, %q) = %d, %d; want %d, %d", c.system, c.value, s, e, c.season, c.ep)
		}
	}
}

func TestKinds(t *testing.T) {
	for cat, want := range map[string]string{
		"Film d'aventures":        "Movie",
		"Téléfilm mélodramatique": "Movie",
		"Comédie dramatique":      "Movie",
		"Court métrage":           "Movie",
		"Film d'animation":        "Movie,Kids",
		"Série":                   "",
		"Série dramatique":        "",
		"Série d'animation":       "Kids",
		"Dessin animé":            "Kids",
		"Magazine jeunesse":       "Kids",
		"Journal":                 "News",
		"Magazine d'information":  "News",
		"Météo":                   "News",
		"Culture Infos":           "News",
		"Football":                "Sports",
		"Magazine sportif":        "Sports",
		"Sports nautiques":        "Sports",
		"Documentaires sportifs":  "Sports",
		"Documentaire":            "",
		"Divertissement":          "",
		"Magazine culinaire":      "",
		"":                        "",
	} {
		if got := strings.Join(Kinds(cat), ","); got != want {
			t.Errorf("Kinds(%q) = %q, want %q", cat, got, want)
		}
	}
}
