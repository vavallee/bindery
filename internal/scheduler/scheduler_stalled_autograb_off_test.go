package scheduler

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/models"
)

// TestSearchWanted_AutoGrabDisabled verifies the autoGrab kill-switch short-circuits.
func TestSearchWanted_AutoGrabDisabled(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	settings := db.NewSettingsRepo(database)
	_ = settings.Set(ctx, "autoGrab.enabled", "false")

	s := &Scheduler{
		books:    db.NewBookRepo(database),
		settings: settings,
	}
	// Should return without touching books; setting nil searcher would panic otherwise.
	s.searchWanted()
}

// TestHandleStalledDownload_NoBookID exercises the early-exit when a download
// has no associated book.
func TestHandleStalledDownload_NoBookID(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	downloads := db.NewDownloadRepo(database)
	dl := &models.Download{
		GUID:     "orphan-guid",
		Title:    "Orphan Stalled",
		Status:   models.DownloadStatusDownloading,
		Protocol: "torrent",
	}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatalf("create: %v", err)
	}

	s := &Scheduler{
		downloads: downloads,
		blocklist: db.NewBlocklistRepo(database),
		history:   db.NewHistoryRepo(database),
	}
	// BookID is nil → handler sets error, records history, skips re-search.
	s.handleStalledDownload(ctx, dl, nil, downloader.StallClientReported)

	// Confirm the download was marked failed.
	got, err := downloads.GetByGUID(ctx, "orphan-guid")
	if err != nil || got == nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.ErrorMessage == "" {
		t.Error("expected error_message to be set")
	}
}

// TestHandleStalledDownload_AutoGrabDisabled verifies the re-search is skipped
// when autoGrab.enabled=false, even with a valid book.
func TestHandleStalledDownload_AutoGrabDisabled(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatalf("OpenMemory: %v", err)
	}
	defer database.Close()

	ctx := context.Background()
	authors := db.NewAuthorRepo(database)
	books := db.NewBookRepo(database)
	downloads := db.NewDownloadRepo(database)
	settings := db.NewSettingsRepo(database)

	a := &models.Author{ForeignID: "OL-AS", Name: "A", SortName: "A", MetadataProvider: "ol", Monitored: true}
	if err := authors.Create(ctx, a); err != nil {
		t.Fatalf("author create: %v", err)
	}
	book := &models.Book{
		ForeignID: "OL-BS", AuthorID: a.ID, Title: "Stalled Book",
		SortTitle: "Stalled Book", Status: models.BookStatusWanted,
		Genres: []string{}, MetadataProvider: "ol", Monitored: true,
	}
	if err := books.Create(ctx, book); err != nil {
		t.Fatalf("book create: %v", err)
	}

	_ = settings.Set(ctx, "autoGrab.enabled", "false")

	dl := &models.Download{
		GUID:     "stalled-guid",
		BookID:   &book.ID,
		Title:    "Stalled Release",
		Status:   models.DownloadStatusDownloading,
		Protocol: "torrent",
	}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatalf("dl create: %v", err)
	}

	s := &Scheduler{
		downloads: downloads,
		blocklist: db.NewBlocklistRepo(database),
		history:   db.NewHistoryRepo(database),
		books:     books,
		settings:  settings,
	}
	s.handleStalledDownload(ctx, dl, nil, downloader.StallClientReported)

	// Download should be marked with an error and book lookup path executed,
	// then the autoGrab=false early-return should have prevented the re-search.
	got, err := downloads.GetByGUID(ctx, "stalled-guid")
	if err != nil || got == nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.ErrorMessage == "" {
		t.Error("expected error_message after stall handling")
	}
}
