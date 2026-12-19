package api

import "testing"

func TestLogoCatalog(t *testing.T) {
	var c logoCatalog
	c.build([]string{
		"countries/france/bein-sports-1-french-fr.png",
		"countries/france/bein-sports-fr.png",
		"countries/france/c8-fr.png",
		"countries/france/canal-plus-fr.png",
		"countries/france/hd/c8-hd-fr.png",
		"countries/france/rmc-sport-3-fr.png",
		"countries/france/tf1-fr.png",
		"countries/united-kingdom/sky-news-uk.png",
		"countries/germany/sky-news-de.png",
		"countries/germany/arte-de.png",
		"misc/readme.png",
	})
	const raw = logoRawURL + "countries/"
	for _, tc := range []struct {
		name, lang, want string
		exact            bool
	}{
		{"C8", "FR", raw + "france/c8-fr.png", true},
		{"FR: TF1 FHD", "FR", raw + "france/tf1-fr.png", true},
		{"B3in Sports 1", "FR", raw + "france/bein-sports-1-french-fr.png", true},
		{"RMC Sports 3", "FR", raw + "france/rmc-sport-3-fr.png", true},
		{"Canal +", "", raw + "france/canal-plus-fr.png", true},
		{"beIN Sports Max 10 (EVENT ONLY)", "FR", raw + "france/bein-sports-fr.png", false},
		{"Sky News", "EN", raw + "united-kingdom/sky-news-uk.png", true},
		{"Sky News", "FR", "", false}, // not the logo of a foreign namesake
		{"Arte", "", raw + "germany/arte-de.png", true},
		{"Unknown Channel 4", "FR", "", false},
	} {
		got, exact := c.find(tc.name, tc.lang, "FR")
		if got != tc.want || exact != (tc.exact && tc.want != "") {
			t.Errorf("find(%q, %q) = %q, %v; want %q, %v", tc.name, tc.lang, got, exact, tc.want, tc.exact)
		}
	}
}
