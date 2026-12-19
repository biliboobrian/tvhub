// Package lang works out the language of a stream: from what its provider
// wrote in its name or group ("FR: TF1", "|UK| Sky News", group "GERMANY"),
// or from the language tags of its audio tracks.
package lang

import (
	"regexp"
	"strings"
	"unicode"
)

// codes maps the country and language codes providers prefix names with to
// a language. Codes that say nothing about the language (BE, CH, CA, IN…)
// are left out on purpose.
var codes = map[string]string{
	"FR": "FR", "FRA": "FR",
	"EN": "EN", "ENG": "EN", "UK": "EN", "GB": "EN", "US": "EN", "USA": "EN", "AU": "EN", "IE": "EN",
	"DE": "DE", "GER": "DE", "DEU": "DE", "AT": "DE",
	"ES": "ES", "ESP": "ES", "SPA": "ES", "MX": "ES", "LAT": "ES",
	"IT": "IT", "ITA": "IT",
	"PT": "PT", "POR": "PT", "BR": "PT",
	"NL": "NL", "NLD": "NL",
	"AR": "AR", "ARA": "AR",
	"TR": "TR", "TUR": "TR",
	"PL": "PL", "POL": "PL",
	"RU": "RU", "RUS": "RU",
	"RO": "RO", "ROU": "RO",
	"GR": "EL", "EL": "EL",
	"AL": "SQ", "ALB": "SQ",
	"SE": "SV", "SWE": "SV",
	"DK": "DA", "NO": "NO", "FI": "FI",
	"HU": "HU", "CZ": "CS", "BG": "BG", "RS": "SR", "HR": "HR", "UA": "UK",
	"IL": "HE", "IR": "FA", "PK": "UR", "CN": "ZH", "JP": "JA", "KR": "KO",
}

// words maps country and language names, as found in group titles.
var words = map[string]string{
	"FRANCE": "FR", "FRENCH": "FR", "FRANCAIS": "FR", "FRANÇAIS": "FR", "FRANCOPHONE": "FR",
	"ENGLISH": "EN", "ANGLAIS": "EN", "BRITISH": "EN", "AMERICA": "EN", "AMERICAN": "EN", "AUSTRALIA": "EN", "IRELAND": "EN",
	"GERMANY": "DE", "GERMAN": "DE", "DEUTSCH": "DE", "DEUTSCHLAND": "DE", "ALLEMAGNE": "DE", "AUSTRIA": "DE",
	"SPAIN": "ES", "SPANISH": "ES", "ESPANA": "ES", "ESPAÑA": "ES", "ESPAGNE": "ES", "ESPANOL": "ES", "ESPAÑOL": "ES", "LATINO": "ES", "MEXICO": "ES",
	"ITALY": "IT", "ITALIA": "IT", "ITALIAN": "IT", "ITALIE": "IT",
	"PORTUGAL": "PT", "PORTUGUESE": "PT", "BRAZIL": "PT", "BRASIL": "PT",
	"NETHERLANDS": "NL", "DUTCH": "NL", "HOLLAND": "NL", "NEDERLAND": "NL",
	"ARABIC": "AR", "ARABE": "AR", "ARAB": "AR", "ARABIA": "AR",
	"TURKEY": "TR", "TURKISH": "TR", "TURKIYE": "TR", "TÜRKIYE": "TR", "TURQUIE": "TR",
	"POLAND": "PL", "POLSKA": "PL", "POLISH": "PL", "POLOGNE": "PL",
	"RUSSIA": "RU", "RUSSIAN": "RU", "RUSSIE": "RU",
	"ROMANIA": "RO", "ROMANIAN": "RO", "ROUMANIE": "RO",
	"GREECE": "EL", "GREEK": "EL", "ALBANIA": "SQ", "ALBANIAN": "SQ",
	"SWEDEN": "SV", "SWEDISH": "SV", "DENMARK": "DA", "DANISH": "DA", "NORWAY": "NO", "FINLAND": "FI",
	"HUNGARY": "HU", "BULGARIA": "BG", "SERBIA": "SR", "CROATIA": "HR", "UKRAINE": "UK",
	"ISRAEL": "HE", "HEBREW": "HE", "IRAN": "FA", "PERSIAN": "FA", "PAKISTAN": "UR", "INDIA": "HI", "HINDI": "HI",
	"CHINA": "ZH", "CHINESE": "ZH", "JAPAN": "JA", "KOREA": "KO",
}

// iso maps ISO 639-2 codes, as written in streams, to the same language codes.
var iso = map[string]string{
	"fra": "FR", "fre": "FR", "eng": "EN", "deu": "DE", "ger": "DE", "spa": "ES", "ita": "IT", "por": "PT",
	"nld": "NL", "dut": "NL", "ara": "AR", "tur": "TR", "pol": "PL", "rus": "RU", "ron": "RO", "rum": "RO",
	"ell": "EL", "gre": "EL", "sqi": "SQ", "alb": "SQ", "swe": "SV", "dan": "DA", "nor": "NO", "fin": "FI",
	"hun": "HU", "ces": "CS", "cze": "CS", "bul": "BG", "srp": "SR", "hrv": "HR", "ukr": "UK", "heb": "HE",
	"fas": "FA", "per": "FA", "urd": "UR", "hin": "HI", "zho": "ZH", "chi": "ZH", "jpn": "JA", "kor": "KO",
}

// FromISO converts the language tag of an audio track ("fra", "en"); it
// returns "" for tags that name no language ("und", "qaa", "mul"…).
func FromISO(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if l, ok := iso[tag]; ok {
		return l
	}
	if len(tag) == 2 && tag != "un" {
		return strings.ToUpper(tag)
	}
	return ""
}

// Normalize converts audio track tags, dropping unknown ones and duplicates.
func Normalize(tags []string) []string {
	var out []string
	for _, t := range tags {
		if l := FromISO(t); l != "" && !contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

var (
	bracketRe = regexp.MustCompile(`[\[(|]\s*([A-Z]{2,3})\s*[\])|]`)
	// "FR: TF1", "FR | TF1", "FR - TF1", "FR★TF1": a code in capitals, then a
	// separator. A plain space is not enough ("AL Jazeera", "BR Fernsehen").
	prefixRe = regexp.MustCompile(`^\s*([A-Z]{2,3})\s*[:|\-–—•·★✦►»/]+\s*(\S.*)$`)
	// "FR TF1": only for the codes that are not also the start of channel names.
	spacePrefixRe = regexp.MustCompile(`^\s*(FR|UK|USA|DE|ES|PT|NL)\s+(\S.*)$`)
	// "Canal+ Sport FR": the same codes, last.
	suffixRe = regexp.MustCompile(`^(.*\S)\s+(FR|UK|USA|DE|ES|PT|NL)\s*$`)
)

// prefix splits "FR: TF1" into the language and "TF1".
func prefix(name string) (code, rest string, ok bool) {
	m := prefixRe.FindStringSubmatch(name)
	if m == nil {
		m = spacePrefixRe.FindStringSubmatch(name)
	}
	if m == nil {
		return "", name, false
	}
	l, known := codes[m[1]]
	if !known {
		return "", name, false
	}
	return l, m[2], true
}

// Strip removes the language markers Guess reads from a name:
// "FR: TF1" -> "TF1", "|UK| Sky News" -> "Sky News", "TF1 [FR]" -> "TF1".
func Strip(name string) string {
	name = bracketRe.ReplaceAllStringFunc(name, func(m string) string {
		if _, ok := codes[bracketRe.FindStringSubmatch(m)[1]]; ok {
			return " "
		}
		return m
	})
	if _, rest, ok := prefix(name); ok {
		name = rest
	} else if m := suffixRe.FindStringSubmatch(name); m != nil {
		name = m[1]
	}
	return strings.Join(strings.Fields(name), " ")
}

func tokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Guess returns the language a stream is announced in by its name or, failing
// that, by its group; "" when neither says.
func Guess(name, group string) string {
	if l, _, ok := prefix(name); ok {
		return l
	}
	if m := suffixRe.FindStringSubmatch(name); m != nil {
		return codes[m[2]]
	}
	// "TF1 [FR]", "|UK| Sky News".
	for _, m := range bracketRe.FindAllStringSubmatch(name, -1) {
		if l, ok := codes[m[1]]; ok {
			return l
		}
	}
	tk := tokens(group)
	if len(tk) > 1 || (len(tk) == 1 && len(group) <= 3) {
		// Groups are labels, not names: "FR SPORT" or just "FR" is enough.
		if l, ok := codes[tk[0]]; ok {
			return l
		}
	}
	for _, m := range bracketRe.FindAllStringSubmatch(group, -1) {
		if l, ok := codes[m[1]]; ok {
			return l
		}
	}
	for _, t := range tk {
		if l, ok := words[strings.ToUpper(t)]; ok {
			return l
		}
	}
	if tk := tokens(name); len(tk) > 1 {
		if l, ok := words[strings.ToUpper(tk[0])]; ok && tk[0] == strings.ToUpper(tk[0]) {
			return l
		}
	}
	return ""
}
