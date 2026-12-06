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
