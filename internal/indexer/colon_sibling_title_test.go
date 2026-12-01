package indexer

import "testing"

// TestColonPrimaryTitleRejectsLibrarySibling pins #4230: a release that
// carries only the part before the colon, plus another of the author's library
// titles or a different series number, is another book.
func TestColonPrimaryTitleRejectsLibrarySibling(t *testing.T) {
	cases := []struct {
		name          string
		title, author string
		release       string
		bc            bookContext
		wantKept      bool
	}{
		{"series prefix then sibling after", "Fate of the Jedi: Abyss", "Troy Denning",
			"Star Wars - Fate of the Jedi - Vortex by Troy Denning",
			bookContext{seriesTitle: "Fate of the Jedi", otherTitles: []string{"Fate of the Jedi: Vortex", "Fate of the Jedi: Backlash"}}, false},
		{"sibling before series name", "X-Wing: Iron Fist", "Aaron Allston",
			"Mercy Kill Star Wars X-Wing by Aaron Allston",
			bookContext{otherTitles: []string{"Mercy Kill", "Starfighters of Adumar"}}, false},
		{"decimal series position", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
			"Tao Wong - [A Thousand Li 03.5] - The Favored Son (azw3)",
			bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4", otherTitles: []string{"The Favored Son"}}, false},
		{"bracketed series number", "Wayward Pines: osa I", "Blake Crouch",
			"Blake Crouch - [Wayward Pines 02] - Wayward (retail) (azw3)",
			bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1", otherTitles: []string{"Wayward"}}, false},
		{"bracketed number only, sibling not in library", "Wayward Pines: osa I", "Blake Crouch",
			"Blake Crouch - [Wayward Pines 02] - Wayward (retail) (azw3)",
			bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1"}, false},

		// Controls.
		{"own release", "Fate of the Jedi: Abyss", "Troy Denning",
			"Star Wars - Fate of the Jedi - Abyss by Troy Denning",
			bookContext{seriesTitle: "Fate of the Jedi", otherTitles: []string{"Fate of the Jedi: Vortex"}}, true},
		{"own release with matching bracket number", "Wayward Pines: osa I", "Blake Crouch",
			"Blake Crouch - [Wayward Pines 01] - Pines (azw3)",
			bookContext{seriesTitle: "Wayward Pines", seriesPosition: "1", otherTitles: []string{"Wayward"}}, true},
		{"one word library title does not count", "X-Wing: Iron Fist", "Aaron Allston",
			"Aaron Allston - X-Wing Rogue (epub)",
			bookContext{otherTitles: []string{"Rogue"}}, true},
		{"library title inside wanted title", "Fate of the Jedi: Abyss", "Troy Denning",
			"Star Wars - Fate of the Jedi - Abyss by Troy Denning",
			bookContext{otherTitles: []string{"Fate of the Jedi"}}, true},
		{"box set", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
			"Tao Wong - A Thousand Li Books 1-3 (epub)",
			bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4", otherTitles: []string{"The Favored Son"}}, true},
		{"release names full and sibling title", "Fate of the Jedi: Abyss", "Troy Denning",
			"Fate of the Jedi: Abyss and Vortex by Troy Denning",
			bookContext{seriesTitle: "Fate of the Jedi", otherTitles: []string{"Fate of the Jedi: Vortex"}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := batchVerdicts(c.title, c.author, []string{c.release}, c.bc)
			if _, present := got[c.release]; !present {
				t.Fatalf("release missing from verdicts")
			}
			if kept := got[c.release] == ""; kept != c.wantKept {
				t.Errorf("wantKept=%v, got %q", c.wantKept, got[c.release])
			}
		})
	}
}
