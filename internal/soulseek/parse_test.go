package soulseek

import "testing"

var phm = Wanted{Title: "Project Hail Mary", Author: "Andy Weir"}

func TestParseNameOrientation(t *testing.T) {
	cases := []struct {
		name         string
		in           string
		w            Wanted
		author, book string
	}{
		{"author first", "Andy Weir - Project Hail Mary", phm, "Andy Weir", "Project Hail Mary"},
		{"title first", "Project Hail Mary - Andy Weir", phm, "Andy Weir", "Project Hail Mary"},
		{"author in parentheses", "Project Hail Mary (Andy Weir)", phm, "Andy Weir", "Project Hail Mary"},
		{"underscores around a dash", "Andy_Weir_-_Project_Hail_Mary", phm, "Andy Weir", "Project Hail Mary"},
		{"underscores only", "Andy_Weir_Project_Hail_Mary", phm, "Andy Weir", "Project Hail Mary"},
		{"title then author with underscores", "Project_Hail_Mary_Andy_Weir", phm, "Andy Weir", "Project Hail Mary"},
		{"year bitrate and format tags", "Andy Weir - Project Hail Mary (2021) [64kbps] [M4B]", phm, "Andy Weir", "Project Hail Mary"},
		{"tags as dash segments", "Project Hail Mary - Andy Weir - 2021 - 64kbps - m4b", phm, "Andy Weir", "Project Hail Mary"},
		{"trailing unabridged", "Andy Weir - Project Hail Mary - Unabridged", phm, "Andy Weir", "Project Hail Mary"},
		{"trailing bitrate token", "Project Hail Mary - Andy Weir 128kbps", phm, "Andy Weir", "Project Hail Mary"},
		{"lastname comma firstname first", "Weir, Andy - Project Hail Mary", phm, "Weir, Andy", "Project Hail Mary"},
		{"lastname comma firstname last", "Project Hail Mary - Weir, Andy", phm, "Weir, Andy", "Project Hail Mary"},
		{"by form", "Project Hail Mary by Andy Weir", phm, "Andy Weir", "Project Hail Mary"},
		{"surname only", "Weir - Project Hail Mary", phm, "Weir", "Project Hail Mary"},
		{"initials", "J.R.R. Tolkien - The Hobbit", Wanted{Title: "The Hobbit", Author: "J.R.R. Tolkien"}, "J.R.R. Tolkien", "The Hobbit"},
		{"subtitle in the wanted title", "Frank Herbert - Dune", Wanted{Title: "Dune: Deluxe Edition", Author: "Frank Herbert"}, "Frank Herbert", "Dune"},
		{"dotted release name", "Andy.Weir.Project.Hail.Mary.2021.M4B", phm, "Andy Weir", "Project Hail Mary"},
		{"title only match keeps the other side as author", "Project Hail Mary - Somebody Else", phm, "Somebody Else", "Project Hail Mary"},
		{"author only match keeps the other side as title", "Andy Weir - Artemis", phm, "Andy Weir", "Artemis"},
		{"title word inside the author name", "Robert Jordan - Jordan", Wanted{Title: "Jordan", Author: "Robert Jordan"}, "Robert Jordan", "Jordan"},
		{"title word inside the author name, reversed", "Jordan - Robert Jordan", Wanted{Title: "Jordan", Author: "Robert Jordan"}, "Robert Jordan", "Jordan"},
		{"one side matches both, the other is neither", "Jordan - Other", Wanted{Title: "Jordan", Author: "Robert Jordan"}, "Other", "Jordan"},
		{"surname alone is the author", "Weir - Artemis", phm, "Weir", "Artemis"},
		{"a lone year after the title is a tag", "Project Hail Mary - 2021", phm, "", "Project Hail Mary"},
		{"tag group is dropped from the title", "Project Hail Mary (Unabridged)", Wanted{Title: "Project Hail Mary", Author: "Unabridged"}, "", "Project Hail Mary"},
		{"spelled part marker is a tag", "Dune - Part One", Wanted{Title: "Dune", Author: "Frank Herbert"}, "", "Dune"},
		{"disc marker after the author", "Dune - Frank Herbert - Disc A", Wanted{Title: "Dune", Author: "Frank Herbert"}, "Frank Herbert", "Dune"},
		// Unsure: both sides stay out of Author and BookTitle, and the full
		// name stays in the result Title for the relevance filter.
		{"no wanted book, two sides", "Andy Weir - Project Hail Mary", Wanted{}, "", ""},
		{"another book entirely", "Frank Herbert - Dune", phm, "", ""},
		{"three sides, nothing known", "A Name - Some Series - A Title", Wanted{}, "", ""},
		{"one side, nothing known", "Project Hail Mary", Wanted{}, "", "Project Hail Mary"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseName(c.in, c.w)
			if got.author != c.author || got.title != c.book {
				t.Errorf("parseName(%q) = author %q title %q, want author %q title %q", c.in, got.author, got.title, c.author, c.book)
			}
		})
	}
}
