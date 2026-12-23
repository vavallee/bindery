package indexer

import (
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// A main title that is the series name (#4273).
//
// For "Mistborn: The Hero of Ages", book 3 of Mistborn, the main title says
// which series and nothing about which book. The plain "Author - Main" release
// that mainTitleOnly keeps for other subtitled books is here the first book or
// an unknown one. So for a single stored position of 2 or more, such a release
// has to say something about this book: its number, or a word of its subtitle.
//
// The number is read as loosely as possible, anywhere in the name and in any
// spelling ("Teil 3", "Saga 03", "bk3", "III", "Third"), because a false drop
// costs more than a false keep. Nothing is judged with no position: releases of
// "Series: Subtitle" books commonly carry the series name alone, and a number
// then proves nothing.

const reasonSeriesNameOnly = "release carries only the series name, and neither this book's number nor its subtitle"

var ordinalsInOrder = []string{
	"first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth",
	"eleventh", "twelfth", "thirteenth", "fourteenth", "fifteenth", "sixteenth", "seventeenth",
	"eighteenth", "nineteenth", "twentieth",
}

// formatDigitWords are format names whose digit is not a book number.
var formatDigitWords = map[string]bool{"mp3": true, "mp4": true, "m4a": true, "m4b": true, "azw3": true}

// seriesNameOnly reports whether a main title only release of a later series
// book names the series and nothing that points at this book.
func (si subtitleInfo) seriesNameOnly(tr *trailingRules, raw, n, identity string, primary []string) bool {
	if si.seriesLike || si.wantsSet || !tr.posKnown || tr.posLo != tr.posHi || tr.posLo < 2 {
		return false
	}
	if len(primary) == 0 || !slices.Equal(bareSeriesName(primary), bareSeriesName(si.seriesIdent)) {
		return false
	}
	// Subtitle words keep their umlauts and the release words are folded, so
	// they are compared as phrases and not for equality.
	for _, w := range si.ident {
		if ContainsPhrase(identity, []string{w}) {
			return false
		}
	}
	for _, w := range strings.Fields(n) {
		if namesNumber(w, tr.posLo) || slices.Contains(si.joined, w) {
			return false
		}
	}
	// "01-24" may be tracks, parts or a set that holds the book, and "1.5" a
	// size or a version: none says which book this is not.
	if joinedNumbers(raw) {
		return false
	}
	return !isSetTitle(raw) && MultiBookPackMarkerFor(raw, si.pack) == ""
}

// joinedNumbers reports whether the release holds two short numbers joined by a
// dash or a dot.
func joinedNumbers(raw string) bool {
	toks, ok := tokenizeRelease(raw)
	if !ok {
		return true
	}
	for i := 1; i < len(toks); i++ {
		sep := strings.TrimSpace(toks[i].sep)
		if len([]rune(sep)) != 1 || !strings.ContainsAny(sep, dashRunes+".") {
			continue
		}
		a, b := toks[i-1].text, toks[i].text
		if len(a) <= 3 && len(b) <= 3 && isAllDigits(a) && isAllDigits(b) {
			return true
		}
	}
	return false
}

// runTogether is the subtitle written as one word ("HeroOfAges"), with and
// without a leading article, in the release alphabet.
func runTogether(subtitle string) []string {
	words := strings.Fields(NormalizeRelease(subtitle))
	if len(words) < 2 {
		return nil
	}
	out := []string{strings.Join(words, "")}
	switch words[0] {
	case "the", "a", "an", "der", "die", "das":
		out = append(out, strings.Join(words[1:], ""))
	}
	return out
}

// bareSeriesName drops the words a series title adds to the name itself.
func bareSeriesName(words []string) []string {
	for len(words) > 1 {
		switch words[len(words)-1] {
		case "series", "saga":
			words = words[:len(words)-1]
		default:
			return words
		}
	}
	return words
}

// namesNumber reports whether the release word w can be read as the number v.
func namesNumber(w string, v int) bool {
	if formatDigitWords[w] {
		return false
	}
	if numberWords[w] == v || (v <= len(ordinalsInOrder) && w == ordinalsInOrder[v-1]) {
		return true
	}
	if isRomanWord(w) && romanValue(strings.ToUpper(w)) == v {
		return true
	}
	for _, digits := range strings.FieldsFunc(w, func(r rune) bool { return !unicode.IsDigit(r) }) {
		if got, err := strconv.Atoi(digits); err == nil && got == v {
			return true
		}
	}
	return false
}
