package epg

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	seasonRe  = regexp.MustCompile(`(?i)\bs(?:aison|eason)?\s*(\d{1,4})`)
	episodeRe = regexp.MustCompile(`(?i)(?:\be|\d\s*e|\bep|\bepisode|\bépisode)\.?\s*(\d{1,5})`)
)

// ParseEpisode reads an <episode-num> value. Season and episode are counted
// from 1, and are 0 when the guide does not give them.
func ParseEpisode(system, value string) (season, episode int) {
	value = strings.TrimSpace(value)
	if strings.EqualFold(strings.TrimSpace(system), "xmltv_ns") {
		// "2.6.0/1": season, episode and part, counted from 0, each
		// optionally followed by "/total".
		parts := strings.Split(value, ".")
		num := func(i int) int {
			if i >= len(parts) {
				return 0
			}
			v, _, _ := strings.Cut(parts[i], "/")
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < 0 {
				return 0
			}
			return n + 1
		}
		return num(0), num(1)
	}
	if m := seasonRe.FindStringSubmatch(value); m != nil {
		season, _ = strconv.Atoi(m[1])
	}
	if m := episodeRe.FindStringSubmatch(value); m != nil {
		episode, _ = strconv.Atoi(m[1])
	} else if n, err := strconv.Atoi(value); err == nil && n > 0 {
		episode = n // "onscreen" value reduced to a number
	}
	return season, episode
}

// fold lowers a text, drops its accents and separates its words by one space,
// with a leading space so that " word" matches the start of any word.
func fold(s string) string {
	var b strings.Builder
	space := true
	b.WriteByte(' ')
	for _, r := range accents.Replace(strings.ToLower(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return b.String()
}

func hasWord(folded string, starts ...string) bool {
	for _, w := range starts {
		if strings.Contains(folded, " "+w) {
			return true
		}
	}
	return false
}

// Genres that guides give to films without the word "film".
var filmGenres = map[string]bool{
	"comedie": true, "drame": true, "western": true, "thriller": true, "policier": true,
	"comedie dramatique": true, "comedie romantique": true, "comedie sentimentale": true,
	"comedie musicale": true, "science fiction": true, "fantastique": true, "horreur": true,
	"epouvante": true, "aventure": true, "aventures": true, "action": true, "peplum": true,
	"biopic": true, "guerre": true, "romance": true, "melodrame": true, "suspense": true,
	"drame sentimental": true, "comedie policiere": true, "espionnage": true,
	"comedie noire": true, "drame historique": true,
}

// The words media centres such as Jellyfin, Emby or Kodi look for in the
// categories of a programme to tell films, sport, news and children's
// programmes apart. They only know English.
const (
	KindMovie  = "Movie"
	KindSports = "Sports"
	KindNews   = "News"
	KindKids   = "Kids"
)

// Kinds classifies a programme from its category, usually given in French.
func Kinds(category string) []string {
	c := fold(category)
	if strings.TrimSpace(c) == "" {
		return nil
	}
	var out []string
	series := hasWord(c, "serie", "feuilleton", "telenovela", "sitcom", "soap", "series")
	if !series && (hasWord(c, "film", "telefilm", "long metrage", "court metrage", "movie") || filmGenres[strings.TrimSpace(c)]) {
		out = append(out, KindMovie)
	}
	if hasWord(c, "sport", "football", "rugby", "tennis", "basket", "golf", "cyclisme", "voile", "handball",
		"formule", "f1", "moto", "automobil", "athletisme", "boxe", "natation", "ski", "biathlon", "equitation",
		"hippisme", "judo", "volley", "hockey", "catch", "mma", "rallye", "snooker", "billard", "surf", "glisse",
		"escrime", "gymnastique", "patinage", "arts martiaux", "combat", "multisports", "petanque", "flechettes",
		"baseball", "cricket", "badminton", "triathlon", "aviron", "soccer", "combine nordique", "cyclo",
		"handisport", "luge", "pelote", "snowboard", "squash", "vtt", "saut") {
		out = append(out, KindSports)
	}
	if hasWord(c, "journal", "info", "actualite", "meteo", "news", "politique", "debat") {
		out = append(out, KindNews)
	}
	if hasWord(c, "jeunesse", "dessin anime", "animation", "enfant", "anime", "kids", "children", "cartoon") {
		out = append(out, KindKids)
	}
	return out
}

// TitleKey reduces a programme title to a comparison key: case, accents and
// punctuation do not count.
func TitleKey(title string) string {
	return strings.TrimSpace(fold(title))
}
