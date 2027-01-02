package indexer

import (
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

func TestFilterRelevantDashSubtitleAttribution(t *testing.T) {
	type testCase struct {
		title, author, release string
		keep                   bool
	}
	var cases []testCase
	for _, dash := range []string{" - ", " – ", " — "} {
		cases = append(cases,
			testCase{"2001: A Space Odyssey", "Arthur C. Clarke", "2001" + dash + "A Space Odyssey" + dash + "Edward Luttwak", false},
			testCase{"Dune: Messiah", "Frank Herbert", "Dune" + dash + "Messiah" + dash + "Eugene Burdick", false},
			testCase{"Dune: Messiah", "Frank Herbert", "Dune" + dash + "Messiah" + dash + "Eugene Burdick EPUB", false},
			testCase{"The Hobbit: Or There and Back Again", "J. R. R. Tolkien", "The Hobbit" + dash + "Or There and Back Again" + dash + "Eugene Burdick", false},
			testCase{"Dune: Messiah", "Frank Herbert", "Dune" + dash + "Messiah" + dash + "Frank Herbert EPUB", true},
			testCase{"Dune: Messiah", "Frank Herbert", "Dune" + dash + "Messiah" + dash + "MP3 by Scott Brick", true},
			testCase{"Dune: Messiah", "Frank Herbert", "02" + dash + "Dune" + dash + "Messiah" + dash + "Eugene Burdick", false},
			testCase{"Dune: Messiah", "Frank Herbert", "02 Dune" + dash + "Messiah" + dash + "Eugene Burdick", false},
			testCase{"Dune: Messiah", "Frank Herbert", "Frank Herbert" + dash + "Dune" + dash + "Messiah" + dash + "MP3 by Scott Brick", true},
			testCase{"Dune: Messiah", "Frank Herbert", "Dune" + dash + "Messiah" + dash + "by Eugene Burdick", false},
			testCase{"Dune: Messiah", "Frank Herbert", "Dune" + dash + "Messiah" + dash + "(Eugene Burdick)", false},
		)
	}
	cases = append(cases,
		testCase{"Dune: Messiah", "Frank Herbert", "Dune - Messiah – Eugene Burdick", false},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune — Messiah - Eugene Burdick", false},
		// These pre-existing readings treat the credit after a bracketed suffix as
		// an author, including when the release uses the original colon title.
		testCase{"2001: A Space Odyssey", "Arthur C. Clarke", "2001 A Space Odyssey (Unabridged) by Dick Hill", false},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune Messiah (Dune 2) - MP3 by Scott Brick", false},
		testCase{"2001: A Space Odyssey", "Arthur C. Clarke", "2001: A Space Odyssey (Unabridged) by Dick Hill", false},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune: Messiah (Dune 2) - MP3 by Scott Brick", false},
		testCase{"2001: A Space Odyssey", "Arthur C. Clarke", "2001 A Space Odyssey (Unabridged) by Edward Luttwak", false},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune Messiah - EPUB by Eugene Burdick", true},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune Messiah (Unabridged)", true},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune - Dune Messiah - MP3 by Scott Brick", false},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune 02 - Dune Messiah - MP3 by Scott Brick", false},
		testCase{"Dune - Messiah", "Frank Herbert", "Dune - Messiah - Eugene Burdick", false},
		testCase{"Dune Messiah", "Frank Herbert", "Dune Messiah (Dune 2) by Eugene Burdick", false},
		testCase{"Dune: Messiah", "Frank Herbert", "Dune - Messiah (Dune 2) by Eugene Burdick", false},
	)
	for _, f := range relevanceFilters {
		for _, c := range cases {
			got := f.fn([]newznab.SearchResult{{Title: c.release}}, c.title, c.author, nil)
			if kept := len(got) == 1; kept != c.keep {
				t.Errorf("%s: %q for %q by %s: kept=%v, want %v", f.name, c.release, c.title, c.author, kept, c.keep)
			}
		}
	}
}

func TestFilterRelevantDashSubtitleAttributionWithContext(t *testing.T) {
	cases := []struct {
		name, title, author, release string
		aliases                      []string
		bc                           bookContext
		keep                         bool
	}{
		{"series narrator", "Dune: Messiah", "Frank Herbert", "Dune - Messiah - MP3 by Scott Brick", nil, bookContext{seriesTitle: "Dune Chronicles", seriesPosition: "2"}, true},
		{"series wrong author", "Dune: Messiah", "Frank Herbert", "Dune – Messiah – Eugene Burdick EPUB", nil, bookContext{seriesTitle: "Dune Chronicles", seriesPosition: "2"}, false},
		{"series other titles narrator", "Dune: Messiah", "Frank Herbert", "Dune — Messiah — MP3 by Scott Brick", nil, bookContext{otherTitles: []string{"Dune", "Dune: Messiah", "Dune: Children of Dune"}}, true},
		{"series other titles wrong author", "Dune: Messiah", "Frank Herbert", "Dune — Messiah — Eugene Burdick", nil, bookContext{otherTitles: []string{"Dune", "Dune: Messiah", "Dune: Children of Dune"}}, false},
		{"alias author", "Dune: Messiah", "弗兰克·赫伯特", "Dune - Messiah - Frank Herbert EPUB", []string{"Frank Herbert"}, bookContext{}, true},
		{"alias wrong author", "Dune: Messiah", "弗兰克·赫伯特", "Dune – Messiah – Eugene Burdick EPUB", []string{"Frank Herbert"}, bookContext{}, false},
		{"alias narrator", "Dune: Messiah", "弗兰克·赫伯特", "Dune — Messiah — MP3 by Scott Brick", []string{"Frank Herbert"}, bookContext{}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			kept, dropped := filterRelevantKeepDropped([]newznab.SearchResult{{Title: c.release}}, c.title, c.author, c.aliases, c.bc)
			if got := len(kept) == 1; got != c.keep {
				t.Errorf("%q for %q by %s: kept=%v, want %v; dropped=%+v", c.release, c.title, c.author, got, c.keep, dropped)
			}
		})
	}
}
