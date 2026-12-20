package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/metadata/audnex"
	"github.com/vavallee/bindery/internal/models"
)

// mockBookSearcher collects SearchAndGrabBook calls via a buffered channel so
// goroutine-launched searches can be awaited in tests.
type mockBookSearcher struct {
	ch chan models.Book
}

func newMockBookSearcher() *mockBookSearcher {
	return &mockBookSearcher{ch: make(chan models.Book, 8)}
}

func (m *mockBookSearcher) SearchAndGrabBook(_ context.Context, book models.Book) {
	select {
	case m.ch <- book:
	default:
	}
}

// waitForCall blocks until a search call arrives or the timeout elapses.
func (m *mockBookSearcher) waitForCall(t *testing.T, timeout time.Duration) models.Book {
	t.Helper()
	select {
	case b := <-m.ch:
		return b
	case <-time.After(timeout):
		t.Fatal("timeout: SearchAndGrabBook was not called within deadline")
		return models.Book{}
	}
}

// assertNoCall fails the test if a search call arrives within the window.
func (m *mockBookSearcher) assertNoCall(t *testing.T, window time.Duration) {
	t.Helper()
	select {
	case b := <-m.ch:
		t.Errorf("unexpected SearchAndGrabBook call for book %q", b.Title)
	case <-time.After(window):
		// good — nothing fired
	}
}

// bookFixture spins up in-memory storage with an author + N books and
// returns a wired BookHandler. The meta aggregator is nil — EnrichAudiobook
// is not exercised here because it hits the external audnex API.
func bookFixture(t *testing.T) (*BookHandler, *db.BookRepo, *db.AuthorRepo, *models.Author, context.Context) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	books := db.NewBookRepo(database)
	authors := db.NewAuthorRepo(database)
	history := db.NewHistoryRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL1A", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	return NewBookHandler(books, nil, history, nil), books, authors, author, ctx
}

func withURLParam(req *http.Request, key, val string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, val)
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

// TestBookList_Empty returns a wrapped envelope with items=[] (not null) so
// the frontend can render without a null-check. A nil body here would break
// the books grid on first load. As of Wave 2 / Bundle E the shape is
// {items, total, limit, offset}, not a bare array.
func TestBookList_Empty(t *testing.T) {
	h, _, _, _, _ := bookFixture(t)
	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/book", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var got bookListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode envelope: %v (body=%s)", err, rec.Body.String())
	}
	if got.Items == nil {
		t.Errorf("expected items=[] (not null) so the frontend can render, got %s", rec.Body.String())
	}
	if got.Total != 0 || got.Offset != 0 || got.Limit != bookListDefaultLimit {
		t.Errorf("expected zero totals + default limit, got %+v", got)
	}
}

// TestBookList_FiltersByAuthor confirms ?authorId= scopes the result. A bug
// here would mean the author detail page shows the entire library.
func TestBookList_FiltersByAuthor(t *testing.T) {
	h, books, authors, a1, ctx := bookFixture(t)
	a2 := &models.Author{ForeignID: "OL2A", Name: "Other", SortName: "Other", MetadataProvider: "openlibrary", Monitored: true}
	if err := authors.Create(ctx, a2); err != nil {
		t.Fatal(err)
	}
	for _, b := range []*models.Book{
		{ForeignID: "B1", AuthorID: a1.ID, Title: "A1-B1", SortTitle: "a1-b1", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "B2", AuthorID: a1.ID, Title: "A1-B2", SortTitle: "a1-b2", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "B3", AuthorID: a2.ID, Title: "A2-B1", SortTitle: "a2-b1", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
	} {
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
	}

	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/book?authorId="+strconv.FormatInt(a1.ID, 10), nil))
	var got bookListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Total != 2 || len(got.Items) != 2 {
		t.Errorf("expected 2 books for author %d, got total=%d items=%d", a1.ID, got.Total, len(got.Items))
	}
}

// seedBooksForPagination creates n books under the given author with
// deterministic sort_titles ("Book 001", "Book 002", ...) so the order is
// stable and the test can assert which slice of titles came back.
func seedBooksForPagination(t *testing.T, books *db.BookRepo, ctx context.Context, authorID int64, n int) []string {
	t.Helper()
	titles := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		title := fmt.Sprintf("Book %03d", i)
		b := &models.Book{
			ForeignID: fmt.Sprintf("PAGE-%03d", i), AuthorID: authorID, Title: title, SortTitle: title,
			Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
		}
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		titles = append(titles, title)
	}
	return titles
}

// TestBookList_Paginates exercises ?limit=N&offset=K with N seeded rows.
// The first page returns three books and the trailing-edge page returns
// the leftover one. Total is the unsliced count regardless of page.
func TestBookList_Paginates(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	titles := seedBooksForPagination(t, books, ctx, author.ID, 10)

	// limit=3 offset=0 — first three by sort_title.
	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/book?limit=3&offset=0", nil))
	var first bookListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode first: %v", err)
	}
	if first.Total != 10 || first.Limit != 3 || first.Offset != 0 || len(first.Items) != 3 {
		t.Errorf("first page envelope = %+v, want total=10 limit=3 offset=0 len=3", first)
	}
	for i, b := range first.Items {
		if b.Title != titles[i] {
			t.Errorf("first page item %d = %q, want %q", i, b.Title, titles[i])
		}
	}

	// offset=9 lands on the last book alone.
	rec = httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/book?limit=3&offset=9", nil))
	var tail bookListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &tail); err != nil {
		t.Fatalf("decode tail: %v", err)
	}
	if tail.Total != 10 || len(tail.Items) != 1 || tail.Items[0].Title != titles[9] {
		t.Errorf("tail page = %+v, want one item %q", tail, titles[9])
	}
}

// TestBookList_DefaultsAndCaps checks the default limit is applied when no
// query param is set and that an oversized request is clamped at the
// configured max so a client cannot pull the entire 50k library at once.
func TestBookList_DefaultsAndCaps(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	seedBooksForPagination(t, books, ctx, author.ID, 3)

	// No params — default limit applies.
	rec := httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/book", nil))
	var defaults bookListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &defaults); err != nil {
		t.Fatalf("decode defaults: %v", err)
	}
	if defaults.Limit != bookListDefaultLimit {
		t.Errorf("expected default limit %d, got %d", bookListDefaultLimit, defaults.Limit)
	}

	// limit=10000 must be clamped to bookListMaxLimit.
	rec = httptest.NewRecorder()
	h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/book?limit=10000", nil))
	var clamped bookListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &clamped); err != nil {
		t.Fatalf("decode clamped: %v", err)
	}
	if clamped.Limit != bookListMaxLimit {
		t.Errorf("expected clamped limit %d, got %d", bookListMaxLimit, clamped.Limit)
	}
}

// TestBookList_OrderStable confirms the same query returns the same order on
// repeat calls. Stability is what backs the frontend's "load next page"
// pattern; if rows could shuffle between requests the user would see
// duplicates or gaps as they scrolled.
func TestBookList_OrderStable(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	seedBooksForPagination(t, books, ctx, author.ID, 5)

	collect := func() []string {
		rec := httptest.NewRecorder()
		h.List(rec, httptest.NewRequest(http.MethodGet, "/api/v1/book?limit=5&offset=0", nil))
		var page bookListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode: %v", err)
		}
		out := make([]string, len(page.Items))
		for i, b := range page.Items {
			out[i] = b.Title
		}
		return out
	}
	first := collect()
	second := collect()
	if len(first) != 5 || len(second) != 5 {
		t.Fatalf("expected 5+5 items, got %d/%d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Errorf("order changed between calls at %d: %q vs %q", i, first[i], second[i])
		}
	}
}

// TestBookGet_NotFound verifies the 404 path rather than a 500 swallowing
// the missing row.
func TestBookGet_NotFound(t *testing.T) {
	h, _, _, _, _ := bookFixture(t)
	req := withURLParam(httptest.NewRequest(http.MethodGet, "/api/v1/book/99999", nil), "id", "99999")
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

// TestBookGet_BadID catches the parse-error branch — non-numeric ids.
func TestBookGet_BadID(t *testing.T) {
	h, _, _, _, _ := bookFixture(t)
	req := withURLParam(httptest.NewRequest(http.MethodGet, "/api/v1/book/abc", nil), "id", "abc")
	rec := httptest.NewRecorder()
	h.Get(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

// TestBookUpdate_PatchesOnlyProvidedFields is the invariant under test:
// omitted keys must leave the existing value alone. A bug that zeroed
// unspecified fields would wipe user metadata on every PUT.
func TestBookUpdate_PatchesOnlyProvidedFields(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "wanted", MediaType: models.MediaTypeEbook, ASIN: "OLD",
		Narrator: "Nobody", Genres: []string{}, MetadataProvider: "openlibrary",
		Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	// Patch only Narrator — the rest must survive.
	body := bytes.NewBufferString(`{"narrator":"Real Person"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := books.GetByID(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Narrator != "Real Person" {
		t.Errorf("narrator not updated, got %q", got.Narrator)
	}
	if got.ASIN != "OLD" {
		t.Errorf("ASIN should survive partial patch, got %q", got.ASIN)
	}
	if got.MediaType != models.MediaTypeEbook {
		t.Errorf("mediaType should survive partial patch, got %q", got.MediaType)
	}
}

// TestBookUpdate_RejectsInvalidMediaType guards the enum. Free-form media
// types would break the importer routing (ebook vs audiobook folder logic).
func TestBookUpdate_RejectsInvalidMediaType(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "wanted", MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	body := bytes.NewBufferString(`{"mediaType":"videogame"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for bogus mediaType, got %d", rec.Code)
	}
}

// TestBookUpdate_RejectsFilePathInBody documents the deliberate omission:
// file_path is set by the importer only. Even if clients send it, the decoder
// must ignore it — otherwise a malicious client could redirect the delete
// sweep at an arbitrary path on disk.
func TestBookUpdate_RejectsFilePathInBody(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "wanted", MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetFilePath(ctx, book.ID, "/safe/path.epub"); err != nil {
		t.Fatal(err)
	}

	body := bytes.NewBufferString(`{"filePath":"/etc/passwd","file_path":"/etc/passwd"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	got, _ := books.GetByID(ctx, book.ID)
	if got.FilePath != "/safe/path.epub" {
		t.Errorf("filePath should be ignored from body, got %q", got.FilePath)
	}
}

// TestBookDelete_MultiFile_RemovesAllOnDisk verifies the #343 fix:
// ?deleteFiles=true enumerates via book_files and removes every on-disk
// file, not just the first registered path.
func TestBookDelete_MultiFile_RemovesAllOnDisk(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	tmp := t.TempDir()

	epub := filepath.Join(tmp, "book.epub")
	mobi := filepath.Join(tmp, "book.mobi")
	pdf := filepath.Join(tmp, "book.pdf")
	for _, p := range []string{epub, mobi, pdf} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	book := &models.Book{
		ForeignID: "B-MF1", AuthorID: author.ID, Title: "Multi Format", SortTitle: "mf",
		Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{epub, mobi, pdf} {
		if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, p); err != nil {
			t.Fatalf("AddBookFile(%s): %v", p, err)
		}
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"?deleteFiles=true", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}

	for _, p := range []string{epub, mobi, pdf} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("file should be removed: %s (stat err=%v)", p, err)
		}
	}
}

// TestBookDelete_WithDeleteFiles exercises the ?deleteFiles=true branch end
// to end: on-disk path must be swept before the row is removed.
func TestBookDelete_WithDeleteFiles(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	path := filepath.Join(t.TempDir(), "Book.epub")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetFilePath(ctx, book.ID, path); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"?deleteFiles=true", nil), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file should be removed, stat err=%v", err)
	}
}

// TestBookDelete_LegacyFallbackSkipsFileOwnedByAnotherBook covers the #1368
// amplifier: deleting a book that has NO book_files rows but a STALE legacy
// path column must not os.Remove a file another book still tracks in
// book_files. Roots are unset here so containment cannot be what saves the
// file — the book_files ownership guard must.
func TestBookDelete_LegacyFallbackSkipsFileOwnedByAnotherBook(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	shared := filepath.Join(t.TempDir(), "book.m4b")
	if err := os.WriteFile(shared, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Owner legitimately tracks the file via book_files.
	owner := &models.Book{
		ForeignID: "OWNER", AuthorID: author.ID, Title: "Owner", SortTitle: "owner",
		Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, owner.ID, models.MediaTypeAudiobook, shared); err != nil {
		t.Fatal(err)
	}

	// Ghost has no book_files rows but a stale legacy column pointing at the
	// same on-disk file (the state a mis-detached reassign leaves behind).
	ghost := &models.Book{
		ForeignID: "GHOST", AuthorID: author.ID, Title: "Ghost", SortTitle: "ghost",
		Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, ghost); err != nil {
		t.Fatal(err)
	}
	ghost.AudiobookFilePath = shared
	if err := books.Update(ctx, ghost); err != nil {
		t.Fatal(err)
	}
	if gf, err := books.ListFiles(ctx, ghost.ID); err != nil || len(gf) != 0 {
		t.Fatalf("ghost should have 0 book_files rows, got %d (err=%v)", len(gf), err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(ghost.ID, 10)+"?deleteFiles=true", nil), "id", strconv.FormatInt(ghost.ID, 10))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d; body=%s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("shared file deleted by removing the ghost record — data loss (#1368): %v", err)
	}
	if of, err := books.ListFiles(ctx, owner.ID); err != nil || len(of) != 1 {
		t.Errorf("owner should still track the file, got %d rows (err=%v)", len(of), err)
	}
}

// TestBookDelete_WithoutDeleteFiles preserves the file even though the row
// is gone — matches author-delete behaviour for non-opt-in sweeps.
func TestBookDelete_WithoutDeleteFiles(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	path := filepath.Join(t.TempDir(), "Book.epub")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetFilePath(ctx, book.ID, path); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), nil), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("file should survive delete without ?deleteFiles=true, stat err=%v", err)
	}
}

// TestBookDeleteFile_FlipsToWanted is the scrub-and-keep flow: the row stays,
// status flips to `wanted`, and the on-disk file is gone.
func TestBookDeleteFile_FlipsToWanted(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	path := filepath.Join(t.TempDir(), "Book.epub")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetFilePath(ctx, book.ID, path); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file", nil), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("file should be removed, stat err=%v", err)
	}
	got, _ := books.GetByID(ctx, book.ID)
	if got.FilePath != "" {
		t.Errorf("filePath should be cleared, got %q", got.FilePath)
	}
	if got.Status != models.BookStatusWanted {
		t.Errorf("status should flip to wanted, got %q", got.Status)
	}
}

// TestBookDeleteFile_NoFilePath is the 400 guard — there's nothing to delete
// if the row has no path.
func TestBookDeleteFile_NoFilePath(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "wanted", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file", nil), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

// TestBookUpdate_RejectsInvalidStatus is the #715 finding 3 guard: an unknown
// status value must be rejected with 400 rather than written verbatim.
func TestBookUpdate_RejectsInvalidStatus(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B-BADSTATUS", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: models.BookStatusWanted, Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	body := bytes.NewBufferString(`{"status":"bananas"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid status, got %d: %s", rec.Code, rec.Body.String())
	}
	// The persisted status must be untouched.
	got, _ := books.GetByID(ctx, book.ID)
	if got.Status != models.BookStatusWanted {
		t.Errorf("status should be unchanged after rejected update, got %q", got.Status)
	}
}

// TestBookUpdate_AcceptsValidStatus confirms a known status constant still
// passes the new validation.
func TestBookUpdate_AcceptsValidStatus(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B-OKSTATUS", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: models.BookStatusImported, Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	body := bytes.NewBufferString(`{"status":"skipped"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid status, got %d: %s", rec.Code, rec.Body.String())
	}
	got, _ := books.GetByID(ctx, book.ID)
	if got.Status != models.BookStatusSkipped {
		t.Errorf("status should be 'skipped', got %q", got.Status)
	}
}

// TestBookUpdate_RejectsRetiredDownloadStatuses pins the API half of #2374.
// 'downloading' and 'downloaded' used to validate here even though no Bindery
// code path ever wrote them, so this endpoint was the only way either value
// could reach the column. Migration 082 rewrites the rows that got in that way,
// and this is the guard that stops new ones arriving.
func TestBookUpdate_RejectsRetiredDownloadStatuses(t *testing.T) {
	for _, status := range []string{"downloading", "downloaded"} {
		t.Run(status, func(t *testing.T) {
			h, books, _, author, ctx := bookFixture(t)
			book := &models.Book{
				ForeignID: "B-RETIRED", AuthorID: author.ID, Title: "T", SortTitle: "t",
				Status: models.BookStatusWanted, Genres: []string{},
				MetadataProvider: "openlibrary", Monitored: true,
			}
			if err := books.Create(ctx, book); err != nil {
				t.Fatal(err)
			}

			body := bytes.NewBufferString(`{"status":"` + status + `"}`)
			req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
			rec := httptest.NewRecorder()
			h.Update(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("expected 400 for retired status %q, got %d: %s", status, rec.Code, rec.Body.String())
			}
			got, _ := books.GetByID(ctx, book.ID)
			if got.Status != models.BookStatusWanted {
				t.Errorf("status should be unchanged, got %q", got.Status)
			}
		})
	}
}

// TestBookDeleteFile_IndividualPath removes only the selected tracked row and
// leaves a sibling file untouched.
func TestBookDeleteFile_IndividualPath(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	tmp := t.TempDir()
	first := filepath.Join(tmp, "first.epub")
	second := filepath.Join(tmp, "second.epub")
	for _, p := range []string{first, second} {
		if err := os.WriteFile(p, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	book := &models.Book{
		ForeignID: "B-INDIVIDUAL", AuthorID: author.ID, Title: "Individual", SortTitle: "individual",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeEbook,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{first, second} {
		if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, p); err != nil {
			t.Fatal(err)
		}
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path="+url.QueryEscape(first)+"&delete=true", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Errorf("selected file should be deleted, stat err=%v", err)
	}
	if _, err := os.Stat(second); err != nil {
		t.Errorf("sibling file must survive, stat err=%v", err)
	}
	files, err := books.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != second {
		t.Errorf("expected only sibling row to remain, got %+v", files)
	}
}

func TestBookDeleteFile_IndividualPathRequiresTrackedRow(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B-INDIVIDUAL-MISSING", AuthorID: author.ID, Title: "Missing", SortTitle: "missing",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeEbook,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path=%2Flibrary%2Fmissing.epub&delete=true", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for an untracked path, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestBookDeleteFile_IndividualPathRefusedWhenNotRemoved pins the PR #2486
// review fix: when the containment guard refuses the on-disk unlink, the
// request must be refused rather than reporting success on a file that is
// still there. Before this fix the handler dropped the book_files row,
// answered 200, and wrote a history event claiming the path was deleted even
// though safeRemoveBookPathExact's skipped result said otherwise.
func TestBookDeleteFile_IndividualPathRefusedWhenNotRemoved(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	books := db.NewBookRepo(database)
	authors := db.NewAuthorRepo(database)
	history := db.NewHistoryRepo(database)
	h := NewBookHandler(books, nil, history, nil)
	libRoot := t.TempDir()
	h.WithRoots(NewLibraryRoots(staticRootLister{paths: []string{libRoot}}))
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL-REFUSE-A", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// The path is outside the configured library root, so safeRemoveBookPathExact
	// will refuse the unlink (skipped=true) without erroring.
	outsideDir := t.TempDir()
	outsidePath := filepath.Join(outsideDir, "outside.epub")
	if err := os.WriteFile(outsidePath, []byte("untouchable"), 0o600); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "B-REFUSE", AuthorID: author.ID, Title: "Refuse", SortTitle: "refuse",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeEbook,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, outsidePath); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path="+url.QueryEscape(outsidePath)+"&delete=true", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when the file could not be removed, got %d: %s", rec.Code, rec.Body.String())
	}

	// The file survives, and so does the tracked row — a refused delete must
	// not orphan the book_files entry.
	if _, err := os.Stat(outsidePath); err != nil {
		t.Errorf("file outside library roots must survive: stat err=%v", err)
	}
	files, err := books.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != outsidePath {
		t.Errorf("tracked row must survive a refused delete, got %+v", files)
	}

	events, err := history.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.EventType == models.HistoryEventBookFileDeleted {
			t.Errorf("a refused delete must not record a history event claiming the file was deleted: %+v", e)
		}
	}
}

// TestBookDeleteFile_FormatScopedKeepsSibling is the #715 finding 2 data-loss
// guard: deleting ?format=ebook must leave the same-stem audiobook on disk.
func TestBookDeleteFile_FormatScopedKeepsSibling(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	tmp := t.TempDir()

	epub := filepath.Join(tmp, "Book.epub")
	m4b := filepath.Join(tmp, "Book.m4b")
	for _, p := range []string{epub, m4b} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	book := &models.Book{
		ForeignID: "B-DUALFMT", AuthorID: author.ID, Title: "Dual Format", SortTitle: "df",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeBoth,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, epub); err != nil {
		t.Fatalf("AddBookFile(epub): %v", err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, m4b); err != nil {
		t.Fatalf("AddBookFile(m4b): %v", err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?format=ebook", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(epub); !os.IsNotExist(err) {
		t.Errorf("ebook should be deleted, stat err=%v", err)
	}
	if _, err := os.Stat(m4b); err != nil {
		t.Errorf("audiobook sibling must survive a format-scoped ebook delete, stat err=%v", err)
	}
}

// TestBookDeleteFile_FormatScopedAudiobookKeepsEbook is the mirror case:
// ?format=audiobook must not destroy the same-stem ebook.
func TestBookDeleteFile_FormatScopedAudiobookKeepsEbook(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	tmp := t.TempDir()

	epub := filepath.Join(tmp, "Book.epub")
	m4b := filepath.Join(tmp, "Book.m4b")
	for _, p := range []string{epub, m4b} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	book := &models.Book{
		ForeignID: "B-DUALFMT2", AuthorID: author.ID, Title: "Dual Format 2", SortTitle: "df2",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeBoth,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, epub); err != nil {
		t.Fatalf("AddBookFile(epub): %v", err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, m4b); err != nil {
		t.Fatalf("AddBookFile(m4b): %v", err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?format=audiobook", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(m4b); !os.IsNotExist(err) {
		t.Errorf("audiobook should be deleted, stat err=%v", err)
	}
	if _, err := os.Stat(epub); err != nil {
		t.Errorf("ebook sibling must survive a format-scoped audiobook delete, stat err=%v", err)
	}
}

// TestBookDeleteFile_AudiobookFolderKeepsEbookInside is the #2052 data-loss
// guard. Audiobook imports register the destination *folder* in book_files, so
// the format-scoped delete lands on a directory. That branch used to be an
// unconditional os.RemoveAll, which took the ebook sitting in the same folder
// with it — and left the ebook's book_files row behind, so it still showed in
// the UI and 404'd on download.
func TestBookDeleteFile_AudiobookFolderKeepsEbookInside(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	// One shared folder, the layout #1959 asks to make the default.
	dir := filepath.Join(t.TempDir(), "Test Author", "Shared Book")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	m4b := filepath.Join(dir, "Shared Book.m4b")
	epub := filepath.Join(dir, "Shared Book.epub")
	cover := filepath.Join(dir, "cover.jpg")
	for _, p := range []string{m4b, epub, cover} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	book := &models.Book{
		ForeignID: "B-SHAREDDIR", AuthorID: author.ID, Title: "Shared Book", SortTitle: "shared book",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeBoth,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	// The audiobook row is the folder — what importer.Scanner records via
	// SetFormatFilePath(destDir).
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatalf("AddBookFile(audiobook dir): %v", err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, epub); err != nil {
		t.Fatalf("AddBookFile(epub): %v", err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?format=audiobook", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(epub); err != nil {
		t.Fatalf("ebook inside the audiobook folder was destroyed — data loss (#2052): %v", err)
	}
	if _, err := os.Stat(m4b); !os.IsNotExist(err) {
		t.Errorf("audiobook file should be removed, stat err=%v", err)
	}
	// The ebook is still there, so its artwork is still wanted.
	if _, err := os.Stat(cover); err != nil {
		t.Errorf("cover should survive while a book file remains in the folder, stat err=%v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("folder should survive while it still holds the ebook, stat err=%v", err)
	}

	// The ebook row must still be registered, and it must still point at a
	// file that exists — the two halves that disagreed in the report.
	files, err := books.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Format != models.MediaTypeEbook || files[0].Path != epub {
		t.Errorf("expected the ebook row to survive alone, got %+v", files)
	}
}

// TestBookDeleteFile_AudiobookFolderRemovedWhenAloneInIt is the other half of
// #2052: scoping the delete must not turn a whole-folder audiobook delete into
// a partial one that strands the folder and its artwork.
func TestBookDeleteFile_AudiobookFolderRemovedWhenAloneInIt(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	dir := filepath.Join(t.TempDir(), "Test Author", "Audio Only")
	if err := os.MkdirAll(filepath.Join(dir, "Disc 1"), 0o750); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(dir, "cover.jpg"),
		filepath.Join(dir, "Audio Only.cue"),
		filepath.Join(dir, "Disc 1", "01.mp3"),
	} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	book := &models.Book{
		ForeignID: "B-AUDIOONLY", AuthorID: author.ID, Title: "Audio Only", SortTitle: "audio only",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeAudiobook,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatalf("AddBookFile(audiobook dir): %v", err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?format=audiobook", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("audiobook folder should be gone when nothing else was in it, stat err=%v", err)
	}
}

// TestBookDeleteFile_AudiobookFolderKeepsAnotherBooksFile is the #1368 guard
// applied to the directory branch. safeRemoveBookPath only ever checked the
// tracked path itself for other-book ownership, so a RemoveAll could take a
// different book's file that happened to live under the folder.
func TestBookDeleteFile_AudiobookFolderKeepsAnotherBooksFile(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	dir := filepath.Join(t.TempDir(), "Test Author", "Omnibus")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(dir, "Omnibus.m4b")
	theirs := filepath.Join(dir, "Book Two.m4b")
	for _, p := range []string{mine, theirs} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	other := &models.Book{
		ForeignID: "B-OTHER", AuthorID: author.ID, Title: "Book Two", SortTitle: "book two",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeAudiobook,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, other.ID, models.MediaTypeAudiobook, theirs); err != nil {
		t.Fatalf("AddBookFile(other): %v", err)
	}

	book := &models.Book{
		ForeignID: "B-OMNIBUS", AuthorID: author.ID, Title: "Omnibus", SortTitle: "omnibus",
		Status: models.BookStatusImported, Genres: []string{}, MediaType: models.MediaTypeAudiobook,
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatalf("AddBookFile(audiobook dir): %v", err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?format=audiobook", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(theirs); err != nil {
		t.Fatalf("another book's file under the folder was destroyed (#1368): %v", err)
	}
	// Two audio files in one folder may be two books, so the folder guard
	// (#4555) leaves this book's file too: a kept file is recoverable.
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("a folder holding two audio files is kept whole, stat err=%v", err)
	}
}

// TestListWanted returns only wanted-status books — the Wanted page query.
func TestListWanted(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	for _, b := range []*models.Book{
		{ForeignID: "B1", AuthorID: author.ID, Title: "W1", SortTitle: "w1", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "B2", AuthorID: author.ID, Title: "W2", SortTitle: "w2", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "B3", AuthorID: author.ID, Title: "I1", SortTitle: "i1", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
	} {
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	h.ListWanted(rec, httptest.NewRequest(http.MethodGet, "/api/v1/wanted", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var got []models.Book
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Errorf("expected 2 wanted, got %d", len(got))
	}
}

// TestEnrichAudiobook_RejectsEbook and _RejectsMissingASIN exercise the
// cheap guards before the audnex call — we never reach a real HTTP hop.
func TestEnrichAudiobook_RejectsEbook(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "wanted", MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/enrich", nil), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.EnrichAudiobook(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for ebook enrich, got %d", rec.Code)
	}
}

func TestEnrichAudiobook_RejectsMissingASIN(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "wanted", MediaType: models.MediaTypeAudiobook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	req := withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/enrich", nil), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.EnrichAudiobook(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for missing ASIN, got %d", rec.Code)
	}
}

// editingAudnexClient stands in for api.audnex.us. While it handles a request
// it runs edit, which commits a user edit to the book row between the
// handler's read and its write (#2926).
type editingAudnexClient struct {
	edit   func(call int)
	calls  int
	title  string
	author string
}

func (c *editingAudnexClient) GetBook(_ context.Context, asin string) (*audnex.Book, error) {
	c.calls++
	if c.edit != nil {
		c.edit(c.calls)
	}
	var authors []audnex.Person
	if c.author != "" {
		authors = []audnex.Person{{Name: c.author}}
	}
	return &audnex.Book{
		ASIN:             asin,
		Title:            c.title,
		Authors:          authors,
		Narrators:        []audnex.Person{{Name: "Audnex Narrator"}},
		RuntimeLengthMin: 600,
		Image:            "https://audnex.test/cover.jpg",
		Summary:          "Audnex summary.",
	}, nil
}

func enrichAudiobookFixture(t *testing.T, client *editingAudnexClient) (*BookHandler, *db.BookRepo, *models.Book, context.Context) {
	t.Helper()
	_, books, _, author, ctx := bookFixture(t)
	h := NewBookHandler(books, metadata.NewAggregator(nil).WithAudnexClient(client), nil, nil)
	book := &models.Book{
		ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, ASIN: "B000000001",
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	return h, books, book, ctx
}

func postEnrichAudiobook(h *BookHandler, id int64) *httptest.ResponseRecorder {
	idStr := strconv.FormatInt(id, 10)
	req := withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/book/"+idStr+"/enrich-audiobook", nil), "id", idStr)
	rec := httptest.NewRecorder()
	h.EnrichAudiobook(rec, req)
	return rec
}

// userEditBook applies an edit the way the book edit endpoint does: a fresh
// read and a full row write, which bumps updated_at.
func userEditBook(t *testing.T, ctx context.Context, books *db.BookRepo, id int64, mutate func(*models.Book)) {
	t.Helper()
	current, err := books.GetByID(ctx, id)
	if err != nil || current == nil {
		t.Errorf("load book for concurrent edit: %v", err)
		return
	}
	mutate(current)
	if err := books.Update(ctx, current); err != nil {
		t.Errorf("concurrent edit: %v", err)
	}
}

func TestEnrichAudiobook_PersistsAudnexFields(t *testing.T) {
	client := &editingAudnexClient{}
	h, books, book, ctx := enrichAudiobookFixture(t, client)

	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.Narrator != "Audnex Narrator" || stored.DurationSeconds != 36000 ||
		stored.ImageURL != "https://audnex.test/cover.jpg" || stored.Description != "Audnex summary." {
		t.Fatalf("audnex enrichment not persisted: %+v", stored)
	}
}

// TestEnrichAudiobook_RetriesAfterConcurrentEdit covers #2926: an edit
// committed during the Audnex call survives. The handler retries once from a
// fresh read, so the enrichment still lands on top of the edit.
func TestEnrichAudiobook_RetriesAfterConcurrentEdit(t *testing.T) {
	client := &editingAudnexClient{}
	h, books, book, ctx := enrichAudiobookFixture(t, client)
	client.edit = func(call int) {
		if call != 1 {
			return
		}
		userEditBook(t, ctx, books, book.ID, func(b *models.Book) {
			b.Monitored = false
			b.ImageURL = "https://example.test/user-cover.jpg"
		})
	}

	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after one retry, got %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.Monitored || stored.ImageURL != "https://example.test/user-cover.jpg" {
		t.Fatalf("concurrent edit overwritten by enrichment: monitored=%v image=%q", stored.Monitored, stored.ImageURL)
	}
	if stored.Narrator != "Audnex Narrator" || stored.DurationSeconds != 36000 {
		t.Fatalf("enrichment not applied on retry: narrator=%q duration=%d", stored.Narrator, stored.DurationSeconds)
	}
	var got models.Book
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	// The response carries the cover the way every book response does, as a
	// proxy URL (#3146).
	if got.Monitored || got.ImageURL != ProxyImageURL("https://example.test/user-cover.jpg") || got.Narrator != "Audnex Narrator" {
		t.Fatalf("response does not match the stored row: %+v", got)
	}
}

// TestEnrichAudiobook_MappedRetriesAfterConcurrentEdit covers the branch that
// maps the book onto the canonical work for its ASIN. That write needs the
// whole row, and it is guarded too (#2926).
func TestEnrichAudiobook_MappedRetriesAfterConcurrentEdit(t *testing.T) {
	client := &editingAudnexClient{title: "Iron Flame", author: "Rebecca Yarros"}
	_, books, authors, _, ctx := bookFixture(t)
	primary := &stubProvider{
		books:  []models.Book{{ForeignID: "OL-IRON", Title: "Iron Flame", EditionCount: 42, Author: &models.Author{Name: "Rebecca Yarros"}}},
		byISBN: &models.Book{ForeignID: "OL-IRON", Title: "Iron Flame", Description: "Canonical OpenLibrary description for Iron Flame.", Author: &models.Author{Name: "Rebecca Yarros"}},
	}
	h := NewBookHandler(books, metadata.NewAggregator(primary).WithAudnexClient(client), nil, nil).WithAuthors(authors)
	author := &models.Author{ForeignID: "OL-RY", Name: "Rebecca Yarros", SortName: "Yarros, Rebecca", MetadataProvider: "openlibrary", Monitored: true}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "abs:book:lib:iron", AuthorID: author.ID, Title: "Iron Flame (Unabridged)", SortTitle: "Iron Flame (Unabridged)",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, ASIN: "B0DBJBFHGT",
		Genres: []string{}, MetadataProvider: "audiobookshelf", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	client.edit = func(call int) {
		if call != 1 {
			return
		}
		userEditBook(t, ctx, books, book.ID, func(b *models.Book) { b.Monitored = false })
	}

	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 after one retry, got %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.ForeignID != "OL-IRON" || stored.Title != "Iron Flame" {
		t.Fatalf("ASIN metadata map not applied: foreignId=%q title=%q", stored.ForeignID, stored.Title)
	}
	if stored.Monitored {
		t.Fatal("concurrent unmonitor overwritten by the mapped enrichment write")
	}
	if stored.Narrator != "Audnex Narrator" {
		t.Fatalf("enrichment not applied: narrator=%q", stored.Narrator)
	}
}

// TestEnrichAudiobook_ConflictWhenEditsKeepLanding: when the row changes
// underneath both attempts the handler reports a conflict and writes nothing.
// Each edit sets a new ASIN, so the retry misses the Audnex cache and the
// fake server gets to edit again.
func TestEnrichAudiobook_ConflictWhenEditsKeepLanding(t *testing.T) {
	client := &editingAudnexClient{}
	h, books, book, ctx := enrichAudiobookFixture(t, client)
	client.edit = func(call int) {
		userEditBook(t, ctx, books, book.ID, func(b *models.Book) {
			b.Monitored = false
			b.Narrator = "User Narrator"
			b.ASIN = fmt.Sprintf("B00000000%d", call+1)
		})
	}

	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["reason"] != "changed" {
		t.Fatalf("409 body = %s, want reason \"changed\"", rec.Body.String())
	}
	if client.calls != 2 {
		t.Fatalf("audnex calls = %d, want 2 (one retry)", client.calls)
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.Monitored || stored.Narrator != "User Narrator" || stored.ASIN != "B000000003" || stored.DurationSeconds != 0 {
		t.Fatalf("concurrent edit overwritten by enrichment: %+v", stored)
	}
}

// bookFixtureWithSearcher is like bookFixture but wires a mock searcher.
func bookFixtureWithSearcher(t *testing.T, searcher BookSearcher) (*BookHandler, *db.BookRepo, *models.Author, context.Context) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	books := db.NewBookRepo(database)
	authors := db.NewAuthorRepo(database)
	history := db.NewHistoryRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL1A", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	return NewBookHandler(books, nil, history, searcher), books, author, ctx
}

// TestBookUpdate_FiresSearchOnTransitionToWanted verifies that updating a book
// from any non-wanted status to "wanted" immediately triggers an indexer
// search. The call happens in a goroutine so we use the channel-based mock.
func TestBookUpdate_FiresSearchOnTransitionToWanted(t *testing.T) {
	searcher := newMockBookSearcher()
	h, books, author, ctx := bookFixtureWithSearcher(t, searcher)

	book := &models.Book{
		ForeignID: "B99", AuthorID: author.ID, Title: "Transition Book", SortTitle: "transition book",
		Status: "imported", MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	body := bytes.NewBufferString(`{"status":"wanted"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	got := searcher.waitForCall(t, time.Second)
	if got.ID != book.ID {
		t.Errorf("searcher called with wrong book id: got %d, want %d", got.ID, book.ID)
	}
}

// TestBookUpdate_NoSearchWhenAlreadyWanted confirms that updating a field on a
// book that is already "wanted" does NOT fire a duplicate search.
func TestBookUpdate_NoSearchWhenAlreadyWanted(t *testing.T) {
	searcher := newMockBookSearcher()
	h, books, author, ctx := bookFixtureWithSearcher(t, searcher)

	book := &models.Book{
		ForeignID: "B88", AuthorID: author.ID, Title: "Already Wanted", SortTitle: "already wanted",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	// Patch the media type — status stays "wanted" throughout, so no new search.
	body := bytes.NewBufferString(`{"status":"wanted","mediaType":"audiobook"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	searcher.assertNoCall(t, 50*time.Millisecond)
}

// TestBookUpdate_MediaTypeChangeReevaluatesStatus covers #1148: promoting an
// imported audiobook-only book to media_type=both must flip it back to wanted
// (the ebook is now monitored but absent) and fire a search for the missing
// format — matching the bulk media-type path.
func TestBookUpdate_MediaTypeChangeReevaluatesStatus(t *testing.T) {
	searcher := newMockBookSearcher()
	h, books, author, ctx := bookFixtureWithSearcher(t, searcher)

	book := &models.Book{
		ForeignID: "B1148", AuthorID: author.ID, Title: "Dual", SortTitle: "dual",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	// Attach the audiobook so the book is fully imported as audiobook-only.
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, "/audiobooks/dual.m4b"); err != nil {
		t.Fatal(err)
	}
	if got, _ := books.GetByID(ctx, book.ID); got == nil || got.Status != models.BookStatusImported {
		t.Fatalf("precondition: expected imported audiobook, got %+v", got)
	}

	// Promote to dual-format; status must NOT be sent so the handler re-evaluates.
	body := bytes.NewBufferString(`{"mediaType":"both"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	got, err := books.GetByID(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != models.BookStatusWanted {
		t.Errorf("status should flip to wanted (ebook missing), got %q", got.Status)
	}
	if got.MediaType != models.MediaTypeBoth {
		t.Errorf("mediaType should be both, got %q", got.MediaType)
	}
	if call := searcher.waitForCall(t, time.Second); call.ID != book.ID {
		t.Errorf("searcher called with wrong book id: got %d, want %d", call.ID, book.ID)
	}
}

// TestBookUpdate_NoSearchWhenUnmonitored is the counterpart to
// TestBookUpdate_MediaTypeChangeReevaluatesStatus: the same transition on an
// unmonitored book must record the change without grabbing anything.
//
// This hook was gated only on the global autoGrab kill-switch, so widening a
// book to 'both' fired an immediate search regardless of Monitored — the one
// per-book control a user has for "track this, don't fetch it". The status
// must still flip: unmonitored suppresses the search, not the bookkeeping.
func TestBookUpdate_NoSearchWhenUnmonitored(t *testing.T) {
	searcher := newMockBookSearcher()
	h, books, author, ctx := bookFixtureWithSearcher(t, searcher)

	book := &models.Book{
		ForeignID: "B-UNMON", AuthorID: author.ID, Title: "Unmonitored Dual", SortTitle: "unmonitored dual",
		Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, "/audiobooks/unmon.m4b"); err != nil {
		t.Fatal(err)
	}
	if got, _ := books.GetByID(ctx, book.ID); got == nil || got.Status != models.BookStatusImported {
		t.Fatalf("precondition: expected imported audiobook, got %+v", got)
	}

	body := bytes.NewBufferString(`{"mediaType":"both"}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	got, err := books.GetByID(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != models.BookStatusWanted {
		t.Errorf("status should still flip to wanted (the ebook is missing), got %q", got.Status)
	}
	if got.MediaType != models.MediaTypeBoth {
		t.Errorf("mediaType should be both, got %q", got.MediaType)
	}
	searcher.assertNoCall(t, 100*time.Millisecond)
}

// TestBookUpdate_FiresSearchWhenMonitoredIsRestored pins the other direction:
// the Monitored gate must not swallow searches for books that are monitored.
// Without this, deleting the gate's condition entirely would still pass
// TestBookUpdate_NoSearchWhenUnmonitored's sibling assertions.
func TestBookUpdate_FiresSearchWhenMonitoredIsRestored(t *testing.T) {
	searcher := newMockBookSearcher()
	h, books, author, ctx := bookFixtureWithSearcher(t, searcher)

	book := &models.Book{
		ForeignID: "B-REMON", AuthorID: author.ID, Title: "Remonitored", SortTitle: "remonitored",
		Status: "imported", MediaType: models.MediaTypeEbook,
		Genres: []string{}, MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	// Monitor and flip to wanted in the same request: the gate reads the
	// post-patch value, so this must search.
	body := bytes.NewBufferString(`{"status":"wanted","monitored":true}`)
	req := withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+strconv.FormatInt(book.ID, 10), body), "id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Update(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	if call := searcher.waitForCall(t, time.Second); call.ID != book.ID {
		t.Errorf("searcher called with wrong book id: got %d, want %d", call.ID, book.ID)
	}
}

// staticRootLister is a RootLister stub that returns a fixed set of root
// folder paths without touching a database. Used by the path-containment
// tests so they don't have to wire a real RootFolderRepo.
type staticRootLister struct {
	paths []string
}

func (s staticRootLister) List(_ context.Context) ([]models.RootFolder, error) {
	out := make([]models.RootFolder, 0, len(s.paths))
	for i, p := range s.paths {
		out = append(out, models.RootFolder{ID: int64(i + 1), Path: p})
	}
	return out, nil
}

// TestBookDelete_PathContainment_RejectsOutsideRoots is the Wave 1 / Bundle B
// defence-in-depth guard: even with ?deleteFiles=true, a DB row whose
// file_path points outside every configured library root must not be
// followed onto disk. The DB row still goes away (the file is already
// orphaned from Bindery's perspective; preserving the row would just leave
// it permanently un-deletable through the UI) but the on-disk file is
// untouched.
func TestBookDelete_PathContainment_RejectsOutsideRoots(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	libA := t.TempDir()
	libB := t.TempDir()
	// Wire the handler with two library roots that do NOT contain the
	// book's file_path.
	h.WithRoots(NewLibraryRoots(staticRootLister{paths: []string{libA, libB}}))

	// Fixture file outside both roots. We use t.TempDir() so the test
	// cleanup deletes it if the production code regresses and removes it
	// here — better an orphan in the temp dir than a real /etc/passwd
	// touch in CI.
	outsideDir := t.TempDir()
	outsidePath := filepath.Join(outsideDir, "definitely-not-mine.epub")
	if err := os.WriteFile(outsidePath, []byte("untouchable"), 0o600); err != nil {
		t.Fatal(err)
	}

	book := &models.Book{
		ForeignID: "B-OUT", AuthorID: author.ID, Title: "Outside", SortTitle: "outside",
		Status: models.BookStatusImported, Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetFilePath(ctx, book.ID, outsidePath); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"?deleteFiles=true", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}

	// The on-disk file must survive.
	if _, err := os.Stat(outsidePath); err != nil {
		t.Errorf("file outside library roots must NOT be deleted: stat err=%v", err)
	}
	// The DB row must be gone.
	if got, _ := books.GetByID(ctx, book.ID); got != nil {
		t.Errorf("book row should be deleted even when on-disk delete is refused, got id=%d", got.ID)
	}
}

// TestBookDelete_PathContainment_AllowsInsideRoots confirms the positive
// case: when the file_path IS inside a configured root, the on-disk file
// is removed and the DB row goes away — the containment check must not
// regress the existing legitimate-delete path.
func TestBookDelete_PathContainment_AllowsInsideRoots(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	libA := t.TempDir()
	libB := t.TempDir()
	h.WithRoots(NewLibraryRoots(staticRootLister{paths: []string{libA, libB}}))

	// File legitimately under libA, mirroring the importer's
	// "<root>/<Author>/<Title>.epub" layout.
	authorDir := filepath.Join(libA, "Test Author")
	if err := os.MkdirAll(authorDir, 0o755); err != nil {
		t.Fatal(err)
	}
	insidePath := filepath.Join(authorDir, "book.epub")
	if err := os.WriteFile(insidePath, []byte("legit"), 0o600); err != nil {
		t.Fatal(err)
	}

	book := &models.Book{
		ForeignID: "B-IN", AuthorID: author.ID, Title: "Inside", SortTitle: "inside",
		Status: models.BookStatusImported, Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetFilePath(ctx, book.ID, insidePath); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"?deleteFiles=true", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(insidePath); !os.IsNotExist(err) {
		t.Errorf("file inside library root SHOULD be deleted, stat err=%v", err)
	}
	if got, _ := books.GetByID(ctx, book.ID); got != nil {
		t.Errorf("book row should be deleted, got id=%d", got.ID)
	}
}

// TestBookDeleteFile_PathContainment_RejectsOutsideRoots covers the
// "scrub-and-keep" flow (DeleteFile, not Delete): an outside-roots
// file_path must not get unlinked, but the book row must keep moving
// through its state transition (book_files row dropped, status flipped
// back to wanted) so the orphan path doesn't get stuck in the UI.
func TestBookDeleteFile_PathContainment_RejectsOutsideRoots(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	libA := t.TempDir()
	h.WithRoots(NewLibraryRoots(staticRootLister{paths: []string{libA}}))

	outsideDir := t.TempDir()
	outsidePath := filepath.Join(outsideDir, "outside.epub")
	if err := os.WriteFile(outsidePath, []byte("untouchable"), 0o600); err != nil {
		t.Fatal(err)
	}

	book := &models.Book{
		ForeignID: "B-DF-OUT", AuthorID: author.ID, Title: "DF Outside", SortTitle: "df out",
		Status: models.BookStatusImported, Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetFilePath(ctx, book.ID, outsidePath); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(
		httptest.NewRequest(http.MethodDelete, "/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// File survives.
	if _, err := os.Stat(outsidePath); err != nil {
		t.Errorf("file outside library roots must NOT be deleted: stat err=%v", err)
	}
	// Status flips, file_path is cleared — the orphan no longer shows up as
	// an imported file.
	got, _ := books.GetByID(ctx, book.ID)
	if got == nil {
		t.Fatal("book row should remain after DeleteFile")
	}
	if got.FilePath != "" {
		t.Errorf("file_path should be cleared after refused delete, got %q", got.FilePath)
	}
}

// TestBookHandler_StatusFlipSearchCancelsOnLifetimeCtx is the #846 guard for
// the search a status flip to wanted starts (#1844): it runs on the lifetime
// ctx, so shutdown cancels it. It drives the real Update path and fails if the
// spawn site goes back to context.Background(). A later WithLifetimeCtx(nil)
// must not clobber the installed ctx.
func TestBookHandler_StatusFlipSearchCancelsOnLifetimeCtx(t *testing.T) {
	searcher := newCtxCapturingSearcher()
	h, books, author, ctx := bookFixtureWithSearcher(t, searcher)
	lifetime, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.WithLifetimeCtx(lifetime)
	h.WithLifetimeCtx(nil) //nolint:staticcheck // SA1012 testing nil-tolerance contract

	book := &models.Book{
		ForeignID: "BLIFE", AuthorID: author.ID, Title: "Lifetime", SortTitle: "lifetime",
		Status: models.BookStatusSkipped, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(book.ID, 10)
	rec := httptest.NewRecorder()
	h.Update(rec, withURLParam(httptest.NewRequest(http.MethodPut, "/api/v1/book/"+id, bytes.NewBufferString(`{"status":"wanted"}`)), "id", id))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	searcher.waitCancelledBy(t, cancel)
}

// TestParseMonitoredParam covers the #1349 Books-list monitored filter. Only
// the two canonical values select a filter; anything else (absent, empty, or
// junk) means "all", so a malformed query string can never silently hide books.
func TestParseMonitoredParam(t *testing.T) {
	if got := parseMonitoredParam("true"); got == nil || !*got {
		t.Errorf(`parseMonitoredParam("true") = %v, want pointer to true`, got)
	}
	if got := parseMonitoredParam("false"); got == nil || *got {
		t.Errorf(`parseMonitoredParam("false") = %v, want pointer to false`, got)
	}
	for _, v := range []string{"", "all", "1", "0", "TRUE", "yes"} {
		if got := parseMonitoredParam(v); got != nil {
			t.Errorf("parseMonitoredParam(%q) = %v, want nil (no filter)", v, *got)
		}
	}
}

// TestBookDeleteFile_DeregisterByPath covers #1692: dropping ONE stale
// book_files row from a book that still has a valid file, with no on-disk
// delete.
//
// The reported case: re-filing books into a new ABS library appended a row for
// the new path without removing the old one, so ~130 books carried dead rows
// and their derived ebookFilePath surfaced a file that no longer existed. The
// format-scoped delete could not fix it — it runs the on-disk delete for every
// path of that format, which would have destroyed the valid new file — and a
// library scan skips any book that still resolves at least one path.
func TestBookDeleteFile_DeregisterByPath(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	dir := t.TempDir()
	stale := filepath.Join(dir, "Old Genre", "Book.epub")
	current := filepath.Join(dir, "New Genre", "Book.epub")
	if err := os.MkdirAll(filepath.Dir(current), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(current, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	book := &models.Book{
		ForeignID: "B-DEREG", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	// Both rows tracked, exactly as an ABS re-import leaves them.
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, stale); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, current); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path="+url.QueryEscape(stale), nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// The valid file must survive — this is the whole point of the mode.
	if _, err := os.Stat(current); err != nil {
		t.Errorf("the valid file must not be touched, stat err=%v", err)
	}
	files, err := books.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 {
		t.Fatalf("expected 1 remaining book_files row, got %d: %+v", len(files), files)
	}
	if files[0].Path != current {
		t.Errorf("remaining row = %q, want the current path %q", files[0].Path, current)
	}
	got, _ := books.GetByID(ctx, book.ID)
	if got.Status != "imported" {
		t.Errorf("book still owns a file, status should stay imported, got %q", got.Status)
	}
}

// TestBookDeleteFile_DeregisterUntrackedPath is the membership guard: a caller
// can only deregister a row that is actually tracked against this book, so the
// mode cannot be used to detach rows from a book the caller does not own.
func TestBookDeleteFile_DeregisterUntrackedPath(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	book := &models.Book{
		ForeignID: "B-UNTRACKED", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, filepath.Join(t.TempDir(), "Mine.epub")); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path=%2Fsomewhere%2FElse.epub", nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for an untracked path, got %d: %s", rec.Code, rec.Body.String())
	}
	files, _ := books.ListFiles(ctx, book.ID)
	if len(files) != 1 {
		t.Errorf("the book's own row must be untouched, got %d rows", len(files))
	}
}

// TestBookDeleteFile_DeregisterLastFileFlipsToWanted pins the aggregate-status
// refresh: deregistering the only remaining row leaves the book owning nothing,
// so it goes back to wanted even though nothing was deleted from disk.
func TestBookDeleteFile_DeregisterLastFileFlipsToWanted(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	path := filepath.Join(t.TempDir(), "Only.epub")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "B-LAST", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, path); err != nil {
		t.Fatal(err)
	}

	req := withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path="+url.QueryEscape(path), nil),
		"id", strconv.FormatInt(book.ID, 10))
	rec := httptest.NewRecorder()
	h.DeleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("deregister must never touch the filesystem, stat err=%v", err)
	}
	got, _ := books.GetByID(ctx, book.ID)
	if got.Status != models.BookStatusWanted {
		t.Errorf("status should flip to wanted with no files left, got %q", got.Status)
	}
}

// TestBookDeleteFile_DeregisterRecordsHistory pins that a deregister is
// distinguishable from a real delete in history. Both write the same event
// type, so the `deregistered` flag in the payload is the only thing telling an
// operator that nothing was removed from disk.
func TestBookDeleteFile_DeregisterRecordsHistory(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	books := db.NewBookRepo(database)
	authors := db.NewAuthorRepo(database)
	history := db.NewHistoryRepo(database)
	h := NewBookHandler(books, nil, history, nil)
	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL-HIST-A", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "Tracked.epub")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "B-HIST", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, path); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.DeleteFile(rec, withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path="+url.QueryEscape(path), nil),
		"id", strconv.FormatInt(book.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	events, err := history.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range events {
		if e.EventType == models.HistoryEventBookFileDeleted && strings.Contains(e.Data, `"deregistered":true`) {
			found = true
			if !strings.Contains(e.Data, path) {
				t.Errorf("history payload should name the path, got %q", e.Data)
			}
		}
	}
	if !found {
		t.Errorf("expected a deregistered-flagged history event, got %+v", events)
	}
}

// TestBookDeleteFile_DeregisterToleratesTrailingSlash covers the path
// normalisation: book_files stores cleaned paths, but an audiobook directory
// copied out of a JSON dump often arrives with a trailing separator.
func TestBookDeleteFile_DeregisterToleratesTrailingSlash(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)

	dir := filepath.Join(t.TempDir(), "Audiobook Folder")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "B-SLASH", AuthorID: author.ID, Title: "T", SortTitle: "t",
		Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, dir); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.DeleteFile(rec, withURLParam(httptest.NewRequest(http.MethodDelete,
		"/api/v1/book/"+strconv.FormatInt(book.ID, 10)+"/file?path="+url.QueryEscape(dir+"/"), nil),
		"id", strconv.FormatInt(book.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for a trailing-slash path, got %d: %s", rec.Code, rec.Body.String())
	}
	if files, _ := books.ListFiles(ctx, book.ID); len(files) != 0 {
		t.Errorf("row should be deregistered, got %+v", files)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("the directory must not be touched, stat err=%v", err)
	}
}

// TestEnrichAudiobook_MapKeepsLocks pins that the ASIN re-map that runs inside
// every Enrich keeps the book's field locks and the values they protect. The
// map is automatic, not a user's choice of a new record, so it has no business
// clearing locks; re-bind, which is that choice, still does.
func TestEnrichAudiobook_MapKeepsLocks(t *testing.T) {
	client := &editingAudnexClient{title: "Iron Flame", author: "Rebecca Yarros"}
	_, books, authors, _, ctx := bookFixture(t)
	mappedDate := time.Date(2023, 11, 7, 0, 0, 0, 0, time.UTC)
	primary := &stubProvider{
		books:  []models.Book{{ForeignID: "OL-IRON-L", Title: "Iron Flame", Description: "Canonical description.", Genres: []string{"Fantasy"}, Language: "eng", ReleaseDate: &mappedDate, EditionCount: 42, Author: &models.Author{Name: "Rebecca Yarros"}}},
		byISBN: &models.Book{ForeignID: "OL-IRON-L", Title: "Iron Flame", Description: "Canonical description.", Genres: []string{"Fantasy"}, Language: "eng", ReleaseDate: &mappedDate, Author: &models.Author{Name: "Rebecca Yarros"}},
	}
	h := NewBookHandler(books, metadata.NewAggregator(primary).WithAudnexClient(client), nil, nil).WithAuthors(authors)
	author := &models.Author{ForeignID: "OL-RY-L", Name: "Rebecca Yarros", SortName: "Yarros, Rebecca", MetadataProvider: "openlibrary", Monitored: true}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	myDate := time.Date(1999, 1, 2, 0, 0, 0, 0, time.UTC)
	book := &models.Book{
		ForeignID: "abs:book:lib:iron-l", AuthorID: author.ID, Title: "Iron Flame (My Title)", SortTitle: "Iron Flame (My Title)",
		Description: "My description.", Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, ASIN: "B0DBJBFHGT",
		Narrator: "My Narrator", Genres: []string{"My Genre"}, Language: "ita", ReleaseDate: &myDate, MetadataProvider: "audiobookshelf", Monitored: true,
		LockedFields: []string{models.BookFieldTitle, models.BookFieldDescription, models.BookFieldGenres, models.BookFieldLanguage, models.BookFieldReleaseDate, models.BookFieldNarrator},
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	rec := postEnrichAudiobook(h, book.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.ForeignID != "OL-IRON-L" {
		t.Fatalf("ASIN metadata map not applied: foreignId=%q", stored.ForeignID)
	}
	if stored.Title != "Iron Flame (My Title)" || stored.Description != "My description." {
		t.Fatalf("locked work fields replaced by the mapped record: title=%q description=%q", stored.Title, stored.Description)
	}
	if len(stored.Genres) != 1 || stored.Genres[0] != "My Genre" || stored.Language != "ita" || stored.ReleaseDate == nil || !stored.ReleaseDate.Equal(myDate) {
		t.Fatalf("locked genres/language/releaseDate replaced: genres=%v language=%q releaseDate=%v", stored.Genres, stored.Language, stored.ReleaseDate)
	}
	if stored.Narrator != "My Narrator" {
		t.Fatalf("locked narrator replaced: %q", stored.Narrator)
	}
	for _, f := range book.LockedFields {
		if !stored.IsFieldLocked(f) {
			t.Fatalf("map cleared lock %q: %v", f, stored.LockedFields)
		}
	}
}
