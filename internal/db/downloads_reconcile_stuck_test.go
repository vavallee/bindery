package db

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// TestReconcile_RequeuesStuckCompleted is the Wave 4 / finding 21 regression
// test: a StateCompleted row whose book has no book_files entry is moved to
// StateImportPending so the normal scanner tick picks it up.
func TestReconcile_RequeuesStuckCompleted(t *testing.T) {
	database, _, book := openTestDB(t)
	ctx := context.Background()
	dlRepo := NewDownloadRepo(database)

	stuck := &models.Download{
		GUID: "stuck-completed", Title: "stuck", NZBURL: "x",
		BookID: &book.ID, Status: models.StateCompleted, Protocol: "torrent",
	}
	if err := dlRepo.Create(ctx, stuck); err != nil {
		t.Fatalf("create stuck: %v", err)
	}
	// Force status to Completed; Create only stores it raw, no migration required.
	if _, err := database.ExecContext(ctx,
		"UPDATE downloads SET status=? WHERE id=?", models.StateCompleted, stuck.ID); err != nil {
		t.Fatalf("force Completed: %v", err)
	}

	recovered, err := dlRepo.RecoverWedgedCompleted(ctx, 3, 0)
	if err != nil {
		t.Fatalf("RecoverWedgedCompleted: %v", err)
	}
	if len(recovered) != 1 || recovered[0] != stuck.ID {
		t.Fatalf("recovered = %v, want exactly [%d]", recovered, stuck.ID)
	}

	got, err := dlRepo.GetByGUID(ctx, stuck.GUID)
	if err != nil || got == nil {
		t.Fatalf("get stuck: %v", err)
	}
	if got.Status != models.StateImportPending {
		t.Errorf("status = %q, want %q", got.Status, models.StateImportPending)
	}
	if got.ImportRetryCount != 1 {
		t.Errorf("import_retry_count = %d, want 1 (bumped to enforce cap across restarts)", got.ImportRetryCount)
	}
}

// TestReconcile_SkipsCompletedWithBookFiles confirms that a Completed row
// whose import actually landed (book_files row exists for the book) is NOT
// re-queued. The reconciliation must be a no-op for already-imported books,
// so a process that crashed AFTER AddBookFile but BEFORE writing
// StateImported never re-copies the bytes.
func TestReconcile_SkipsCompletedWithBookFiles(t *testing.T) {
	database, _, book := openTestDB(t)
	ctx := context.Background()
	dlRepo := NewDownloadRepo(database)
	bookRepo := NewBookRepo(database)

	if err := bookRepo.AddBookFile(ctx, book.ID, models.MediaTypeEbook, "/lib/already-imported.epub"); err != nil {
		t.Fatalf("seed book_file: %v", err)
	}

	dl := &models.Download{
		GUID: "completed-with-file", Title: "ok", NZBURL: "x",
		BookID: &book.ID, Status: models.StateCompleted, Protocol: "torrent",
	}
	if err := dlRepo.Create(ctx, dl); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := database.ExecContext(ctx,
		"UPDATE downloads SET status=? WHERE id=?", models.StateCompleted, dl.ID); err != nil {
		t.Fatalf("force Completed: %v", err)
	}

	recovered, err := dlRepo.RecoverWedgedCompleted(ctx, 3, 0)
	if err != nil {
		t.Fatalf("RecoverWedgedCompleted: %v", err)
	}
	if len(recovered) != 0 {
		t.Errorf("recovered = %v, want empty (book already has a book_file row)", recovered)
	}
}

// TestReconcile_CapsWorkPerTick verifies the per-call cap. Seeding cap+10 wedged
// rows must yield exactly cap recovered rows, so a first boot after upgrade
// with thousands of wedged downloads does not stampede the importer in a
// single sweep.
func TestReconcile_CapsWorkPerTick(t *testing.T) {
	database, _, _ := openTestDB(t)
	ctx := context.Background()
	dlRepo := NewDownloadRepo(database)

	const cap = 5
	const extra = 10
	for i := 0; i < cap+extra; i++ {
		dl := &models.Download{
			GUID: "wedged-" + time.Duration(i).String(), Title: "x", NZBURL: "x",
			Status: models.StateCompleted, Protocol: "torrent",
		}
		if err := dlRepo.Create(ctx, dl); err != nil {
			t.Fatalf("create %d: %v", i, err)
		}
		if _, err := database.ExecContext(ctx,
			"UPDATE downloads SET status=? WHERE id=?", models.StateCompleted, dl.ID); err != nil {
			t.Fatalf("force Completed %d: %v", i, err)
		}
	}

	recovered, err := dlRepo.RecoverWedgedCompleted(ctx, 3, cap)
	if err != nil {
		t.Fatalf("RecoverWedgedCompleted: %v", err)
	}
	if len(recovered) != cap {
		t.Errorf("recovered = %d, want exactly cap=%d", len(recovered), cap)
	}

	// Remaining wedged rows survive untouched for the next sweep.
	var remaining int
	if err := database.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM downloads WHERE status=?", models.StateCompleted).Scan(&remaining); err != nil {
		t.Fatalf("count remaining: %v", err)
	}
	if remaining != extra {
		t.Errorf("remaining Completed = %d, want %d (cap left them alone)", remaining, extra)
	}
}

// TestReconcile_SkipsExhaustedRetryBudget verifies that a row whose
// import_retry_count has reached importRetryLimit is NOT re-queued. The
// reconciliation must not loop forever on a permanently broken row across
// restart cycles.
func TestReconcile_SkipsExhaustedRetryBudget(t *testing.T) {
	database, _, book := openTestDB(t)
	ctx := context.Background()
	dlRepo := NewDownloadRepo(database)

	dl := &models.Download{
		GUID: "exhausted", Title: "x", NZBURL: "x",
		BookID: &book.ID, Status: models.StateCompleted, Protocol: "torrent",
	}
	if err := dlRepo.Create(ctx, dl); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := database.ExecContext(ctx,
		"UPDATE downloads SET status=?, import_retry_count=? WHERE id=?",
		models.StateCompleted, 3, dl.ID); err != nil {
		t.Fatalf("force Completed + exhausted: %v", err)
	}

	recovered, err := dlRepo.RecoverWedgedCompleted(ctx, 3, 0)
	if err != nil {
		t.Fatalf("RecoverWedgedCompleted: %v", err)
	}
	if len(recovered) != 0 {
		t.Errorf("recovered = %v, want empty (retry budget exhausted)", recovered)
	}

	// The over-limit counter sees it.
	n, err := dlRepo.CountWedgedCompletedOverRetryLimit(ctx, 3)
	if err != nil {
		t.Fatalf("CountWedgedCompletedOverRetryLimit: %v", err)
	}
	if n != 1 {
		t.Errorf("over-limit count = %d, want 1", n)
	}
}
