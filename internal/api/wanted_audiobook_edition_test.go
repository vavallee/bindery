package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func editionNoteFixture(t *testing.T) (*BookHandler, *db.BookRepo, *sql.DB, *models.Author, context.Context) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	books := db.NewBookRepo(database)
	authors := db.NewAuthorRepo(database)
	author := &models.Author{
		ForeignID: "OL1A", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	return NewBookHandler(books, nil, db.NewHistoryRepo(database), nil), books, database, author, ctx
}

// seedEditionNoteBooks plants one book the note applies to and the books that
// must not carry it even though the column says none. Returns the matching title.
func seedEditionNoteBooks(t *testing.T, books *db.BookRepo, database *sql.DB, author *models.Author, ctx context.Context) string {
	t.Helper()
	const match = "Bare"
	type spec struct {
		title, foreign, provider, media, asin, narrator string
		duration                                        int
		file, idProv                                    string
	}
	for _, s := range []spec{
		{title: match, foreign: "hc:bare", provider: "hardcover", media: models.MediaTypeAudiobook},
		{title: "Ebook", foreign: "hc:ebook", provider: "hardcover", media: models.MediaTypeEbook},
		{title: "File", foreign: "hc:file", provider: "hardcover", media: models.MediaTypeAudiobook, file: "/audio/file.m4b"},
		{title: "Has ASIN", foreign: "hc:asin", provider: "hardcover", media: models.MediaTypeAudiobook, asin: "B001"},
		{title: "Narrated", foreign: "hc:narr", provider: "hardcover", media: models.MediaTypeAudiobook, narrator: "Nora"},
		{title: "Runtime", foreign: "hc:run", provider: "hardcover", media: models.MediaTypeAudiobook, duration: 90},
		{title: "Audible", foreign: "hc:audible", provider: "audible", media: models.MediaTypeAudiobook},
		{title: "Audnex", foreign: "audnex:work", provider: "hardcover", media: models.MediaTypeAudiobook},
		{title: "Identifier", foreign: "hc:ident", provider: "hardcover", media: models.MediaTypeAudiobook, idProv: "Audible"},
	} {
		b := &models.Book{
			ForeignID: s.foreign, AuthorID: author.ID, Title: s.title, SortTitle: s.title,
			Status: models.BookStatusWanted, Monitored: true, MediaType: s.media,
			MetadataProvider: s.provider, ASIN: s.asin, Narrator: s.narrator,
			DurationSeconds: s.duration, Genres: []string{},
		}
		if err := books.Create(ctx, b); err != nil {
			t.Fatalf("create %s: %v", s.title, err)
		}
		if err := books.SetAudiobookEdition(ctx, b.ID, models.AudiobookEditionNone); err != nil {
			t.Fatal(err)
		}
		if s.file != "" {
			if _, err := database.Exec(`INSERT INTO book_files (book_id, format, path) VALUES (?, 'audiobook', ?)`, b.ID, s.file); err != nil {
				t.Fatal(err)
			}
		}
		if s.idProv != "" {
			if _, err := database.Exec(`INSERT INTO book_identifiers (book_id, provider, foreign_id) VALUES (?, ?, ?)`, b.ID, s.idProv, "B0IDENT"); err != nil {
				t.Fatal(err)
			}
		}
	}
	return match
}

func assertNoStoredAudiobookWord(t *testing.T, body string) {
	t.Helper()
	if strings.Contains(body, "audiobookEdition") {
		t.Fatalf("response includes the stored word: %s", body)
	}
	if strings.Contains(body, `"noAudiobookEdition":false`) {
		t.Fatalf("response includes noAudiobookEdition false: %s", body)
	}
}

func TestListWanted_NoAudioEdition(t *testing.T) {
	h, books, database, author, ctx := editionNoteFixture(t)
	match := seedEditionNoteBooks(t, books, database, author, ctx)
	const seeded = 9

	_, only := wantedGet(t, h, "?limit=50&noAudioEdition=only")
	if only.Total != 1 || !slices.Equal(wantedTitles(only.Items), []string{match}) || !only.Items[0].NoAudiobookEdition {
		t.Fatalf("only = total %d titles %v flagged %v, want [%s] flagged", only.Total, wantedTitles(only.Items), only.Items[0].NoAudiobookEdition, match)
	}

	_, hide := wantedGet(t, h, "?limit=50&noAudioEdition=hide")
	if hide.Total != seeded-1 || slices.Contains(wantedTitles(hide.Items), match) {
		t.Fatalf("hide total %d titles %v, want %d without %s", hide.Total, wantedTitles(hide.Items), seeded-1, match)
	}
	for _, b := range hide.Items {
		if b.NoAudiobookEdition {
			t.Errorf("hide row %s is flagged", b.Title)
		}
	}

	rec, unknown := wantedGet(t, h, "?limit=50&noAudioEdition=maybe")
	if unknown.Total != seeded {
		t.Fatalf("unknown value total %d, want %d", unknown.Total, seeded)
	}
	assertNoStoredAudiobookWord(t, rec.Body.String())
	if strings.Count(rec.Body.String(), `"noAudiobookEdition":true`) != 1 {
		t.Fatalf("unknown value should stamp the one matching book: %s", rec.Body.String())
	}

	_, absent := wantedGet(t, h, "?limit=50")
	if absent.Total != seeded {
		t.Fatalf("absent param total %d, want %d", absent.Total, seeded)
	}

	raw := wantedArray(t, h, "?noAudioEdition=only")
	if len(raw) != 1 || raw[0].Title != match || !raw[0].NoAudiobookEdition {
		t.Fatalf("unpaged only = %+v, want [%s] flagged", wantedTitles(raw), match)
	}
	hidden := wantedArray(t, h, "?noAudioEdition=hide")
	if len(hidden) != seeded-1 || slices.Contains(wantedTitles(hidden), match) {
		t.Fatalf("unpaged hide = %v", wantedTitles(hidden))
	}
	all := wantedArray(t, h, "")
	if len(all) != seeded {
		t.Fatalf("unpaged len %d, want %d", len(all), seeded)
	}
	for _, b := range all {
		if (b.Title == match) != b.NoAudiobookEdition {
			t.Errorf("unpaged %s flagged=%v", b.Title, b.NoAudiobookEdition)
		}
	}

	var matchID int64
	for _, b := range all {
		if b.Title == match {
			matchID = b.ID
		}
	}
	get := httptest.NewRecorder()
	h.Get(get, withURLParam(httptest.NewRequest(http.MethodGet, "/api/v1/book/"+strconv.FormatInt(matchID, 10), nil), "id", strconv.FormatInt(matchID, 10)))
	if get.Code != http.StatusOK {
		t.Fatalf("GET book status %d: %s", get.Code, get.Body.String())
	}
	assertNoStoredAudiobookWord(t, get.Body.String())
	if strings.Contains(get.Body.String(), "noAudiobookEdition") {
		t.Fatalf("GET book carries the Wanted note: %s", get.Body.String())
	}
}

func wantedArray(t *testing.T, h *BookHandler, query string) []models.Book {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ListWanted(rec, httptest.NewRequest(http.MethodGet, "/api/v1/wanted/missing"+query, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", query, rec.Code, rec.Body.String())
	}
	var arr []models.Book
	if err := json.Unmarshal(rec.Body.Bytes(), &arr); err != nil {
		t.Fatalf("decode array: %v body %s", err, rec.Body.String())
	}
	assertNoStoredAudiobookWord(t, rec.Body.String())
	return arr
}

func TestApplyNoAudiobookEdition_LookupFailureLeavesRows(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	books := db.NewBookRepo(database)
	database.Close()
	h := NewBookHandler(books, nil, nil, nil)
	in := []models.Book{{ID: 1, Title: "Kept"}}
	out := h.applyNoAudiobookEdition(context.Background(), in, db.NoAudioEditionOnly)
	if len(out) != 1 || out[0].Title != "Kept" || out[0].NoAudiobookEdition {
		t.Fatalf("fail open = %+v, want the row kept and unstamped", out)
	}
}

func TestRebind_ClearsAudiobookEditionWhenIdentityChanges(t *testing.T) {
	h, books, _, _, author, book, ctx := rebindFixture(t)
	book.MediaType = models.MediaTypeAudiobook
	book.ASIN = "B000000001"
	book.Narrator = "Kept Narrator"
	book.DurationSeconds = 3600
	book.LockedFields = []string{models.BookFieldNarrator, models.BookFieldDurationSeconds, models.BookFieldASIN}
	if err := books.Update(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	h.WithMetaLookup(&stubLookup{book: &models.Book{
		Title: "Correct Book", SortTitle: "Correct Book",
		Author: &models.Author{ForeignID: author.ForeignID, Name: author.Name},
	}})
	rec := httptest.NewRecorder()
	h.Rebind(rec, rebindRequest(book.ID, map[string]any{"provider": "openlibrary", "foreign_id": "OL2W"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.ForeignID != "OL2W" {
		t.Fatalf("foreign id = %q, want OL2W", stored.ForeignID)
	}
	if stored.AudiobookEdition != "" {
		t.Fatalf("column = %q, want unknown after the identity change", stored.AudiobookEdition)
	}
	if stored.ASIN != "B000000001" || stored.Narrator != "Kept Narrator" || stored.DurationSeconds != 3600 {
		t.Fatalf("recording fields = asin %q narrator %q duration %d", stored.ASIN, stored.Narrator, stored.DurationSeconds)
	}
	if !slices.Equal(stored.LockedFields, book.LockedFields) {
		t.Fatalf("locks = %v, want %v", stored.LockedFields, book.LockedFields)
	}
	if strings.Contains(rec.Body.String(), "noAudiobookEdition") || strings.Contains(rec.Body.String(), "audiobookEdition") {
		t.Fatalf("rebind response carries the note: %s", rec.Body.String())
	}
}

func TestRebind_ConflictKeepsAudiobookEdition(t *testing.T) {
	h, books, _, _, author, book, ctx := rebindFixture(t)
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	h.WithMetaLookup(&editingLookup{
		book: &models.Book{
			Title:  "Correct Book",
			Author: &models.Author{ForeignID: author.ForeignID, Name: author.Name},
		},
		edit: func() {
			userEditBook(t, ctx, books, book.ID, func(b *models.Book) { b.Monitored = false })
		},
	})
	rec := httptest.NewRecorder()
	h.Rebind(rec, rebindRequest(book.ID, map[string]any{"provider": "openlibrary", "foreign_id": "OL2W"}))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.AudiobookEdition != models.AudiobookEditionNone || stored.ForeignID != "OL1W" {
		t.Fatalf("conflict wrote column %q foreign id %q", stored.AudiobookEdition, stored.ForeignID)
	}
}

func TestEnrichAudiobook_ASINMapClearsAudiobookEdition(t *testing.T) {
	provider := &asinMapProvider{stubMetaProvider{name: "openlibrary", getBookByID: map[string]*models.Book{
		"OL-IRON": {ForeignID: "OL-IRON", Title: "Iron Flame", MetadataProvider: "openlibrary",
			Author: &models.Author{ForeignID: "OL1A", Name: "Test Author"}},
	}}}
	h, books, authors, author, ctx := bookFixture(t)
	h.meta = metadata.NewAggregator(provider).WithAudnexClient(&editingAudnexClient{title: "Iron Flame", author: "Test Author"})
	h.authors = authors
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, ASIN: "B000000001",
		Narrator: "Before", DurationSeconds: 10, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.ForeignID != "OL-IRON" {
		t.Fatalf("foreign id = %q, want the map to land", stored.ForeignID)
	}
	if stored.AudiobookEdition != "" {
		t.Fatalf("column = %q, want unknown after the map", stored.AudiobookEdition)
	}
	if stored.ASIN != "B000000001" || stored.Narrator == "" || stored.DurationSeconds <= 0 {
		t.Fatalf("recording fields dropped: asin %q narrator %q duration %d", stored.ASIN, stored.Narrator, stored.DurationSeconds)
	}
}

func TestEnrichAudiobook_ASINMapConflictKeepsAudiobookEdition(t *testing.T) {
	provider := &asinMapProvider{stubMetaProvider{name: "openlibrary", getBookByID: map[string]*models.Book{
		"OL-IRON": {ForeignID: "OL-IRON", Title: "Iron Flame", MetadataProvider: "openlibrary",
			Author: &models.Author{ForeignID: "OL1A", Name: "Test Author"}},
	}}}
	h, books, authors, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, ASIN: "B000000001",
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	// Enrich retries once. A single edit is picked up on that retry and the
	// map lands. Changing the ASIN on every Audnex call misses the cache, so
	// the second attempt loses the guard too and the handler returns 409.
	client := &editingAudnexClient{
		title: "Iron Flame", author: "Test Author",
		edit: func(call int) {
			userEditBook(t, ctx, books, book.ID, func(b *models.Book) {
				b.Description = "meanwhile"
				b.ASIN = "B00000000" + strconv.Itoa(call+1)
			})
		},
	}
	h.meta = metadata.NewAggregator(provider).WithAudnexClient(client)
	h.authors = authors
	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if client.calls != 2 {
		t.Fatalf("audnex calls = %d, want 2", client.calls)
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.AudiobookEdition != models.AudiobookEditionNone || stored.ForeignID != "B1" {
		t.Fatalf("conflict wrote column %q foreign id %q", stored.AudiobookEdition, stored.ForeignID)
	}
}

func TestEnrichAudiobook_WithoutIdentityMapKeepsAudiobookEdition(t *testing.T) {
	h, books, book, ctx := enrichAudiobookFixture(t, &editingAudnexClient{})
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.AudiobookEdition != models.AudiobookEditionNone {
		t.Fatalf("column = %q, want none when the book was not remapped", stored.AudiobookEdition)
	}
	if stored.Narrator == "" {
		t.Fatal("enrich did not run")
	}
}
