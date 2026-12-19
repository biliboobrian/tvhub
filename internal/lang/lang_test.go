package lang

import (
	"reflect"
	"testing"
)

func TestGuess(t *testing.T) {
	for _, c := range []struct{ name, group, want string }{
		{"FR: TF1 HD", "", "FR"},
		{"FR | TF1", "", "FR"},
		{"|UK| Sky News", "", "EN"},
		{"TF1 FHD [FR]", "", "FR"},
		{"DE - Das Erste", "Sport", "DE"},
		{"TF1", "FRANCE | Généralistes", "FR"},
		{"Rai 1", "IT | Intrattenimento", "IT"},
		{"beIN Sports 1", "Sport", ""},
		{"BE IN SPORTS", "", ""},
		{"It Crowd TV", "", ""},
		{"TF1", "", ""},
		{"Sky Sport", "Germany Sports", "DE"},
		{"FR", "", ""},
		{"AR: MBC 1", "", "AR"},
		{"AL JAZEERA", "", ""},
		{"BR Fernsehen", "", ""},
		{"TF1", "FR SPORT", "FR"},
		{"FR PLANETE+ CRIME", "", "FR"},
		{"IT Crowd TV", "", ""},
		{"Canal+ Sport FR", "", "FR"},
	} {
		if got := Guess(c.name, c.group); got != c.want {
			t.Errorf("Guess(%q, %q) = %q, want %q", c.name, c.group, got, c.want)
		}
	}
}

func TestStrip(t *testing.T) {
	for in, want := range map[string]string{
		"FR: TF1":           "TF1",
		"FR | TF1 HD":       "TF1 HD",
		"|UK| Sky News":     "Sky News",
		"TF1 [FR]":          "TF1",
		"DE - Das Erste":    "Das Erste",
		"AL JAZEERA":        "AL JAZEERA",
		"FR CHASSE & PECHE": "CHASSE & PECHE",
		"France 24 FR":      "France 24",
		"M6 - Boutique":     "M6 - Boutique",
		"France 2":          "France 2",
	} {
		if got := Strip(in); got != want {
			t.Errorf("Strip(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalize(t *testing.T) {
	got := Normalize([]string{"fra", "und", "fre", "eng", "qaa", "en", "it"})
	if want := []string{"FR", "EN", "IT"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Normalize = %v, want %v", got, want)
	}
}
