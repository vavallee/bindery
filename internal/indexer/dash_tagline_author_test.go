package indexer

import "testing"

// The dash form of #4527: "Title - Tagline" with no author. conflictingTitleAuthor
// reads what follows the dash as an author, so a release that carries only the
// series tagline the library shares was dropped as naming a different author.
func TestDashTaglineIsNotAnAuthor(t *testing.T) {
	two := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure"}}
	one := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure"}}
	real := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure",
			"The Primal Hunter 17: Wrath of the Void"}}
	cases := []struct {
		name, release string
		bc            bookContext
		keep          bool
	}{
		{"dash tagline, format tag only", "The Primal Hunter 16 - A LitRPG Adventure [M4B]", two, true},
		{"dash tagline, year and format", "The Primal Hunter 16 - A LitRPG Adventure (2024) [M4B]", two, true},
		{"dash tagline, language and format", "The Primal Hunter 16 - A LitRPG Adventure [English / M4B]", two, true},
		{"dash tagline with the author", "The Primal Hunter 16 - A LitRPG Adventure by Zogarth [ENG / M4B]", two, true},
		{"dash tagline, other volumes also real titled", "The Primal Hunter 16 - A LitRPG Adventure [M4B]", real, true},

		{"another person after the tagline", "The Primal Hunter 16 - A LitRPG Adventure - Someone Else [M4B]", two, false},
		{"by another author after the tagline", "The Primal Hunter 16 - A LitRPG Adventure by Someone Else [M4B]", two, false},
		{"a name that is not a tagline", "The Primal Hunter 16 - Someone Else [M4B]", two, false},
		{"name before the tagline", "The Primal Hunter 16 - Someone Else A LitRPG Adventure [M4B]", two, false},
		{"tagline held by one sibling only", "The Primal Hunter 16 - A LitRPG Adventure [M4B]", one, false},
		{"no sibling carries the tagline", "The Primal Hunter 16 - A LitRPG Adventure [M4B]",
			bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16"}, false},
		{"box set wording", "The Primal Hunter 16 - A LitRPG Adventure Box Set [M4B]", two, false},
		{"complete series wording", "The Primal Hunter 16 - A LitRPG Adventure Complete Series [M4B]", two, false},
		{"range of volumes", "The Primal Hunter 16-17 - A LitRPG Adventure [M4B]", two, false},
		{"earlier volume", "The Primal Hunter 15 - A LitRPG Adventure [M4B]", two, false},
		{"later volume", "The Primal Hunter 17 - A LitRPG Adventure [M4B]", two, false},
		{"another volume's real title", "The Primal Hunter 16 - Wrath of the Void [M4B]", real, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			kept, reason := relevanceVerdict("The Primal Hunter 16", "Zogarth", c.release, c.bc)
			if kept != c.keep {
				t.Fatalf("kept=%v (%q), want %v: %q", kept, reason, c.keep, c.release)
			}
		})
	}
}

// A tagline on a single numbered sibling cannot be told from that sibling's
// real title ("17: Wrath of the Void"), so it stays another title (#4527).
func TestSingleSiblingTaglineStaysAnotherTitle(t *testing.T) {
	bc := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure"}}
	kept, reason := relevanceVerdict("The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", bc)
	if kept || reason != reasonAnotherTitle {
		t.Fatalf("kept=%v reason=%q", kept, reason)
	}
}

// dashTaglineIsNotAuthor is exercised directly where the other title rule
// would also reject the release and hide a broken author side.
func TestDashTaglineIsNotAuthorHelper(t *testing.T) {
	tr := func(titles ...string) *trailingRules {
		return newTrailingRules("The Primal Hunter 16", bookContext{seriesTitle: "The Primal Hunter",
			seriesPosition: "16", otherTitles: titles}, []string{"primal", "hunter", "16"})
	}
	shared := []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure"}
	const rel = "The Primal Hunter 16 - A LitRPG Adventure [M4B]"
	const title = "The Primal Hunter 16"
	if !tr(shared...).dashTaglineIsNotAuthor(rel, title) {
		t.Error("shared tagline with a format tag should not be an author")
	}
	if tr(append(shared, "A LitRPG Adventure")...).dashTaglineIsNotAuthor(rel, title) {
		t.Error("a tagline that is also a book of its own must stay an attribution")
	}
	if tr(shared...).dashTaglineIsNotAuthor("The Primal Hunter 16 - Someone Else A LitRPG Adventure [M4B]", title) {
		t.Error("a name in front of the tagline must stay an attribution")
	}
	if tr(shared...).dashTaglineIsNotAuthor("The Primal Hunter 15 - A LitRPG Adventure [M4B]", title) {
		t.Error("a different title in front of the dash must not be skipped")
	}
}
