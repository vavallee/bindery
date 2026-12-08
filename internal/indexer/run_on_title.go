package indexer

import (
	"slices"
	"strings"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// reasonRunsOn is the drop reason for a release whose title runs on past the
// wanted multi-word title into a longer one (#4401).
const reasonRunsOn = "release title runs on past this title into a longer one"

// connectiveFurniture are words that may follow a connective in a correct release
// name and name a device, a store, the file layout or a German edition note:
// "Title for Kindle", "Title from Audible", "Titel in ungekürzter Lesung".
var connectiveFurniture = []string{
	"kindle", "kobo", "nook", "ipad", "audible", "chapterized", "large", "bonus",
	"deutscher", "ungekuerzter", "gekuerzter",
}

// runOnRule is the multi-word counterpart of keywordExtendsIntoLongerTitle
// (#1731). That rule is applied in titleMatchesResult to one-word titles only,
// so a multi-word title was accepted wherever its phrase appeared: "Pride and
// Prejudice and Zombies" was grabbed for "Pride and Prejudice" (#4401). The
// spin-off names Jane Austen, so author corroboration passes it, and only the
// words after the title can tell the two books apart.
//
// It reads every place the release carries the wanted title and rejects only
// when each of them runs on: the next word is a connective and the first
// significant word after it is not release furniture (extendsAfter, the #1731
// test). One clean occurrence is enough to keep the release. Not a run-on
// either:
//
//   - an "or" that opens the book's alternate title (opensAlternateTitle),
//     unless what follows the "or" is another library book that begins with
//     the wanted title (namesOtherTitle);
//   - a connective into another of the author's library titles, whole or after
//     its series prefix: "Fate of the Jedi: Abyss and Vortex" names two books,
//     and "Rotten School and Punk'd and Skunked" is a prefixed sibling's own
//     full title (#3382). Which book that is, is for the other rules to say;
//   - a connective behind a colon, a dash or an opening bracket, which starts
//     a subtitle or a note rather than carrying the title on ("Learning and
//     Memory: From Brain to Behavior"). A comma does not, as in #1731;
//   - the wanted title's own words. A title can end in a connective that the
//     keyword phrase drops ("Worth Dying For"), and a release read on the main
//     title can go on with the start of the book's own subtitle ("Uncle Toms
//     Cabin or Life" for "Uncle Tom's Cabin: Or, Life Among the Lowly").
//     Release words that repeat the title's words after the matched phrase are
//     skipped before the connective is looked for.
type runOnRule struct {
	// wanted is the wanted title as release words.
	wanted []string
	// authorToks are the significant words of the author and aliases, which
	// may follow a connective ("Pride and Prejudice and Jane Austen").
	authorToks []string
	// otherTitles are the author's other library books, as stored.
	otherTitles []string
	// siblings are the identity words of those books, whole, before a colon
	// and after a series prefix.
	siblings [][]string
}

func newRunOnRule(title string, bc bookContext) runOnRule {
	r := runOnRule{wanted: strings.Fields(NormalizeRelease(title)), otherTitles: bc.otherTitles}
	for _, a := range bc.authorNames {
		r.authorToks = append(r.authorToks, authorTokens(a)...)
	}
	r.authorToks = append(r.authorToks, connectiveFurniture...)
	// "Leviathan Wakes of The Expanse" goes on into the book's own series.
	if ident := titleIdentityKeywords(bc.seriesTitle); len(ident) > 0 {
		r.siblings = append(r.siblings, ident)
	}
	for _, raw := range bc.otherTitles {
		cleaned := newznab.StripFormatQualifiers(newznab.NormalizeQueryTitle(raw))
		readings := []string{cleaned, primaryTitle(cleaned)}
		for _, sep := range []string{":", " - "} {
			if _, after, ok := strings.Cut(cleaned, sep); ok {
				readings = append(readings, after)
			}
		}
		for _, v := range readings {
			if ident := titleIdentityKeywords(v); len(ident) > 0 {
				r.siblings = append(r.siblings, ident)
			}
		}
	}
	return r
}

// runsOn reports whether the release runs on past the wanted title, read with
// the first of idents that has a phrase hit. A one-word reading is left to
// keywordExtendsIntoLongerTitle, and a release that matched only through the
// unordered keyword fallback has no phrase to read after.
func (r runOnRule) runsOn(raw, n string, idents ...[]string) bool {
	for _, ident := range idents {
		if len(ident) == 0 {
			continue
		}
		if hit, runs := r.extends(raw, n, ident); hit {
			return len(ident) >= 2 && runs
		}
	}
	return false
}

// extends reports whether the phrase ident occurs in n (hit) and whether every
// occurrence runs on.
func (r runOnRule) extends(raw, n string, ident []string) (hit, runs bool) {
	re := phraseRegex(ident)
	toks := strings.Fields(n)
	rawToks, rawOK := tokenizeRelease(raw)
	own := r.ownWordsAfter(ident)
	for start := 0; start < len(n); {
		loc := re.FindStringIndex(n[start:])
		if loc == nil {
			break
		}
		hit = true
		end := start + loc[1]
		// The match takes the separator after the phrase, so the next search
		// starts on a word.
		start = end
		i := len(strings.Fields(n[:end])) - 1
		for _, w := range own {
			if i+1 >= len(toks) || toks[i+1] != w {
				break
			}
			i++
		}
		if !extendsAfter(toks, i, r.authorToks) || r.opensLibraryTitle(toks[i+2:]) {
			return true, false
		}
		// The release name's own punctuation can still say the occurrence
		// does not run on. When it cannot be read, the occurrence runs on, as
		// in keywordExtendsIntoLongerTitle.
		if rawOK && (strings.ContainsAny(rawToks[i+1].sep, subtitleBreakRunes) ||
			periodSpaceRe.MatchString(rawToks[i+1].sep) ||
			(opensAlternateTitle(rawToks, i+1) && !r.namesOtherTitle(toks, i, ident))) {
			return true, false
		}
	}
	return hit, hit
}

// subtitleBreakRunes are the separators that start a subtitle or a note after
// a title: a colon, a hyphen, an en or em dash and the opening brackets. Built
// from code points so the source carries no dash literally.
var subtitleBreakRunes = string([]rune{':', '-', 0x2013, 0x2014, '(', '[', '{'})

// ownWordsAfter returns the wanted title's words that follow the phrase ident
// in the title itself: "for" in "Worth Dying For", or a subtitle when ident is
// the main title. nil when the title does not contain the phrase.
func (r runOnRule) ownWordsAfter(ident []string) []string {
	joined := strings.Join(r.wanted, " ")
	loc := phraseRegex(ident).FindStringIndex(joined)
	if loc == nil {
		return nil
	}
	return r.wanted[len(strings.Fields(joined[:loc[1]])):]
}

// opensLibraryTitle reports whether rest, the words after a connective, opens
// with another of the author's library titles, articles aside.
func (r runOnRule) opensLibraryTitle(rest []string) bool {
	rest = dropOrArticles(rest, false)
	if len(rest) == 0 {
		return false
	}
	haystack := strings.Join(rest, " ")
	for _, ident := range r.siblings {
		if loc := phraseRegex(ident).FindStringIndex(haystack); loc != nil && loc[0] == 0 {
			return true
		}
	}
	return false
}

// namesOtherTitle is namesOtherTitle for a phrase: whether the words after the
// "or" at toks[i+1] spell out another library book that begins with ident
// ("Twelfth Night, or Malvolio's Revenge" when the library holds that title).
func (r runOnRule) namesOtherTitle(toks []string, i int, ident []string) bool {
	if len(r.otherTitles) == 0 || i+2 >= len(toks) {
		return false
	}
	after := dropOrArticles(toks[i+2:], false)
	if len(after) == 0 {
		return false
	}
	re := phraseRegex(ident)
	for _, o := range r.otherTitles {
		on := NormalizeRelease(o)
		loc := re.FindStringIndex(on)
		if loc == nil || loc[0] != 0 {
			continue
		}
		rest := dropOrArticles(strings.Fields(on[loc[1]:]), true)
		if len(rest) > 0 && len(after) >= len(rest) && slices.Equal(after[:len(rest)], rest) {
			return true
		}
	}
	return false
}
