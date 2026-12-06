package indexer

import (
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// The rules added for the search corpus gaps (#3455). The drops need positive
// evidence; every keep here is a release one step short of it.
func TestSearchPrecision3455(t *testing.T) {
	hawk := bookContext{seriesTitle: "Maximum Ride: Hawk", seriesPosition: "1", otherTitles: []string{"City of the Dead"}}
	widowers := func(position string, others ...string) bookContext {
		return bookContext{seriesTitle: "Black Widowers", seriesPosition: position, otherTitles: others}
	}
	const (
		tales = "Tales of the Black Widowers"
		more  = "More Tales of the Black Widowers"
	)
	cases := []struct {
		name, title, author, release string
		bc                           bookContext
		keep                         bool
	}{
		{"year after a later number, other title named", "Hawk", "James Patterson",
			"James Patterson City Of The Dead Hawk 2 2021 EPUB", hawk, false},
		{"wanted number before the year", "Hawk", "James Patterson",
			"James Patterson City Of The Dead and Hawk 1 2021 EPUB", hawk, true},
		{"not a year after the number", "Hawk", "James Patterson",
			"James Patterson City Of The Dead Hawk 2 3021 EPUB", hawk, true},
		{"no other title named", "Hawk", "James Patterson",
			"James Patterson Hawk 2 2021 EPUB", hawk, true},

		{"longer title and another number", tales, "Isaac Asimov",
			"Isaac Asimov - [Black Widowers 02] - " + more + " (epub)", widowers("1", more), false},
		{"longer title, no number", tales, "Isaac Asimov",
			"Isaac Asimov - " + more + " (epub)", widowers("1", more), true},
		{"longer title, no stored position", tales, "Isaac Asimov",
			"Isaac Asimov - [Black Widowers 02] - " + more + " (epub)", widowers("", more), true},
		{"wanted title also stands alone", tales, "Isaac Asimov",
			"Isaac Asimov - [Black Widowers 02] - " + tales + " and " + more + " (epub)", widowers("1", more), true},
		{"possessive duplicate in the library", "Rainbow Six", "Tom Clancy",
			"[Jack Ryan 09] Tom Clancy's Rainbow Six - Tom Clancy (epub)",
			bookContext{seriesTitle: "Jack Ryan", seriesPosition: "10", otherTitles: []string{"Tom Clancy's Rainbow Six"}}, true},
		{"franchise prefixed duplicate in the library", "Wedge's Gamble", "Michael Stackpole",
			"Michael Stackpole - [X-Wing 02] Star Wars Wedge's Gamble (epub)",
			bookContext{seriesTitle: "X-Wing", seriesPosition: "1", otherTitles: []string{"Star Wars: Wedge's Gamble"}}, true},

		{"series number inside the longer title", "The Magician's Nephew", "C S Lewis",
			"C S Lewis - The Chronicles of Narnia 01 - The Magician's Nephew",
			bookContext{seriesTitle: "Narnia", seriesPosition: "6", otherTitles: []string{"Chronicles of Narnia The Magician's Nephew"}}, true},
		{"roman series number inside the longer title", "The Magician's Nephew", "C S Lewis",
			"C S Lewis - The Chronicles of Narnia II - The Magician's Nephew",
			bookContext{seriesTitle: "Narnia", seriesPosition: "6", otherTitles: []string{"Chronicles of Narnia The Magician's Nephew"}}, true},

		{"summary of a title with an article", "The Hobbit", "J.R.R. Tolkien",
			"Summary of The Hobbit by J.R.R. Tolkien (epub)", bookContext{}, false},
		{"workbook for the book", "Atomic Habits: Tiny Changes", "James Clear",
			"Workbook for Atomic Habits by James Clear (epub)", bookContext{}, false},
		{"summary of something longer", "Dune", "Frank Herbert",
			"Frank Herbert - Summary of Dune Lore (epub)", bookContext{}, true},
		{"title that is itself a guide", "Study Guide for Dune", "Kari Nordmann",
			"Study Guide for Dune - Kari Nordmann (epub)", bookContext{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := []newznab.SearchResult{{GUID: "g", Title: c.release}}
			kept, dropped := filterRelevantKeepDropped(res, c.title, c.author, nil, c.bc)
			if got := len(kept) == 1; got != c.keep {
				t.Errorf("%q for %q: kept %v, want %v (%v)", c.release, c.title, got, c.keep, droppedFilterDebug(dropped))
			}
		})
	}
}
