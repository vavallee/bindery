package indexer

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/vavallee/bindery/internal/models"
)

// functionWordLanguages maps words that only appear in a release name written
// in another language to the languages they can belong to (#4273). Most
// indexers send no language for a release, and a German title such as
// "Kinder des Nebels" carries no tag word, so before this it passed an
// English only profile and was auto grabbed.
//
// A word here drops a release on its own, so it has to be strong evidence:
//   - articles and conjunctions (der, des, und, les, une, los, las, della,
//     degli) count only when written in lower case inside a name that is not
//     all lower case. Release names capitalise names and title words, so
//     "Des Hunt" and "Les Miserables" are not read, while a German, French,
//     Spanish or Italian title keeps its articles lower case. An all lower
//     case name ("los.alamos.noir.2019.epub") has no case to go by and is
//     not read at all;
//   - Teil and Folge (German "part" and "episode") count only next to a
//     number ("Teil 2", "Folge 101", "2. Teil"); alone they can be a surname;
//   - a lower case English function word (the, of, and, with, from) anywhere
//     in the name marks it as English, and nothing is read;
//   - words of the wanted book's own title and author never count
//     (SplitByAllowedLanguagesFor).
//
// Deliberately absent: die, das, le, la, du, de, del, en, el, il and et (English
// words, name particles such as "du Maurier", "del Toro", "le Carre", or Latin);
// band and tome (English words); libro (the Libro.fm store in audiobook names);
// livre alone (only "livre audio" is a French marker, see
// TestReleaseLanguageMarkersDoNotFalsePositive).
var functionWordLanguages = map[string][]string{
	"der": {"ger"}, "des": {"ger", "fre"}, "und": {"ger"},
	"les": {"fre"}, "une": {"fre"},
	"los": {"spa"}, "las": {"spa"},
	"della": {"ita"}, "degli": {"ita"},
}

// numberedNounRe finds Teil or Folge joined to a number by spaces, dots,
// underscores or dashes, on either side.
var numberedNounRe = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:(teil|folge)[\s._-]*\d+|\d+\.?[\s._-]*(teil|folge))(?:[^\p{L}]|$)`)

// englishFunctionWords mark a name as English when one appears in lower case.
var englishFunctionWords = map[string]bool{"the": true, "of": true, "and": true, "with": true, "from": true}

// nameParticles precede "der" and "des" in Dutch and German surnames ("Bessel
// van der Kolk", "von der Leyen"), where the article is part of a name.
var nameParticles = map[string]bool{"van": true, "von": true, "ter": true, "vander": true}

// functionWordLanguage returns a language outside set that a function word in
// the release name points to, or "". A word counts only when every language it
// can belong to is outside set, so "des" does not drop a release for a profile
// that allows French. English is never a candidate. phrases are the wanted
// book's title and author as lower case words; see ownWordsIn.
func functionWordLanguage(title string, set map[string]bool, phrases [][]string) string {
	title = repairMojibake(title)
	if title == strings.ToLower(title) {
		return ""
	}
	words := letterWords(title)
	own := ownWordsIn(words, phrases)
	for _, w := range words {
		// A tag naming an allowed language ("[ENG]", "English") wins. Unlike
		// nameMentionsAllowed, a short lower case word is prose here, not a
		// tag: "en" in "une saison en enfer" is French, not English.
		if (len(w) > 3 || w != strings.ToLower(w)) && set[models.NormalizeReleaseLanguageCode(strings.ToLower(w))] {
			return ""
		}
		if englishFunctionWords[w] {
			return ""
		}
	}
	outsideSet := func(langs []string) bool {
		for _, code := range langs {
			if set[code] {
				return false
			}
		}
		return true
	}
	for _, m := range numberedNounRe.FindAllStringSubmatch(title, -1) {
		noun := strings.ToLower(m[1] + m[2])
		if !own[noun] && outsideSet([]string{"ger"}) {
			return "ger"
		}
	}
	for i, w := range words {
		langs, ok := functionWordLanguages[w]
		if !ok || own[w] || (i > 0 && nameParticles[strings.ToLower(words[i-1])]) {
			continue
		}
		if outsideSet(langs) {
			return langs[0]
		}
	}
	return ""
}

// letterWords splits s into its runs of letters.
func letterWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
}

// ownPhrases returns the wanted book's title, the title before a colon, and
// the author, each as lower case words.
func ownPhrases(names []string) [][]string {
	var out [][]string
	add := func(n string) {
		if ws := letterWords(strings.ToLower(repairMojibake(n))); len(ws) > 0 {
			out = append(out, ws)
		}
	}
	for _, n := range names {
		add(n)
		if head, _, ok := strings.Cut(n, ":"); ok {
			add(head)
		}
	}
	return out
}

// ownWordsIn returns the words of every phrase the release name carries in
// full, every word of it present. Only those words are exempt, and only for
// this release: wanting "The Count of Des Moines" does not let "des" through
// in "Kinder des Nebels", which carries neither "count" nor "moines".
func ownWordsIn(words []string, phrases [][]string) map[string]bool {
	have := make(map[string]bool, len(words))
	for _, w := range words {
		have[strings.ToLower(w)] = true
	}
	own := map[string]bool{}
	for _, ph := range phrases {
		all := true
		for _, w := range ph {
			all = all && have[w]
		}
		if all {
			for _, w := range ph {
				own[w] = true
			}
		}
	}
	return own
}
