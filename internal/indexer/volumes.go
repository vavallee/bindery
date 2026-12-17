package indexer

import (
	"regexp"
	"strings"
)

// volumeSubtitleRe matches a subtitle that only numbers the book: a number of
// up to three digits, alone or after one of a short list of volume words,
// with an optional dot ("Year 2", "Volume 3", "Vol. 4", "4").
//
// The list is closed on purpose. Any word plus a number also matches
// "Edition 7", "Version 2", "Grade 5" and "Agent 47", which number an edition
// or are simply the title, and treating those as volumes turns two editions
// of one book into two books. A volume word missing from the list ("Teil 2",
// "Band 3", "Tome 2") only leaves the old behaviour in place: the records
// merge by title as they always did.
var volumeSubtitleRe = regexp.MustCompile(`(?i)^(?:(?:year|book|volume|vol|part|episode|season|issue|number|no)\.? )?\d{1,3}$`)

// IsVolumeSubtitle reports whether a subtitle does nothing but number the
// book within a set that shares one title, as in "Super Powereds: Year 2".
func IsVolumeSubtitle(subtitle string) bool {
	return volumeSubtitleRe.MatchString(strings.TrimSpace(subtitle))
}

// VolumeSets records which main titles are a numbered set: at least two
// titles that share a main title and carry different volume subtitles, such
// as "Super Powereds: Year 2" and "Super Powereds: Year 3" (#4500).
//
// It exists because the one-sided subtitle rule (TitlesNeedCorroboration
// accepted as the same work, which is what TitleIndex.Lookup does) is wrong
// for the numbered titles of such a set. A plain "Super Powereds" beside
// those two is not one of them with its subtitle dropped by the source:
// nothing says which, and binding it to either merges two books. Every other
// pair keeps the rule, inside a set too, so "Dune" and "Dune: A Novel" are
// still one work, and so are "The Stand" and "The Stand: The Complete and
// Uncut Edition" when "The Stand: Volume 1" and ": Volume 2" exist.
//
// The zero value is not usable; call NewVolumeSets. A nil *VolumeSets
// contains nothing.
type VolumeSets struct {
	// main title key to the distinct volume subtitles seen under it.
	volumes map[string]map[string]struct{}
}

// NewVolumeSets returns an empty set.
func NewVolumeSets() *VolumeSets {
	return &VolumeSets{volumes: make(map[string]map[string]struct{})}
}

// Add records a title. Titles without a volume subtitle are ignored.
func (s *VolumeSets) Add(title string) {
	main, sub := SplitSubtitle(title)
	if !IsVolumeSubtitle(sub) {
		return
	}
	key := NormalizeTitleForDedup(main)
	if key == "" {
		return
	}
	if s.volumes[key] == nil {
		s.volumes[key] = make(map[string]struct{})
	}
	s.volumes[key][strings.ToLower(sub)] = struct{}{}
}

// Contains reports whether title belongs to a numbered set: its main title
// has at least two different volume subtitles on record. It is true for the
// numbered titles themselves and for the plain title beside them.
func (s *VolumeSets) Contains(title string) bool {
	if s == nil {
		return false
	}
	return len(s.volumes[MainTitleKey(title)]) >= 2
}

// Separates reports whether a and b are a plain title and a numbered title
// of one set: exactly one of them carries a subtitle, that subtitle is a
// volume subtitle, and the main title is a numbered set. Such a pair is two
// books, although CompareTitles calls it TitlesNeedCorroboration. It is the
// rule LookupWork applies, for a caller that adjudicates pairs itself.
func (s *VolumeSets) Separates(a, b string) bool {
	if !s.Contains(a) {
		return false
	}
	_, subA := SplitSubtitle(a)
	_, subB := SplitSubtitle(b)
	switch {
	case subA == "" && subB != "":
		return IsVolumeSubtitle(subB)
	case subA != "" && subB == "":
		return IsVolumeSubtitle(subA)
	}
	return false
}

// LookupWork is Lookup for a caller that knows which titles are numbered
// sets. Inside a set one match is refused: a one-sided subtitle whose
// subtitled side is a volume subtitle, in either direction. So the plain
// "Super Powereds" and "Super Powereds: Year 2" never stand for each other,
// while an equal canonical key still matches, and so does a one-sided
// subtitle that describes the book ("The Stand" against "The Stand: The
// Complete and Uncut Edition"). A title outside every set gets Lookup
// unchanged.
func (ix *TitleIndex[T]) LookupWork(title string, sets *VolumeSets) (T, bool) {
	if !sets.Contains(title) {
		return ix.Lookup(title)
	}
	var zero T
	key := CanonicalDedupKey(title)
	if v, ok := ix.exact[key]; ok {
		return v, true
	}
	main := MainTitleKey(title)
	if main != key {
		// The incoming title carries a subtitle. Two different subtitles are
		// two works (CompareTitles), so the only candidate is a stored row
		// that dropped it, and a volume subtitle is never one a row dropped.
		if _, sub := SplitSubtitle(title); IsVolumeSubtitle(sub) {
			return zero, false
		}
		v, ok := ix.exact[main]
		return v, ok
	}
	// The incoming title is the plain one: it matches a stored row whose
	// subtitle describes the book, never one whose subtitle numbers it.
	for _, e := range ix.byMain[main] {
		if _, sub := SplitSubtitle(e.title); IsVolumeSubtitle(sub) {
			continue
		}
		if CompareTitles(title, e.title) != TitlesDifferent {
			return e.value, true
		}
	}
	return zero, false
}
