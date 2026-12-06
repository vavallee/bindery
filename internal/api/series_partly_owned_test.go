package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// seriesPartlyOwnedFixture is the GET /series response SeriesPage.test.tsx
// renders. The Go test below holds it equal to what the handler really sends,
// so the page cannot be tested against a field the server never fills.
// Regenerate with BINDERY_UPDATE_FIXTURES=1.
const seriesPartlyOwnedFixture = "../../web/src/pages/__fixtures__/seriesPartlyOwned.json"

// scrubVolatile blanks the values that differ on every run.
func scrubVolatile(v any) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			scrubVolatile(e)
		}
	case map[string]any:
		for k, e := range x {
			switch k {
			case "createdAt", "updatedAt":
				x[k] = "2026-01-01T00:00:00Z"
			case "foreignSeriesId":
				x[k] = "manual:series:fixture"
			default:
				scrubVolatile(e)
			}
		}
	}
}

// A manual series holding one unmonitored dual format book with only the ebook
// on disk. The page needs inLibrary and book.mediaType to call it partly owned
// and to keep Fill gaps, and the series queries did not select media_type.
func TestSeriesPartlyOwnedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	seriesRepo, bookRepo, authorRepo := db.NewSeriesRepo(database), db.NewBookRepo(database), db.NewAuthorRepo(database)
	searcher := newMockBookSearcher()
	h := NewSeriesHandler(seriesRepo, bookRepo, authorRepo, nil, searcher)

	author := &models.Author{ForeignID: "OL-PO-A", Name: "Franz Kafka", SortName: "Kafka, Franz", Monitored: true}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "OL-PO-B", AuthorID: author.ID, Title: "Die Verwandlung", SortTitle: "Die Verwandlung",
		Status: models.BookStatusWanted, Monitored: false, MediaType: models.MediaTypeBoth, Genres: []string{},
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.AddBookFile(ctx, book.ID, models.MediaTypeEbook, "/books/verwandlung.epub"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.Create(rec, httptest.NewRequest(http.MethodPost, "/api/v1/series", strings.NewReader(`{"title":"Fixture Partly Owned"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create series: %d %s", rec.Code, rec.Body.String())
	}
	var created models.Series
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(created.ID, 10)
	rec = httptest.NewRecorder()
	h.AddBook(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/"+id+"/books",
		strings.NewReader(`{"bookId":`+strconv.FormatInt(book.ID, 10)+`,"positionInSeries":"1"}`)), "id", id))
	if rec.Code != http.StatusOK {
		t.Fatalf("add book: %d %s", rec.Code, rec.Body.String())
	}

	check := func(name string, s models.Series) {
		t.Helper()
		if len(s.Books) != 1 || s.Books[0].Book == nil {
			t.Fatalf("%s: want one book, got %+v", name, s.Books)
		}
		entry := s.Books[0]
		if !entry.InLibrary || entry.Book.MediaType != models.MediaTypeBoth ||
			entry.Book.Status != models.BookStatusWanted || entry.Book.Monitored {
			t.Errorf("%s: inLibrary=%v mediaType=%q status=%q monitored=%v, want true both wanted false",
				name, entry.InLibrary, entry.Book.MediaType, entry.Book.Status, entry.Book.Monitored)
		}
	}
	get := func(handler http.HandlerFunc, req *http.Request, into any) []byte {
		t.Helper()
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", req.URL, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
		return rec.Body.Bytes()
	}

	var list []models.Series
	raw := get(h.List, httptest.NewRequest(http.MethodGet, "/api/v1/series", nil), &list)
	if len(list) != 1 {
		t.Fatalf("list: got %d series", len(list))
	}
	check("list", list[0])
	var page seriesListResponse
	get(h.List, httptest.NewRequest(http.MethodGet, "/api/v1/series?limit=10", nil), &page)
	if len(page.Items) != 1 {
		t.Fatalf("page: got %d series", len(page.Items))
	}
	check("page", page.Items[0])
	var detail models.Series
	get(h.Get, withURLParam(httptest.NewRequest(http.MethodGet, "/api/v1/series/"+id, nil), "id", id), &detail)
	check("detail", detail)
	byAuthor, err := seriesRepo.ListByAuthorAndUser(ctx, author.ID, 0)
	if err != nil || len(byAuthor) != 1 {
		t.Fatalf("by author: %d series, err %v", len(byAuthor), err)
	}
	check("by author", byAuthor[0])

	var got any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	scrubVolatile(got)
	if os.Getenv("BINDERY_UPDATE_FIXTURES") != "" {
		out, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(seriesPartlyOwnedFixture, append(out, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	file, err := os.ReadFile(seriesPartlyOwnedFixture)
	if err != nil {
		t.Fatal(err)
	}
	var want any
	if err := json.Unmarshal(file, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GET /series no longer matches %s; rerun with BINDERY_UPDATE_FIXTURES=1 and check the page tests", seriesPartlyOwnedFixture)
	}

	// Fill gaps on the unmonitored series and book: the book is monitored and
	// searched with its ebook path known, so only the audiobook is needed.
	rec = httptest.NewRecorder()
	h.Fill(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/"+id+"/fill", nil), "id", id))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"queued":1`) {
		t.Fatalf("fill: %d %s", rec.Code, rec.Body.String())
	}
	searched := searcher.waitForCall(t, 5*time.Second)
	if !searched.Monitored || searched.NeedsEbook() || !searched.NeedsAudiobook() {
		t.Errorf("fill searched monitored=%v needsEbook=%v needsAudiobook=%v, want true false true",
			searched.Monitored, searched.NeedsEbook(), searched.NeedsAudiobook())
	}
}
