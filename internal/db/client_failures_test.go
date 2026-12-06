package db

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

func TestClientFailureQueries(t *testing.T) {
	ctx := context.Background()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	history, downloads := NewHistoryRepo(database), NewDownloadRepo(database)

	author := &models.Author{Name: "A", ForeignID: "a", SortName: "A"}
	if err := NewAuthorRepo(database).Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{AuthorID: author.ID, Title: "B", ForeignID: "b", Status: "wanted", MediaType: models.MediaTypeEbook}
	if err := NewBookRepo(database).Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	client := &models.DownloadClient{Name: "sab", Type: "sabnzbd", Host: "h", Port: 1, Enabled: true}
	if err := NewDownloadClientRepo(database).Create(ctx, client); err != nil {
		t.Fatal(err)
	}
	dl := &models.Download{GUID: "g", Title: "T", Status: models.StateDownloading, Protocol: "usenet", BookID: &book.ID, DownloadClientID: &client.ID}
	if err := downloads.Create(ctx, dl); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := database.Exec(`UPDATE downloads SET media_type = 'ebook', completed_at = ?, imported_at = ?`, now, now); err != nil {
		t.Fatal(err)
	}
	add := func(eventType, data string) {
		t.Helper()
		if err := history.Create(ctx, &models.HistoryEvent{BookID: &book.ID, EventType: eventType, SourceTitle: "T", Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	hourAgo := now.Add(-time.Hour)

	if at, err := history.LastClientBlock(ctx, book.ID, "ebook", "autoBlocked", "usenet"); err != nil || !at.IsZero() {
		t.Fatalf("LastClientBlock with no block = %v, %v", at, err)
	}
	failure := `{"guid":"g","class":"clientProcess","clientId":"1","autoBlocked":"usenet","mediaType":"ebook"}`
	add(models.HistoryEventDownloadFailed, failure)
	add(models.HistoryEventBookImported, `{"guid":"g"}`)
	add(models.HistoryEventDownloadFailed, failure)
	add(models.HistoryEventDownloadFailed, failure)

	// The import ends the earlier run, and the gap folds the last two into one.
	run, err := history.ClientFailureRun(ctx, "g", "T", &book.ID, hourAgo, "clientProcess", time.Minute)
	if err != nil || run.Count != 1 {
		t.Fatalf("ClientFailureRun = %+v, %v; want one failure", run, err)
	}
	if n, err := history.ClientFailuresElsewhere(ctx, 1, "other", []string{"clientProcess"}, hourAgo); err != nil || n != 3 {
		t.Fatalf("ClientFailuresElsewhere = %d, %v; want 3", n, err)
	}
	if at, err := history.LastClientBlock(ctx, book.ID, "ebook", "autoBlocked", "usenet"); err != nil || at.IsZero() {
		t.Fatalf("LastClientBlock = %v, %v; want a time", at, err)
	}
	for mediaType, want := range map[string]bool{"ebook": true, "audiobook": false} {
		if got, err := downloads.ClientCompletedElsewhere(ctx, client.ID, "other", mediaType, hourAgo); err != nil || got != want {
			t.Errorf("ClientCompletedElsewhere(%s) = %v, %v; want %v", mediaType, got, err, want)
		}
		if got, err := downloads.BookImportedSince(ctx, book.ID, mediaType, hourAgo); err != nil || got != want {
			t.Errorf("BookImportedSince(%s) = %v, %v; want %v", mediaType, got, err, want)
		}
	}

	database.Close()
	if _, err := history.ClientFailureRun(ctx, "g", "T", nil, hourAgo, "clientProcess", 0); err == nil {
		t.Error("ClientFailureRun on a closed database: no error")
	}
	if _, err := history.ClientFailuresElsewhere(ctx, 1, "g", nil, hourAgo); err == nil {
		t.Error("ClientFailuresElsewhere on a closed database: no error")
	}
	if _, err := history.LastClientBlock(ctx, 1, "", "k", "v"); err == nil {
		t.Error("LastClientBlock on a closed database: no error")
	}
	if _, err := downloads.ClientCompletedElsewhere(ctx, 1, "g", "", hourAgo); err == nil {
		t.Error("ClientCompletedElsewhere on a closed database: no error")
	}
	if _, err := downloads.BookImportedSince(ctx, 1, "", hourAgo); err == nil {
		t.Error("BookImportedSince on a closed database: no error")
	}
}
