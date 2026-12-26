package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

func TestSearchAndGrabFormat_EventGrabbedMetadataEbook(t *testing.T) {
	f := newRegrabFixture(t)
	ctx := context.Background()
	spy := &spyNotifier{}
	f.s.WithNotifier(spy)

	releaseDate := time.Date(1965, 8, 1, 0, 0, 0, 0, time.UTC)
	f.book.MediaType = models.MediaTypeBoth
	f.book.Description = "<p>A desert planet called <b>Arrakis</b>.</p>"
	f.book.ReleaseDate = &releaseDate
	f.book.ImageURL = "https://covers.openlibrary.org/b/id/8675309-L.jpg"
	f.book.Narrator = "Scott Brick, Orlagh Cassidy"

	searcher := f.s.searcher.(*fixedResultsSearcher)
	searcher.results[0].Title = "Regrab Author - Regrab Book [EPUB]"
	searcher.results[0].Size = 2048000

	f.s.searchAndGrabFormat(ctx, f.book, models.MediaTypeEbook, nil)

	if n := f.adds.Load(); n != 1 {
		t.Fatalf("expected one send to the client, got %d", n)
	}
	call := spy.lookup(notifierEventGrabbed)
	if call == nil {
		t.Fatalf("expected %q notification, got %+v", notifierEventGrabbed, spy.calls)
	}

	want := map[string]any{
		"title":       "Regrab Author - Regrab Book [EPUB]",
		"size":        int64(2048000),
		"author":      "Regrab Author",
		"authorId":    f.book.AuthorID,
		"bookId":      f.book.ID,
		"bookTitle":   "Regrab Book",
		"mediaType":   models.MediaTypeEbook,
		"releaseDate": "1965-08-01",
		"description": "A desert planet called Arrakis.",
		"imageUrl":    "https://covers.openlibrary.org/b/id/8675309-L.jpg",
	}
	for k, v := range want {
		if got := call.payload[k]; got != v {
			t.Errorf("payload[%q] = %#v, want %#v", k, got, v)
		}
	}
	if got, ok := call.payload["narrator"]; ok {
		t.Errorf("ebook grab must omit narrator, got %#v", got)
	}
}

func TestSearchAndGrabFormat_EventGrabbedMetadataAudiobook(t *testing.T) {
	f := newRegrabFixture(t)
	ctx := context.Background()
	spy := &spyNotifier{}
	f.s.WithNotifier(spy)

	releaseDate := time.Date(1965, 8, 1, 0, 0, 0, 0, time.UTC)
	f.book.MediaType = models.MediaTypeAudiobook
	f.book.Description = "Desert planet audiobook."
	f.book.ReleaseDate = &releaseDate
	f.book.ImageURL = "bindery-cover:deadbeef.jpg"
	f.book.Narrator = "Scott Brick, Orlagh Cassidy"

	searcher := f.s.searcher.(*fixedResultsSearcher)
	searcher.results[0].Title = "Regrab Author - Regrab Book [M4B]"
	searcher.results[0].Size = 409600000

	f.s.searchAndGrabFormat(ctx, f.book, models.MediaTypeAudiobook, nil)

	if n := f.adds.Load(); n != 1 {
		t.Fatalf("expected one send to the client, got %d", n)
	}
	call := spy.lookup(notifierEventGrabbed)
	if call == nil {
		t.Fatalf("expected %q notification, got %+v", notifierEventGrabbed, spy.calls)
	}

	want := map[string]any{
		"title":       "Regrab Author - Regrab Book [M4B]",
		"size":        int64(409600000),
		"author":      "Regrab Author",
		"authorId":    f.book.AuthorID,
		"bookId":      f.book.ID,
		"bookTitle":   "Regrab Book",
		"mediaType":   models.MediaTypeAudiobook,
		"releaseDate": "1965-08-01",
		"description": "Desert planet audiobook.",
		"narrator":    "Scott Brick, Orlagh Cassidy",
	}
	for k, v := range want {
		if got := call.payload[k]; got != v {
			t.Errorf("payload[%q] = %#v, want %#v", k, got, v)
		}
	}
	if got, ok := call.payload["imageUrl"]; ok {
		t.Errorf("local bindery-cover image must be omitted, got %#v", got)
	}
}
