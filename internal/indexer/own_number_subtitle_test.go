package indexer

import "testing"

// TestOwnNumberSubtitleReporterScenario is #4527 as reported: the wanted book
// is "The Primal Hunter 16", the library holds volume 15 stored with the
// series tagline, and the only release repeats that tagline after volume 16.
func TestOwnNumberSubtitleReporterScenario(t *testing.T) {
	bc := bookContext{
		seriesTitle:    "The Primal Hunter",
		seriesPosition: "16",
		otherTitles: []string{
			"The Primal Hunter 15: A LitRPG Adventure",
			"The Primal Hunter 14: A LitRPG Adventure",
		},
	}
	kept, reason := relevanceVerdict("The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", bc)
	if !kept {
		t.Fatalf("release dropped: %q", reason)
	}
}

// TestOwnNumberSubtitleKeepsGuards pins the protections the own number rule
// must not weaken. Each case is dropped on main and has to stay dropped.
func TestOwnNumberSubtitleKeepsGuards(t *testing.T) {
	ph := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure"}}
	cases := []struct {
		name, title, author, release string
		bc                           bookContext
	}{
		{"run on title, #4401", "Pride and Prejudice", "Jane Austen",
			"Pride and Prejudice and Zombies by Jane Austen and Seth Grahame-Smith", bookContext{}},
		{"later volume, #4230", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 17: A LitRPG Adventure by Zogarth", ph},
		{"earlier volume, #4174", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 15: A LitRPG Adventure by Zogarth", ph},
		{"Title 2 against Title 20", "Mage Errant 2", "John Bierce",
			"Mage Errant 20: A LitRPG Adventure by John Bierce",
			bookContext{seriesTitle: "Mage Errant", seriesPosition: "2",
				otherTitles: []string{"Mage Errant 1: A LitRPG Adventure"}}},
		{"box set", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter Books 1-16 Box Set by Zogarth", ph},
		{"sibling book named after the title", "Harry Potter and the Philosopher's Stone", "J. K. Rowling",
			"J. K. Rowling - Harry Potter and the Philosopher's Stone - Harry Potter and the Chamber of Secrets (epub)",
			bookContext{otherTitles: []string{"Harry Potter and the Chamber of Secrets"}}},
		{"main title only sibling release, #4389", "Title", "Some Author",
			"Title 2: Second Subtitle by Some Author",
			bookContext{otherTitles: []string{"Title 2: Second Subtitle"}}},
		{"distinct book after own number", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16 - Fall of the Dungeon by Zogarth",
			bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
				otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "Fall of the Dungeon"}}},
		{"unnumbered subtitle of a numbered sibling, no own number", "Title", "Some Author",
			"Title: Second Subtitle by Some Author",
			bookContext{otherTitles: []string{"Title 2: Second Subtitle"}}},
		{"subtitle also a book of its own in the library", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: A LitRPG Adventure by Zogarth",
			bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
				otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "A LitRPG Adventure"}}},
		{"title words between the own number and the subtitle", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16 Fall of the Dungeon A LitRPG Adventure by Zogarth", ph},
		{"box set wording after the tagline", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: A LitRPG Adventure (Box Set) by Zogarth", ph},
		{"complete series wording after the tagline", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: A LitRPG Adventure Complete Series by Zogarth", ph},
		{"omnibus of two volumes", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16 and 17: A LitRPG Adventure Omnibus by Zogarth", ph},
		{"range of volumes", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16-17: A LitRPG Adventure by Zogarth", ph},
		{"another volume's real title after the own number", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: Wrath of the Void by Zogarth",
			bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
				otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 17: Wrath of the Void"}}},
		{"another volume's real title after a dash", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16 - Wrath of the Void by Zogarth",
			bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
				otherTitles: []string{"The Primal Hunter 17: Wrath of the Void"}}},
		{"one sibling's real title after the own number", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: Fall of the Dungeon by Zogarth",
			bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
				otherTitles: []string{"The Primal Hunter 15: Fall of the Dungeon"}}},
		{"the wanted number equals a sibling's number", "The Primal Hunter 15", "Zogarth",
			"The Primal Hunter 15: A LitRPG Adventure by Zogarth", bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "15",
				otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure"}}},
		{"decimal volume", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16.5: A LitRPG Adventure by Zogarth", ph},
		{"bundle wording after the tagline", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: A LitRPG Adventure Bundle by Zogarth", ph},
		{"compendium wording after the tagline", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: A LitRPG Adventure Compendium by Zogarth", ph},
		{"another volume's multi word title after the tagline", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: A LitRPG Adventure: Wrath of the Void by Zogarth",
			bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
				otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure", "The Primal Hunter 14: A LitRPG Adventure", "The Primal Hunter 17: Wrath of the Void"}}},
		{"wrong author", "The Primal Hunter 16", "Zogarth",
			"The Primal Hunter 16: A LitRPG Adventure by Someone Else", ph},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if kept, _ := relevanceVerdict(c.title, c.author, c.release, c.bc); kept {
				t.Fatalf("release kept: %q", c.release)
			}
		})
	}
}

func TestOwnNumberHelpers(t *testing.T) {
	toks := func(raw string) []relTok {
		r, _ := tokenizeRelease(raw)
		return r
	}
	tr := &trailingRules{titleNum: 16, posKnown: true, posLo: 16, posHi: 16}
	if got := tr.ownNumber(toks("Primal Hunter 16 A LitRPG"), 2); got != 16 {
		t.Errorf("number right after the title: got %d, want 16", got)
	}
	if got := tr.ownNumber(toks("Primal Hunter 17 A LitRPG"), 2); got != 0 {
		t.Errorf("number outside the position: got %d, want 0", got)
	}
	noPos := &trailingRules{titleNum: 16}
	if got := noPos.ownNumber(toks("Primal Hunter 17 A LitRPG"), 3); got != 0 {
		t.Errorf("title number not carried by the release: got %d, want 0", got)
	}
	if got := noPos.ownNumber(toks("Primal Hunter 16 A LitRPG"), 3); got != 16 {
		t.Errorf("title number carried by the release: got %d, want 16", got)
	}
	if got := titleEndNumber("The Primal Hunter 16"); got != 16 {
		t.Errorf("titleEndNumber: got %d", got)
	}
	if got := titleEndNumber("Fahrenheit 451 and More 1999"); got != 0 {
		t.Errorf("titleEndNumber on a year: got %d", got)
	}
	if got := seriesPositionNumber("the primal hunter 15: a litrpg adventure"); got != 15 {
		t.Errorf("seriesPositionNumber: got %d", got)
	}
}

func TestOwnSubtitleDecisions(t *testing.T) {
	toks := func(raw string) []relTok {
		r, _ := tokenizeRelease(raw)
		return r
	}
	shared := otherTitle{siblingNums: []int{15, 14}}
	rest := toks("16 A LitRPG Adventure")
	if !ownSubtitle(shared, rest, 1, 16) {
		t.Error("tagline shared by two siblings after the own number should be skipped")
	}
	if ownSubtitle(shared, rest, 1, 0) {
		t.Error("no own number must not skip")
	}
	if ownSubtitle(otherTitle{siblingNums: []int{15}}, rest, 1, 16) {
		t.Error("a subtitle on one sibling alone must not skip")
	}
	if ownSubtitle(otherTitle{siblingNums: []int{15, 15}}, rest, 1, 16) {
		t.Error("two entries with the same number are one sibling")
	}
	if ownSubtitle(otherTitle{siblingNums: []int{16, 15}}, rest, 1, 16) {
		t.Error("a sibling with the own number must not skip")
	}
	if ownSubtitle(otherTitle{siblingNums: []int{15, 14}, standalone: true}, rest, 1, 16) {
		t.Error("a standalone title must not skip")
	}
	if ownSubtitle(shared, toks("17 A LitRPG Adventure"), 1, 16) {
		t.Error("another number in front of the subtitle must not skip")
	}
	if ownSubtitle(shared, toks("16 Fall A LitRPG Adventure"), 2, 16) {
		t.Error("title words in front of the subtitle must not skip")
	}
	if !ownSubtitle(shared, toks("Book 16 A LitRPG Adventure"), 2, 16) {
		t.Error("a marker word and the own number in front should be skipped")
	}
	if !ownSubtitle(shared, toks("16 of A LitRPG Adventure"), 2, 16) {
		t.Error("a connecting word in front should be skipped")
	}
}

func TestOwnNumberBoundaries(t *testing.T) {
	toks := func(raw string) []relTok {
		r, _ := tokenizeRelease(raw)
		return r
	}
	tr := &trailingRules{posKnown: true, posLo: 16, posHi: 18}
	for _, c := range []struct {
		raw  string
		k    int
		want int
	}{
		{"Hunter 16 A", 1, 16},
		{"Hunter 18 A", 1, 18},
		{"Hunter 15 A", 1, 0},
		{"Hunter 19 A", 1, 0},
		{"Hunter Book 17 A", 1, 17},
		{"Hunter Vol 17 A", 1, 17},
		{"Hunter 1017 A", 1, 0},
	} {
		if got := tr.ownNumber(toks(c.raw), c.k); got != c.want {
			t.Errorf("%q: got %d, want %d", c.raw, got, c.want)
		}
	}
	// A four digit number is a year, never a volume.
	year := &trailingRules{posKnown: true, posLo: 2024, posHi: 2024}
	if got := year.ownNumber(toks("Hunter 2024 A"), 1); got != 0 {
		t.Errorf("year: got %d", got)
	}
	if got := seriesPositionNumber("hunter 2024: a litrpg adventure"); got != 0 {
		t.Errorf("year in a sibling title: got %d", got)
	}
	// No position and nothing implied: only the title's own number counts.
	bare := &trailingRules{}
	if got := bare.ownNumber(toks("Hunter 16 A"), 1); got != 0 {
		t.Errorf("no position: got %d", got)
	}
	// k at 0 must not index before the start.
	titled := &trailingRules{titleNum: 16}
	if got := titled.ownNumber(toks("16 A"), 0); got != 0 {
		t.Errorf("k 0: got %d", got)
	}
	implied := &trailingRules{implied: true, posLo: 2, posHi: 2}
	if got := implied.ownNumber(toks("Hunter 2 A"), 1); got != 2 {
		t.Errorf("implied position: got %d", got)
	}
}

// Wording main already keeps for another reason still never takes the skip.
func TestOwnNumberUnlessSetWording(t *testing.T) {
	tr := &trailingRules{titleNum: 16}
	for _, raw := range []string{
		"The Primal Hunter 16: A LitRPG Adventure Box Set",
		"The Primal Hunter 16: A LitRPG Adventure Bundle",
		"The Primal Hunter 16: A LitRPG Adventure Series Bundle",
		"The Primal Hunter 16: A LitRPG Adventure Compendium",
		"The Primal Hunter 16: A LitRPG Adventure 3-in-1",
		"The Primal Hunter 16: A LitRPG Adventure 3 in 1",
		"The Primal Hunter 16: A LitRPG Adventure Trilogy",
	} {
		toks, _ := tokenizeRelease(raw)
		if got := tr.ownNumberUnlessSet(raw, toks, 4); got != 0 {
			t.Errorf("%q: got %d, want 0", raw, got)
		}
	}
	raw := "The Primal Hunter 16: A LitRPG Adventure [M4B]"
	toks, _ := tokenizeRelease(raw)
	if got := tr.ownNumberUnlessSet(raw, toks, 4); got != 16 {
		t.Errorf("single book: got %d, want 16", got)
	}
}
