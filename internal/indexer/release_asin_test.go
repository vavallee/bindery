package indexer

import "testing"

// #4640: the release parser read any all capitals ten letter word starting
// with B as an Audible ASIN, so "BEGINNINGS" or "BARCHESTER" in a title set
// p.ASIN. A word with no digit is not an ASIN, the rule findASIN in the
// importer follows since #4623. Real ASINs, including one after a lookalike
// word in the same title, still parse.
func TestParseReleaseASIN_RequiresADigit(t *testing.T) {
	cases := []struct {
		title string
		want  string
	}{
		// The reporter's shape: a mixed audio and ebook title with an all
		// capitals B word and no real ASIN.
		{"Stephen King - BEGINNINGS (2024) MP3 + EPUB", ""},
		{"Anthony Trollope - BARCHESTER Towers EPUB + M4B", ""},
		{"BOOKSHELFS.BLACKWATER.Collection.m4b", ""},
		// Real ASINs.
		{"Dune.Herbert.[B0036S4B2G].m4b", "B0036S4B2G"},
		{"Project Hail Mary B08G9PRS1K Unabridged M4B", "B08G9PRS1K"},
		{"Andy Weir - The Martian {B00B5HZGUG} mp3", "B00B5HZGUG"},
		// Any digit qualifies, not only a B0 prefix, matching findASIN in
		// the importer (#4623).
		{"Dune B1ABCDEFGH m4b", "B1ABCDEFGH"},
		// Two ASINs: the first one in the title wins.
		{"Dune [B0036S4B2G] Messiah [B08G9PRS1K] m4b", "B0036S4B2G"},
		// A lookalike word ahead of the real ASIN does not hide it.
		{"BEGINNINGS Anthology B017V4IM1G M4B + PDF", "B017V4IM1G"},
	}
	for _, tc := range cases {
		if got := ParseRelease(tc.title).ASIN; got != tc.want {
			t.Errorf("ParseRelease(%q).ASIN = %q, want %q", tc.title, got, tc.want)
		}
	}
}
