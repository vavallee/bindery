package seriesmatch

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// splitEditionMarkerRe matches a "Part N" marker, with an optional "of M":
// "Part 1", "Pt. 2", "Part 1 of 3". It is the same pattern the importer and
// the series diff (#2524) use for the same marker.
var splitEditionMarkerRe = regexp.MustCompile(`(?i)\b(?:part|pt)\.?\s*\d+(?:\.\d+)?(?:\s+of\s+\d+)?\b`)

// SplitEditionPartOf reports whether the book titled partTitle at
// partPosition is one part of a split edition of the book titled wholeTitle
// at wholePosition: Stormlight's "The Way of Kings, Part 1" at 1.1 under
// "The Way of Kings" at 1.
//
// It is the two signal rule #2524 introduced for the Hardcover series diff,
// applied to rows already in the library (#3048). Both signals are required:
//
//  1. partPosition is fractional and its integer floor is wholePosition.
//  2. partTitle is wholeTitle followed by a "Part N" marker. A subtitle after
//     the marker is ignored ("The Great Hunt, Part 2 of 2: New Threads in
//     the Pattern").
//
// Position alone is not enough: a real novella sits at a fractional position
// too (Edgedancer at 2.5 beside Words of Radiance at 2) and has no marker. A
// title alone is not enough either: a series made only of split parts, with
// no whole at the integer position, has nothing to be covered by.
func SplitEditionPartOf(partTitle, partPosition, wholeTitle, wholePosition string) bool {
	floor, ok := fractionalFloor(partPosition)
	if !ok || !SamePosition(floor, wholePosition) {
		return false
	}
	return SplitEditionTitleOf(partTitle, wholeTitle)
}

// SplitEditionTitleOf is signal 2 of SplitEditionPartOf on its own: partTitle
// is wholeTitle followed by a "Part N" marker. It is only a sound test by
// itself where signal 1 cannot be evaluated, which is a part and a whole that
// share no series (#3324): each series numbers its own volumes, so a position
// in one says nothing about a position in the other. Inside one series, use
// SplitEditionPartOf.
func SplitEditionTitleOf(partTitle, wholeTitle string) bool {
	base, ok := SplitEditionBase(partTitle)
	return ok && base == CleanTitle(wholeTitle)
}

// SplitEditionBase returns the CleanTitle form of the title before a "Part N"
// marker, which is what SplitEditionTitleOf compares to CleanTitle of the
// whole, and false when partTitle has no marker or nothing before it. It lets
// a caller pairing one part against many wholes parse the part once.
func SplitEditionBase(partTitle string) (string, bool) {
	loc := splitEditionMarkerRe.FindStringIndex(partTitle)
	if loc == nil {
		return "", false
	}
	base := CleanTitle(strings.TrimRight(strings.TrimSpace(partTitle[:loc[0]]), " ,:;-"))
	return base, base != ""
}

// fractionalFloor returns the integer floor of pos when pos is a fractional
// number ("1.1" gives "1"), and false for a whole number, a blank or anything
// that does not parse.
func fractionalFloor(pos string) (string, bool) {
	f, ok := numericPosition(pos)
	if !ok {
		return "", false
	}
	floor := math.Floor(f)
	if math.Abs(f-floor) < 1e-9 {
		return "", false
	}
	return strconv.FormatFloat(floor, 'f', -1, 64), true
}

// OnlyFractionalPositions reports whether at least one position is numeric
// and every numeric position is fractional. Blank and nonnumeric values are ignored.
func OnlyFractionalPositions(positions []string) bool {
	numeric := false
	for _, pos := range positions {
		f, ok := numericPosition(pos)
		if !ok {
			continue
		}
		if math.Abs(f-math.Floor(f)) < 1e-9 {
			return false
		}
		numeric = true
	}
	return numeric
}

func numericPosition(pos string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(pos), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}
