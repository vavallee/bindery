package abs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// An import run creates a book. Bindery then grabs and imports a file for it.
// Rolling the run back must not delete a book that now holds a file the run
// never registered: the book_files row would cascade away and the file would
// stay on disk tracked by nothing. The preview says so before anything runs.
func TestRollbackKeepsABookThatGainedAFileAfterTheRun(t *testing.T) {
	importer, _, bookRepo, _, _, _, _, _, _, _ := newABSImporterFixture(t)
	ctx := context.Background()

	runID := runSingleABSImport(t, importer, sampleABSItem())
	books, err := bookRepo.List(ctx)
	if err != nil || len(books) != 1 {
		t.Fatalf("books after import = %d err=%v, want 1", len(books), err)
	}
	bookID := books[0].ID

	placed := filepath.Join(t.TempDir(), "Author", "Title", "Title.epub")
	if err := os.MkdirAll(filepath.Dir(placed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(placed, []byte("epub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.AddBookFile(ctx, bookID, models.MediaTypeEbook, placed); err != nil {
		t.Fatalf("AddBookFile: %v", err)
	}

	preview, err := importer.RollbackPreview(ctx, runID)
	if err != nil {
		t.Fatalf("RollbackPreview: %v", err)
	}
	if preview.FilesOnDiskWarning == "" || preview.Stats.FilesRetained != 1 {
		t.Errorf("preview warning = %q, filesRetained = %d, want a warning and 1", preview.FilesOnDiskWarning, preview.Stats.FilesRetained)
	}
	var bookAction *RollbackAction
	for i := range preview.Actions {
		if preview.Actions[i].EntityType == entityTypeBook {
			bookAction = &preview.Actions[i]
		}
	}
	if bookAction == nil || bookAction.Action == "delete_book" || !strings.Contains(bookAction.Reason, "file") {
		t.Fatalf("preview book action = %+v, want the book kept with a reason naming the file", bookAction)
	}

	if _, err := importer.Rollback(ctx, runID); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	after, err := bookRepo.GetByID(ctx, bookID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if after == nil {
		t.Fatalf("rollback deleted book %d, which holds %s placed after the run", bookID, placed)
	}
	owner, err := bookRepo.GetByTrackedPath(ctx, placed)
	if err != nil || owner == nil || owner.ID != bookID {
		t.Fatalf("the placed file is tracked by %v (err %v), want book %d", owner, err, bookID)
	}
	if _, err := os.Stat(placed); err != nil {
		t.Fatalf("placed file: %v", err)
	}
}

// A book the run created and nothing else touched is still deleted by a
// rollback, and the result carries no file warning.
func TestRollbackStillDeletesARunBookWithNoLaterFiles(t *testing.T) {
	importer, _, bookRepo, _, _, _, _, _, _, _ := newABSImporterFixture(t)
	ctx := context.Background()

	runID := runSingleABSImport(t, importer, sampleABSItem())
	res, err := importer.Rollback(ctx, runID)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if res.FilesOnDiskWarning != "" || res.Stats.FilesRetained != 0 {
		t.Errorf("warning = %q retained = %d, want none", res.FilesOnDiskWarning, res.Stats.FilesRetained)
	}
	books, _ := bookRepo.List(ctx)
	if len(books) != 0 {
		t.Fatalf("books after rollback = %d, want 0", len(books))
	}
}
