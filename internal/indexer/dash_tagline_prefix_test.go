package indexer

import "testing"

// #4709 review: conflictingTitleAuthor reads the dash attribution after a
// benign prefix since #4631, and relevanceVerdict lets dashTaglineIsNotAuthor
// overrule it. The tagline check still wanted the bare title before the dash,
// so the #4527 escape stopped working once a track number or "Book 16" led the
// title: a shared tagline was dropped as a different author. Both readings now
// accept the same prefixes.
func TestDashTaglineAfterABenignPrefix(t *testing.T) {
	bc := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure"}}
	const title = "The Primal Hunter 16"
	kept := []string{
		"The Primal Hunter 16 - A LitRPG Adventure [M4B]",
		"03 The Primal Hunter 16 - A LitRPG Adventure [M4B]",
		"Book 16 The Primal Hunter 16 - A LitRPG Adventure [M4B]",
	}
	for _, rel := range kept {
		tr := newTrailingRules(title, bc, []string{"primal", "hunter", "16"})
		if !tr.dashTaglineIsNotAuthor(rel, title) {
			t.Errorf("dashTaglineIsNotAuthor(%q) = false, want true", rel)
		}
		if ok, reason := relevanceVerdict(title, "Zogarth", rel, bc); !ok {
			t.Errorf("release dropped (%s): %q", reason, rel)
		}
	}
	// A prefix that is not benign still keeps the attribution read: a name
	// before the title is not a track number.
	const named = "Someone Else The Primal Hunter 16 - A LitRPG Adventure [M4B]"
	if newTrailingRules(title, bc, []string{"primal", "hunter", "16"}).dashTaglineIsNotAuthor(named, title) {
		t.Errorf("dashTaglineIsNotAuthor(%q) = true, want false", named)
	}
	// A person after the dash is still another author with the prefix too.
	const other = "03 The Primal Hunter 16 - Someone Else [M4B]"
	if ok, reason := relevanceVerdict(title, "Zogarth", other, bc); ok || reason != authorReason {
		t.Errorf("relevanceVerdict(%q) = %v (%s), want dropped for the author", other, ok, reason)
	}
}

// Current policy, pinned rather than widened (#4709 review, finding 2): a
// "Title - Series" or "Title - Subtitle" release reads the text after the dash
// as the author, with or without a benign prefix, so both forms conflict
// alike.
func TestConflictingTitleAuthorPrefixedSubtitleMatchesUnprefixed(t *testing.T) {
	cases := []struct{ title, author, unprefixed, prefixed string }{
		{"The Name of the Wind", "Patrick Rothfuss", "The Name of the Wind - The Kingkiller Chronicle", "01 The Name of the Wind - The Kingkiller Chronicle"},
		{"The Name of the Wind", "Patrick Rothfuss", "The Name of the Wind - Kingkiller Chronicle EPUB", "Book 1 The Name of the Wind - Kingkiller Chronicle EPUB"},
		{"Dune", "Frank Herbert", "Dune - Deluxe Edition", "Vol 1 Dune - Deluxe Edition"},
	}
	for _, c := range cases {
		sets := [][]string{authorTokens(c.author)}
		u := conflictingTitleAuthor(c.unprefixed, c.title, sets)
		p := conflictingTitleAuthor(c.prefixed, c.title, sets)
		if !u || !p {
			t.Errorf("conflict unprefixed %q = %v, prefixed %q = %v; want both true (current policy)", c.unprefixed, u, c.prefixed, p)
		}
	}
}

// The prefix is cut at a word boundary: "12 Rules" does not end in the title
// "2 Rules", so nothing after its dash is read as an attribution. Without the
// space in the suffix the leftover "1" would pass as a benign number.
func TestDashLeftMatchesTitleNeedsAWordBoundary(t *testing.T) {
	if dashLeftMatchesTitle("12 rules", "2 rules") {
		t.Error(`dashLeftMatchesTitle("12 rules", "2 rules") = true, want false`)
	}
	if !dashLeftMatchesTitle("1 2 rules", "2 rules") {
		t.Error(`dashLeftMatchesTitle("1 2 rules", "2 rules") = false, want true`)
	}
	if conflictingTitleAuthor("12 Rules - Someone Else", "2 Rules", [][]string{authorTokens("Jordan Peterson")}) {
		t.Error("a title glued to a number prefix was read as crediting another author")
	}
}
