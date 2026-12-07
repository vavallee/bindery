package indexer

import (
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

// #4273, a later book of a series whose main title is the series name.
func TestFilterRelevant_SeriesNameOnlyForLaterBook(t *testing.T) {
	const author = "Brandon Sanderson"
	const title = "Mistborn: The Hero of Ages"
	cases := []struct {
		name, title, series, position, release string
		kept                                   bool
	}{
		// Names the series and nothing that identifies book 3.
		{"bare series", title, "Mistborn", "3", "Mistborn (2012) MP3", false},
		{"saga suffix on series", title, "The Mistborn Saga", "3", "Mistborn (2012) MP3", false},
		{"book one label", title, "Mistborn", "3", "Kinder des Nebels (Mistborn 1) (2012) MP3", false},
		{"other number then year", title, "Mistborn", "3", "Mistborn 5 (2015) MP3", false},
		{"two other numbers", title, "Mistborn", "3", "Mistborn 5/6 (2016) MP3", false},
		{"other title", title, "Mistborn Series", "3", "Mistborn - Kinder des Nebels MP3", false},

		// Anything that may be book 3 stays.
		{"number", title, "Mistborn", "3", "Mistborn 03 (epub)", true},
		{"number then year", title, "Mistborn", "3", "Mistborn 3 (2015) MP3", true},
		{"german marker", title, "Mistborn", "3", "Mistborn Teil 3 MP3", true},
		{"saga marker", title, "Mistborn", "3", "Mistborn Saga 03 (epub)", true},
		{"number before", title, "Mistborn", "3", "03 - Mistborn (epub)", true},
		{"glued marker", title, "Mistborn", "3", "Mistborn bk3 (epub)", true},
		{"number word", title, "Mistborn", "3", "Mistborn Book Three (epub)", true},
		{"roman", title, "Mistborn", "3", "Mistborn III (epub)", true},
		{"ordinal", title, "Mistborn", "3", "Mistborn - The Third Book (epub)", true},
		{"full title", title, "Mistborn", "3", "Mistborn - The Hero of Ages (epub)", true},
		{"part of subtitle", title, "Mistborn", "3", "Mistborn - Hero (epub)", true},
		{"range may be tracks", title, "Mistborn", "3", "Mistborn 01-24 (mp3)", true},
		{"range of other numbers", title, "Mistborn", "3", "Mistborn 04-06 (epub)", true},
		{"size", title, "Mistborn", "3", "Mistborn 1.5 GB (mp3)", true},
		{"complete series", title, "Mistborn", "3", "Mistborn Complete Series (epub)", true},

		// The subtitle written another way.
		{"umlaut word", "Starfall: Die Rückkehr der Königin", "Starfall", "2", "Starfall - Königin (epub)", true},
		{"other umlaut word", "Starfall: Die Rückkehr der Königin", "Starfall", "2", "Starfall - Rückkehr (epub)", true},
		{"transliterated umlaut", "Starfall: Die Rückkehr der Königin", "Starfall", "2", "Starfall - Koenigin (epub)", true},
		{"umlaut book, bare series", "Starfall: Die Rückkehr der Königin", "Starfall", "2", "Starfall (epub)", false},
		{"run together without article", title, "Mistborn", "3", "Mistborn.HeroOfAges.EPUB", true},
		{"run together with article", "Mistborn: The Well of Ascension", "Mistborn", "2", "Mistborn - TheWellofAscension", true},

		// Not enough evidence, left as before.
		{"first book", "Mistborn: The Final Empire", "Mistborn", "1", "Mistborn (2006) (epub)", true},
		{"no position", "Mistborn: Collected Tales", "Mistborn", "", "Mistborn (2012) MP3", true},
		{"no position numbered", "Mistborn: Collected Tales", "Mistborn", "", "Mistborn 3 (2012) MP3", true},
		{"half position", "Mistborn: Secret History", "Mistborn", "3.5", "Mistborn (2012) MP3", true},
		{"main title is not the series", "Elantris: Tenth Anniversary Edition", "Cosmere", "3", "Elantris (epub)", true},
		{"no series", title, "", "3", "Mistborn (2012) MP3", true},
		{"set wanted", "Mistborn: The Original Trilogy", "Mistborn", "3", "Mistborn (2012) MP3", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			release := author + " - " + c.release
			kept, dropped := filterRelevantKeepDropped([]newznab.SearchResult{{GUID: "g", Title: release}},
				c.title, author, nil, bookContext{seriesTitle: c.series, seriesPosition: c.position})
			if got := len(kept) == 1; got != c.kept {
				reason := ""
				if len(dropped) > 0 {
					reason = dropped[0].Reason
				}
				t.Fatalf("%q: kept=%v, want %v (%s)", release, got, c.kept, reason)
			}
		})
	}
}
