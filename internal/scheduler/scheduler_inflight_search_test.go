package scheduler

import (
	"context"
	"reflect"
	"testing"

	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/searchruns"
)

// #4257: with import.mode=external a finished download parks in importExternal
// and the book stays wanted until a library scan reconciles the file. The
// wanted sweep already skips that format; a Search or Monitor click used to
// pass through and grab a different release for it.
func TestSearchAndGrabBook_SkipsAFormatWithAHandOffOutstanding(t *testing.T) {
	for _, status := range []models.DownloadState{
		models.StateImportExternal, models.StateImportHeld, models.StateDownloading,
	} {
		t.Run(string(status), func(t *testing.T) {
			f := newRegrabFixture(t)
			store := searchruns.NewStore(10, searchruns.DefaultTTL)
			f.s.WithSearchRuns(store)
			runID := store.Start(f.bob, f.book.ID, "book")
			ctx := searchruns.WithRunID(context.Background(), runID)

			// The first grab, already handed off. It has a different GUID
			// from the release the indexer returns now.
			first := &models.Download{
				GUID: "g-4257-first", BookID: &f.book.ID, OwnerUserID: f.bob,
				Title: "Regrab Book.first.epub", NZBURL: "http://old.example/old.nzb",
				Status: status, Protocol: "usenet",
			}
			if err := f.downloads.Create(ctx, first); err != nil {
				t.Fatal(err)
			}

			f.s.SearchAndGrabBook(ctx, f.book)

			if n := f.adds.Load(); n != 0 {
				t.Fatalf("a second release was sent to the client (%d requests) while the first is %s", n, status)
			}
			if got, err := f.downloads.GetByGUID(ctx, regrabGUID); err != nil || got != nil {
				t.Errorf("no row for the new release expected, got %+v, %v", got, err)
			}
			run, ok := store.Get(runID, 0)
			if !ok || run.State != searchruns.StateFinished || run.Outcome != OutcomeInFlight {
				t.Errorf("want a finished run with outcome %q, got %+v", OutcomeInFlight, run)
			}
		})
	}
}

// A book whose earlier download is dead (failed) still gets searched: only
// formats that are on their way are skipped.
func TestSearchAndGrabBook_StillGrabsWhenTheEarlierDownloadFailed(t *testing.T) {
	f := newRegrabFixture(t)
	ctx := context.Background()
	failed := &models.Download{
		GUID: "g-4257-failed", BookID: &f.book.ID, OwnerUserID: f.bob,
		Title: "Regrab Book.first.epub", NZBURL: "http://old.example/old.nzb",
		Status: models.StateFailed, Protocol: "usenet",
	}
	if err := f.downloads.Create(ctx, failed); err != nil {
		t.Fatal(err)
	}

	f.s.SearchAndGrabBook(ctx, f.book)

	if n := f.adds.Load(); n != 1 {
		t.Fatalf("expected the release to be grabbed once, got %d requests", n)
	}
}

// formatsNotInFlight is the one rule the sweep and SearchAndGrabBook share.
func TestFormatsNotInFlight(t *testing.T) {
	both := models.Book{MediaType: models.MediaTypeBoth, Status: models.BookStatusWanted}
	ebook := models.Book{MediaType: models.MediaTypeEbook, Status: models.BookStatusWanted}
	tests := []struct {
		name string
		book models.Book
		held map[string]bool
		want []string
	}{
		{"nothing in flight", both, nil, []string{models.MediaTypeEbook, models.MediaTypeAudiobook}},
		{"ebook in flight, audiobook still needed", both,
			map[string]bool{models.MediaTypeEbook: true}, []string{models.MediaTypeAudiobook}},
		{"both in flight", both,
			map[string]bool{models.MediaTypeEbook: true, models.MediaTypeAudiobook: true}, nil},
		{"undetermined format blocks the whole book", both, map[string]bool{"": true}, nil},
		{"single-format book with any download in flight", ebook,
			map[string]bool{models.MediaTypeAudiobook: true}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, skip := formatsNotInFlight(&tt.book, tt.held)
			if len(got) == 0 {
				got = nil
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
			if (got == nil) != (skip != "") {
				t.Errorf("a reason must come back exactly when nothing is left, got formats %v reason %q", got, skip)
			}
		})
	}
}

// A handed off ebook whose title names no format must not stop the audiobook
// of a dual format book from being searched.
func TestDownloadMediaType_UsesTheGrabStamp(t *testing.T) {
	for _, mediaType := range []string{models.MediaTypeEbook, models.MediaTypeAudiobook} {
		got := downloadMediaType(&models.Download{Title: "Regrab Author - Regrab Book", MediaType: mediaType})
		if got != mediaType {
			t.Errorf("downloadMediaType with stamp %q = %q", mediaType, got)
		}
	}
}
