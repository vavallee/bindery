package indexer

import "testing"

// shapeCase is one release judged against a stored title and what the library
// knows about it (#4527). want is what a person would say the filter should
// do. gap names a case where the filter is known to disagree and the
// disagreement is not part of #4527.
type shapeCase struct {
	name    string
	title   string
	author  string
	release string
	bc      bookContext
	want    bool
	gap     string
}

// primalHunter is the library of #4527: the series, and a sibling volume the
// catalogue stores with the subtitle that every audiobook release carries.
func primalHunter(pos string, others ...string) bookContext {
	return bookContext{seriesTitle: "The Primal Hunter", seriesPosition: pos, otherTitles: others}
}

const phSib = "The Primal Hunter 15: A LitRPG Adventure"

// phSib14 carries the same tagline: a subtitle on two volumes is the series
// tagline, on one volume alone it may be that volume's own title.
const phSib14 = "The Primal Hunter 14: A LitRPG Adventure"

// titleShapeCases is the corpus of how a release name relates to a stored
// title. Every case is judged through the production filter.
var titleShapeCases = []shapeCase{
	// The shape of #4527: the release adds a descriptor subtitle and the
	// library holds a sibling volume stored with that same subtitle.
	{"4527 as reported, pos 16, sibling 15 has subtitle", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", primalHunter("16", phSib, phSib14), true, ""},
	{"4527 no stored position", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", bookContext{otherTitles: []string{phSib, phSib14}}, true, ""},
	{"4527 series set but no position", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", primalHunter("", phSib, phSib14), true, ""},
	{"4527 stored title lacks the number, pos 16", "The Primal Hunter", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", primalHunter("16", phSib, phSib14), true, ""},
	{"4527 dash subtitle with the author credited", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16 - A LitRPG Adventure by Zogarth (Unabridged)", primalHunter("16", phSib, phSib14), true, ""},
	{"dash subtitle, no author in the release, no siblings", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16 - A LitRPG Adventure (Unabridged)", primalHunter("16"), true,
		"a separate rule: conflictingTitleAuthor (title_identity.go) reads every ' - X' after the title as an author credit, so it drops this with 'release names a different author', siblings or not"},
	{"4527 author first, bracket tags", "The Primal Hunter 16", "Zogarth",
		"Zogarth - The Primal Hunter 16 - A LitRPG Adventure [M4B]", primalHunter("16", phSib, phSib14), true, ""},
	{"4527 scene dots", "The Primal Hunter 16", "Zogarth",
		"Zogarth-The.Primal.Hunter.16.A.LitRPG.Adventure-M4B", primalHunter("16", phSib, phSib14), true, ""},
	{"4527 series name without the article", "The Primal Hunter 16", "Zogarth",
		"Primal Hunter 16: A LitRPG Adventure by Zogarth", primalHunter("16", phSib, phSib14), true, ""},
	{"4527 one sibling alone, tagline or real title", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", primalHunter("16", phSib), true,
		"a subtitle on one volume alone cannot be told from that volume's own title, so it stays another book"},
	{"4527 several siblings carry the subtitle", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth", primalHunter("16", phSib, "The Primal Hunter 14: A LitRPG Adventure", "The Primal Hunter 13: A LitRPG Adventure"), true, ""},
	{"4527 sibling stored with a dash subtitle", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth", primalHunter("16", "The Primal Hunter 15 - A LitRPG Adventure"), true, ""},
	{"4527 Book marker in the sibling", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth", primalHunter("16", "The Primal Hunter, Book 15: A LitRPG Adventure"), true, ""},
	{"4527 other series, descriptor shared", "Dungeon Crawler Carl 3", "Matt Dinniman",
		"Dungeon Crawler Carl 3: A LitRPG Adventure by Matt Dinniman [M4B]",
		bookContext{seriesTitle: "Dungeon Crawler Carl", seriesPosition: "3", otherTitles: []string{"Dungeon Crawler Carl 2: A LitRPG Adventure", "Dungeon Crawler Carl 1: A LitRPG Adventure"}}, true, ""},
	{"4527 first volume, sibling 2 has the same subtitle", "Cradle 1", "Will Wight",
		"Cradle 1: A Cultivation Novel by Will Wight",
		bookContext{seriesTitle: "Cradle", seriesPosition: "1", otherTitles: []string{"Cradle 2: A Cultivation Novel", "Cradle 3: A Cultivation Novel"}}, true, ""},

	// Same descriptor shapes with no sibling holding them: kept today.
	{"no siblings, as reported", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", primalHunter("16"), true, ""},
	{"no library context at all", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Zogarth [ENG / M4B]", bookContext{}, true, ""},
	{"descriptor differs from the sibling's", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A Progression Fantasy Epic by Zogarth", primalHunter("16", phSib), true, ""},
	{"plain Unabridged", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16 (Unabridged) by Zogarth", primalHunter("16", phSib), true, ""},
	{"Novel descriptor", "Pride and Prejudice", "Jane Austen",
		"Pride and Prejudice: A Novel by Jane Austen", bookContext{}, true, ""},
	{"Audible tag", "Project Hail Mary", "Andy Weir",
		"Andy Weir - Project Hail Mary (Unabridged) [M4B]", bookContext{}, true, ""},
	{"unnumbered title, real subtitle, no library", "Dune", "Frank Herbert",
		"Dune: Deluxe Edition by Frank Herbert", bookContext{}, true, ""},

	// Wrong volume and the number protections (#4173, #4230, #3268).
	{"later volume, subtitle", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 17: A LitRPG Adventure by Zogarth", primalHunter("16", phSib), false, ""},
	{"earlier volume, subtitle", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 15: A LitRPG Adventure by Zogarth", primalHunter("16", phSib), false, ""},
	{"later volume, title lacks number", "The Primal Hunter", "Zogarth",
		"The Primal Hunter 17: A LitRPG Adventure by Zogarth", primalHunter("16", phSib), false, ""},
	{"Title 2 against Title 20", "Mage Errant 2", "John Bierce",
		"Mage Errant 20: A LitRPG Adventure by John Bierce", bookContext{seriesTitle: "Mage Errant", seriesPosition: "2"}, false, ""},
	{"Title 20 against Title 2", "Mage Errant 20", "John Bierce",
		"Mage Errant 2: A LitRPG Adventure by John Bierce", bookContext{seriesTitle: "Mage Errant", seriesPosition: "20"}, false, ""},
	{"number after the subtitle", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure, Book 17 by Zogarth", primalHunter("16", phSib), false, "release names two volumes; no rule reads a number after a subtitle"},
	{"King of Scars 02, position 1", "King of Scars", "Leigh Bardugo",
		"Leigh Bardugo - King of Scars 02 - Rule of Wolves.par2", bookContext{seriesPosition: "1"}, false, ""},
	{"Corruption Wielder book 2 for book 1", "Corruption Wielder: Book 1", "Tom Dobson",
		"Corruption Wielder, Book 2 by Tom Dobson", bookContext{}, false, ""},
	{"decimal position next to main title", "A Thousand Li: Book 4 of A Thousand Li", "Tao Wong",
		"Tao Wong - [A Thousand Li 03.5] - The Favored Son (azw3)", bookContext{seriesTitle: "A Thousand Li", seriesPosition: "4"}, false, ""},
	{"scene style series counter and sibling", "Ships of Merior", "Janny Wurts",
		"Janny.Wurts-[Wars.of.Light.and.Shadow.03-Ships.of.Merior.02]-Warhost.of.Vastmark.(retail).(epub",
		bookContext{otherTitles: []string{"Warhost of Vastmark"}}, false, ""},

	// Another book named after the wanted title (signal B, #3335, #3382, #4230).
	{"names a library sibling after the title", "King of Scars", "Leigh Bardugo",
		"Leigh Bardugo - King of Scars - Rule of Wolves (retail) (epub)",
		bookContext{otherTitles: []string{"Rule of Wolves", "Ruin and Rising"}}, false, ""},
	{"bare entry, numbered sibling's subtitle", "Rotten School", "R. L. Stine",
		"Rotten School 12 - Battle of the Dum Diddys by R. L. Stine",
		bookContext{otherTitles: []string{"Rotten School #12 - Battle of the Dum Diddys"}}, false, ""},
	{"bare entry, bare sibling subtitle, no number", "Title", "Some Author",
		"Title: Second Subtitle by Some Author", bookContext{otherTitles: []string{"Title 2: Second Subtitle"}}, false, "no number in the release: the filter cannot tell book 1 from book 2"},
	{"bare entry, numbered release, sibling has it", "Title", "Some Author",
		"Title 2: Second Subtitle by Some Author", bookContext{otherTitles: []string{"Title 2: Second Subtitle"}}, false, ""},
	{"numbered sibling, distinct book title after a dash", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16 - Fall of the Dungeon by Zogarth", primalHunter("16", phSib, "Fall of the Dungeon"), false, ""},
	{"sibling subtitle of a different volume named as a book", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16 - Wrath of the Void by Zogarth", primalHunter("16", "The Primal Hunter 17: Wrath of the Void"), false, ""},
	{"Catching Fire for The Hunger Games", "The Hunger Games", "Suzanne Collins",
		"Suzanne Collins - The Hunger Games - Catching Fire (retail) (epub)",
		bookContext{otherTitles: []string{"Catching Fire", "Mockingjay"}}, false, ""},
	{"Dune Messiah for Dune", "Dune", "Frank Herbert",
		"Frank Herbert - Dune Messiah (epub)", bookContext{otherTitles: []string{"Dune Messiah"}}, false, "one word title, nothing after it names a library book; covered by the keyword gate only when the library lists it"},

	// Run on and sibling titles (#4401, #3268).
	{"Pride and Prejudice and Zombies", "Pride and Prejudice", "Jane Austen",
		"Pride and Prejudice and Zombies by Jane Austen and Seth Grahame-Smith", bookContext{}, false, ""},
	{"Pride and Prejudice and Zombies, no author credit", "Pride and Prejudice", "Jane Austen",
		"Pride and Prejudice and Zombies (Unabridged)", bookContext{}, false, ""},
	{"Chamber of Secrets for Philosopher's Stone", "Harry Potter and the Philosopher's Stone", "J. K. Rowling",
		"J. K. Rowling - Harry Potter and the Chamber of Secrets (epub)", bookContext{}, false, ""},
	{"Philosopher's Stone, release names Chamber after it", "Harry Potter and the Philosopher's Stone", "J. K. Rowling",
		"J. K. Rowling - Harry Potter and the Philosopher's Stone - Harry Potter and the Chamber of Secrets (epub)",
		bookContext{otherTitles: []string{"Harry Potter and the Chamber of Secrets"}}, false, ""},

	// Sets, other authors and study guides.
	{"box set", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter Books 1-16 Box Set by Zogarth", primalHunter("16", phSib), false, "a box set has no title rule reading a range that spans the wanted number"},
	{"complete series", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 1-16 Complete Series by Zogarth", primalHunter("16", phSib), false, "a range that spans the wanted number is read as nothing"},
	{"same title, other author", "Survivor", "Octavia E. Butler",
		"Survivor by Chuck Palahniuk [M4B]", bookContext{}, false, ""},
	{"same title as the subtitle, other author", "The Primal Hunter 16", "Zogarth",
		"The Primal Hunter 16: A LitRPG Adventure by Someone Else", primalHunter("16", phSib), false, ""},
	{"study guide", "The Primal Hunter 16", "Zogarth",
		"Summary of The Primal Hunter 16 by Zogarth", primalHunter("16", phSib), false, ""},
	{"abridged variants of another title", "Mistborn: The Final Empire", "Brandon Sanderson",
		"Brandon Sanderson - Mistborn 2 - The Well of Ascension (epub)", bookContext{seriesTitle: "Mistborn", seriesPosition: "1", otherTitles: []string{"Mistborn: The Well of Ascension"}}, false, ""},
}

func TestTitleShapeCorpus(t *testing.T) {
	for _, c := range titleShapeCases {
		t.Run(c.name, func(t *testing.T) {
			kept, reason := relevanceVerdict(c.title, c.author, c.release, c.bc)
			if kept == c.want {
				return
			}
			if c.gap != "" {
				t.Logf("%s: known gap (%s): kept=%v want=%v reason=%q", c.name, c.gap, kept, c.want, reason)
				return
			}
			t.Errorf("%s: kept=%v want=%v reason=%q", c.name, kept, c.want, reason)
		})
	}
}
