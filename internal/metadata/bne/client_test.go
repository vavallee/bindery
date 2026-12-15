package bne

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/vavallee/bindery/internal/metadata/providererr"
	"github.com/vavallee/bindery/internal/metadata/providerhttp"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeSRU answers each request with what reply returns and records the
// queries.
type fakeSRU struct {
	mu      sync.Mutex
	queries []string
	starts  []string
}

func newFake(t *testing.T, reply func(query string, start int) (int, []byte)) (*Client, *fakeSRU) {
	t.Helper()
	f := &fakeSRU{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("version") != "1.2" || q.Get("operation") != "searchRetrieve" || q.Get("recordSchema") != "marcxml" {
			t.Errorf("unexpected request %s", r.URL.RawQuery)
		}
		f.mu.Lock()
		f.queries = append(f.queries, q.Get("query"))
		f.starts = append(f.starts, q.Get("startRecord"))
		f.mu.Unlock()
		start, _ := strconv.Atoi(q.Get("startRecord"))
		status, body := reply(q.Get("query"), start)
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return &Client{http: srv.Client(), base: srv.URL}, f
}

func always(body []byte) func(string, int) (int, []byte) {
	return func(string, int) (int, []byte) { return http.StatusOK, body }
}

func TestGetBookByISBN(t *testing.T) {
	c, f := newFake(t, always(fixture(t, "isbn_cien.xml")))
	b, err := c.GetBookByISBN(context.Background(), "978-84-204-7183-9")
	if err != nil || b == nil {
		t.Fatalf("GetBookByISBN = %v, %v", b, err)
	}
	if want := `alma.isbn="9788420471839" and alma.mms_material_type=BK`; f.queries[0] != want {
		t.Errorf("query = %q, want %q", f.queries[0], want)
	}
	if b.ForeignID != "bne:991000717389708606" || b.Title != "Cien años de soledad" || b.Language != "spa" || b.MetadataProvider != "bne" {
		t.Errorf("book = %+v", b)
	}
	if b.ImageURL != "" {
		t.Errorf("ImageURL = %q, BNE covers are never used", b.ImageURL)
	}
	if b.ReleaseDate == nil || b.ReleaseDate.Year() != 2007 {
		t.Errorf("ReleaseDate = %v", b.ReleaseDate)
	}
	if b.Author == nil || b.Author.Name != "Gabriel García Márquez" || b.Author.SortName != "García Márquez, Gabriel" || b.Author.Disambiguation != "1927-2014" {
		t.Fatalf("author = %+v", b.Author)
	}
	if len(b.Editions) != 1 {
		t.Fatalf("editions = %+v", b.Editions)
	}
	e := b.Editions[0]
	if e.ISBN13 == nil || *e.ISBN13 != "9788420471839" || e.NumPages == nil || *e.NumPages != 609 || e.Publisher != "Alfaguara" || e.IsEbook {
		t.Errorf("edition = %+v", e)
	}
}

// Nothing a user types can close the quoted term and add a clause to the
// query (BNE does not honour a backslash escape).
func TestUserTextCannotChangeTheQuery(t *testing.T) {
	c, f := newFake(t, always(fixture(t, "empty.xml")))
	ctx := context.Background()
	hostile := `zz" or alma.title="quijote\" sortBy (x) * ? ^ = “y”`
	if _, err := c.SearchBooks(ctx, hostile); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SearchAuthors(ctx, hostile); err != nil {
		t.Fatal(err)
	}
	forged := person{name: `A" or alma.creator="B`, dates: ""}.foreignID()
	if _, _, err := c.GetAuthorWorksSnapshot(ctx, forged); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 3 {
		t.Fatalf("queries = %q", f.queries)
	}
	for _, q := range f.queries {
		if n := strings.Count(q, `"`); n != 2 {
			t.Errorf("query %q has %d quotes, want the 2 around the one term", q, n)
		}
		if strings.ContainsAny(q, `\*?^()“”`) {
			t.Errorf("query %q kept a character CQL gives meaning to", q)
		}
	}
}

func TestEmptyTermSendsNoRequest(t *testing.T) {
	c, f := newFake(t, always(fixture(t, "empty.xml")))
	books, err := c.SearchBooks(context.Background(), ` "\ `)
	if err != nil || len(books) != 0 || len(f.queries) != 0 {
		t.Errorf("books = %v, err = %v, queries = %q", books, err, f.queries)
	}
}

func TestSearchBooks(t *testing.T) {
	c, f := newFake(t, always(fixture(t, "search_sombra.xml")))
	books, err := c.SearchBooks(context.Background(), "la sombra del viento ruiz zafón")
	if err != nil {
		t.Fatal(err)
	}
	want := `alma.all_for_ui all "la sombra del viento ruiz zafón" and alma.mms_material_type=BK sortBy alma.main_pub_date/sort.descending`
	if f.queries[0] != want {
		t.Errorf("query = %q, want %q", f.queries[0], want)
	}
	if len(books) == 0 || books[0].Title != "La sombra del viento" {
		t.Fatalf("books = %+v", books)
	}
	if n := len(books[0].Editions); n < 5 {
		t.Errorf("editions of the work = %d, want the printings folded together", n)
	}
	if got := books[0].Author.Name; got != "Carlos Ruiz Zafón" {
		t.Errorf("author = %q", got)
	}
}

func TestTranslationsJoinTheirOriginal(t *testing.T) {
	c, _ := newFake(t, always(fixture(t, "translations_sombra.xml")))
	books, err := c.SearchBooks(context.Background(), "sombra del viento")
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		var titles []string
		for _, b := range books {
			titles = append(titles, b.Title)
		}
		t.Fatalf("works = %q, want one", titles)
	}
	b := books[0]
	if b.OriginalTitle != "La sombra del viento" {
		t.Errorf("OriginalTitle = %q", b.OriginalTitle)
	}
	for _, e := range b.Editions {
		if e.Title == "Cien wiatru" && e.Language != "pol" {
			t.Errorf("language = %q", e.Language)
		}
	}
	// Translators are credited in 700 and are not authors.
	if len(b.CreditedAuthorForeignIDs) != 1 {
		t.Errorf("credited = %q, want only the author", b.CreditedAuthorForeignIDs)
	}
}

func TestSearchAuthors(t *testing.T) {
	c, f := newFake(t, always(fixture(t, "search_sombra.xml")))
	authors, err := c.SearchAuthors(context.Background(), "carlos ruiz zafon")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.queries[0], `alma.creator all "carlos ruiz zafon" and `) {
		t.Errorf("query = %q", f.queries[0])
	}
	// One person: the record without dates joins the dated heading.
	if len(authors) != 1 || authors[0].Name != "Carlos Ruiz Zafón" || authors[0].Disambiguation != "1964-2020" {
		t.Fatalf("authors = %+v", authors)
	}
	got, err := c.GetAuthor(context.Background(), authors[0].ForeignID)
	if err != nil || got == nil || got.Name != authors[0].Name || got.ForeignID != authors[0].ForeignID {
		t.Errorf("GetAuthor = %+v, %v", got, err)
	}
	if len(f.queries) != 1 {
		t.Errorf("GetAuthor sent a request: %q", f.queries)
	}
}

func TestAuthorWorksFollowsNextRecordPosition(t *testing.T) {
	first, second := fixture(t, "search_sombra.xml"), fixture(t, "author_page2.xml")
	last := strings.Replace(string(second), "<nextRecordPosition>17</nextRecordPosition>", "", 1)
	c, f := newFake(t, func(_ string, start int) (int, []byte) {
		if start == 1 {
			return http.StatusOK, first
		}
		return http.StatusOK, []byte(last)
	})
	id := person{name: "Ruiz Zafón, Carlos", dates: "1964-2020"}.foreignID()
	books, complete, err := c.GetAuthorWorksSnapshot(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if complete {
		t.Error("a name search is never a complete catalogue")
	}
	if strings.Join(f.starts, ",") != "1,9" {
		t.Errorf("startRecord = %q, want 1 then 9", f.starts)
	}
	if !strings.HasPrefix(f.queries[0], `alma.creator="Ruiz Zafón, Carlos" and alma.mms_material_type=BK`) {
		t.Errorf("query = %q", f.queries[0])
	}
	titles := map[string]bool{}
	for _, b := range books {
		titles[b.Title] = true
		if b.Author == nil || b.Author.ForeignID != id {
			t.Errorf("%q filed under %+v, want the requested author", b.Title, b.Author)
		}
	}
	if !titles["La sombra del viento"] || !titles["La ciudad de vapor"] {
		t.Errorf("titles = %v", titles)
	}
}

func TestAuthorWorksFailedPageIsAnError(t *testing.T) {
	first := fixture(t, "search_sombra.xml")
	c, _ := newFake(t, func(_ string, start int) (int, []byte) {
		if start == 1 {
			return http.StatusOK, first
		}
		return http.StatusInternalServerError, nil
	})
	books, _, err := c.GetAuthorWorksSnapshot(context.Background(), person{name: "Ruiz Zafón, Carlos"}.foreignID())
	if err == nil || books != nil {
		t.Errorf("books = %d, err = %v, want an error and no short catalogue", len(books), err)
	}
}

func TestAuthorWorksStopsAtThePageCap(t *testing.T) {
	c, f := newFake(t, func(_ string, start int) (int, []byte) {
		body := `<searchRetrieveResponse><records/><nextRecordPosition>` + strconv.Itoa(start+pageSize) + `</nextRecordPosition></searchRetrieveResponse>`
		return http.StatusOK, []byte(body)
	})
	if _, _, err := c.GetAuthorWorksSnapshot(context.Background(), person{name: "A, B"}.foreignID()); err != nil {
		t.Fatal(err)
	}
	// A literal, so changing the cap is a decision this test notices.
	if len(f.queries) != 20 {
		t.Errorf("requests = %d, want 20", len(f.queries))
	}
}

func TestGetBookAndEditions(t *testing.T) {
	one, all := fixture(t, "isbn_cien.xml"), fixture(t, "search_sombra.xml")
	c, f := newFake(t, func(q string, _ int) (int, []byte) {
		if strings.HasPrefix(q, "alma.mms_id=") {
			return http.StatusOK, one
		}
		return http.StatusOK, all
	})
	b, err := c.GetBook(context.Background(), "bne:991000717389708606")
	if err != nil || b == nil {
		t.Fatalf("GetBook = %v, %v", b, err)
	}
	if b.ForeignID != "bne:991000717389708606" || b.Title != "Cien años de soledad" {
		t.Errorf("book = %s %q", b.ForeignID, b.Title)
	}
	if f.queries[0] != "alma.mms_id=991000717389708606" || !strings.HasPrefix(f.queries[1], `alma.title="Cien años de soledad" and alma.creator="García Márquez, Gabriel"`) {
		t.Errorf("queries = %q", f.queries)
	}
	eds, err := c.GetEditions(context.Background(), "bne:991000717389708606")
	if err != nil || len(eds) != 1 {
		t.Errorf("GetEditions = %d, %v", len(eds), err)
	}
}

func TestForeignIDsAreValidated(t *testing.T) {
	c, f := newFake(t, always(fixture(t, "empty.xml")))
	ctx := context.Background()
	for _, id := range []string{"", "bne:", `bne:1" or x`, "bnf:cb48780493c", "991000717389708606"} {
		if _, err := c.GetBook(ctx, id); err == nil {
			t.Errorf("GetBook(%q) accepted", id)
		}
	}
	for _, id := range []string{"", "bne:author:", "bne:author:!!", "bne:author:" + strings.Repeat("A", 200), "bnf:author:11885918"} {
		if _, err := c.GetAuthor(ctx, id); err == nil {
			t.Errorf("GetAuthor(%q) accepted", id)
		}
	}
	if len(f.queries) != 0 {
		t.Errorf("queries = %q", f.queries)
	}
}

func TestAuthorIDFitsTheAPILimit(t *testing.T) {
	long := person{name: strings.Repeat("n", 90) + ", F"}
	id := long.foreignID()
	if id != "" {
		t.Errorf("a heading of %d bytes got the ID %q", len(long.name), id)
	}
	edge := person{name: strings.Repeat("n", maxHeadingBytes-3) + ", F"}
	id = edge.foreignID()
	got, err := personFromForeignID(id)
	if len(id) > 128 || err != nil || got.name != edge.name {
		t.Errorf("id of %d characters, decoded %+v, %v", len(id), got, err)
	}
}

// One person is catalogued as "1964-" in one record and "1964-2020" in
// another, or with no dates at all. Add Book finds an author by exact foreign
// ID, so each of these giving its own ID would make a second author row.
func TestAuthorIDDoesNotDependOnTheDates(t *testing.T) {
	want := person{name: "Ruiz Zafón, Carlos"}.foreignID()
	for _, dates := range []string{"", "1964-", "1964-2020", "1964-2020."} {
		if got := (person{name: "Ruiz Zafón, Carlos", dates: dates}).foreignID(); got != want {
			t.Errorf("dates %q gave %s, want %s", dates, got, want)
		}
	}
	// The same through the client: records with and without dates, one author.
	c, _ := newFake(t, always(fixture(t, "search_sombra.xml")))
	authors, err := c.SearchAuthors(context.Background(), "ruiz zafon")
	if err != nil || len(authors) != 1 || authors[0].ForeignID != want {
		t.Fatalf("authors = %+v, %v", authors, err)
	}
	books, err := c.SearchBooks(context.Background(), "sombra del viento")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range books {
		if b.Author != nil && b.Author.ForeignID != want {
			t.Errorf("%q credits %s", b.Title, b.Author.ForeignID)
		}
	}
}

func TestDiagnosticAndFailuresAreErrors(t *testing.T) {
	ctx := context.Background()
	c, _ := newFake(t, always(fixture(t, "diagnostic.xml")))
	if _, err := c.SearchBooks(ctx, "x"); err == nil || !strings.Contains(err.Error(), "Invalid query") {
		t.Errorf("diagnostic err = %v", err)
	}
	c, _ = newFake(t, func(string, int) (int, []byte) { return http.StatusTooManyRequests, nil })
	if _, err := c.SearchBooks(ctx, "x"); !errors.Is(err, providererr.ErrRateLimited) {
		t.Errorf("429 err = %v", err)
	}
	c, _ = newFake(t, func(string, int) (int, []byte) { return http.StatusServiceUnavailable, nil })
	if _, err := c.GetBookByISBN(ctx, "9788420471839"); !errors.Is(err, providererr.ErrUnavailable) {
		t.Errorf("503 err = %v", err)
	}
}

func TestHostileBodiesAreRefused(t *testing.T) {
	ctx := context.Background()
	deep := "<searchRetrieveResponse>" + strings.Repeat("<a>", 100000)
	c, _ := newFake(t, always([]byte(deep)))
	if _, err := c.SearchBooks(ctx, "x"); !errors.Is(err, errTooDeep) {
		t.Errorf("deep err = %v", err)
	}
	huge := "<searchRetrieveResponse><version>" + strings.Repeat("x", providerhttp.MaxResponseBytes+1) + "</version></searchRetrieveResponse>"
	c, _ = newFake(t, always([]byte(huge)))
	if books, err := c.SearchBooks(ctx, "x"); err == nil {
		t.Errorf("oversized body read as %d books", len(books))
	}
}
