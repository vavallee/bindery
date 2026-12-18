package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// Fix match (relocate) detaches the file from its current book before the
// import runs. When the import then refuses (here: the target already has an
// audiobook), the row must be put back, so the folder stays tracked by the
// book it was on and that book does not drop to Wanted.
func TestFixMatchRefusedImportKeepsTheSourceBookTracked(t *testing.T) {
	f := newOwnedFixture(t)
	ctx := context.Background()

	// The target already has an audiobook on disk.
	have := filepath.Join(f.library, "TJF Saga", "Defiance of the Fall 3")
	if err := os.MkdirAll(have, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(have, "01.mp3"), []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.books.AddBookFile(ctx, f.right.ID, models.MediaTypeAudiobook, have); err != nil {
		t.Fatal(err)
	}

	// An audiobook folder attached to the wrong book.
	misfiled := filepath.Join(f.library, "TJF Saga", "Misfiled")
	if err := os.MkdirAll(misfiled, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(misfiled, "01.mp3"), []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := f.books.AddBookFile(ctx, f.wrong.ID, models.MediaTypeAudiobook, misfiled); err != nil {
		t.Fatal(err)
	}
	before, _ := f.books.GetByID(ctx, f.wrong.ID)

	f.post(t, f.h.Reassign, "/api/v1/queue/manual-import/reassign",
		map[string]any{"path": misfiled, "targetBookId": f.right.ID, "format": models.MediaTypeAudiobook})
	f.wait(t, "")

	dl := f.onlyDownload(t)
	if dl.Status != models.StateImportBlocked {
		t.Fatalf("download status = %s (%s), want the import refused", dl.Status, dl.ErrorMessage)
	}
	if _, err := os.Stat(filepath.Join(misfiled, "01.mp3")); err != nil {
		t.Fatalf("misfiled folder should still be on disk: %v", err)
	}
	// The download settles a moment before the handler puts the row back.
	var owner *models.Book
	var err error
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if owner, err = f.books.GetByTrackedPath(ctx, misfiled); err != nil {
			t.Fatal(err)
		}
		if b, _ := f.books.GetByID(ctx, f.wrong.ID); owner != nil && b != nil && b.Status == before.Status {
			break
		}
	}
	if owner == nil || owner.ID != f.wrong.ID {
		t.Fatalf("%s is tracked by %v after the refused Fix match, want the source book %d", misfiled, owner, f.wrong.ID)
	}
	after, _ := f.books.GetByID(ctx, f.wrong.ID)
	if after.Status != before.Status {
		t.Errorf("source book status = %s, want %s as before the Fix match", after.Status, before.Status)
	}
	files := f.files(t, f.wrong.ID)
	if len(files) != 1 || files[0].Format != models.MediaTypeAudiobook || files[0].Path != misfiled {
		t.Errorf("source book files = %+v, want its audiobook row back", files)
	}
	if targetFiles := f.files(t, f.right.ID); len(targetFiles) != 1 {
		t.Errorf("target book files = %+v, want only the audiobook it already had", targetFiles)
	}
}
