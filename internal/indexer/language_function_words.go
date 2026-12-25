package indexer

import (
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
// A word here drops a release on its own, so each one has to be strong:
//   - articles and conjunctions (der, des, und, les, une, los, las, della)
//     count only when written in lower case. Release names capitalise names,
//     and an English name or title word ("Des Hunt", "Live and Let Die",
//     "Les Miserables") is capitalised, while a German, French, Spanish or
//     Italian title keeps its articles lower case;
//   - two German nouns (teil, folge) count in any case: German capitalises
//     nouns, and neither is an English word.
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

// functionNounLanguages are the words above that count in any letter case.
var functionNounLanguages = map[string][]string{
	"teil": {"ger"}, "folge": {"ger"},
}

// nameParticles precede "der" and "des" in Dutch and German surnames ("Bessel
// van der Kolk", "von der Leyen"), where the article is part of a name.
var nameParticles = map[string]bool{"van": true, "von": true, "ter": true, "vander": true}

// functionWordLanguage returns a language outside set that a function word in
// the release name points to, or "". A word counts only when every language it
// can belong to is outside set, so "des" does not drop a release for a profile
// that allows French. English is never a candidate.
func functionWordLanguage(title string, set map[string]bool) string {
	words := strings.FieldsFunc(repairMojibake(title), func(r rune) bool { return !unicode.IsLetter(r) })
	// A tag naming an allowed language ("[ENG]", "English") wins. Unlike
	// nameMentionsAllowed, a short lower case word is prose here, not a tag:
	// "en" in "une saison en enfer" is French, not English.
	for _, w := range words {
		if (len(w) > 3 || w != strings.ToLower(w)) && set[models.NormalizeReleaseLanguageCode(strings.ToLower(w))] {
			return ""
		}
	}
	for i, w := range words {
		langs, ok := functionNounLanguages[strings.ToLower(w)]
		if !ok && w == strings.ToLower(w) {
			langs, ok = functionWordLanguages[w]
			if ok && i > 0 && nameParticles[strings.ToLower(words[i-1])] {
				continue
			}
		}
		if !ok {
			continue
		}
		outside := true
		for _, code := range langs {
			outside = outside && !set[code]
		}
		if outside {
			return langs[0]
		}
	}
	return ""
}
