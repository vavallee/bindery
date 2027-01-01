package indexer

import (
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
)

func TestFilterRelevantSubtitleWithoutColon(t *testing.T) {
	cases := []struct {
		title, author, release string
		keep                   bool
	}{
		{"2001: A Space Odyssey", "Arthur C. Clarke", "2001 A Space Odyssey - MP3 by Dick Hill", true},
		{"2001: A Space Odyssey", "Arthur C. Clarke", "2001: A Space Odyssey - MP3 by Dick Hill", true},
		{"2001 A Space Odyssey", "Arthur C. Clarke", "2001 A Space Odyssey - MP3 by Dick Hill", true},
		{"Dune: Messiah", "Frank Herbert", "Dune Messiah - MP3 by Scott Brick", true},
		{"2001: A Space Odyssey", "Arthur C. Clarke", "2001 A Space Odyssey - Edward Luttwak", false},
		{"2001: A Space Odyssey", "Arthur C. Clarke", "2001 A Space Odyssey by Edward Luttwak", false},
		{"Dune: Messiah", "Frank Herbert", "Dune - Edward Luttwak", false},
		{"Dune: Messiah", "Frank Herbert", "Dune by Edward Luttwak", false},
		{"Dune: Messiah", "Frank Herbert", "Dune by Edward Luttwak (Dune Messiah)", false},
	}
	for _, f := range relevanceFilters {
		for _, c := range cases {
			got := f.fn([]newznab.SearchResult{{Title: c.release}}, c.title, c.author, nil)
			if kept := len(got) == 1; kept != c.keep {
				t.Errorf("%s: %q for %q by %s: kept=%v, want %v", f.name, c.release, c.title, c.author, kept, c.keep)
			}
		}
	}
}
