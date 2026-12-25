package db

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// A re-grabbed row is a new attempt: it must not carry the previous hand off's
// stamp, or a scan could retire it on a file from before it was handed off
// (#4257).
func TestRetryImportedClearsHandedOffAt(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	repo := NewDownloadRepo(database)

	dl := &models.Download{GUID: "g", Title: "t", Status: models.StateImported, Protocol: "torrent"}
	if err := repo.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	if err := repo.SetHandedOffAt(ctx, dl.ID, at); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetByID(ctx, dl.ID)
	if err != nil || got.HandedOffAt == nil || !got.HandedOffAt.Equal(at) {
		t.Fatalf("handedOffAt = %+v, %v; want %v", got, err, at)
	}
	if ok, err := repo.RetryImported(ctx, got); err != nil || !ok {
		t.Fatalf("retry = %v, %v", ok, err)
	}
	after, err := repo.GetByID(ctx, dl.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.HandedOffAt != nil || got.HandedOffAt != nil {
		t.Errorf("handedOffAt survived the re-grab: stored %v, in memory %v", after.HandedOffAt, got.HandedOffAt)
	}
}

// A hand off records the format it dropped on a row that has none, as a
// manual import's row is created (#4649), and never overwrites the format a
// grab stamped, even when the caller's copy of the row is stale.
func TestStampMediaTypeIfUnset(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	repo := NewDownloadRepo(database)

	mediaType := func(id int64) string {
		t.Helper()
		got, err := repo.GetByID(ctx, id)
		if err != nil || got == nil {
			t.Fatalf("get download %d: %v", id, err)
		}
		return got.MediaType
	}

	manual := &models.Download{GUID: "manual", Title: "t", Status: models.StateImporting}
	grab := &models.Download{GUID: "grab", Title: "t", Status: models.StateImporting, MediaType: models.MediaTypeEbook}
	for _, dl := range []*models.Download{manual, grab} {
		if err := repo.Create(ctx, dl); err != nil {
			t.Fatal(err)
		}
	}

	stamped, err := repo.StampMediaTypeIfUnset(ctx, manual.ID, models.MediaTypeAudiobook)
	if err != nil || !stamped {
		t.Fatalf("unset row: stamped = %v, %v; want true", stamped, err)
	}
	if got := mediaType(manual.ID); got != models.MediaTypeAudiobook {
		t.Errorf("unset row media type = %q, want audiobook", got)
	}

	for _, id := range []int64{manual.ID, grab.ID} {
		stamped, err := repo.StampMediaTypeIfUnset(ctx, id, "other")
		if err != nil || stamped {
			t.Errorf("row %d already stamped: stamped = %v, %v; want false", id, stamped, err)
		}
	}
	if got := mediaType(manual.ID); got != models.MediaTypeAudiobook {
		t.Errorf("second stamp overwrote the first: %q", got)
	}
	if got := mediaType(grab.ID); got != models.MediaTypeEbook {
		t.Errorf("stamp overwrote the grab's format: %q", got)
	}
}

// A failed write is reported, not taken for "already stamped".
func TestStampMediaTypeIfUnsetReportsAWriteError(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	repo := NewDownloadRepo(database)

	dl := &models.Download{GUID: "g", Title: "t", Status: models.StateImporting}
	if err := repo.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	if _, err := database.ExecContext(ctx, `CREATE TRIGGER refuse_media_type BEFORE UPDATE OF media_type ON downloads
		BEGIN SELECT RAISE(ABORT, 'media type write refused'); END`); err != nil {
		t.Fatal(err)
	}
	if stamped, err := repo.StampMediaTypeIfUnset(ctx, dl.ID, models.MediaTypeEbook); err == nil || stamped {
		t.Errorf("stamped = %v, err = %v; want false and the write error", stamped, err)
	}
}
