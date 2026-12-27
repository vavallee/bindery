package bookhydrate

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

func assertAudiobookEdition(t *testing.T, books *db.BookRepo, ctx context.Context, book *models.Book, want string) {
	t.Helper()
	if book.AudiobookEdition != want {
		t.Errorf("in-memory audiobook edition = %q, want %q", book.AudiobookEdition, want)
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatalf("reload book: %v", err)
	}
	if stored.AudiobookEdition != want {
		t.Errorf("stored audiobook edition = %q, want %q", stored.AudiobookEdition, want)
	}
	// The signal write must not move updated_at past the value hydration
	// already published, or the next guarded write would lose.
	if stored.UpdatedAtRaw != book.UpdatedAtRaw {
		t.Errorf("updated_at moved from %q to %q", book.UpdatedAtRaw, stored.UpdatedAtRaw)
	}
}

func rawAudiobookEdition(t *testing.T, database *sql.DB, id int64) sql.NullString {
	t.Helper()
	var raw sql.NullString
	if err := database.QueryRow(`SELECT audiobook_edition FROM books WHERE id = ?`, id).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestHydrateHardcoverEditions_NoFlagAndNoEvidenceStoresNone(t *testing.T) {
	books, editions, book, ctx := newHydrateBook(t, "hc:print-only", "hardcover", models.MediaTypeAudiobook)
	before := book.UpdatedAtRaw
	fetched := []models.Edition{
		{ForeignID: "hc:hc", Title: "Hardcover", Format: "Hardcover"},
		{ForeignID: "hc:pb", Title: "Paperback", Format: "Paperback"},
		{ForeignID: "hc:k", Title: "Kindle", Format: "Kindle", IsEbook: true},
	}
	result := HydrateHardcoverEditions(ctx, Options{
		Book: book, Provider: "hardcover", Editions: editions, Books: books,
		FetchEditions: func(context.Context, string) ([]models.Edition, error) { return fetched, nil },
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	for i := range fetched {
		if fetched[i].IsAudiobook {
			t.Fatalf("edition %s IsAudiobook flipped", fetched[i].Format)
		}
	}
	if book.UpdatedAtRaw != before {
		t.Fatalf("updated_at changed from %q to %q with no book edit", before, book.UpdatedAtRaw)
	}
	assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionNone)
}

func TestHydrateHardcoverEditions_IsAudiobookFlagStoresAvailable(t *testing.T) {
	for _, format := range []string{"Libro.fm", "Digital", "Unabridged", ""} {
		t.Run(format, func(t *testing.T) {
			books, editions, book, ctx := newHydrateBook(t, "hc:flag-"+format, "hardcover", models.MediaTypeAudiobook)
			fetched := []models.Edition{
				{ForeignID: "hc:print", Title: "Print", Format: "Hardcover"},
				{ForeignID: "hc:audio", Title: "Audio", Format: format, IsAudiobook: true},
			}
			result := HydrateHardcoverEditions(ctx, Options{
				Book: book, Provider: "hardcover", Editions: editions, Books: books,
				FetchEditions: func(context.Context, string) ([]models.Edition, error) { return fetched, nil },
			})
			if result.Err != nil {
				t.Fatal(result.Err)
			}
			if !fetched[1].IsAudiobook {
				t.Fatal("IsAudiobook was cleared")
			}
			assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionAvailable)
		})
	}
}

func TestHydrateHardcoverEditions_EvidenceGainedStoresAvailable(t *testing.T) {
	t.Run("asin promotion", func(t *testing.T) {
		books, editions, book, ctx := newHydrateBook(t, "hc:asin", "hardcover", models.MediaTypeAudiobook)
		asin := "b0asin0001"
		fetched := []models.Edition{{
			ForeignID: "hc:audio", Title: "Audio", Format: "Audiobook", ASIN: &asin, IsAudiobook: false,
		}}
		result := HydrateHardcoverEditions(ctx, Options{
			Book: book, Provider: "hardcover", Editions: editions, Books: books,
			FetchEditions: func(context.Context, string) ([]models.Edition, error) { return fetched, nil },
		})
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		if fetched[0].IsAudiobook {
			t.Fatal("IsAudiobook flipped")
		}
		if book.ASIN == "" {
			t.Fatal("ASIN was not promoted")
		}
		assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionAvailable)
	})

	t.Run("duration copied from empty format", func(t *testing.T) {
		books, editions, book, ctx := newHydrateBook(t, "hc:runtime", "hardcover", models.MediaTypeAudiobook)
		fetched := []models.Edition{{
			ForeignID: "hc:runtime", Title: "Runtime", Format: "", DurationSeconds: 36000, IsAudiobook: false,
		}}
		result := HydrateHardcoverEditions(ctx, Options{
			Book: book, Provider: "hardcover", Editions: editions, Books: books,
			FetchEditions: func(context.Context, string) ([]models.Edition, error) { return fetched, nil },
		})
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		if fetched[0].IsAudiobook {
			t.Fatal("IsAudiobook flipped")
		}
		if book.DurationSeconds != 36000 {
			t.Fatalf("duration = %d, want 36000 copied onto the book", book.DurationSeconds)
		}
		assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionAvailable)
	})
}

func TestHydrateHardcoverEditions_AudioMarkerWithoutEvidenceStoresNone(t *testing.T) {
	books, editions, book, ctx := newHydrateBook(t, "hc:marker", "hardcover", models.MediaTypeAudiobook)
	fetched := []models.Edition{{
		ForeignID: "hc:audio", Title: "Audio", Format: "Audiobook", Language: "eng", IsAudiobook: false,
	}}
	result := HydrateHardcoverEditions(ctx, Options{
		Book: book, Provider: "hardcover", Editions: editions, Books: books,
		FetchEditions: func(context.Context, string) ([]models.Edition, error) { return fetched, nil },
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if fetched[0].IsAudiobook {
		t.Fatal("IsAudiobook flipped")
	}
	if book.Language == "" {
		t.Fatal("language was not copied; the audio-shaped edition was not applied")
	}
	if book.ASIN != "" || book.DurationSeconds > 0 || book.Narrator != "" {
		t.Fatalf("book gained audio evidence it should not have: asin %q duration %d narrator %q", book.ASIN, book.DurationSeconds, book.Narrator)
	}
	assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionNone)
}

func TestHydrateHardcoverEditions_LoadedIdentifierStoresAvailable(t *testing.T) {
	books, editions, book, ctx := newHydrateBook(t, "hc:idents", "hardcover", models.MediaTypeAudiobook)
	book.Identifiers = []models.BookIdentifier{{Provider: "Audible", ForeignID: "B0IDENT"}}
	fetched := []models.Edition{{
		ForeignID: "hc:audio", Title: "Audio", Format: "Audiobook", Language: "eng", IsAudiobook: false,
	}}
	result := HydrateHardcoverEditions(ctx, Options{
		Book: book, Provider: "hardcover", Editions: editions, Books: books,
		FetchEditions: func(context.Context, string) ([]models.Edition, error) { return fetched, nil },
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if book.ASIN != "" || book.DurationSeconds > 0 || book.Narrator != "" {
		t.Fatalf("audio evidence other than the identifier: asin %q duration %d narrator %q", book.ASIN, book.DurationSeconds, book.Narrator)
	}
	assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionAvailable)
}

func TestHydrateHardcoverEditions_AudibleIdentityStoresAvailable(t *testing.T) {
	t.Run("provider", func(t *testing.T) {
		books, editions, book, ctx := newHydrateBook(t, "OL-AUD", "Audible", models.MediaTypeAudiobook)
		result := HydrateHardcoverEditions(ctx, Options{
			Book: book, Provider: "hardcover", Editions: editions, Books: books,
			FetchEditions: func(context.Context, string) ([]models.Edition, error) {
				return []models.Edition{{ForeignID: "hc:print", Title: "Print", Format: "Hardcover"}}, nil
			},
		})
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionAvailable)
	})
	t.Run("foreign id", func(t *testing.T) {
		books, editions, book, ctx := newHydrateBook(t, "audnex:work", "hardcover", models.MediaTypeAudiobook)
		result := HydrateHardcoverEditions(ctx, Options{
			Book: book, Provider: "hardcover", Editions: editions, Books: books,
			FetchEditions: func(context.Context, string) ([]models.Edition, error) {
				return []models.Edition{{ForeignID: "hc:print", Title: "Print", Format: "Paperback"}}, nil
			},
		})
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		assertAudiobookEdition(t, books, ctx, book, models.AudiobookEditionAvailable)
	})
}

func TestHydrateHardcoverEditions_EmptyListClearsPriorNone(t *testing.T) {
	books, editions, book, ctx, database := newHydrateBookWithDB(t, "hc:empty", "hardcover", models.MediaTypeAudiobook)
	book.ASIN = "B0STILLSET"
	if err := books.Update(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	fresh, err := books.GetByID(ctx, book.ID)
	if err != nil || fresh == nil {
		t.Fatal(err)
	}
	result := HydrateHardcoverEditions(ctx, Options{
		Book: fresh, Provider: "hardcover", Editions: editions, Books: books,
		FetchEditions: func(context.Context, string) ([]models.Edition, error) { return nil, nil },
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if fresh.ASIN != "B0STILLSET" {
		t.Fatalf("ASIN = %q, want it left in place", fresh.ASIN)
	}
	assertAudiobookEdition(t, books, ctx, fresh, "")
	if raw := rawAudiobookEdition(t, database, book.ID); raw.Valid {
		t.Fatalf("column = %q, want NULL", raw.String)
	}
}

func TestHydrateHardcoverEditions_FetchErrorKeepsPriorNone(t *testing.T) {
	books, editions, book, ctx := newHydrateBook(t, "hc:err", "hardcover", models.MediaTypeAudiobook)
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	fresh, err := books.GetByID(ctx, book.ID)
	if err != nil || fresh == nil {
		t.Fatal(err)
	}
	before := fresh.UpdatedAtRaw
	result := HydrateHardcoverEditions(ctx, Options{
		Book: fresh, Provider: "hardcover", Editions: editions, Books: books,
		FetchEditions: func(context.Context, string) ([]models.Edition, error) {
			return nil, errors.New("hardcover down")
		},
	})
	if result.Err == nil {
		t.Fatal("expected the fetch error")
	}
	if fresh.UpdatedAtRaw != before {
		t.Fatalf("updated_at changed from %q to %q", before, fresh.UpdatedAtRaw)
	}
	assertAudiobookEdition(t, books, ctx, fresh, models.AudiobookEditionNone)
}

func TestHydrateHardcoverEditions_NonHardcoverDoesNotWrite(t *testing.T) {
	books, editions, book, ctx := newHydrateBook(t, "OL1W", "openlibrary", models.MediaTypeAudiobook)
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionAvailable); err != nil {
		t.Fatal(err)
	}
	fresh, err := books.GetByID(ctx, book.ID)
	if err != nil || fresh == nil {
		t.Fatal(err)
	}
	called := false
	result := HydrateHardcoverEditions(ctx, Options{
		Book: fresh, Provider: "openlibrary", Editions: editions, Books: books,
		FetchEditions: func(context.Context, string) ([]models.Edition, error) {
			called = true
			return []models.Edition{{ForeignID: "x", Title: "X", IsAudiobook: true}}, nil
		},
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if called {
		t.Fatal("fetched a non-Hardcover book")
	}
	assertAudiobookEdition(t, books, ctx, fresh, models.AudiobookEditionAvailable)
}

func TestHydrateHardcoverEditions_NilFetcherDoesNotWrite(t *testing.T) {
	books, editions, book, ctx := newHydrateBook(t, "hc:nil-fetch", "hardcover", models.MediaTypeAudiobook)
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	fresh, err := books.GetByID(ctx, book.ID)
	if err != nil || fresh == nil {
		t.Fatal(err)
	}
	result := HydrateHardcoverEditions(ctx, Options{
		Book: fresh, Provider: "hardcover", Editions: editions, Books: books,
	})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	assertAudiobookEdition(t, books, ctx, fresh, models.AudiobookEditionNone)
}

func TestEditionsOnly_DoesNotWriteAudiobookEdition(t *testing.T) {
	books, editions, book, ctx := newHydrateBook(t, "hc:editions-only", "hardcover", models.MediaTypeAudiobook)
	if err := books.SetAudiobookEdition(ctx, book.ID, models.AudiobookEditionNone); err != nil {
		t.Fatal(err)
	}
	hydrate := EditionsOnly(editions, func(context.Context, string) ([]models.Edition, error) {
		return []models.Edition{{ForeignID: "hc:audio", Title: "Audio", Format: "Libro.fm", IsAudiobook: true}}, nil
	})
	if err := hydrate(ctx, book); err != nil {
		t.Fatal(err)
	}
	stored, err := books.GetByID(ctx, book.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.AudiobookEdition != models.AudiobookEditionNone {
		t.Fatalf("editions-only wrote %q, want the previous none left in place", stored.AudiobookEdition)
	}
}
