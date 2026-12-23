package textutil

import (
	"encoding/json"
	"os"
	"testing"
)

// The sort name of every entry in the hard names table. The importer, ABS and
// Calibre wrappers removed in #3796 were each a bare call to SortName, so
// these are their outputs too. {SortAuthor} folder names come from here: a
// changed row is a change on disk.
func TestSortNameHardNames(t *testing.T) {
	// Names absent from want come back unchanged.
	want := map[string]string{
		"J. R. R. Tolkien":                   "Tolkien, J. R. R.",
		"J.R.R. Tolkien":                     "Tolkien, J.R.R.",
		"JRR Tolkien":                        "Tolkien, JRR",
		"Tolkien J.R.R.":                     "J.R.R., Tolkien",
		"John Ronald Reuel Tolkien":          "Tolkien, John Ronald Reuel",
		"J. K. Rowling":                      "Rowling, J. K.",
		"J. Rowling":                         "Rowling, J.",
		"George R. R. Martin":                "Martin, George R. R.",
		"George Martin":                      "Martin, George",
		"R. R. Haywood":                      "Haywood, R. R.",
		"Heinrich Böll":                      "Böll, Heinrich",
		"Heinrich Boll":                      "Boll, Heinrich",
		"Heinrich Boell":                     "Boell, Heinrich",
		"Jo Nesbø":                           "Nesbø, Jo",
		"Jo Nesbo":                           "Nesbo, Jo",
		"Gabriel García Márquez":             "Márquez, Gabriel García",
		"Gabriel Garcia Marquez":             "Marquez, Gabriel Garcia",
		"Kurt Vonnegut":                      "Vonnegut, Kurt",
		"Kurt Vonnegut Jr.":                  "Vonnegut, Kurt Jr.",
		"Martin Luther King Jr.":             "King, Martin Luther Jr.",
		"Neil Gaiman & Terry Pratchett":      "Pratchett, Neil Gaiman & Terry",
		"Neil Gaiman":                        "Gaiman, Neil",
		"Terry Pratchett":                    "Pratchett, Terry",
		"Rachel Reid":                        "Reid, Rachel",
		"Adam Reid":                          "Reid, Adam",
		"Stephen King":                       "King, Stephen",
		"King Stephen":                       "Stephen, King",
		"Richard Bachman":                    "Bachman, Richard",
		"Robert Galbraith":                   "Galbraith, Robert",
		"Haruki Murakami":                    "Murakami, Haruki",
		"Лев Толстой":                        "Толстой, Лев",
		"Stephen  King":                      "King, Stephen",
		"  Stephen King  ":                   "King, Stephen",
		"Ursula K. Le Guin":                  "Le Guin, Ursula K.",
		"Vincent van Gogh":                   "Gogh, Vincent van",
		"John Smith":                         "Smith, John",
		"Smith John":                         "John, Smith",
		"J. Smith":                           "Smith, J.",
		"John S":                             "S, John",
		"John S.":                            "S., John",
		"J S":                                "S, J",
		"Jane Smith":                         "Smith, Jane",
		"Jane Doe":                           "Doe, Jane",
		"John Smith V":                       "V, John Smith",
		"John Smith III":                     "Smith, John III",
		"Kevin Smith":                        "Smith, Kevin",
		"Nick Lane":                          "Lane, Nick",
		"N. Lane":                            "Lane, N.",
		"Nck Lane":                           "Lane, Nck",
		"A. B. Smith":                        "Smith, A. B.",
		"A. C. Smith":                        "Smith, A. C.",
		"Alan Bob Smith":                     "Smith, Alan Bob",
		"A. Smith":                           "Smith, A.",
		"Ａｌａｎ Smith":                         "Smith, Ａｌａｎ",
		"Flann O’Brien":                      "O’Brien, Flann",
		"Mary-Kate Olsen":                    "Olsen, Mary-Kate",
		"Mary Kate Olsen":                    "Olsen, Mary Kate",
		"Gabriel Garci\u0301a Ma\u0301rquez": "Ma\u0301rquez, Gabriel Garci\u0301a",
		"J.  R. R.  Tolkien":                 "Tolkien, J. R. R.",
		"محمد علي":                           "علي, محمد",
		"Л. Толстой":                         "Толстой, Л.",
		"Ф. Достоевский":                     "Достоевский, Ф.",
		"Фёдор Достоевский":                  "Достоевский, Фёдор",
		"R. Salvatore":                       "Salvatore, R.",
		"R.A. Salvatore":                     "Salvatore, R.A.",
	}
	raw, err := os.ReadFile("testdata/hard_author_names.json")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		exp, ok := want[name]
		if !ok {
			exp = name
		}
		if got := SortName(name); got != exp {
			t.Errorf("SortName(%q) = %q, want %q", name, got, exp)
		}
	}
}
