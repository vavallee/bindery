package indexer

import "testing"

// TestFilterRelevantMultiWordRunOnTitle covers #4401, the multi-word form of
// #1731: a release whose title carries on past the wanted title with a
// connective ("Pride and Prejudice and Zombies" for "Pride and Prejudice") is
// a different book. The spin-off names Jane Austen, so the author check passes
// it and only the words after the title can tell the two apart.
//
// Every keep case is a shape a correct release takes after a multi-word title:
// connectives into a language, a format or the author, a title that itself ends
// in a connective, the wanted title's own subtitle, and an alternate "or" title.
func TestFilterRelevantMultiWordRunOnTitle(t *testing.T) {
	const (
		pp     = "Pride and Prejudice"
		austen = "Jane Austen"
	)
	cases := []struct {
		name                   string
		title, author, release string
		bc                     bookContext
		want                   bool
	}{
		{
			name:  "reported grab: spin-off with the author in the name",
			title: pp, author: austen,
			release: "Seth Grahame-Smith - [Pride and Prejudice and Zombies 01] - Pride and Prejudice and Zombies and Jane Austen (retail) (epub)",
		},
		{
			name:  "reported grab, mobi",
			title: pp, author: austen,
			release: "Seth Grahame-Smith - [Pride and Prejudice and Zombies 01] - Pride and Prejudice and Zombies and Jane Austen (retail) (mobi)",
		},
		{
			name:  "scene name crediting both authors",
			title: pp, author: austen,
			release: "Jane.Austen.and.Seth.Grahame-Smith.Pride.and.Prejudice.and.Zombies.2009.RETAiL.EPUB.eBook-NODE",
		},
		{
			name:  "spin-off attributed to the author",
			title: pp, author: austen,
			release: "Pride.and.Prejudice.and.Zombies.by.Jane.Austen",
		},
		{
			name:  "other spin-off",
			title: pp, author: austen,
			release: "Jane.Austen.&amp;.Pamela.Jane.&amp;.Deborah.Guyol-Pride.and.Prejudice.and.Kitties.(epub)",
		},
		{
			name:  "for connective",
			title: pp, author: austen,
			release: "Pride.and.Prejudice.For.Dummies.epub",
		},
		{
			name:  "different book with the title inside it",
			title: "Extreme Ownership", author: "Jocko Willink",
			release: "The Dichotomy of Leadership Balancing the Challenges of Extreme Ownership to Lead and Win by Jocko Willink-EPUB",
		},
		{
			name:  "another book after the connective, not in the library",
			title: pp, author: austen,
			release: "Jane Austen - Pride and Prejudice and Persuasion (epub)",
		},
		{
			name:  "a comma before the connective does not stop the run-on",
			title: pp, author: austen,
			release: "Jane Austen - Pride and Prejudice, and Zombies (epub)",
		},
		{
			name:  "retail release of the book",
			title: pp, author: austen,
			release: "Jane.Austen.Pride.and.Prejudice.2000.RETAiL.EPUB.eBook-NODE",
			want:    true,
		},
		{
			name:  "author after the title",
			title: pp, author: austen,
			release: "Pride and Prejudice by Jane Austen (epub)",
			want:    true,
		},
		{
			name:  "connective into a language tag",
			title: pp, author: austen,
			release: "Jane.Austen.Pride.and.Prejudice.in.English.epub",
			want:    true,
		},
		{
			name:  "connective into a format token",
			title: pp, author: austen,
			release: "Jane.Austen.Pride.and.Prejudice.in.EPUB.retail",
			want:    true,
		},
		{
			name:  "connective into the author's name",
			title: pp, author: austen,
			release: "Pride.and.Prejudice.and.Jane.Austen.epub",
			want:    true,
		},
		{
			name:  "one clean occurrence is enough",
			title: pp, author: austen,
			release: "Jane Austen - Pride and Prejudice (the novel behind Pride and Prejudice and Zombies) (epub)",
			want:    true,
		},
		{
			name:  "subtitle behind a colon",
			title: "Learning and Memory", author: "Mark A. Gluck",
			release: "Mark A. Gluck - Learning and Memory: From Brain to Behavior (epub)",
			want:    true,
		},
		{
			name:  "note in brackets",
			title: pp, author: austen,
			release: "Jane Austen - Pride and Prejudice (In Large Print) (epub)",
			want:    true,
		},
		{
			name:  "connective into a one-word library book",
			title: pp, author: austen,
			release: "Jane Austen - Pride and Prejudice and Emma (epub)",
			bc:      bookContext{otherTitles: []string{"Sense and Sensibility", "Emma"}},
			want:    true,
		},
		{
			name:  "the spin-off is kept when it is the wanted book",
			title: "Pride and Prejudice and Zombies", author: "Seth Grahame-Smith",
			release: "Seth Grahame-Smith - [Pride and Prejudice and Zombies 01] - Pride and Prejudice and Zombies and Jane Austen (retail) (epub)",
			want:    true,
		},
		{
			name:  "title ending in a connective, then a series descriptor",
			title: "Worth Dying For", author: "Lee Child",
			release: "Lee.Child.Worth.Dying.For.A.Jack.Reacher.Novel.epub",
			want:    true,
		},
		{
			name:  "title ending in a connective, then the series",
			title: "Worth Dying For", author: "Lee Child",
			release: "Lee Child - Worth Dying For - Jack Reacher 15 (epub)",
			want:    true,
		},
		{
			name:  "full title with an or subtitle",
			title: "Uncle Tom's Cabin: Or, Life Among the Lowly", author: "Harriet Beecher Stowe",
			release: "Harriet Beecher Stowe - Uncle Toms Cabin or Life Among the Lowly (epub)",
			want:    true,
		},
		{
			name:  "main title followed by the start of its own subtitle",
			title: "Uncle Tom's Cabin: Or, Life Among the Lowly", author: "Harriet Beecher Stowe",
			release: "Harriet.Beecher.Stowe.Uncle.Toms.Cabin.or.Life.epub",
			want:    true,
		},
		{
			name:  "alternate or title",
			title: "Twelfth Night", author: "William Shakespeare",
			release: "William Shakespeare - Twelfth Night, or What You Will (epub)",
			want:    true,
		},
		{
			name:  "alternate or title naming another library book",
			title: "Twelfth Night", author: "William Shakespeare",
			release: "William Shakespeare - Twelfth Night, or Malvolio's Revenge (epub)",
			bc:      bookContext{otherTitles: []string{"Twelfth Night or Malvolio's Revenge"}},
		},
		{
			name:  "for a device",
			title: pp, author: austen,
			release: "Pride and Prejudice for Kindle - Jane Austen (mobi)",
			want:    true,
		},
		{
			name:  "from a store",
			title: pp, author: austen,
			release: "Jane Austen Pride and Prejudice from Audible 64kbps",
			want:    true,
		},
		{
			name:  "in large print",
			title: pp, author: austen,
			release: "Jane Austen - Pride and Prejudice in Large Print epub",
			want:    true,
		},
		{
			name:  "and bonus material",
			title: pp, author: austen,
			release: "Jane Austen - Pride and Prejudice and Bonus Material epub",
			want:    true,
		},
		{
			name:  "German edition note",
			title: "Das Parfum", author: "Patrick Süskind",
			release: "Patrick Süskind - Das Parfum in ungekürzter Lesung",
			want:    true,
		},
		{
			name:  "full stop before the connective",
			title: pp, author: austen,
			release: "Jane Austen, Pride and Prejudice. In the Penguin Classics series",
			want:    true,
		},
		{
			name:  "of the book's own series",
			title: "Leviathan Wakes", author: "James S. A. Corey",
			release: "James S A Corey - Leviathan Wakes of The Expanse",
			bc:      bookContext{seriesTitle: "The Expanse", seriesPosition: "1"},
			want:    true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kept, reason := relevanceVerdict(tc.title, tc.author, tc.release, tc.bc)
			if kept != tc.want {
				t.Errorf("relevance(%q, %q) kept=%v (%q), want %v", tc.title, tc.release, kept, reason, tc.want)
			}
			if !tc.want && reason != reasonRunsOn {
				t.Errorf("relevance(%q, %q) reason=%q, want %q", tc.title, tc.release, reason, reasonRunsOn)
			}
		})
	}
}
