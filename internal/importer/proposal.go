package importer

import (
	"slices"
	"strings"
	"unicode"

	"github.com/vavallee/bindery/internal/textutil"
)

// "Match all" in Manual Import (#4200) proposes a metadata record for a unit
// the library has no book for. A wrong proposal is worse than none, so the
// scoring here is stricter than titleMatch's token overlap.

const (
	// subtitleProposalScore is two titles that differ only by a subtitle.
	subtitleProposalScore = 0.9
	// unknownAuthorProposalScore is an exact title with no author to check.
	unknownAuthorProposalScore = 0.7
	// minProposalSimilarity is the lowest title similarity worth showing.
	minProposalSimilarity = 0.92
)

// ProposalScore says how well a metadata result fits the title and author read
// from a unit. A score of 0 means it must not be proposed: no title, another
// author, another volume or a title that is not close. confident is true only
// for the same title by the same author, which is what may start ticked.
func ProposalScore(title, author, candidateTitle, candidateAuthor string) (score float64, confident bool) {
	want, got := normalizeTitle(title), normalizeTitle(candidateTitle)
	if want == "" || got == "" || strings.TrimSpace(candidateAuthor) == "" {
		return 0, false
	}
	author = strings.TrimSpace(author)
	if author != "" && !lookupAuthorMatch(author, candidateAuthor) {
		return 0, false
	}
	if want == got {
		if author == "" {
			return unknownAuthorProposalScore, false
		}
		return 1, confidentAuthorMatch(author, candidateAuthor)
	}
	if author == "" || differentVolumes(candidateTitle, title) || !slices.Equal(titleNumbers(want), titleNumbers(got)) {
		return 0, false
	}
	if TitlesDifferBySubtitle(title, candidateTitle) {
		return subtitleProposalScore, false
	}
	if s := textutil.JaroWinkler(want, got); s >= minProposalSimilarity {
		return min(s, 0.99), false
	}
	return 0, false
}

// TitlesDifferBySubtitle reports whether one title is the other with a
// subtitle or bracketed note added ("Dune" and "Dune: Deluxe Edition").
func TitlesDifferBySubtitle(a, b string) bool {
	na, nb := normalizeTitle(a), normalizeTitle(b)
	return na != nb && (normalizeTitle(mainTitle(a)) == nb || normalizeTitle(mainTitle(b)) == na)
}

// RecordAddsSubtitle reports whether record is title with a subtitle or
// bracketed note added. It is one way: a title that carries a subtitle the
// record lacks may name another book of the same series.
func RecordAddsSubtitle(title, record string) bool {
	n := normalizeTitle(title)
	return n != "" && n != normalizeTitle(record) && n == normalizeTitle(mainTitle(record))
}

// SameProposalTitle reports whether two titles are the same once normalised.
func SameProposalTitle(a, b string) bool {
	n := normalizeTitle(a)
	return n != "" && n == normalizeTitle(b)
}

// ProposalAuthorMatches reports whether two author names are surely the same.
func ProposalAuthorMatches(a, b string) bool { return confidentAuthorMatch(a, b) }

func mainTitle(s string) string {
	for _, sep := range []string{":", " - ", " (", " ["} {
		if i := strings.Index(s, sep); i > 0 {
			s = s[:i]
		}
	}
	return s
}

func titleNumbers(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsDigit(r) })
}
