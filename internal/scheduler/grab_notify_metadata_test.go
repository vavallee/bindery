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

func TestSearchAndGrabFormat_EventGrabbedPreservesRawAuthor(t *testing.T) {
	t.Run("raw markup in author stays untouched while new fields are sanitised", func(t *testing.T) {
		f := newRegrabFixture(t)
		ctx := context.Background()
		spy := &spyNotifier{}
		f.s.WithNotifier(spy)

		rawAuthor := "Regrab <@U123> [Author]"
		a, err := f.s.authors.GetByID(ctx, f.book.AuthorID)
		if err != nil || a == nil {
			t.Fatalf("get author: %v (%v)", a, err)
		}
		a.Name = rawAuthor
		if err := f.s.authors.Update(ctx, a); err != nil {
			t.Fatalf("update author: %v", err)
		}

		f.book.Title = "Regrab Book @everyone"
		f.book.Description = "<p>See <a href=\"https://evil.example\">@here</a> [notes].</p>"
		searcher := f.s.searcher.(*fixedResultsSearcher)
		searcher.results[0].Title = rawAuthor + " - " + f.book.Title + " [EPUB]"
		searcher.results[0].Size = 1024000

		f.s.searchAndGrabFormat(ctx, f.book, models.MediaTypeEbook, nil)

		call := spy.lookup(notifierEventGrabbed)
		if call == nil {
			t.Fatalf("expected %q notification, got %+v", notifierEventGrabbed, spy.calls)
		}
		if got := call.payload["author"]; got != rawAuthor {
			t.Errorf("payload[author] = %#v, want raw %q", got, rawAuthor)
		}
		if got, _ := call.payload["bookTitle"].(string); got == f.book.Title || got == "" {
			t.Errorf("payload[bookTitle] = %q, want SafeText-sanitised non-empty title", got)
		}
		if got, _ := call.payload["description"].(string); got == "" || got == f.book.Description {
			t.Errorf("payload[description] = %q, want stripped & sanitised description", got)
		}
	})

	t.Run("empty author name is still always sent as empty string", func(t *testing.T) {
		f := newRegrabFixture(t)
		ctx := context.Background()
		spy := &spyNotifier{}
		f.s.WithNotifier(spy)
		f.s.authors = nil

		searcher := f.s.searcher.(*fixedResultsSearcher)
		searcher.results[0].Title = "Regrab Book [EPUB]"
		searcher.results[0].Size = 1024000

		f.s.searchAndGrabFormat(ctx, f.book, models.MediaTypeEbook, nil)

		call := spy.lookup(notifierEventGrabbed)
		if call == nil {
			t.Fatalf("expected %q notification, got %+v", notifierEventGrabbed, spy.calls)
		}
		if v, ok := call.payload["author"]; !ok || v != "" {
			t.Errorf("payload[author] = (%#v, %v), want (\"\", true)", v, ok)
		}
		if call.payload["authorId"] != f.book.AuthorID {
			t.Errorf("payload[authorId] = %#v, want %d", call.payload["authorId"], f.book.AuthorID)
		}
		if call.payload["bookId"] != f.book.ID {
			t.Errorf("payload[bookId] = %#v, want %d", call.payload["bookId"], f.book.ID)
		}
	})
}
