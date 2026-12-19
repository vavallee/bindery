package indexer

import "testing"

// TestOwnNumberSubtitleReporterScenario is #4527 as reported: the wanted book
// is "The Primal Hunter 16", the library holds volume 15 stored with the
// series tagline, and the only release repeats that tagline after volume 16.
func TestOwnNumberSubtitleReporterScenario(t *testing.T) {
	bc := bookContext{
		seriesTitle:    "The Primal Hunter",
		seriesPosition: "16",
		otherTitles:    []string{"The Primal Hunter 15: A LitRPG Adventure"},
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
		otherTitles: []string{"The Primal Hunter 15: A LitRPG Adventure"}}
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

// TestOwnNumberSubtitleAcceptsOtherVolumesSubtitle records the one incoherent
// shape the rule accepts: the wanted book's own number followed by a subtitle
// that only another volume carries. Nothing in the release says which is
// wrong, the number or the subtitle, and the number is the part a release
// states on purpose, so the release is kept. A wrong volume number is still
// rejected (TestOwnNumberSubtitleKeepsGuards).
func TestOwnNumberSubtitleAcceptsOtherVolumesSubtitle(t *testing.T) {
	bc := bookContext{seriesTitle: "The Primal Hunter", seriesPosition: "16",
		otherTitles: []string{"The Primal Hunter 17: Wrath of the Void"}}
	kept, reason := relevanceVerdict("The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16 - Wrath of the Void by Zogarth", bc)
	if !kept {
		t.Fatalf("expected kept, dropped: %q", reason)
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
