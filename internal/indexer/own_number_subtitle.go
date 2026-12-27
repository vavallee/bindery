package indexer

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// A subtitle the library reads off a numbered sibling is not a title (#4527).
//
// The library stores one volume of a series as "The Primal Hunter 15: A LitRPG
// Adventure". Signal B reads the part after the number as that volume's own
// title ("A LitRPG Adventure", see newznab.SeriesPositionTitle and siblingTail),
// which is right when it is a title ("Feral Mage 4: The Mining Company
// Contract") and wrong when it is a tagline the whole series shares. A release
// for volume 16 that carries the same tagline was then dropped as naming
// another book.
//
// What tells the two apart is the number the release itself carries. A release
// that names the wanted book's own number, directly in front of the subtitle,
// and a number that no sibling has, is not naming that sibling: the subtitle
// belongs to the wanted book. A subtitle that is also a book of its own in the
// library, or one that follows no number of the wanted book's, is read as
// before.

// ownNumber returns the volume number the wanted book has and the release
// carries right before rest[0], or 0. Two sources, both needing the release to
// say it: the wanted title ends in a number and the release's title match
// ends there, or the wanted book has a stored position (or one implied by its
// title) and the number directly after the title lies inside it.
func (tr *trailingRules) ownNumber(toks []relTok, k int) int {
	if tr.titleNum > 0 && k > 0 && k <= len(toks) && toks[k-1].text == strconv.Itoa(tr.titleNum) {
		return tr.titleNum
	}
	if !tr.posKnown && !tr.implied {
		return 0
	}
	i := k
	for i < len(toks) && seriesNumberMarkers[toks[i].text] {
		i++
	}
	if i >= len(toks) || len(toks[i].text) > 3 || !isAllDigits(toks[i].text) {
		return 0
	}
	if n, _ := strconv.Atoi(toks[i].text); n >= tr.posLo && n <= tr.posHi {
		return n
	}
	return 0
}

// extraSetWordingRe names more multi book wording than isSetTitle knows:
// bundle, compendium, "3-in-1" and "3 in 1". It is used only by the
// own number skip, so widening it cannot change any other rule.
var extraSetWordingRe = regexp.MustCompile(`(?i)\b(?:bundles?|compendi(?:um|a)|(?:\d+|two|three|four|five|six)\s*-?\s*in\s*-?\s*(?:1|one))\b`)

// ownNumberUnlessSet is ownNumber for a release that names one book. A release
// that also carries box set, omnibus, complete or range wording names several
// books, and the tagline in front of that wording must stay a guard.
func (tr *trailingRules) ownNumberUnlessSet(raw string, toks []relTok, k int) int {
	if isSetTitle(oneBookNumberRe.ReplaceAllStringFunc(raw, dropOneBookNumber)) || extraSetWordingRe.MatchString(raw) {
		return 0
	}
	return tr.ownNumber(toks, k)
}

// titleEndNumber returns the number a wanted title ends in ("The Primal Hunter
// 16" is 16), or 0.
func titleEndNumber(title string) int {
	f := strings.Fields(NormalizeRelease(title))
	if len(f) < 2 {
		return 0
	}
	last := f[len(f)-1]
	if len(last) > 3 || !isAllDigits(last) {
		return 0
	}
	n, _ := strconv.Atoi(last)
	return n
}

// seriesPositionNumber returns the number in front of the colon of a
// "Series N: Title" library title, the shape newznab.SeriesPositionTitle
// reads, or 0.
func seriesPositionNumber(cleaned string) int {
	i := strings.Index(cleaned, ":")
	if i <= 0 {
		return 0
	}
	head := strings.Fields(cleaned[:i])
	if len(head) == 0 {
		return 0
	}
	pos := strings.TrimSuffix(strings.TrimPrefix(head[len(head)-1], "#"), ".")
	if pos == "" || len(pos) > 3 || !isAllDigits(pos) {
		return 0
	}
	n, _ := strconv.Atoi(pos)
	return n
}

// derivedNumbers returns, for each variant of a library title that was read
// off a numbered sibling, the sibling's number. A variant missing from the map
// is a title in its own right.
func derivedNumbers(cleaned string, tailNum int, tail string) map[string]int {
	out := map[string]int{}
	if v := newznab.SeriesPositionTitle(cleaned); v != "" {
		if n := seriesPositionNumber(cleaned); n > 0 {
			out[v] = n
		}
	}
	if tailNum > 0 && tail != "" {
		out[tail] = tailNum
	}
	return out
}

// ownSubtitle reports whether the occurrence of a numbered sibling's subtitle
// at rest[start:] is the wanted book's own subtitle: the sibling's subtitle is
// a derived one carried by at least two library books with different numbers
// (a tagline the series shares; a subtitle on one sibling alone may be that
// book's real title, as in "17: Wrath of the Void", and stays another book),
// none of those numbers is the release's own number, and only that number,
// marker words and connecting words sit between the title and it.
func ownSubtitle(ot otherTitle, rest []relTok, start, own int) bool {
	if own == 0 || ot.standalone || slices.Contains(ot.siblingNums, own) || distinctCount(ot.siblingNums) < 2 {
		return false
	}
	for _, t := range rest[:start] {
		if connectingWords[t.text] || readMarkers[t.text] {
			continue
		}
		if len(t.text) <= 3 && isAllDigits(t.text) {
			if n, _ := strconv.Atoi(t.text); n == own {
				continue
			}
		}
		return false
	}
	return true
}

// distinctCount returns how many different values nums holds.
func distinctCount(nums []int) int {
	seen := map[int]bool{}
	for _, n := range nums {
		seen[n] = true
	}
	return len(seen)
}

// dashTaglineIsNotAuthor reports whether the text after "Title - " in the
// release is a tagline the library shares and nothing else but a short list of
// release furniture. conflictingTitleAuthor reads that text as the author, so
// "The Primal Hunter 16 - A LitRPG Adventure [M4B]" was dropped as naming a
// different author although it names none (#4527).
//
// It is exact on purpose and only for the full wanted title, which must end in
// the book's own number (titleNum) and be the whole text before the dash, apart
// from the benign prefix (a track number, "Book 16") that dashLeftMatchesTitle
// accepts for conflictingTitleAuthor too, so the two readings stay in step:
//   - the text after the dash starts, after connecting words only, with a
//     tagline ownSubtitle would accept: derived from numbered siblings, at least
//     two different numbers, all of them below the book's own number (a
//     tagline carried by later volumes, or by duplicated rows, is not shown to
//     be this book's), never a book of its own;
//   - every token after the tagline is on dashFurniture or is a year. A name of
//     any length, a number, Book, Part, Vol, Complete, a language or any other
//     word keeps the author conflict.
func (tr *trailingRules) dashTaglineIsNotAuthor(release, title string) bool {
	if tr == nil || tr.titleNum == 0 || titleEndNumber(title) != tr.titleNum {
		return false
	}
	own := tr.titleNum
	wanted := foldTitleTokens(NormalizeRelease(title))
	for _, sep := range []string{" - ", " \u2013 ", " \u2014 "} {
		before, after, ok := strings.Cut(release, sep)
		if !ok || !dashLeftMatchesTitle(foldTitleTokens(NormalizeRelease(before)), wanted) {
			continue
		}
		attribution := NormalizeRelease(after)
		for _, ot := range tr.others {
			if ot.standalone || distinctCount(ot.siblingNums) < 2 || slices.Max(ot.siblingNums) >= own {
				continue
			}
			loc := phraseRegex(ot.ident).FindStringIndex(attribution)
			if loc == nil || !onlyConnecting(strings.Fields(attribution[:loc[0]])) {
				continue
			}
			if onlyFurniture(strings.Fields(attribution[loc[1]:])) {
				return true
			}
		}
		return false
	}
	return false
}

// dashFurniture are the only words that may follow the tagline after the dash:
// file formats. Judged on raw tokens, so no word is dropped for being short.
var dashFurniture = map[string]bool{
	"m4b": true, "m4a": true, "mp3": true, "epub": true, "pdf": true,
	"azw3": true, "mobi": true, "flac": true,
}

// onlyFurniture reports whether every token is a format word or a year from
// 1900 to the current year.
func onlyFurniture(toks []string) bool {
	for _, w := range toks {
		if dashFurniture[w] {
			continue
		}
		if y, err := strconv.Atoi(w); err == nil && len(w) == 4 && y >= 1900 && y <= time.Now().Year() {
			continue
		}
		return false
	}
	return true
}

// onlyConnecting reports whether every word is a connecting word.
func onlyConnecting(words []string) bool {
	for _, w := range words {
		if !connectingWords[w] {
			return false
		}
	}
	return true
}
