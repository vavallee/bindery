package indexer

import (
	"regexp"
	"strings"
)

// volumeSubtitleRe matches a subtitle that only numbers the book: "Year 2",
// "Volume 3", "Vol. 4", "4".
var volumeSubtitleRe = regexp.MustCompile(`^(?:\p{L}+\.? )?\d{1,3}$`)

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
// inside such a set. A plain "Super Powereds" beside those two is not one of
// them with its subtitle dropped by the source: nothing says which, and
// binding it to either merges two books. Outside a set the rule is unchanged,
// so "Dune" and "Dune: A Novel" are still one work.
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

// LookupWork is Lookup for a caller that knows which titles are numbered
// sets. A title inside a set matches only a title with the same canonical
// key, so the plain title and a numbered sibling never stand for each other
// in either direction; every other title gets Lookup unchanged.
func (ix *TitleIndex[T]) LookupWork(title string, sets *VolumeSets) (T, bool) {
	if !sets.Contains(title) {
		return ix.Lookup(title)
	}
	v, ok := ix.exact[CanonicalDedupKey(title)]
	return v, ok
}
