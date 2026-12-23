package importer

import "testing"

func TestParseFilenameASINNeedsDigit(t *testing.T) {
	cases := []struct {
		in, title, author, asin string
	}{
		{"BARCHESTER TOWERS - Anthony Trollope", "BARCHESTER TOWERS", "Anthony Trollope", ""},
		{"BEGINNINGS - Some Author", "BEGINNINGS", "Some Author", ""},
		{"Dune - Frank Herbert [B07X7KKYSC]", "Dune", "Frank Herbert", "B07X7KKYSC"},
		{"Dune - Frank Herbert B0036S4B2G", "Dune", "Frank Herbert", "B0036S4B2G"},
		{"[B0DBJBFHGT] Dune - Frank Herbert", "Dune", "Frank Herbert", "B0DBJBFHGT"},
		{"Dune - Frank Herbert {B0DBJBFHGT}", "Dune", "Frank Herbert", "B0DBJBFHGT"},
		{"BEGINNINGS B07X7KKYSC - Some Author", "BEGINNINGS", "Some Author", "B07X7KKYSC"},
		{"B07X7KKYSC BEGINNINGS - Some Author", "BEGINNINGS", "Some Author", "B07X7KKYSC"},
		{"BARCHESTER BEGINNINGS - Some Author", "BARCHESTER BEGINNINGS", "Some Author", ""},
		// The first ASIN wins, and the second is stripped too.
		{"Dune B07X7KKYSC B0036S4B2G", "Dune", "", "B07X7KKYSC"},
		// Not every ASIN starts B0, and the digit need not be the second character.
		{"Dune B1ABCDEFGH", "Dune", "", "B1ABCDEFGH"},
		{"Dune BAB1CDEFGH", "Dune", "", "BAB1CDEFGH"},
		// A B word inside a longer token is not an ASIN.
		{"Dune XB07X7KKYSCX", "Dune XB07X7KKYSCX", "", ""},
		{"Dune B07X7KKYSC1", "Dune B07X7KKYSC1", "", ""},
		// Lowercase never matches (the pattern is case sensitive), so it is
		// left in the name rather than read as an ASIN.
		{"Dune - Frank Herbert b07x7kkysc", "Dune", "Frank Herbert b07x7kkysc", ""},
		{"Barchester Towers - Anthony Trollope", "Barchester Towers", "Anthony Trollope", ""},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			p := ParseFilename(c.in)
			if p.ASIN != c.asin {
				t.Errorf("ASIN = %q, want %q", p.ASIN, c.asin)
			}
			if p.Title != c.title {
				t.Errorf("Title = %q, want %q", p.Title, c.title)
			}
			if p.Author != c.author {
				t.Errorf("Author = %q, want %q", p.Author, c.author)
			}
		})
	}
}

func TestNameASINMatchesParseFilename(t *testing.T) {
	for _, name := range []string{"BARCHESTER TOWERS - Anthony Trollope", "BEGINNINGS", "Dune [B07X7KKYSC]", "B0036S4B2G Dune"} {
		if got, want := nameASIN("/in/"+name), ParseFilename("/in/"+name).ASIN; got != want {
			t.Errorf("%q: nameASIN = %q, ParseFilename ASIN = %q", name, got, want)
		}
	}
}
