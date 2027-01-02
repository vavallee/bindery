package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/models"
)

// lookupRequest builds a GET request for the manual-import lookup endpoint,
// properly percent-encoding the path so directory names with spaces don't
// produce a malformed URL.
func lookupRequest(path string) *http.Request {
	u := "/api/v1/queue/manual-import/lookup?" + url.Values{"path": {path}}.Encode()
	return httptest.NewRequest(http.MethodGet, u, nil)
}

// stubManualImportScanner satisfies manualImportScanner for testing.
// ImportFromPath is a no-op because the handler calls it in a goroutine and
// the tests only verify the synchronous HTTP response.
type stubManualImportScanner struct {
	lookupResult     importer.LookupResult
	lookupErr        error
	lookupBatchCalls int

	// importMu guards the fields below: ImportFromPath is invoked in a goroutine
	// by the handler, so tests read these under the lock after a short wait.
	importMu    sync.Mutex
	importCalls int
	lastPath    string
	lastBookID  int64
	lastFiles   []string

	// markImportedIn, when set, makes ImportFromPath end the download imported,
	// as a real import that placed the file does. Without it the stub models an
	// import that did nothing, which Fix match treats as a refusal and undoes.
	markImportedIn *db.DownloadRepo
	markErr        error // first failed status step of markImportedIn, guarded by importMu

	// Fix Match destination preview (#2055).
	preview        importer.DestinationPreview
	previewErr     error
	previewCalls   int
	previewBookID  int64
	previewPath    string
	previewFormatH string
}

func (s *stubManualImportScanner) Lookup(_ context.Context, _ string) (importer.LookupResult, error) {
	return s.lookupResult, s.lookupErr
}

func (s *stubManualImportScanner) LookupBatchLayout(_ context.Context, _ string, paths []string) ([]importer.LookupResult, error) {
	s.lookupBatchCalls++
	if s.lookupErr != nil {
		return nil, s.lookupErr
	}
	out := make([]importer.LookupResult, len(paths))
	for i := range paths {
		out[i] = s.lookupResult
	}
	return out, nil
}

func (s *stubManualImportScanner) ImportFromPath(ctx context.Context, dl *models.Download, path, _ string) {
	if s.markImportedIn != nil {
		// The manual download starts completed, and UpdateStatus only allows
		// completed to importPending to importing to imported. A direct hop to
		// imported is refused, which left the download completed (#4851).
		for _, next := range []models.DownloadState{models.StateImportPending, models.StateImporting, models.StateImported} {
			if err := s.markImportedIn.UpdateStatus(ctx, dl.ID, next); err != nil {
				s.importMu.Lock()
				s.markErr = err
				s.importMu.Unlock()
				break
			}
		}
	}
	s.importMu.Lock()
	defer s.importMu.Unlock()
	s.importCalls++
	s.lastPath = path
	if dl.BookID != nil {
		s.lastBookID = *dl.BookID
	}
}

func (s *stubManualImportScanner) ImportUploadedEPUB(ctx context.Context, dl *models.Download, path string) bool {
	s.ImportFromPath(ctx, dl, path, models.MediaTypeEbook)
	return true
}

func (s *stubManualImportScanner) BookHasEbook(context.Context, *models.Book) bool { return false }

func (s *stubManualImportScanner) ImportFilesFromPath(_ context.Context, dl *models.Download, dir string, files []string, _ string) {
	s.importMu.Lock()
	defer s.importMu.Unlock()
	s.importCalls++
	s.lastPath = dir
	s.lastFiles = append([]string(nil), files...)
	if dl.BookID != nil {
		s.lastBookID = *dl.BookID
	}
}

func (s *stubManualImportScanner) PreviewImportDestination(_ context.Context, bookID int64, srcPath, formatHint string) (importer.DestinationPreview, error) {
	s.previewCalls++
	s.previewBookID = bookID
	s.previewPath = srcPath
	s.previewFormatH = formatHint
	return s.preview, s.previewErr
}

// RelinkFile records nothing: the correct-match-only path is exercised against
// the real importer in manual_import_owned_test.go.
func (s *stubManualImportScanner) RelinkFile(_ context.Context, _ int64, paths []string, formatHint string) (importer.RelinkResult, error) {
	return importer.RelinkResult{Path: paths[0], Format: formatHint}, nil
}

// FolderRelocationRefusal never refuses: the real check runs against the
// importer in manual_import_owned_test.go.
func (s *stubManualImportScanner) FolderRelocationRefusal(context.Context, int64, string, string, int64) (string, error) {
	return "", nil
}

// manualImportFixture spins up an in-memory DB and wires a ManualImportHandler.
func manualImportFixture(t *testing.T) (*ManualImportHandler, *stubManualImportScanner, *db.DownloadRepo, *db.BookRepo, context.Context) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	stub := &stubManualImportScanner{}
	return NewManualImportHandler(stub, downloads, books), stub, downloads, books, context.Background()
}

// seedBook inserts a minimal author + book and returns the book.
func seedBook(t *testing.T, authors *db.AuthorRepo, books *db.BookRepo, ctx context.Context) *models.Book {
	t.Helper()
	a := &models.Author{
		ForeignID: "mi-author-1", Name: "Test Author", SortName: "Author, Test",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authors.Create(ctx, a); err != nil {
		t.Fatalf("seed author: %v", err)
	}
	b := &models.Book{
		ForeignID: "mi-book-1", AuthorID: a.ID,
		Title: "Test Book", SortTitle: "test book",
		Status: "wanted", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, b); err != nil {
		t.Fatalf("seed book: %v", err)
	}
	return b
}

// ── Lookup handler ──────────────────────────────────────────────────────────

func TestManualImportLookup_EmptyPath(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	rec := httptest.NewRecorder()
	h.Lookup(rec, httptest.NewRequest(http.MethodGet, "/api/v1/queue/manual-import/lookup", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "path parameter required") {
		t.Errorf("body = %q, want 'path parameter required'", rec.Body.String())
	}
}

func TestManualImportLookup_RelativePath(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/queue/manual-import/lookup?path=relative/path/book.epub", nil)
	h.Lookup(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "path must be absolute") {
		t.Errorf("body = %q, want 'path must be absolute'", rec.Body.String())
	}
}

func TestManualImportLookup_PathNotAccessible(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/queue/manual-import/lookup?path=/does/not/exist/book.epub", nil)
	h.Lookup(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "path not accessible") {
		t.Errorf("body = %q, want 'path not accessible'", rec.Body.String())
	}
}

func TestManualImportLookup_ScannerError(t *testing.T) {
	t.Parallel()
	h, stub, _, _, _ := manualImportFixture(t)
	stub.lookupErr = errors.New("catalogue unavailable")

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "book.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/queue/manual-import/lookup?path="+epub, nil)
	h.Lookup(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "internal server error") {
		t.Errorf("body = %q, want generic server error", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "catalogue unavailable") {
		t.Errorf("body = %q, must not leak the internal error", rec.Body.String())
	}
}

func TestManualImportLookup_Success(t *testing.T) {
	t.Parallel()
	h, stub, _, _, _ := manualImportFixture(t)
	stub.lookupResult = importer.LookupResult{
		Match:          "confident",
		DetectedFormat: models.MediaTypeEbook,
		ParsedTitle:    "Test Book",
		ParsedAuthor:   "Test Author",
	}

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "Test.Book.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/queue/manual-import/lookup?path="+epub, nil)
	h.Lookup(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}

	var result importer.LookupResult
	if err := json.NewDecoder(rec.Body).Decode(&result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if result.Match != "confident" {
		t.Errorf("match = %q, want confident", result.Match)
	}
	if result.DetectedFormat != models.MediaTypeEbook {
		t.Errorf("detectedFormat = %q, want ebook", result.DetectedFormat)
	}
}

// ── Import handler ───────────────────────────────────────────────────────────

func TestManualImportImport_BadJSON(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewBufferString("not-json")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "invalid request body") {
		t.Errorf("body = %q, want 'invalid request body'", rec.Body.String())
	}
}

func TestManualImportImport_EmptyPath(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	body := bytes.NewBufferString(`{"path":"","bookId":1}`)
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "path is required") {
		t.Errorf("body = %q, want 'path is required'", rec.Body.String())
	}
}

func TestManualImportImport_RelativePath(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	body := bytes.NewBufferString(`{"path":"relative/book.epub","bookId":1}`)
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "path must be absolute") {
		t.Errorf("body = %q, want 'path must be absolute'", rec.Body.String())
	}
}

func TestManualImportImport_NoBookID(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	body := bytes.NewBufferString(`{"path":"/some/book.epub","bookId":0}`)
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "bookId is required") {
		t.Errorf("body = %q, want 'bookId is required'", rec.Body.String())
	}
}

func TestManualImportImport_InvalidFormat(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	body := bytes.NewBufferString(`{"path":"/some/book.epub","bookId":1,"format":"pdf"}`)
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "format must be") {
		t.Errorf("body = %q, want format error", rec.Body.String())
	}
}

func TestManualImportImport_PathNotAccessible(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	body := bytes.NewBufferString(`{"path":"/does/not/exist/book.epub","bookId":1}`)
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "path not accessible") {
		t.Errorf("body = %q, want 'path not accessible'", rec.Body.String())
	}
}

func TestManualImportImport_NotABookFile(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	tmp := t.TempDir()
	// .zip is not in bookExtensions; it must not be mistaken for a book file.
	zip := filepath.Join(tmp, "archive.zip")
	if err := os.WriteFile(zip, []byte("not a book"), 0o644); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"path": zip, "bookId": 1})
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "not a recognised book file") {
		t.Errorf("body = %q, want 'not a recognised book file'", rec.Body.String())
	}
}

func TestManualImportImport_BookNotFound(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "book.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"path": epub, "bookId": 9999})
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "book not found") {
		t.Errorf("body = %q, want 'book not found'", rec.Body.String())
	}
}

func TestManualImportImport_DownloadCreateFails(t *testing.T) {
	// Use two separate in-memory DBs so books.GetByID can succeed (bookDB stays
	// open) while downloads.Create fails (downloadsDB is closed before the
	// request). This isolates exactly the "failed to create import record" 500
	// path without inadvertently causing GetByID to fail first.
	bookDB, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bookDB.Close() })

	downloadsDB, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	// downloadsDB is closed manually below to make downloads.Create fail.

	authors := db.NewAuthorRepo(bookDB)
	books := db.NewBookRepo(bookDB)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	downloadsDB.Close()

	stub := &stubManualImportScanner{}
	h := NewManualImportHandler(stub, db.NewDownloadRepo(downloadsDB), books)

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "book.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"path": epub, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when downloads.Create fails; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "failed to create import record") {
		t.Errorf("body = %q, want 'failed to create import record'", rec.Body.String())
	}
}

// TestMatchDownload_ImportsRecordedPath is the #1589 core: an unmatched
// import-failed download that recorded where its files are is matched to a book
// and imported directly against it — book assigned, ImportFromPath invoked with
// the recorded path.
func TestMatchDownload_ImportsRecordedPath(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	stub := &stubManualImportScanner{}
	h := NewManualImportHandler(stub, downloads, books) // nil roots ⇒ containment allows

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "unmatched.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dl := &models.Download{
		GUID: "match-guid", Title: "Unmatched Release", NZBURL: "http://x/y.nzb",
		Status: models.StateImportFailed, Protocol: "usenet",
	}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	if err := downloads.SetImportPath(ctx, dl.ID, epub); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Imported bool `json:"imported"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Imported {
		t.Errorf("imported = false, want true (recorded path present)")
	}
	// Book assigned to the download.
	got, _ := downloads.GetByID(ctx, dl.ID)
	if got.BookID == nil || *got.BookID != book.ID {
		t.Errorf("download book = %v, want %d", got.BookID, book.ID)
	}
	// ImportFromPath invoked (async) with the recorded path and the assigned book.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stub.importMu.Lock()
		calls, path, bid := stub.importCalls, stub.lastPath, stub.lastBookID
		stub.importMu.Unlock()
		if calls > 0 {
			if path != epub {
				t.Errorf("import path = %q, want %q", path, epub)
			}
			if bid != book.ID {
				t.Errorf("import bookID = %d, want %d", bid, book.ID)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("ImportFromPath was not called within 2s")
}

// TestMatchDownload_RecoversBlockedDownload: a download terminally blocked after
// exhausting its retry budget ("stuck after three attempts") is still matchable —
// the gate accepts importBlocked and the recorded path imports directly (#1589).
func TestMatchDownload_RecoversBlockedDownload(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	stub := &stubManualImportScanner{}
	h := NewManualImportHandler(stub, downloads, books)

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "blocked.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dl := &models.Download{
		GUID: "match-blocked", Title: "Blocked Release", NZBURL: "http://x/y.nzb",
		Status: models.StateImportFailed, Protocol: "usenet",
	}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	if err := downloads.SetImportPath(ctx, dl.ID, epub); err != nil {
		t.Fatal(err)
	}
	// Move it to the terminal blocked state, as the scanner would after 3 retries.
	if _, err := database.ExecContext(ctx, "UPDATE downloads SET status=?, import_retry_count=3 WHERE id=?",
		models.StateImportBlocked, dl.ID); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Imported bool `json:"imported"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Imported {
		t.Errorf("imported = false, want true (recorded path present on a blocked download)")
	}
	got, _ := downloads.GetByID(ctx, dl.ID)
	if got.BookID == nil || *got.BookID != book.ID {
		t.Errorf("download book = %v, want %d", got.BookID, book.ID)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		stub.importMu.Lock()
		calls := stub.importCalls
		stub.importMu.Unlock()
		if calls > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("ImportFromPath was not called within 2s")
}

// TestMatchDownload_ClientFallbackResetsRetry: a download with no recorded path
// but an owning download client is assigned the book and its retry is reset so
// the next client poll re-derives the location and imports.
func TestMatchDownload_ClientFallbackResetsRetry(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	clients := db.NewDownloadClientRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	client := &models.DownloadClient{Name: "sab", Type: "sabnzbd", Host: "h", Port: 1, Enabled: true}
	if err := clients.Create(ctx, client); err != nil {
		t.Fatal(err)
	}

	stub := &stubManualImportScanner{}
	h := NewManualImportHandler(stub, downloads, books)

	dl := &models.Download{
		GUID: "match-client", Title: "Client Release", NZBURL: "http://x/y.nzb",
		Status: models.StateImportFailed, Protocol: "usenet", DownloadClientID: &client.ID,
	}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "UPDATE downloads SET import_retry_count=3, download_client_id=? WHERE id=?", client.ID, dl.ID); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
	got, _ := downloads.GetByID(ctx, dl.ID)
	if got.BookID == nil || *got.BookID != book.ID {
		t.Errorf("download book = %v, want %d", got.BookID, book.ID)
	}
	if got.ImportRetryCount != 0 {
		t.Errorf("retry count = %d, want 0 (reset for re-poll)", got.ImportRetryCount)
	}
}

// TestMatchDownload_NoPathNoClientReportsUnlocated: with neither a recorded path
// nor an owning client there are no files to import and nothing to re-poll — the
// book is still assigned, but the response reports located=false so the UI can
// tell the user honestly instead of promising a retry that never fires (#1589).
func TestMatchDownload_NoPathNoClientReportsUnlocated(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)
	dl := &models.Download{
		GUID: "match-orphan", Title: "No Files", NZBURL: "http://x/y.nzb",
		Status: models.StateImportFailed, Protocol: "usenet",
	}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Imported    bool `json:"imported"`
		RetryQueued bool `json:"retryQueued"`
		Located     bool `json:"located"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.Imported || resp.RetryQueued || resp.Located {
		t.Errorf("resp = %+v, want all false (nothing to import, nothing to re-poll)", resp)
	}
	// Book is still assigned so the queue shows it as matched.
	got, _ := downloads.GetByID(ctx, dl.ID)
	if got.BookID == nil || *got.BookID != book.ID {
		t.Errorf("download book = %v, want %d", got.BookID, book.ID)
	}
}

// TestMatchDownload_RejectsNonImportFailed guards against matching a book onto a
// download that isn't in the importFailed state.
func TestMatchDownload_RejectsNonImportFailed(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)
	dl := &models.Download{
		GUID: "match-completed", Title: "Done", NZBURL: "http://x/y.nzb",
		Status: models.StateCompleted, Protocol: "usenet",
	}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestMatchDownload_BadJSON(t *testing.T) {
	h, _, _, _, _ := manualImportFixture(t)
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewBufferString("not-json")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestMatchDownload_MissingIDs(t *testing.T) {
	h, _, _, _, _ := manualImportFixture(t)
	for _, body := range []string{`{}`, `{"downloadId":1}`, `{"bookId":1}`} {
		rec := httptest.NewRecorder()
		h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewBufferString(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, rec.Code)
		}
	}
}

func TestMatchDownload_DownloadNotFound(t *testing.T) {
	h, _, _, _, _ := manualImportFixture(t)
	body, _ := json.Marshal(map[string]any{"downloadId": 999, "bookId": 1})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestMatchDownload_BookNotFound(t *testing.T) {
	h, _, downloads, _, ctx := manualImportFixture(t)
	dl := &models.Download{GUID: "match-nobook", Title: "t", NZBURL: "x", Status: models.StateImportFailed, Protocol: "usenet"}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": 9999})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (book not found)", rec.Code)
	}
}

// TestMatchDownload_RecordedPathMissingFallsBack: import_path is set but the
// file no longer exists on disk, so the direct-import branch is skipped and the
// handler falls through — here with no client, so it reports located=false.
func TestMatchDownload_RecordedPathMissingFallsBack(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)
	dl := &models.Download{GUID: "match-gonepath", Title: "t", NZBURL: "x", Status: models.StateImportFailed, Protocol: "usenet"}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	if err := downloads.SetImportPath(ctx, dl.ID, filepath.Join(t.TempDir(), "vanished.epub")); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
	var resp struct{ Imported, Located bool }
	_ = json.NewDecoder(rec.Body).Decode(&resp)
	if resp.Imported || resp.Located {
		t.Errorf("resp = %+v, want imported=false located=false (recorded file gone, no client)", resp)
	}
}

// TestMatchDownload_LoadError forces the initial GetByID to fail by closing the
// database, exercising the writeServerError branch.
func TestMatchDownload_LoadError(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)
	database.Close() // subsequent queries error

	body, _ := json.Marshal(map[string]any{"downloadId": 1, "bookId": 1})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 on DB error", rec.Code)
	}
}

// TestMatchDownload_SetBookError forces the SetBookID write to fail (read-only
// DB) after the reads succeed, exercising that writeServerError branch.
func TestMatchDownload_SetBookError(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	database.SetMaxOpenConns(1) // one conn so the query_only pragma sticks

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)
	dl := &models.Download{GUID: "match-roerr", Title: "t", NZBURL: "x", Status: models.StateImportFailed, Protocol: "usenet"}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	// Reads still succeed; the next UPDATE (SetBookID) fails.
	if _, err := database.ExecContext(ctx, "PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}

	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)
	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when SetBookID fails; body = %s", rec.Code, rec.Body.String())
	}
}

// TestMatchDownload_RetryResetError reaches the client fallback (no recorded
// path, has a client) and forces ResetImportRetry to fail via a trigger that
// aborts only import_retry_count updates — so SetBookID still succeeds but the
// retry reset errors, exercising that writeServerError branch.
func TestMatchDownload_RetryResetError(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	database.SetMaxOpenConns(1)

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	clients := db.NewDownloadClientRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)
	client := &models.DownloadClient{Name: "sab", Type: "sabnzbd", Host: "h", Port: 1, Enabled: true}
	if err := clients.Create(ctx, client); err != nil {
		t.Fatal(err)
	}
	dl := &models.Download{GUID: "match-reseterr", Title: "t", NZBURL: "x", Status: models.StateImportFailed, Protocol: "usenet", DownloadClientID: &client.ID}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, "UPDATE downloads SET download_client_id=? WHERE id=?", client.ID, dl.ID); err != nil {
		t.Fatal(err)
	}
	// Fires only when import_retry_count is updated: SetBookID (book_id) passes,
	// ResetImportRetry (import_retry_count) aborts.
	if _, err := database.ExecContext(ctx,
		"CREATE TRIGGER fail_retry_reset BEFORE UPDATE OF import_retry_count ON downloads BEGIN SELECT RAISE(ABORT, 'boom'); END;"); err != nil {
		t.Fatal(err)
	}

	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)
	body, _ := json.Marshal(map[string]any{"downloadId": dl.ID, "bookId": book.ID})
	rec := httptest.NewRecorder()
	h.MatchDownload(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/match", bytes.NewReader(body)))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 when ResetImportRetry fails; body = %s", rec.Code, rec.Body.String())
	}
	// SetBookID still applied before the failing reset.
	got, _ := downloads.GetByID(ctx, dl.ID)
	if got.BookID == nil || *got.BookID != book.ID {
		t.Errorf("book = %v, want %d assigned before the reset error", got.BookID, book.ID)
	}
}

func TestManualImportImport_Success(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	stub := &stubManualImportScanner{}
	h := NewManualImportHandler(stub, downloads, books)

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "test.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]any{
		"path":   epub,
		"bookId": book.ID,
		"format": models.MediaTypeEbook,
	})
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}

	var dl models.Download
	if err := json.NewDecoder(rec.Body).Decode(&dl); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if dl.ID == 0 {
		t.Error("expected response to contain a non-zero download ID")
	}
	if !strings.HasPrefix(dl.GUID, "manual-") {
		t.Errorf("GUID = %q, want 'manual-...' prefix", dl.GUID)
	}
	if dl.Title != book.Title {
		t.Errorf("Title = %q, want %q", dl.Title, book.Title)
	}
	if dl.Status != models.StateCompleted {
		t.Errorf("Status = %q, want %q", dl.Status, models.StateCompleted)
	}
	if dl.BookID == nil || *dl.BookID != book.ID {
		t.Errorf("BookID = %v, want %d", dl.BookID, book.ID)
	}
}

// TestManualImportImport_DirectoryPath verifies that a directory (audiobook
// folder) is accepted without triggering the "not a recognised book file" guard.
func TestManualImportImport_DirectoryPath(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	stub := &stubManualImportScanner{}
	h := NewManualImportHandler(stub, downloads, books)

	dir := t.TempDir() // use a real directory as the "audiobook folder"

	body, _ := json.Marshal(map[string]any{
		"path":   dir,
		"bookId": book.ID,
		"format": models.MediaTypeAudiobook,
	})
	rec := httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
}

// ── Path containment checks ─────────────────────────────────────────────────
//
// These tests exercise isAllowedPath only. The containment check fires before
// any repo call, so no database is needed — handlers are constructed with nil
// repos to avoid the migration overhead under -race.

// makeBookPath creates a path that looks like a supported ebook or audiobook.
// For audiobooks it creates a real directory (the import handler accepts dirs
// for multi-part audiobooks).
func makeBookPath(t *testing.T, dir, name string, isDir bool) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if isDir {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// containmentHandler returns a ManualImportHandler with the given allowed
// roots but no backing database — safe for tests that only reach roots.Contains.
func containmentHandler(roots ...string) *ManualImportHandler {
	return NewManualImportHandler(&stubManualImportScanner{}, nil, nil).
		WithRoots(NewLibraryRoots(nil, roots...))
}

// TestManualImportLookup_PathOutsideAllowedRoots verifies that Lookup returns
// 403 for any path (ebook file, audiobook file, audiobook directory) that falls
// outside the configured allowed roots.
func TestManualImportLookup_PathOutsideAllowedRoots(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, file string
		isDir      bool
	}{
		{"ebook file", "book.epub", false},
		{"audiobook file", "narration.m4b", false},
		{"audiobook directory", "Audiobook Title", true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := containmentHandler(t.TempDir()) // allowed root is a different dir

			outside := t.TempDir()
			p := makeBookPath(t, outside, tc.file, tc.isDir)

			rec := httptest.NewRecorder()
			h.Lookup(rec, lookupRequest(p))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "outside the configured library roots") {
				t.Errorf("body = %q, want containment error", rec.Body.String())
			}
		})
	}
}

// TestManualImportLookup_PathInsideAllowedRoots verifies that Lookup accepts
// paths under the ebook root (cfg.LibraryDir) and the audiobook root
// (cfg.AudiobookDir) — two separate roots, mirroring production wiring.
func TestManualImportLookup_PathInsideAllowedRoots(t *testing.T) {
	t.Parallel()

	ebookRoot := t.TempDir()
	audiobookRoot := t.TempDir()
	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, nil, nil).WithRoots(NewLibraryRoots(nil, ebookRoot, audiobookRoot))

	cases := []struct {
		name, file string
		root       string
		isDir      bool
	}{
		{"ebook file in ebook root", "book.epub", ebookRoot, false},
		{"audiobook file in audiobook root", "narration.m4b", audiobookRoot, false},
		{"audiobook directory in audiobook root", "Audiobook Title", audiobookRoot, true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := makeBookPath(t, tc.root, tc.file, tc.isDir)

			rec := httptest.NewRecorder()
			h.Lookup(rec, lookupRequest(p))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestManualImport_SymlinkEscapeRejected is the regression test for the
// arbitrary-file-read/move defect: a symlink that physically lives inside the
// allowed root but points at a file OUTSIDE it must be rejected by both
// endpoints, not silently followed.
func TestManualImport_SymlinkEscapeRejected(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.epub")
	if err := os.WriteFile(secret, []byte("top secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "innocent.epub")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	h := containmentHandler(root)

	// Lookup must refuse to follow the escaping symlink.
	rec := httptest.NewRecorder()
	h.Lookup(rec, lookupRequest(link))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Lookup status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "outside the configured library roots") {
		t.Errorf("Lookup body = %q, want containment error", rec.Body.String())
	}

	// Import must refuse it too (403 fires before any repo call).
	body, _ := json.Marshal(map[string]any{"path": link, "bookId": 1})
	rec = httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Import status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "outside the configured library roots") {
		t.Errorf("Import body = %q, want containment error", rec.Body.String())
	}
}

// TestManualImportImport_PathOutsideAllowedRoots verifies that Import returns
// 403 for ebook and audiobook paths that fall outside the allowed roots.
// The 403 fires before any repo call so no database is needed.
func TestManualImportImport_PathOutsideAllowedRoots(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, file string
		isDir      bool
	}{
		{"ebook file", "secret.epub", false},
		{"audiobook file", "secret.m4b", false},
		{"audiobook directory", "Secret Audiobook", true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := containmentHandler(t.TempDir())

			outside := t.TempDir()
			p := makeBookPath(t, outside, tc.file, tc.isDir)

			body, _ := json.Marshal(map[string]any{"path": p, "bookId": 1})
			rec := httptest.NewRecorder()
			h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), "outside the configured library roots") {
				t.Errorf("body = %q, want containment error", rec.Body.String())
			}
		})
	}
}

// ── Scan handler ────────────────────────────────────────────────────────────

func scanRequest(path string) *http.Request {
	u := "/api/v1/queue/manual-import/scan?" + url.Values{"path": {path}}.Encode()
	return httptest.NewRequest(http.MethodGet, u, nil)
}

func browseFoldersRequest(path string) *http.Request {
	u := "/api/v1/queue/manual-import/folders"
	if path != "" {
		u += "?" + url.Values{"path": {path}}.Encode()
	}
	return httptest.NewRequest(http.MethodGet, u, nil)
}

func TestManualImportBrowseFolders_ListsOnlyContainedDirectories(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	root := resolvedTempDir(t)
	otherRoot := resolvedTempDir(t)
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "book.epub"))
	outside := resolvedTempDir(t)
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	h.WithRoots(NewLibraryRoots(nil, root, otherRoot))

	rec := httptest.NewRecorder()
	h.BrowseFolders(rec, browseFoldersRequest(""))
	if rec.Code != http.StatusOK {
		t.Fatalf("root list status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var roots ImportFolderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &roots); err != nil {
		t.Fatal(err)
	}
	wantRoots := []string{otherRoot, root}
	slices.Sort(wantRoots)
	if got, want := roots.Directories, wantRoots; !slices.Equal(got, want) {
		t.Errorf("root directories = %v, want %v", got, want)
	}

	rec = httptest.NewRecorder()
	h.BrowseFolders(rec, browseFoldersRequest(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("child list status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var children ImportFolderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &children); err != nil {
		t.Fatal(err)
	}
	if children.Path != root || children.Parent != "" {
		t.Errorf("response path/parent = %q/%q, want %q/empty", children.Path, children.Parent, root)
	}
	if got, want := children.Directories, []string{inside}; !slices.Equal(got, want) {
		t.Errorf("child directories = %v, want %v", got, want)
	}
}

func TestManualImportBrowseFolders_RejectsOutsideAndReportsParent(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	root := resolvedTempDir(t)
	nested := filepath.Join(root, "one", "two")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	h.WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.BrowseFolders(rec, browseFoldersRequest(nested))
	if rec.Code != http.StatusOK {
		t.Fatalf("nested list status = %d; body = %s", rec.Code, rec.Body.String())
	}
	var response ImportFolderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Parent != filepath.Join(root, "one") {
		t.Errorf("parent = %q, want %q", response.Parent, filepath.Join(root, "one"))
	}

	rec = httptest.NewRecorder()
	h.BrowseFolders(rec, browseFoldersRequest(resolvedTempDir(t)))
	if rec.Code != http.StatusForbidden {
		t.Errorf("outside status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
}

// resolvedTempDir returns t.TempDir() with symlinks resolved. Scan reports
// paths under the symlink-resolved folder, and on macOS t.TempDir() sits under
// /var, a symlink to /private/var, so expectations built from the raw temp dir
// never match (#2868).
func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeTestFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestManualImportScan_EnumeratesBookUnits(t *testing.T) {
	t.Parallel()
	h, stub, _, _, _ := manualImportFixture(t)
	stub.lookupResult = importer.LookupResult{Match: "none", ParsedTitle: "x"}

	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "Book One.epub"))            // book file -> unit
	writeTestFile(t, filepath.Join(root, "Book Two.mobi"))            // book file -> unit
	writeTestFile(t, filepath.Join(root, "cover.jpg"))                // non-book -> skipped
	writeTestFile(t, filepath.Join(root, "Author - Title", "ab.m4b")) // subdir w/ book -> unit
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err) // subdir w/o book -> skipped
	}

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 3 {
		t.Fatalf("items = %d, want 3 (2 book files + 1 book subdir); got %+v", len(resp.Items), resp.Items)
	}
	if resp.Truncated {
		t.Error("unexpected truncation for a small folder")
	}
	// Regression guard for #1473: however many units a scan enumerates, it must
	// load the catalogue exactly once (a single batch lookup) rather than once
	// per item, which is the N+1 that stalled large scans past WriteTimeout.
	if stub.lookupBatchCalls != 1 {
		t.Errorf("LookupBatch called %d times, want exactly 1 for the whole scan", stub.lookupBatchCalls)
	}
}

func TestFileMatchesTracked_EdgeCases(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	trackedPath := filepath.Join(root, "tracked.epub")
	otherPath := filepath.Join(root, "other.epub")
	writeTestFile(t, trackedPath)
	writeTestFile(t, otherPath)
	trackedInfo, err := os.Stat(trackedPath)
	if err != nil {
		t.Fatal(err)
	}

	if !fileMatchesTracked(trackedPath, []os.FileInfo{trackedInfo}) {
		t.Fatal("tracked path should match its own file identity")
	}
	if fileMatchesTracked(otherPath, []os.FileInfo{trackedInfo}) {
		t.Fatal("different file should not match tracked identity")
	}
	if fileMatchesTracked(filepath.Join(root, "missing.epub"), []os.FileInfo{trackedInfo}) {
		t.Fatal("missing path should not match")
	}
}

func TestDirectoryMatchesTracked_WalkError(t *testing.T) {
	t.Parallel()
	if directoryMatchesTracked(filepath.Join(t.TempDir(), "missing"), nil, nil) {
		t.Fatal("unreadable or missing directory should not be considered tracked")
	}
}

func TestBookHasImportedFormat_EdgeCases(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	present := filepath.Join(root, "book.epub")
	missing := filepath.Join(root, "missing.epub")
	writeTestFile(t, present)
	book := &models.Book{ID: 1}

	if bookHasImportedFormat(nil, models.MediaTypeEbook, "", nil) {
		t.Fatal("nil book should not report an imported format")
	}
	if bookHasImportedFormat(book, models.MediaTypeEbook, "", []models.BookFile{{Format: models.MediaTypeAudiobook, Path: present}}) {
		t.Fatal("different format should not count")
	}
	if bookHasImportedFormat(book, models.MediaTypeEbook, "", []models.BookFile{{Format: models.MediaTypeEbook, Path: missing}}) {
		t.Fatal("missing file should not count as imported")
	}
	if !bookHasImportedFormat(book, models.MediaTypeEbook, "", []models.BookFile{{Format: models.MediaTypeEbook, Path: present}}) {
		t.Fatal("present file should count as imported")
	}
	// Ebooks compare by extension (#1357): an AZW3 is another format of a
	// book that has an EPUB, a second EPUB is not.
	if bookHasImportedFormat(book, models.MediaTypeEbook, "/in/book.azw3", []models.BookFile{{Format: models.MediaTypeEbook, Path: present}}) {
		t.Fatal("an ebook in another extension should not count as imported")
	}
	if !bookHasImportedFormat(book, models.MediaTypeEbook, "/in/copy.EPUB", []models.BookFile{{Format: models.MediaTypeEbook, Path: present}}) {
		t.Fatal("an ebook with the tracked file's extension should count as imported")
	}
}

func TestDirectoryMatchesTracked(t *testing.T) {
	root := t.TempDir()
	trackedPath := filepath.Join(root, "tracked.epub")
	otherTrackedPath := filepath.Join(root, "tracked.mobi")
	if err := os.WriteFile(trackedPath, []byte("epub"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherTrackedPath, []byte("mobi"), 0o600); err != nil {
		t.Fatal(err)
	}

	tracked := map[string]struct{}{
		filepath.Clean(trackedPath):      {},
		filepath.Clean(otherTrackedPath): {},
	}
	trackedFiles := []os.FileInfo{}
	for _, path := range []string{trackedPath, otherTrackedPath} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		trackedFiles = append(trackedFiles, info)
	}

	if !directoryMatchesTracked(root, tracked, trackedFiles) {
		t.Fatal("fully tracked directory should be skipped")
	}

	untrackedPath := filepath.Join(root, "new.epub")
	if err := os.WriteFile(untrackedPath, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if directoryMatchesTracked(root, tracked, trackedFiles) {
		t.Fatal("directory with an untracked importable file should remain eligible")
	}
}

func TestManualImportScan_SkipsAlreadyTrackedFiles(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books)

	trackedBook := seedBook(t, authors, books, ctx)
	root := resolvedTempDir(t)
	tracked := filepath.Join(root, "already-imported.epub")
	newFile := filepath.Join(root, "new-book.epub")
	writeTestFile(t, tracked)
	writeTestFile(t, newFile)
	canonical := filepath.Join(root, "canonical", "already-imported.epub")
	if err := os.MkdirAll(filepath.Dir(canonical), 0o755); err != nil {
		t.Fatalf("mkdir canonical path: %v", err)
	}
	if err := os.Link(tracked, canonical); err != nil {
		t.Fatalf("hard-link tracked file: %v", err)
	}
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, canonical); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	h.WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Path != newFile {
		t.Fatalf("items = %+v, want only the new file %q", resp.Items, newFile)
	}
	if stub.lookupBatchCalls != 1 {
		t.Fatalf("LookupBatch called %d times, want 1", stub.lookupBatchCalls)
	}
}

func TestManualImportScan_SkipsCopiedSourceForTrackedBook(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := t.TempDir()
	source := filepath.Join(root, "Department Q", "7. A Department Q Novel - Caroline Waight, Jussi Adler-Olsen (2024).epub")
	canonical := filepath.Join(root, "library", "Department Q.epub")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(canonical), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, source)
	writeTestFile(t, canonical)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, canonical); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{
		Match: "confident", Book: trackedBook, DetectedFormat: models.MediaTypeEbook,
	}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("items = %+v, want copied source skipped because the matched format is already tracked", resp.Items)
	}
}

// scanRequestIncludeImported builds a GET request for the manual-import scan
// endpoint with includeImported=true, so already-tracked units are surfaced
// (labelled) instead of excluded (#2480).
func scanRequestIncludeImported(path string) *http.Request {
	u := "/api/v1/queue/manual-import/scan?" + url.Values{"path": {path}, "includeImported": {"true"}}.Encode()
	return httptest.NewRequest(http.MethodGet, u, nil)
}

// TestManualImportScan_LargeTrackedRegionDoesNotStarveTheCap is the exact
// repro from the #2480 review: enumerateImportUnits' 1000-unit cap trips
// entirely within an already-tracked region (walk order is alphabetical, and
// the tracked files sort first), so filtering the CAPPED result — rather than
// filtering during the walk itself — comes back empty with truncated=true
// even though untracked files exist further down the tree. The fix folds the
// tracked check into the walk so the cap counts only surfaced units.
func TestManualImportScan_LargeTrackedRegionDoesNotStarveTheCap(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books)
	root := resolvedTempDir(t)

	const trackedCount = maxScanEntries + 5
	for i := 0; i < trackedCount; i++ {
		// "a"-prefixed names sort before the "z"-prefixed new files below, so
		// the pre-fix walk order hits the cap entirely within the tracked
		// region before ever reaching a new file.
		p := filepath.Join(root, fmt.Sprintf("a-tracked-%04d.epub", i))
		writeTestFile(t, p)
		if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, p); err != nil {
			t.Fatalf("track file %d: %v", i, err)
		}
	}
	const newCount = 5
	newPaths := make([]string, 0, newCount)
	for i := 0; i < newCount; i++ {
		p := filepath.Join(root, fmt.Sprintf("z-new-%d.epub", i))
		writeTestFile(t, p)
		newPaths = append(newPaths, p)
	}
	h.WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Truncated {
		t.Error("truncated = true, want false: every unit was either tracked or one of the returned new files")
	}
	if len(resp.Items) != newCount {
		t.Fatalf("items = %d, want exactly the %d new files; got %+v", len(resp.Items), newCount, resp.Items)
	}
	got := map[string]bool{}
	for _, it := range resp.Items {
		got[it.Path] = true
		if it.AlreadyImported {
			t.Errorf("new file %q should not be labelled AlreadyImported", it.Path)
		}
	}
	for _, p := range newPaths {
		if !got[p] {
			t.Errorf("missing expected new file %q in response", p)
		}
	}
}

// TestManualImportScan_RefillsAcrossRoundsWhenFormatFilterEmptiesAPage covers
// the second, post-lookup already-imported filter (bookHasImportedFormat):
// when it empties an entire round, Scan re-walks for more rather than
// returning a short page while truncated is still true (#2480).
func TestManualImportScan_RefillsAcrossRoundsWhenFormatFilterEmptiesAPage(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := t.TempDir()
	canonical := filepath.Join(root, "library", "canonical.epub")
	writeTestFile(t, canonical)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, canonical); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}

	// Every one of these confidently matches trackedBook, which already has an
	// ebook file (canonical, above) — so the format filter drops every single
	// one. One more than maxScanRounds full rounds' worth, so even the last
	// round hits its own cap (roundTruncated stays true) instead of
	// exhausting the tree — otherwise the walk would legitimately finish and
	// correctly report truncated=false.
	const copyCount = maxScanEntries*maxScanRounds + 1
	for i := 0; i < copyCount; i++ {
		writeTestFile(t, filepath.Join(root, "copies", fmt.Sprintf("copy-%04d.epub", i)))
	}
	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{
		Match: "confident", Book: trackedBook, DetectedFormat: models.MediaTypeEbook,
	}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("items = %+v, want none: every copy matches an already-imported format", resp.Items)
	}
	if !resp.Truncated {
		t.Error("truncated = false, want true: more copies exist beyond the round budget")
	}
	// The round budget bounds cost: exactly maxScanRounds batch lookups, not
	// one massive or unbounded walk.
	if stub.lookupBatchCalls != maxScanRounds {
		t.Errorf("LookupBatch called %d times, want exactly maxScanRounds=%d", stub.lookupBatchCalls, maxScanRounds)
	}
}

// TestManualImportScan_ShowsAnotherEbookFormatOfAnImportedBook: a book that
// already has an EPUB is not "already imported" for an AZW3 of it (#1357).
// The importer adds the AZW3 next to the EPUB, so the scan must offer it. A
// second EPUB is still hidden, as the importer would only count it as the
// file it already has.
func TestManualImportScan_ShowsAnotherEbookFormatOfAnImportedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := resolvedTempDir(t)
	canonical := filepath.Join(root, "library", "canonical.epub")
	writeTestFile(t, canonical)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, canonical); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	otherFormat := filepath.Join(root, "incoming", "book.azw3")
	sameFormat := filepath.Join(root, "incoming", "copy.epub")
	writeTestFile(t, otherFormat)
	writeTestFile(t, sameFormat)

	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{
		Match: "confident", Book: trackedBook, DetectedFormat: models.MediaTypeEbook,
	}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(filepath.Join(root, "incoming")))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 1 || resp.Items[0].Path != otherFormat {
		t.Fatalf("items = %+v, want only %s (another format of an imported book)", resp.Items, otherFormat)
	}
}

// TestManualImportScan_IncludeImportedSurfacesTrackedUnits verifies
// includeImported=true disables both already-imported filters and labels the
// surfaced units instead of dropping them (#2480), so a corrupt already-
// imported file or one needing a relink can still be found.
func TestManualImportScan_IncludeImportedSurfacesTrackedUnits(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := resolvedTempDir(t)

	// Exact-path tracked file (filter 1).
	trackedPath := filepath.Join(root, "already-imported.epub")
	writeTestFile(t, trackedPath)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, trackedPath); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	// A genuinely new file, for contrast.
	newPath := filepath.Join(root, "new-book.epub")
	writeTestFile(t, newPath)

	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequestIncludeImported(root))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("items = %+v, want both the tracked and the new file surfaced", resp.Items)
	}
	byPath := map[string]ScanItem{}
	for _, it := range resp.Items {
		byPath[it.Path] = it
	}
	if !byPath[trackedPath].AlreadyImported {
		t.Errorf("tracked file should be labelled AlreadyImported, got %+v", byPath[trackedPath])
	}
	if byPath[newPath].AlreadyImported {
		t.Errorf("new file should not be labelled AlreadyImported, got %+v", byPath[newPath])
	}

	// Without the toggle, only the new file is returned (existing behavior).
	rec2 := httptest.NewRecorder()
	h.Scan(rec2, scanRequest(root))
	var resp2 ScanResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp2.Items) != 1 || resp2.Items[0].Path != newPath {
		t.Fatalf("without includeImported, items = %+v, want only the new file", resp2.Items)
	}
}

// TestManualImportScan_RevealsFileAfterBookDeletedByCascade is the maintainer
// review repro for #2480: a tracked-file cache keyed on an in-process counter
// that only BookFileRepo's own methods bumped went stale the moment a
// book_files row disappeared some other way. Deleting a book removes its
// book_files rows via the books(id) ON DELETE CASCADE FK (BookRepo.Delete),
// never touching BookFileRepo directly, so the file scan hid forever even
// though nothing tracks it anymore. The fix reads a fingerprint off the table
// itself instead of trusting a counter to have seen every mutation.
func TestManualImportScan_RevealsFileAfterBookDeletedByCascade(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := resolvedTempDir(t)
	tracked := filepath.Join(root, "tracked.epub")
	writeTestFile(t, tracked)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, tracked); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}

	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root))
	var resp ScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("before delete: items = %+v, want the tracked file hidden", resp.Items)
	}

	// Delete the book, keeping the file on disk. book_files loses its row
	// through the FK cascade, not through any BookFileRepo call.
	if err := books.Delete(ctx, trackedBook.ID); err != nil {
		t.Fatalf("delete book: %v", err)
	}

	rec2 := httptest.NewRecorder()
	h.Scan(rec2, scanRequest(root))
	var resp2 ScanResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp2.Items) != 1 || resp2.Items[0].Path != tracked {
		t.Fatalf("after delete: items = %+v, want the orphaned file surfaced", resp2.Items)
	}
}

// TestManualImportScan_SeesReorganizeMoveBetweenScans pins the second #2480
// review finding: a (COUNT, MAX(id)) fingerprint cannot see an in place
// UPDATE of book_files.path, and the library reorganize action does exactly
// that through UpdateBookFilePath. Without a rename aware cache key the second
// scan reuses the first scan's index, so a fresh file that lands at the old
// path stays hidden and the moved file at its new path is offered for import
// again. The move is done as copy then remove so the new path gets a new
// inode, the way a cross device reorganize does, and hardlink detection
// cannot paper over the stale path set. The rename goes through a separate
// BookRepo, as reorganize does in production.
func TestManualImportScan_SeesReorganizeMoveBetweenScans(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := resolvedTempDir(t)
	oldPath := filepath.Join(root, "old.epub")
	newPath := filepath.Join(root, "Author", "new.epub")
	writeTestFile(t, oldPath)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, oldPath); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	files, err := books.ListBookFiles(ctx, trackedBook.ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("list book files: %v (%d rows)", err, len(files))
	}

	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	scan := func() []string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.Scan(rec, scanRequest(root))
		var resp ScanResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v (%s)", err, rec.Body.String())
		}
		paths := make([]string, 0, len(resp.Items))
		for _, it := range resp.Items {
			paths = append(paths, it.Path)
		}
		return paths
	}

	if got := scan(); len(got) != 0 {
		t.Fatalf("before move: items = %v, want the tracked file hidden", got)
	}

	// Reorganize: copy to the new location (new inode), remove the old file,
	// then repoint the row in place. Count and max id are unchanged.
	data, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(newPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(oldPath); err != nil {
		t.Fatal(err)
	}
	if err := db.NewBookRepo(database).UpdateBookFilePath(ctx, files[0].ID, trackedBook.ID, newPath); err != nil {
		t.Fatalf("update book file path: %v", err)
	}
	// A new, untracked download lands where the old file used to be.
	if err := os.WriteFile(oldPath, []byte("a different book"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := scan()
	if len(got) != 1 || got[0] != oldPath {
		t.Fatalf("after move: items = %v, want only the new file at the old path %q (moved file at %q must stay hidden)", got, oldPath, newPath)
	}
}

// TestManualImportScan_ReusedInodeIsNotTreatedAsTracked covers a hazard the
// tracked-file cache (#2480) introduced. The cache keeps the os.FileInfo of
// every tracked file so hardlinks can be spotted with os.SameFile, which
// compares device and inode only. If a tracked file is deleted outside
// Bindery (its book_files row stays, so the cache is not rebuilt) the
// filesystem is free to hand that inode to the next file created, and ext4
// does so immediately. The typical trigger is deleting a corrupt library copy
// and downloading a fresh one: the fresh file then matched the stale FileInfo
// and was hidden as already imported. A real hardlink shares the inode's size
// and mtime as well, so requiring those to match too keeps hardlink detection
// while rejecting a recycled inode.
func TestManualImportScan_ReusedInodeIsNotTreatedAsTracked(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := resolvedTempDir(t)
	libDir := filepath.Join(root, "library")
	dlDir := filepath.Join(root, "downloads")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dlDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tracked := filepath.Join(libDir, "corrupt.epub")
	writeTestFile(t, tracked)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, tracked); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	trackedInfo, err := os.Stat(tracked)
	if err != nil {
		t.Fatal(err)
	}

	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	scan := func() []string {
		t.Helper()
		rec := httptest.NewRecorder()
		h.Scan(rec, scanRequest(dlDir))
		var resp ScanResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v (%s)", err, rec.Body.String())
		}
		paths := make([]string, 0, len(resp.Items))
		for _, it := range resp.Items {
			paths = append(paths, it.Path)
		}
		return paths
	}
	if got := scan(); len(got) != 0 {
		t.Fatalf("empty downloads folder: items = %v", got)
	}

	// The user deletes the corrupt library copy by hand and a fresh download
	// arrives. book_files is untouched, so the cache is not rebuilt.
	if err := os.Remove(tracked); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(dlDir, "fresh.epub")
	time.Sleep(10 * time.Millisecond) // a distinct mtime, as any real download has
	if err := os.WriteFile(fresh, []byte("a good copy of the book"), 0o644); err != nil {
		t.Fatal(err)
	}
	if freshInfo, err := os.Stat(fresh); err == nil && os.SameFile(freshInfo, trackedInfo) {
		t.Logf("inode %v was recycled for the fresh download", freshInfo.Sys())
	} else {
		t.Logf("filesystem did not recycle the inode; this run does not exercise the hazard")
	}

	if got := scan(); len(got) != 1 || got[0] != fresh {
		t.Fatalf("items = %v, want the fresh download %q surfaced", got, fresh)
	}
}

// TestManualImportScan_TrackedPathMissingAtRebuildStillHidden pins the exact
// path half of isAlreadyTracked. A tracked file whose stat failed when the
// index was built (an NFS mount that was briefly away, say) has no FileInfo
// for hardlink matching, so once it is back on disk only the path set keeps
// it from being offered for import again.
func TestManualImportScan_TrackedPathMissingAtRebuildStillHidden(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := resolvedTempDir(t)
	tracked := filepath.Join(root, "away.epub")
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, tracked); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root)) // builds the index while the file is absent
	if rec.Code != http.StatusOK {
		t.Fatalf("first scan: %d %s", rec.Code, rec.Body.String())
	}

	writeTestFile(t, tracked) // the mount comes back
	rec2 := httptest.NewRecorder()
	h.Scan(rec2, scanRequest(root))
	var resp ScanResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("items = %+v, want the tracked file hidden by its exact path", resp.Items)
	}
}

// TestManualImportScan_SymlinkedLibraryRootMatchesTrackedPaths covers a
// library root configured through a symlink (#2868). Scan walks the resolved
// folder, while book_files holds paths under the configured symlink, so the
// exact-path filter never matched and only the inode fallback hid tracked
// files. That fallback cannot help a tracked file that was missing when the
// index was built (an unmounted share) or was rewritten in place since (size
// and mtime changed), and both surfaced as importable.
func TestManualImportScan_SymlinkedLibraryRootMatchesTrackedPaths(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)

	realRoot := resolvedTempDir(t)
	linkRoot := filepath.Join(resolvedTempDir(t), "library")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	away := filepath.Join(linkRoot, "Author", "away.epub")
	edited := filepath.Join(linkRoot, "Author", "edited.epub")
	writeTestFile(t, edited)
	for _, p := range []string{away, edited} {
		if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, p); err != nil {
			t.Fatalf("attach tracked file %s: %v", p, err)
		}
	}
	stub := &stubManualImportScanner{lookupResult: importer.LookupResult{Match: "none"}}
	h := NewManualImportHandler(stub, downloads, books).WithRoots(NewLibraryRoots(nil, linkRoot))

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(linkRoot)) // builds the index while away.epub is absent
	if rec.Code != http.StatusOK {
		t.Fatalf("first scan: %d %s", rec.Code, rec.Body.String())
	}

	writeTestFile(t, away) // the mount comes back
	if err := os.WriteFile(edited, []byte("rewritten in place"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec2 := httptest.NewRecorder()
	h.Scan(rec2, scanRequest(linkRoot))
	var resp ScanResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 0 {
		t.Fatalf("items = %+v, want both tracked files hidden by path through the symlinked root", resp.Items)
	}
}

// TestManualImportHandler_TrackedFileIndex_CachesUntilBookFilesChange
// verifies the tracked-file index is rebuilt only when book_files actually
// changes (#2480): mutating the map trackedFileIndex returns and calling it
// again with no intervening write must still see that mutation, proving the
// second call served the cached map rather than rebuilding a fresh one.
func TestManualImportHandler_TrackedFileIndex_CachesUntilBookFilesChange(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	trackedBook := seedBook(t, authors, books, ctx)
	root := t.TempDir()
	tracked := filepath.Join(root, "tracked.epub")
	writeTestFile(t, tracked)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, tracked); err != nil {
		t.Fatalf("attach tracked file: %v", err)
	}
	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)

	set1, _, err := h.trackedFileIndex(ctx, root)
	if err != nil {
		t.Fatalf("first trackedFileIndex: %v", err)
	}
	if _, ok := set1[filepath.Clean(tracked)]; !ok {
		t.Fatalf("expected %q in the tracked set, got %v", tracked, set1)
	}

	// Add a second tracked file — the version bump must force a rebuild on
	// the next call even though we haven't closed the DB yet.
	tracked2 := filepath.Join(root, "tracked2.epub")
	writeTestFile(t, tracked2)
	if err := books.AddBookFile(ctx, trackedBook.ID, models.MediaTypeEbook, tracked2); err != nil {
		t.Fatalf("attach second tracked file: %v", err)
	}
	set2, _, err := h.trackedFileIndex(ctx, root)
	if err != nil {
		t.Fatalf("second trackedFileIndex: %v", err)
	}
	if _, ok := set2[filepath.Clean(tracked2)]; !ok {
		t.Fatalf("expected the newly tracked file to appear after a book_files write, got %v", set2)
	}

	// No further writes: mark the returned map so a rebuild would lose the
	// mark, then call again. Getting the mark back proves the exact same map
	// was reused rather than rebuilt from a fresh query.
	set2[filepath.Clean("/sentinel")] = struct{}{}
	set3, _, err := h.trackedFileIndex(ctx, root)
	if err != nil {
		t.Fatalf("third trackedFileIndex: %v", err)
	}
	if _, ok := set3[filepath.Clean("/sentinel")]; !ok {
		t.Error("expected the cached map to be reused (same map) when book_files did not change")
	}
}

func TestManualImportScan_TrackedFilesError(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}

	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "book.epub"))
	h.WithRoots(NewLibraryRoots(nil, root))
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(root))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "database is closed") {
		t.Errorf("body leaked database error: %q", rec.Body.String())
	}
}

// TestManualImportScan_AllowsConfiguredRootItself reproduces #1373: pasting a
// configured root ("/books") or an allow-listed download dir ("/downloads")
// into bulk import must scan it, not 403. Before the fix, ResolveContained
// reused the delete path's strict containment (root != contained), so the two
// most obvious targets for the feature both failed with "path is outside the
// configured library roots".
func TestManualImportScan_AllowsConfiguredRootItself(t *testing.T) {
	t.Parallel()
	h, stub, _, _, _ := manualImportFixture(t)
	stub.lookupResult = importer.LookupResult{Match: "none", ParsedTitle: "x"}

	libraryDir := t.TempDir()
	downloadDir := t.TempDir()
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(libraryDir, "Book One.epub"))
	writeTestFile(t, filepath.Join(downloadDir, "Backlog Book.epub"))
	writeTestFile(t, filepath.Join(outside, "secret.epub"))
	// Mirror the production wiring (#1373): the manual-import allow-list holds
	// the library root AND the download dir.
	h.WithRoots(NewLibraryRoots(nil, libraryDir, downloadDir))

	for _, dir := range []string{libraryDir, downloadDir} {
		rec := httptest.NewRecorder()
		h.Scan(rec, scanRequest(dir))
		if rec.Code != http.StatusOK {
			t.Errorf("Scan(%s) status = %d, want 200; body = %s", dir, rec.Code, rec.Body.String())
			continue
		}
		var resp ScanResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(resp.Items) != 1 {
			t.Errorf("Scan(%s) items = %d, want 1", dir, len(resp.Items))
		}
	}

	// The gate itself still stands: an unconfigured dir is rejected.
	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(outside))
	if rec.Code != http.StatusForbidden {
		t.Errorf("Scan(outside) status = %d, want 403", rec.Code)
	}
}

func TestManualImportScan_RejectsSingleFile(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	root := t.TempDir()
	f := filepath.Join(root, "book.epub")
	writeTestFile(t, f)
	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(f))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (scan needs a folder, not a file)", rec.Code)
	}
}

func TestManualImportScan_EmptyPath(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	rec := httptest.NewRecorder()
	h.Scan(rec, httptest.NewRequest(http.MethodGet, "/api/v1/queue/manual-import/scan", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

// ── Batch import ────────────────────────────────────────────────────────────

func TestManualImportBatch_MixedValidity(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	book := seedBook(t, authors, books, ctx)

	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)

	root := t.TempDir()
	good := filepath.Join(root, "good.epub")
	writeTestFile(t, good)
	noBook := filepath.Join(root, "nobook.epub")
	writeTestFile(t, noBook)

	items := []map[string]any{
		{"path": good, "bookId": book.ID, "format": models.MediaTypeEbook}, // valid
		{"path": noBook, "bookId": 0},                                      // missing bookId
		{"path": filepath.Join(root, "missing.epub"), "bookId": book.ID},   // path not accessible
	}
	body, _ := json.Marshal(items)
	rec := httptest.NewRecorder()
	h.ImportBatch(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/batch", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}
	var resp BatchImportResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Accepted != 1 || resp.Failed != 2 {
		t.Fatalf("accepted=%d failed=%d, want 1/2; results=%+v", resp.Accepted, resp.Failed, resp.Results)
	}
	if !resp.Results[0].Accepted || resp.Results[0].DownloadID == 0 {
		t.Errorf("first item should be accepted with a download id; got %+v", resp.Results[0])
	}
	if resp.Results[1].Accepted || resp.Results[2].Accepted {
		t.Errorf("invalid items should not be accepted; got %+v", resp.Results[1:])
	}
	all, err := downloads.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Errorf("download rows = %d, want 1 (only the valid item created one)", len(all))
	}
}

func TestManualImportBatch_Empty(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	rec := httptest.NewRecorder()
	h.ImportBatch(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/batch", bytes.NewReader([]byte("[]"))))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for empty batch", rec.Code)
	}
}

// waitReassignImported blocks until the stubbed import has ended the download
// imported, which is the last thing the reassign background job needs before
// restoreSourceIfNotImported leaves the detached source alone. Reading the
// source book before that point raced the job (#4851).
func waitReassignImported(t *testing.T, stub *stubManualImportScanner, downloads *db.DownloadRepo) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		stub.importMu.Lock()
		calls, markErr := stub.importCalls, stub.markErr
		stub.importMu.Unlock()
		if markErr != nil {
			t.Fatalf("stub could not mark the download imported: %v", markErr)
		}
		if calls > 0 {
			all, err := downloads.List(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(all) == 1 && all[0].Status == models.StateImported {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("reassign background import did not finish")
}

func TestManualImportReassign_DetachesSourceAndImportsTarget(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	bookFiles := db.NewBookFileRepo(database)
	ctx := context.Background()

	src := seedBook(t, authors, books, ctx) // file is wrongly attached here
	target := &models.Book{
		ForeignID: "mi-book-2", AuthorID: src.AuthorID,
		Title: "Correct Book", SortTitle: "correct book",
		Status: "wanted", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, target); err != nil {
		t.Fatalf("seed target: %v", err)
	}

	tmp := t.TempDir()
	epub := filepath.Join(tmp, "mismatched.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, src.ID, models.MediaTypeEbook, epub); err != nil {
		t.Fatalf("attach file to source: %v", err)
	}

	stub := &stubManualImportScanner{markImportedIn: downloads}
	group := jobs.NewGroup(context.Background())
	// Registered after the database cleanup, so it runs first and the job
	// never sees a closed database.
	t.Cleanup(func() { group.Shutdown(5 * time.Second) })
	h := NewManualImportHandler(stub, downloads, books).WithJobs(group)
	body, _ := json.Marshal(map[string]any{"path": epub, "targetBookId": target.ID, "format": models.MediaTypeEbook})
	rec := httptest.NewRecorder()
	h.Reassign(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/reassign", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}

	// The stale association is gone from the source book (the actual move to the
	// target is performed by the stubbed ImportFromPath, exercised live, not here).
	// Wait for the background job first: it may re-attach the source.
	waitReassignImported(t, stub, downloads)
	srcFiles, err := bookFiles.ListByBook(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(srcFiles) != 0 {
		t.Errorf("source book still has %d file(s); want 0 after reassign", len(srcFiles))
	}
}

// TestManualImportReassign_SymlinkedLibrary_DetachesSource reproduces #1368
// Bug A: when the file being reassigned is stored in book_files under an
// unresolved (symlinked) path, prepareImport resolves it via EvalSymlinks and
// the detach must STILL empty the source book. Before the fix the detach ran
// against the resolved path only, missed the exact-match book_files row, and
// left the source book holding a live reference — so a later delete removed the
// target's file.
func TestManualImportReassign_SymlinkedLibrary_DetachesSource(t *testing.T) {
	realDir := t.TempDir()
	linkParent := t.TempDir()
	link := filepath.Join(linkParent, "lib")
	if err := os.Symlink(realDir, link); err != nil {
		t.Skipf("symlinks unsupported on this platform: %v", err)
	}

	// Physical file lives under the real directory.
	authorDir := filepath.Join(realDir, "Author")
	if err := os.MkdirAll(authorDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(authorDir, "book.m4b"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The path AS STORED in book_files goes through the symlink.
	storedPath := filepath.Join(link, "Author", "book.m4b")

	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()

	src := seedBook(t, authors, books, ctx)
	if err := books.AddBookFile(ctx, src.ID, models.MediaTypeAudiobook, storedPath); err != nil {
		t.Fatalf("attach audiobook to source: %v", err)
	}
	target := &models.Book{
		ForeignID: "mi-target", AuthorID: src.AuthorID,
		Title: "Correct Book", SortTitle: "correct book",
		Status: "wanted", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := books.Create(ctx, target); err != nil {
		t.Fatalf("seed target: %v", err)
	}

	stub := &stubManualImportScanner{markImportedIn: downloads}
	group := jobs.NewGroup(context.Background())
	t.Cleanup(func() { group.Shutdown(5 * time.Second) })
	h := NewManualImportHandler(stub, downloads, books).WithJobs(group).
		WithRoots(NewLibraryRoots(staticRootLister{paths: []string{link}}))
	body, _ := json.Marshal(map[string]any{"path": storedPath, "targetBookId": target.ID, "format": models.MediaTypeAudiobook})
	rec := httptest.NewRecorder()
	h.Reassign(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/reassign", bytes.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body = %s", rec.Code, rec.Body.String())
	}

	// The source must be fully detached despite the symlink path mismatch.
	waitReassignImported(t, stub, downloads)
	srcFiles, err := books.ListFiles(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(srcFiles) != 0 {
		t.Errorf("source still has %d book_files row(s) after reassign; want 0 (detach must match the symlinked stored path)", len(srcFiles))
	}
	after, err := books.GetByID(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.AudiobookFilePath != "" || after.FilePath != "" {
		t.Errorf("source legacy paths not cleared: audiobook=%q file=%q", after.AudiobookFilePath, after.FilePath)
	}
	if after.Status != models.BookStatusWanted {
		t.Errorf("source status = %q, want wanted after losing its only file", after.Status)
	}
}

// TestRemoveStaleSource_KeepsSourceWhenImportPlacedNothing reproduces #1368
// Bug B: removeStaleSource must not delete the source file just because the
// target already owns an unrelated file (e.g. an ebook). Only a file absent
// from the pre-import snapshot proves this reassign actually moved something.
func TestRemoveStaleSource_KeepsSourceWhenImportPlacedNothing(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	authors := db.NewAuthorRepo(database)
	downloads := db.NewDownloadRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	h := NewManualImportHandler(&stubManualImportScanner{}, downloads, books)

	target := seedBook(t, authors, books, ctx)
	tmp := t.TempDir()

	// Target already owns an unrelated ebook that exists on disk.
	existing := filepath.Join(tmp, "existing.epub")
	if err := os.WriteFile(existing, []byte("e"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, target.ID, models.MediaTypeEbook, existing); err != nil {
		t.Fatal(err)
	}
	// Snapshot taken before the (failed / no-op) import: it already contains the
	// pre-existing ebook.
	preexisting := h.targetFilePaths(ctx, target.ID)

	src := filepath.Join(tmp, "source.m4b")
	if err := os.WriteFile(src, []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The import placed nothing new for the target, so the source must survive.
	h.removeStaleSource(ctx, src, target.ID, preexisting)
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("source file deleted despite no new import (data loss): %v", err)
	}

	// Positive control: once the import DOES add a new file the source is cleaned.
	moved := filepath.Join(tmp, "moved.m4b")
	if err := os.WriteFile(moved, []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, target.ID, models.MediaTypeAudiobook, moved); err != nil {
		t.Fatal(err)
	}
	h.removeStaleSource(ctx, src, target.ID, preexisting)
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Errorf("source should be removed once a new file is placed at the target; stat err=%v", err)
	}
}

func TestManualImportReassign_EmptyPath(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	body, _ := json.Marshal(map[string]any{"path": "  ", "targetBookId": 1})
	rec := httptest.NewRecorder()
	h.Reassign(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/reassign", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
}

func TestManualImportReassign_TargetNotFound(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	tmp := t.TempDir()
	epub := filepath.Join(tmp, "book.epub")
	if err := os.WriteFile(epub, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"path": epub, "targetBookId": 9999})
	rec := httptest.NewRecorder()
	h.Reassign(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import/reassign", bytes.NewReader(body)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (book not found); body = %s", rec.Code, rec.Body.String())
	}
}

// ── Fix Match destination preview (#2055) ───────────────────────────────────

// previewRequest builds a GET for the reassign-preview endpoint.
func previewRequest(path string, bookID int64, format string) *http.Request {
	q := url.Values{}
	if path != "" {
		q.Set("path", path)
	}
	if bookID != 0 {
		q.Set("targetBookId", strconv.FormatInt(bookID, 10))
	}
	if format != "" {
		q.Set("format", format)
	}
	return httptest.NewRequest(http.MethodGet, "/api/v1/queue/manual-import/reassign/preview?"+q.Encode(), nil)
}

func TestReassignPreview_ReturnsDestination(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := makeBookPath(t, root, "wrong-book.epub", false)
	stub := &stubManualImportScanner{preview: importer.DestinationPreview{
		Source:      src,
		Destination: filepath.Join(root, "Jane Doe", "Right Book (2020)", "Right Book - Jane Doe.epub"),
		Format:      models.MediaTypeEbook,
		Status:      importer.ReorgStatusMove,
	}}
	h := NewManualImportHandler(stub, nil, nil).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.ReassignPreview(rec, previewRequest(src, 42, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	var got reassignPreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Destination != stub.preview.Destination {
		t.Errorf("destination = %q, want %q", got.Destination, stub.preview.Destination)
	}
	if got.Status != importer.ReorgStatusMove {
		t.Errorf("status = %q, want %q", got.Status, importer.ReorgStatusMove)
	}
	if stub.previewBookID != 42 {
		t.Errorf("previewed bookID = %d, want 42", stub.previewBookID)
	}
	// Nothing may be imported by a preview: it is read-only.
	stub.importMu.Lock()
	defer stub.importMu.Unlock()
	if stub.importCalls != 0 {
		t.Errorf("importCalls = %d, want 0; a preview must not move anything", stub.importCalls)
	}
}

func TestReassignPreview_Rejects(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := makeBookPath(t, root, "book.epub", false)

	cases := []struct {
		name string
		req  *http.Request
		want int
	}{
		{"missing path", previewRequest("", 1, ""), http.StatusBadRequest},
		{"relative path", previewRequest("relative/book.epub", 1, ""), http.StatusBadRequest},
		{"missing target book", previewRequest(src, 0, ""), http.StatusBadRequest},
		{"bad format", previewRequest(src, 1, "comic"), http.StatusBadRequest},
		{"path outside roots", previewRequest(filepath.Join(t.TempDir(), "elsewhere.epub"), 1, ""), http.StatusForbidden},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stub := &stubManualImportScanner{}
			h := NewManualImportHandler(stub, nil, nil).WithRoots(NewLibraryRoots(nil, root))
			rec := httptest.NewRecorder()
			h.ReassignPreview(rec, tc.req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.want, rec.Body.String())
			}
			if stub.previewCalls != 0 {
				t.Errorf("previewCalls = %d, want 0 on a rejected request", stub.previewCalls)
			}
		})
	}
}

func TestReassignPreview_UnknownBookIsBadRequest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	src := makeBookPath(t, root, "book.epub", false)
	stub := &stubManualImportScanner{previewErr: fmt.Errorf("%w: 99", importer.ErrPreviewBookNotFound)}
	h := NewManualImportHandler(stub, nil, nil).WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.ReassignPreview(rec, previewRequest(src, 99, ""))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "not found") {
		t.Errorf("body = %q, want the not-found reason", rec.Body.String())
	}
}

// TestManualImportOutsideRoots_MessageNamesRoots covers the UX half of the
// containment refusal: a 403 that only says "outside the configured library
// roots" leaves an admin guessing what a valid path is, so every handler that
// refuses now names the configured roots. Scan is the one the folder import
// screen calls, and Lookup and Import share the same message.
func TestManualImportOutsideRoots_MessageNamesRoots(t *testing.T) {
	t.Parallel()

	ebookRoot := t.TempDir()
	audiobookRoot := t.TempDir()
	outside := t.TempDir()
	h := containmentHandler(ebookRoot, audiobookRoot)

	check := func(name, body string) {
		t.Helper()
		if !strings.Contains(body, "outside the configured library roots") {
			t.Errorf("%s body = %q, want the containment error", name, body)
		}
		for _, root := range []string{ebookRoot, audiobookRoot} {
			if !strings.Contains(body, root) {
				t.Errorf("%s body = %q, want it to name root %q", name, body, root)
			}
		}
	}

	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(outside))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Scan status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	check("Scan", rec.Body.String())

	p := makeBookPath(t, outside, "book.epub", false)

	rec = httptest.NewRecorder()
	h.Lookup(rec, lookupRequest(p))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Lookup status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	check("Lookup", rec.Body.String())

	body, _ := json.Marshal(map[string]any{"path": p, "bookId": 1})
	rec = httptest.NewRecorder()
	h.Import(rec, httptest.NewRequest(http.MethodPost, "/api/v1/queue/manual-import", bytes.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Import status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	check("Import", rec.Body.String())
}

// TestManualImportOutsideRoots_MessageWithNoRootsConfigured checks the other
// half: with no root configured at all, ResolveContained fails closed, and the
// message has to say why rather than listing nothing.
func TestManualImportOutsideRoots_MessageWithNoRootsConfigured(t *testing.T) {
	t.Parallel()

	h := containmentHandler()
	rec := httptest.NewRecorder()
	h.Scan(rec, scanRequest(t.TempDir()))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "no library root is configured yet") {
		t.Errorf("body = %q, want the unconfigured hint", rec.Body.String())
	}
}

// TestRemoveStaleSource_KeepsSourceUnderAnotherBooksFolder (#3336): the stale
// source sits inside a folder another book tracks, so it is not ours to delete.
func TestRemoveStaleSource_KeepsSourceUnderAnotherBooksFolder(t *testing.T) {
	t.Parallel()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	ctx := context.Background()
	h := NewManualImportHandler(&stubManualImportScanner{}, db.NewDownloadRepo(database), books)

	target := seedBook(t, authors, books, ctx)
	folderOwner := &models.Book{ForeignID: "B-F3336", AuthorID: target.AuthorID, Title: "Box", SortTitle: "box", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, folderOwner); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	box := filepath.Join(tmp, "Box")
	src := filepath.Join(box, "Vol 2", "source.m4b")
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, folderOwner.ID, models.MediaTypeAudiobook, box); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(tmp, "moved.m4b")
	if err := os.WriteFile(moved, []byte("m"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, target.ID, models.MediaTypeAudiobook, moved); err != nil {
		t.Fatal(err)
	}

	h.removeStaleSource(ctx, src, target.ID, map[string]bool{})
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("source under another book's folder was deleted: %v", err)
	}
}

// An intake folder can hold thousands of files beside its subfolders. Files
// must not use up the listing budget, and a folder with more subfolders than
// the cap says it was cut short instead of silently dropping the rest.
func TestManualImportBrowseFolders_FilesDoNotHideFoldersAndCapIsReported(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	root := resolvedTempDir(t)
	for i := 0; i < maxBrowseDirectories+20; i++ {
		writeTestFile(t, filepath.Join(root, fmt.Sprintf("file-%04d.epub", i)))
	}
	if err := os.Mkdir(filepath.Join(root, "zz-wanted"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.WithRoots(NewLibraryRoots(nil, root))

	rec := httptest.NewRecorder()
	h.BrowseFolders(rec, browseFoldersRequest(root))
	var got ImportFolderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("status %d: %v", rec.Code, err)
	}
	if want := []string{filepath.Join(root, "zz-wanted")}; !slices.Equal(got.Directories, want) || got.Truncated {
		t.Fatalf("directories = %v truncated = %v, want %v and not truncated", got.Directories, got.Truncated, want)
	}

	many := resolvedTempDir(t)
	for i := 0; i < maxBrowseDirectories+1; i++ {
		if err := os.Mkdir(filepath.Join(many, fmt.Sprintf("d%04d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.WithRoots(NewLibraryRoots(nil, many))
	rec = httptest.NewRecorder()
	h.BrowseFolders(rec, browseFoldersRequest(many))
	got = ImportFolderResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Directories) != maxBrowseDirectories || !got.Truncated {
		t.Fatalf("listed %d truncated = %v, want %d and truncated", len(got.Directories), got.Truncated, maxBrowseDirectories)
	}
}

type countingRootLister struct {
	calls atomic.Int64
	roots []models.RootFolder
}

func (l *countingRootLister) List(context.Context) ([]models.RootFolder, error) {
	l.calls.Add(1)
	return l.roots, nil
}

// Browsing an intake folder of thousands of files must not look up the root
// folders once per file, and a symlinked subfolder is listed under its own
// name, so two links to one folder stay two rows.
func TestManualImportBrowseFolders_FilesCostNoRootLookupsAndLinksKeepTheirName(t *testing.T) {
	t.Parallel()
	h, _, _, _, _ := manualImportFixture(t)
	root := resolvedTempDir(t)
	for i := 0; i < 500; i++ {
		writeTestFile(t, filepath.Join(root, fmt.Sprintf("file-%03d.epub", i)))
	}
	target := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"link1", "link2"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	lister := &countingRootLister{roots: []models.RootFolder{{Path: root}}}
	h.WithRoots(NewLibraryRoots(lister))

	rec := httptest.NewRecorder()
	h.BrowseFolders(rec, browseFoldersRequest(root))
	var got ImportFolderResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("status %d: %v", rec.Code, err)
	}
	want := []string{filepath.Join(root, "a"), filepath.Join(root, "link1"), filepath.Join(root, "link2")}
	if !slices.Equal(got.Directories, want) {
		t.Fatalf("directories = %v, want %v", got.Directories, want)
	}
	// One lookup for the requested path, its parent, and one per symlink.
	if n := lister.calls.Load(); n > 10 {
		t.Fatalf("root folder lookups = %d for 500 files, want a handful", n)
	}
}
