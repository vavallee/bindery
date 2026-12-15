package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// With a read pool attached, every database read the polled queue endpoints
// make goes through it, so they answer while a write transaction holds the
// writer's one connection (#2147). If a future change adds a read on the
// writer to List, ListArrCompatible or FailedCount, this test times out on it.
// The read pool needs a real file, hence db.Open rather than db.OpenMemory.
func TestQueueReadPool_PolledReadsDoNotWaitForTheWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	writer, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	pool, err := db.OpenReadPool(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	ctx := context.Background()

	author := &models.Author{ForeignID: "OL-POOL-A", Name: "Ursula K. Le Guin", SortName: "Le Guin, Ursula K.", MetadataProvider: "openlibrary"}
	if err := db.NewAuthorRepo(writer).Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{ForeignID: "OL-POOL-W", AuthorID: author.ID, Title: "The Dispossessed", SortTitle: "dispossessed",
		Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"}
	books := db.NewBookRepo(writer)
	if err := books.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	// Disabled, so the list resolves it from the database but never polls it.
	client := &models.DownloadClient{Name: "sab", Type: "sabnzbd", Host: "127.0.0.1", Port: 1}
	clients := db.NewDownloadClientRepo(writer)
	if err := clients.Create(ctx, client); err != nil {
		t.Fatal(err)
	}
	downloads := db.NewDownloadRepo(writer)
	for _, d := range []*models.Download{
		{GUID: "pool-live", Title: "The Dispossessed", Status: models.StateDownloading, Protocol: "usenet", BookID: &book.ID, DownloadClientID: &client.ID},
		{GUID: "pool-failed", Title: "The Dispossessed", Status: models.StateFailed, Protocol: "usenet", BookID: &book.ID},
	} {
		if err := downloads.Create(ctx, d); err != nil {
			t.Fatal(err)
		}
	}

	h := NewQueueHandler(downloads, clients, books, db.NewHistoryRepo(writer)).WithReadPool(pool)

	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE downloads SET title = 'mid write'"); err != nil {
		t.Fatal(err)
	}

	call := func(fn http.HandlerFunc, target string) *httptest.ResponseRecorder {
		t.Helper()
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest(http.MethodGet, target, nil).WithContext(rctx))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d while the writer is held: %s", target, rec.Code, rec.Body.String())
		}
		return rec
	}

	var list queueListResponse
	if err := json.Unmarshal(call(h.List, "/api/v1/queue").Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("queue has %d items, want 2", len(list.Items))
	}
	for _, it := range list.Items {
		if it.Title != "The Dispossessed" {
			t.Errorf("item %s title %q: the pool must see committed rows, not the open transaction", it.GUID, it.Title)
		}
		if it.Book == nil || it.Book.AuthorName != "Ursula K. Le Guin" {
			t.Errorf("item %s book ref = %+v, want the book with its author", it.GUID, it.Book)
		}
	}

	var failed map[string]int
	if err := json.Unmarshal(call(h.FailedCount, "/api/v1/queue/failed-count").Body.Bytes(), &failed); err != nil {
		t.Fatal(err)
	}
	if failed["failed"] != 1 {
		t.Fatalf("failed count = %d, want 1", failed["failed"])
	}

	call(h.ListArrCompatible, "/api/v3/queue")
}

// Without a pool, as on db.OpenMemory, the handler reads through the repos it
// was built with.
func TestQueueReadPool_NilPoolUsesTheWriter(t *testing.T) {
	h, _, downloads, clients, books, _ := queueFixture(t)
	h.WithReadPool(nil)
	r := h.listReads()
	if r.downloads != downloads || r.clients != clients || r.books != books {
		t.Fatal("with no read pool the polled reads must use the handler's own repos")
	}
}
