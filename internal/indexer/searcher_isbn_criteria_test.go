package indexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

func strptr(s string) *string { return &s }

// The exact-match bonus in scoreResult compares MatchCriteria.ISBN against the
// ISBN parsed out of the release name, and nothing ever populated the criteria
// side, so the bonus could not fire (#1724). CriteriaISBN is what both search
// paths now call to fill it in, and this walks the whole way from a book whose
// only recorded ISBN is an edition's isbn_10 through to the boost changing the
// ranking of real releases fetched through the real searcher.
//
// Non-vacuity: with CriteriaISBN returning "" (the old behaviour) the two
// releases score identically and the stable sort keeps insertion order, so the
// ISBN-carrying release does not come first.
func TestCriteriaISBN_EditionISBN10FiresRankingBoost(t *testing.T) {
	// 0441172717 is the ISBN-10 of Dune; 9780441172719 the ISBN-13 of the same
	// edition. A release name can only ever carry the ISBN-13 form.
	const isbn13 = "9780441172719"
	book := &models.Book{ID: 7, Title: "Dune"}
	editions := []models.Edition{{ID: 1, BookID: 7, ISBN10: strptr("0-441-17271-7")}}

	crit := MatchCriteria{Title: "Dune", Author: "Frank Herbert"}
	crit.ISBN = CriteriaISBN(book, editions)
	if crit.ISBN != isbn13 {
		t.Fatalf("CriteriaISBN = %q, want the ISBN-13 form %q", crit.ISBN, isbn13)
	}

	const rssBody = `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
  <channel>
    <newznab:response offset="0" total="2"/>
    <item>
      <title>Dune Frank Herbert epub</title>
      <guid isPermaLink="false">no-isbn</guid>
      <enclosure url="https://fake/dl/1" length="1000" type="application/x-nzb"/>
      <newznab:attr name="author" value="Frank Herbert"/>
    </item>
    <item>
      <title>Dune Frank Herbert 9780441172719 epub</title>
      <guid isPermaLink="false">isbn</guid>
      <enclosure url="https://fake/dl/2" length="1000" type="application/x-nzb"/>
      <newznab:attr name="author" value="Frank Herbert"/>
    </item>
  </channel>
</rss>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(rssBody))
	}))
	defer srv.Close()

	idxs := []models.Indexer{{ID: 1, Name: "test", URL: srv.URL, Enabled: true, Categories: []int{7020}}}
	results := newTestSearcher().SearchBook(context.Background(), idxs, crit)

	if len(results) != 2 {
		t.Fatalf("expected both releases back, got %d: %v", len(results), resultTitles(results))
	}
	// Sanity: the release side really does parse the ISBN the criteria carries.
	if got := ParseRelease("Dune Frank Herbert 9780441172719 epub").ISBN; got != crit.ISBN {
		t.Fatalf("release ISBN %q != criteria ISBN %q", got, crit.ISBN)
	}
	if results[0].GUID != "isbn" {
		t.Errorf("ISBN-matching release should rank first, got order: %v", resultTitles(results))
	}
}

// A book with several editions carries one ISBN into MatchCriteria, so the
// edition the user actually selected must win over the merely-first one.
func TestCriteriaISBN_PrefersSelectedEdition(t *testing.T) {
	selected := int64(2)
	book := &models.Book{ID: 7, SelectedEditionID: &selected}
	editions := []models.Edition{
		{ID: 1, BookID: 7, ISBN13: strptr("9780441013593")},
		{ID: 2, BookID: 7, ISBN13: strptr("978-0-441-17271-9")},
	}
	if got := CriteriaISBN(book, editions); got != "9780441172719" {
		t.Errorf("CriteriaISBN = %q, want the selected edition's ISBN 9780441172719", got)
	}
}

// Providers list translations among a book's editions, sometimes first. The
// ISBN has to name the book in its own language, or no edition at all.
func TestCriteriaISBN_PrefersBookLanguage(t *testing.T) {
	const czech, unknown, english = "9780306406157", "9780441013593", "9780441172719"
	edition := func(id int64, isbn, lang string) models.Edition {
		return models.Edition{ID: id, BookID: 7, ISBN13: strptr(isbn), Language: lang}
	}
	selected := int64(1)
	for _, tt := range []struct {
		name     string
		language string
		selected *int64
		editions []models.Edition
		want     string
	}{
		{"own language listed last", "eng", nil, []models.Edition{edition(1, czech, "cze"), edition(2, unknown, ""), edition(3, english, "eng")}, english},
		{"two letter code matches", "eng", nil, []models.Edition{edition(1, czech, "cs"), edition(3, english, "en")}, english},
		{"no language recorded beats a translation", "eng", nil, []models.Edition{edition(1, czech, "cze"), edition(2, unknown, "")}, unknown},
		{"und counts as no language", "eng", nil, []models.Edition{edition(1, czech, "cze"), edition(2, unknown, "und")}, unknown},
		{"mul counts as no language", "eng", nil, []models.Edition{edition(1, czech, "cze"), edition(2, unknown, "mul")}, unknown},
		{"only a translation", "eng", nil, []models.Edition{edition(1, czech, "cze")}, ""},
		{"own language edition without an isbn", "eng", nil, []models.Edition{edition(1, czech, "cze"), {ID: 3, BookID: 7, Language: "eng"}}, ""},
		{"translated library keeps its translation", "cze", nil, []models.Edition{edition(3, english, "eng"), edition(1, czech, "cze")}, czech},
		{"book language unknown", "", nil, []models.Edition{edition(1, czech, "cze"), edition(3, english, "eng")}, czech},
		{"book language und", "und", nil, []models.Edition{edition(1, czech, "cze"), edition(3, english, "eng")}, czech},
		{"selected translation", "eng", &selected, []models.Edition{edition(3, english, "eng"), edition(1, czech, "cze")}, czech},
	} {
		t.Run(tt.name, func(t *testing.T) {
			book := &models.Book{ID: 7, Language: tt.language, SelectedEditionID: tt.selected}
			if got := CriteriaISBN(book, tt.editions); got != tt.want {
				t.Errorf("CriteriaISBN = %q, want %q", got, tt.want)
			}
		})
	}
}

// What the choice is for: a release carrying a translation's ISBN must not
// outrank the book in its own language. It used to earn the ISBN bonus and,
// under a profile that restricts languages, the language bonus as well.
func TestCriteriaISBN_TranslationListedFirstDoesNotRankHigher(t *testing.T) {
	const czech, english = "9780306406157", "9780441172719"
	book := &models.Book{ID: 7, Title: "Dune", Language: "eng"}
	crit := MatchCriteria{Title: "Dune", Author: "Frank Herbert", MediaType: models.MediaTypeEbook, AllowedLanguages: []string{"eng"}}
	crit.ISBN = CriteriaISBN(book, []models.Edition{
		{ID: 1, BookID: 7, ISBN13: strptr(czech), Language: "cze"},
		{ID: 2, BookID: 7, ISBN13: strptr(english), Language: "eng"},
	})
	score := func(title string) float64 {
		return scoreResult(newznab.SearchResult{Title: title}, crit, nil)
	}
	translation := score("Dune Frank Herbert " + czech + " epub")
	plain := score("Dune Frank Herbert epub")
	own := score("Dune Frank Herbert " + english + " epub")
	if translation > plain {
		t.Errorf("translation scores %v, above the release with no ISBN at %v", translation, plain)
	}
	if own <= translation {
		t.Errorf("own language edition scores %v, not above the translation at %v", own, translation)
	}
}

func TestCriteriaISBN_NoUsableISBN(t *testing.T) {
	book := &models.Book{ID: 7}
	for _, tt := range []struct {
		name     string
		editions []models.Edition
	}{
		{name: "no editions"},
		{name: "editions without isbns", editions: []models.Edition{{ID: 1, BookID: 7}}},
		{name: "unusable isbn", editions: []models.Edition{{ID: 1, BookID: 7, ISBN13: strptr("not-an-isbn")}}},
		// An ISBN whose check digit does not verify is not a usable search
		// criterion: it cannot name a real book, and the ISBN-10 case is
		// worse than useless, because the conversion recomputes the ISBN-13
		// check digit from a mistyped core and so produces a well-formed
		// identifier for a book nobody asked for.
		{name: "isbn13 with a bad check digit", editions: []models.Edition{{ID: 1, BookID: 7, ISBN13: strptr("9780306406152")}}},
		{name: "isbn10 with a bad check digit", editions: []models.Edition{{ID: 1, BookID: 7, ISBN10: strptr("0441127717")}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := CriteriaISBN(book, tt.editions); got != "" {
				t.Errorf("CriteriaISBN = %q, want empty", got)
			}
		})
	}
}
