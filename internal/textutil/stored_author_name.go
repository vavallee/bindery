package textutil

import "strings"

// StoredAuthorNameTrusted decides whether to go on honouring a link between
// two author names that is already stored: an alias with no provider source, or
// a link from an Audiobookshelf author to a local one. Use it for nothing else.
// A new pairing is MatchAuthorName's to judge.
//
// It is looser than MatchAuthorName on purpose: it also reads a one letter
// word as the start of the other side's word ("R. Salvatore" for "R.A.
// Salvatore", "Ф. Достоевский" for "Фёдор Достоевский"). Narrowing it silently
// undoes choices users made in the review queue before those were marked
// (#3796).
//
// It lives here, and not in the Audiobookshelf importer that reads aliases
// with it, because the alias repository asks the same question before a review
// choice takes a name from another author (#4463). The two must agree, or a
// choice would replace an alias the importer still honours.
func StoredAuthorNameTrusted(a, b string) bool {
	return MatchAuthorName(a, b).Auto() || authorInitialVariantMatch(a, b)
}

func authorInitialVariantMatch(a, b string) bool {
	for _, av := range NormalizeAuthorNameWithVariants(a) {
		for _, bv := range NormalizeAuthorNameWithVariants(b) {
			if normalizedAuthorInitialVariantMatch(av, bv) {
				return true
			}
		}
	}
	return false
}

func normalizedAuthorInitialVariantMatch(a, b string) bool {
	aTokens := strings.Fields(a)
	bTokens := strings.Fields(b)
	if len(aTokens) == 0 || len(aTokens) != len(bTokens) {
		return false
	}
	sawInitial := false
	for idx := range aTokens {
		if aTokens[idx] == bTokens[idx] {
			continue
		}
		if singleRune(aTokens[idx]) && strings.HasPrefix(bTokens[idx], aTokens[idx]) {
			sawInitial = true
			continue
		}
		if singleRune(bTokens[idx]) && strings.HasPrefix(aTokens[idx], bTokens[idx]) {
			sawInitial = true
			continue
		}
		return false
	}
	return sawInitial
}

func singleRune(s string) bool {
	return len([]rune(s)) == 1
}
