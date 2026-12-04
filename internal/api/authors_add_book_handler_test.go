package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

func TestAddBook_DoesNotResolveOtherUsersAlternateAuthorIdentifier(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatalf("create alice: %v", err)
	}
	bob, err := users.Create(ctx, "bob", "h2")
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	aliceAuthor := &models.Author{
		ForeignID:        "OL-ALICE",
		Name:             "Alice Author",
		SortName:         "Author, Alice",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.CreateForUser(ctx, aliceAuthor, alice.ID); err != nil {
		t.Fatalf("seed alice author: %v", err)
	}
	if err := authorRepo.UpsertAuthorIdentifier(ctx, aliceAuthor.ID, "hc:alice-author"); err != nil {
		t.Fatalf("seed alice identifier: %v", err)
	}
	provider := &searchableAuthorProvider{
		stubMetaProvider: stubMetaProvider{name: "hardcover"},
		authors: map[string]*models.Author{
			"hc:alice-author": {
				ForeignID:        "hc:alice-author",
				Name:             "Alice Author",
				SortName:         "Author, Alice",
				MetadataProvider: "hardcover",
			},
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "hc:book-one",
		"foreignAuthorId": "hc:alice-author",
		"authorName":      "Alice Author",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).
		WithContext(auth.WithUserID(context.Background(), bob.ID))
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	// Alice's alternate id no longer blocks bob with a 409 (#3555): bob's add
	// goes ahead with his own author row. The stub has no such book, so the
	// add ends in 404 and the orphan cleanup removes bob's empty row. What
	// matters is that it never resolved to alice's author.
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 from the stub's missing book, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Alice Author") || strings.Contains(rec.Body.String(), "OL-ALICE") {
		t.Fatalf("response leaked alice's author: %s", rec.Body.String())
	}
	if books, _ := bookRepo.ListByAuthor(ctx, aliceAuthor.ID); len(books) != 0 {
		t.Fatalf("bob's add filed books under alice's author: %+v", books)
	}
	if got, err := authorRepo.GetByForeignIDForUser(ctx, "hc:alice-author", bob.ID); err != nil || got != nil {
		t.Fatalf("bob's empty author row survived the failed add: %+v err=%v", got, err)
	}
	if got, err := authorRepo.GetByID(ctx, aliceAuthor.ID); err != nil || got == nil || got.ForeignID != "OL-ALICE" {
		t.Fatalf("alice author after AddBook = %+v err=%v", got, err)
	}
}

func TestAddBook_DirectInsertCoversAlternateAuthorIdentifier(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	existing := &models.Author{
		ForeignID:        "OL-ALICE",
		Name:             "Alice Author",
		SortName:         "Author, Alice",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, existing); err != nil {
		t.Fatalf("seed author: %v", err)
	}
	if err := authorRepo.UpsertAuthorIdentifier(ctx, existing.ID, "hc:alice-author"); err != nil {
		t.Fatalf("seed author identifier: %v", err)
	}
	primary := &models.Book{
		ForeignID:        "hc:book-one",
		Title:            "Book One",
		SortTitle:        "Book One",
		Status:           models.BookStatusWanted,
		Genres:           []string{},
		MetadataProvider: "hardcover",
	}
	provider := &stubMetaProvider{
		name:  "hardcover",
		works: nil,
		getBookByID: map[string]*models.Book{
			"hc:book-one": primary,
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "hc:book-one",
		"foreignAuthorId": "hc:alice-author",
		"authorName":      "Alice Author",
	})
	parent, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).WithContext(parent)
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := bookRepo.GetByForeignID(ctx, "hc:book-one")
	if err != nil || got == nil {
		t.Fatalf("book after AddBook = %+v err=%v, want persisted", got, err)
	}
	if got.AuthorID != existing.ID {
		t.Fatalf("book author_id = %d, want existing author %d", got.AuthorID, existing.ID)
	}
	if !got.Monitored {
		t.Fatalf("book should be monitored after AddBook success")
	}
	authors, err := authorRepo.List(ctx)
	if err != nil {
		t.Fatalf("List authors: %v", err)
	}
	if len(authors) != 1 {
		t.Fatalf("authors = %d, want existing author reused", len(authors))
	}
}

// TestAddBook_InvalidMediaTypeRejected pins the request validation for the
// optional mediaType field (#1397): anything outside ebook/audiobook/both
// fails fast with a 400 before any author/book work happens.
func TestAddBook_InvalidMediaTypeRejected(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(&stubMetaProvider{name: "openlibrary"}), nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL-BOOK",
		"foreignAuthorId": "OL-AUTHOR",
		"mediaType":       "paperback",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mediaType, got %d: %s", rec.Code, rec.Body.String())
	}
}

// TestAddBook_MediaTypeOverridesProvider verifies the explicit request
// choice (#1397) wins over the provider's media type on the direct-insert
// path and is persisted on the final monitored book.
func TestAddBook_MediaTypeOverridesProvider(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	ctx := context.Background()
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	existing := &models.Author{
		ForeignID:        "OL-ALICE",
		Name:             "Alice Author",
		SortName:         "Author, Alice",
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}
	if err := authorRepo.Create(ctx, existing); err != nil {
		t.Fatalf("seed author: %v", err)
	}
	if err := authorRepo.UpsertAuthorIdentifier(ctx, existing.ID, "hc:alice-author"); err != nil {
		t.Fatalf("seed author identifier: %v", err)
	}
	primary := &models.Book{
		ForeignID:        "hc:book-one",
		Title:            "Book One",
		SortTitle:        "Book One",
		Status:           models.BookStatusWanted,
		Genres:           []string{},
		MediaType:        models.MediaTypeEbook, // provider says ebook; request forces audiobook
		MetadataProvider: "hardcover",
	}
	provider := &stubMetaProvider{
		name:  "hardcover",
		works: nil,
		getBookByID: map[string]*models.Book{
			"hc:book-one": primary,
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "hc:book-one",
		"foreignAuthorId": "hc:alice-author",
		"authorName":      "Alice Author",
		"mediaType":       models.MediaTypeAudiobook,
	})
	parent, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).WithContext(parent)
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := bookRepo.GetByForeignID(ctx, "hc:book-one")
	if err != nil || got == nil {
		t.Fatalf("book after AddBook = %+v err=%v, want persisted", got, err)
	}
	if got.MediaType != models.MediaTypeAudiobook {
		t.Fatalf("book mediaType = %q, want %q (request override)", got.MediaType, models.MediaTypeAudiobook)
	}
	if !got.Monitored {
		t.Fatalf("book should be monitored after AddBook success")
	}
}

// TestAddBook_OrphanAuthorDeletedOnTimeout is the end-to-end guarantee
// for issue #667. With a DNB-shaped synthetic author ID, the
// (legacy-flow) async fetch returns zero books deterministically and the
// poll loop times out. Before this fix the author row stayed in the DB
// forever; now the deferred cleanup removes it. We short-circuit the
// poll with a fast ctx cancel rather than waiting the full 15s.
func TestAddBook_OrphanAuthorDeletedOnTimeout(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	// stubMetaProvider.GetAuthorWorks returns empty by default, which
	// exactly mirrors what DNB's GetAuthorWorks now does for synthetic
	// IDs. The poll loop will never see a book.
	stub := &stubMetaProvider{works: nil}
	agg := metadata.NewAggregator(stub)

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "dnb:doesnotexist",
		"foreignAuthorId": "dnb:author:phantom-author",
		"authorName":      "Phantom Author",
	})

	// Short-deadline context so the poll loop's ctx.Done() branch fires
	// in ~50ms instead of the hardcoded 15s. The defer should still
	// run after the 504 response.
	parent, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).WithContext(parent)
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	// Either 504 (ctx cancel) or 404 (poll deadline) is acceptable —
	// both must trigger the orphan cleanup.
	if rec.Code != http.StatusGatewayTimeout && rec.Code != http.StatusNotFound {
		t.Fatalf("expected 504 or 404, got %d: %s", rec.Code, rec.Body.String())
	}

	// Give any in-flight async goroutine a moment to drain before
	// checking; the orphan-cleanup defer ran synchronously on
	// AddBook return so the author should already be gone.
	time.Sleep(50 * time.Millisecond)

	got, _ := authorRepo.GetByForeignID(context.Background(), "dnb:author:phantom-author")
	if got != nil {
		t.Fatalf("orphan author was not cleaned up after timeout: %+v", got)
	}
}

// TestAddBook_DNBDirectInsertSucceeds is the end-to-end guarantee that
// adding a DNB-prefixed book no longer hangs on the poll loop. The
// async FetchAuthorBooks goroutine returns zero books for DNB synthetic
// IDs (correctly, since DNB SRU has no author→works endpoint); the new
// direct-insert path in AddBook fetches the requested record and
// persists it before the poll loop starts. Without this fix, the poll
// times out at 15 s and the request returns 404 — the exact failure
// zippoking saw on bindery-dev with ISBN 978-3-8449-3577-6.
func TestAddBook_DNBDirectInsertSucceeds(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	// Mirrors what DNB.GetBook returns for ISBN 978-3-8449-3577-6:
	// a *models.Book carrying its own embedded synthetic author.
	primary := &models.Book{
		ForeignID:        "dnb:1305873874",
		Title:            "Der war's",
		SortTitle:        "Der war's",
		Language:         "ger",
		Status:           models.BookStatusWanted,
		Genres:           []string{},
		MetadataProvider: "dnb",
		Monitored:        true,
	}
	stub := &stubMetaProvider{
		name:  "dnb", // aggregator routes "dnb:" prefix to a provider named "dnb"
		works: nil,   // GetAuthorWorks empty — matches real DNB short-circuit
		getBookByID: map[string]*models.Book{
			"dnb:1305873874": primary,
		},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "dnb:1305873874",
		"foreignAuthorId": "dnb:gnd:123120802",
		"authorName":      "Juli Zeh",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	// Book persisted with author linkage and marked monitored.
	got, err := bookRepo.GetByForeignID(context.Background(), "dnb:1305873874")
	if err != nil || got == nil {
		t.Fatalf("book not persisted: err=%v got=%v", err, got)
	}
	if !got.Monitored {
		t.Errorf("book should be Monitored=true after AddBook success")
	}
	if got.AuthorID == 0 {
		t.Errorf("book AuthorID should be linked to the author row")
	}

	// Author persisted with the synthetic foreign ID.
	auth, err := authorRepo.GetByForeignID(context.Background(), "dnb:gnd:123120802")
	if err != nil || auth == nil {
		t.Fatalf("author not persisted: err=%v auth=%v", err, auth)
	}
	// DNB has no author lookup by id, so the author is built from the
	// request. Its provider label must still be DNB's: it used to be stamped
	// openlibrary on a dnb: id, the mismatch behind #2117.
	if auth.MetadataProvider != "dnb" {
		t.Errorf("author metadata_provider = %q for %s, want dnb", auth.MetadataProvider, auth.ForeignID)
	}
}

// TestAddBook_NameOnlyResolvesToExistingLibraryAuthor covers the Google-Books
// add path: a result carrying an author NAME but no author ID and no ISBN (so
// resolveAuthorForBook returns nil) must still be addable. It resolves by name
// onto the user's existing author (no duplicate), direct-inserts the chosen
// edition, and stamps a media type (GB leaves it empty, which would otherwise
// mis-route the indexer search).
func TestAddBook_NameOnlyResolvesToExistingLibraryAuthor(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	// Existing library author, stored INVERTED to prove inversion-aware matching.
	existing := &models.Author{
		ForeignID: "OL564887A", Name: "Brooks, Arthur C.", SortName: "Brooks, Arthur C.",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, existing); err != nil {
		t.Fatal(err)
	}

	// A Google Books result: author name, no author ID, no ISBN editions, and no
	// media type set.
	gbBook := &models.Book{
		ForeignID: "gb:cMGGEQAAQBAJ", Title: "The Meaning of Your Life",
		SortTitle: "meaning of your life", Status: models.BookStatusWanted,
		Genres: []string{}, MetadataProvider: "googlebooks",
	}
	stub := &stubMetaProvider{
		name:        "googlebooks", // aggregator routes "gb:" to this provider
		getBookByID: map[string]*models.Book{"gb:cMGGEQAAQBAJ": gbBook},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId": "gb:cMGGEQAAQBAJ",
		"authorName":    "Arthur C. Brooks", // natural form; matches the inverted record
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	got, err := bookRepo.GetByForeignID(ctx, "gb:cMGGEQAAQBAJ")
	if err != nil || got == nil {
		t.Fatalf("book not persisted: err=%v got=%v", err, got)
	}
	if got.AuthorID != existing.ID {
		t.Errorf("book should link to the existing author %d, got %d", existing.ID, got.AuthorID)
	}
	if got.MediaType == "" {
		t.Error("media type should be stamped (not empty) so the indexer search routes correctly")
	}
	authors, err := authorRepo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 1 {
		t.Errorf("expected no duplicate author (1 total), got %d", len(authors))
	}
}

// TestAddBook_DirectInsertCoversSlowAsyncSync is the #804 regression test.
//
// Scenario from the bug report: a user adds a single book by a prolific
// author (Stephenie Meyer, 175 works). OpenLibrary's GetAuthorWorks takes
// longer than the 15s poll budget. The poll loop times out → 404 → the
// orphan-cleanup defer deletes the just-created author row → the still-
// running async goroutine then logs a FK-constraint failure for every
// book it tries to insert against the now-deleted author_id.
//
// The fix lifts the existing DNB direct-insert path so it also fires when
// the author was just created, regardless of provider. We simulate the
// slow OL by having GetAuthorWorks block past the test's wall-clock
// budget; the test asserts that AddBook still returns 201 because the
// direct-insert ran synchronously before the poll loop.
func TestAddBook_DirectInsertCoversSlowAsyncSync(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	// Mirrors OpenLibrary's response for the user's requested book.
	primary := &models.Book{
		ForeignID:        "OL12345W",
		Title:            "Twilight",
		SortTitle:        "Twilight",
		Language:         "eng",
		Status:           models.BookStatusWanted,
		Genres:           []string{},
		MetadataProvider: "openlibrary",
	}
	// works empty: simulates an OL author whose works list is still being
	// fetched when the poll loop starts. Without the direct-insert path the
	// poll would time out (no books appear) and the cleanup defer would
	// delete the just-created author.
	stub := &stubMetaProvider{
		name:  "openlibrary",
		works: nil,
		getBookByID: map[string]*models.Book{
			"OL12345W": primary,
		},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL12345W",
		"foreignAuthorId": "OL1391085A",
		"authorName":      "Stephenie Meyer",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	// 201 (not 404) proves the direct-insert ran before the poll loop —
	// without the fix, this fails with "book not found after author sync".
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	got, err := bookRepo.GetByForeignID(context.Background(), "OL12345W")
	if err != nil || got == nil {
		t.Fatalf("book not persisted: err=%v got=%v", err, got)
	}
	if !got.Monitored {
		t.Errorf("book should be Monitored=true after AddBook success")
	}
	if got.AuthorID == 0 {
		t.Errorf("book AuthorID should be linked to the author row")
	}

	// Author kept (not orphan-cleaned): the direct-insert persisted a book
	// against author.ID, so cleanupOrphanIfNoBooks sees len(books)>0 and
	// skips deletion. Before the fix, the goroutine's inserts all FK-failed
	// because the author row had already been removed.
	auth, err := authorRepo.GetByForeignID(context.Background(), "OL1391085A")
	if err != nil || auth == nil {
		t.Fatalf("author was orphan-cleaned despite direct-insert: err=%v auth=%v", err, auth)
	}
}

// TestAddBook_ExistingAuthorDirectInsertWhenSyncSkipsWork is the #1612
// regression test.
//
// Scenario from the bug report: the author already exists and their catalogue
// has been synced, but the sync deterministically skips one specific work —
// here via the allowed-languages filter (the live case was OpenLibrary's
// "Harry Potter and the Chamber of Secrets", whose work-level language was
// derived from a translated-edition sample). AddBook ran no direct insert for
// an existing author: it only polled for a row the sync refused to create, so
// every attempt returned 404 "book not found after author sync — try again
// shortly" forever, even though GetBook resolved the work fine.
//
// The test also pins the sync-side filters in place: the junk-title and
// allowed-languages skips still apply to everything the user did NOT
// explicitly pick, and the explicit add creates only the requested work.
func TestAddBook_ExistingAuthorDirectInsertWhenSyncSkipsWork(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	// The author is already in the library, added long before this request, and
	// belongs to a real user — which is what every author on a multi-user
	// install looks like.
	//
	// The owner is not incidental to this test. Seeding it through
	// CreateForUser (with a users row to satisfy the books.owner_user_id
	// foreign key) is what makes the tenancy assertion at the bottom mean
	// something: against a zero-owned author it compared 0 to 0 and would have
	// passed with tenancy inheritance deleted outright (#1760, #1843). Setting
	// the struct field alone does not work — Create writes NULL regardless.
	owner, err := db.NewUserRepo(database).Create(ctx, "reader", "hash")
	if err != nil {
		t.Fatal(err)
	}
	author := &models.Author{
		ForeignID: "OL23919A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.CreateForUser(ctx, author, owner.ID); err != nil {
		t.Fatal(err)
	}
	if author.OwnerUserID == 0 {
		t.Fatal("fixture: the author must be owned, or the tenancy assertion below is vacuous")
	}

	// The catalogue sync sees the requested work tagged with a language the
	// seeded Standard profile (allowed_languages='eng') rejects, plus a
	// junk-titled work and an allowed sibling. GetBook returns the full
	// record — mirroring the live case where /book/lookup resolved the work
	// while the add kept failing.
	requested := &models.Book{
		ForeignID: "OL82537W", Title: "Harry Potter and the Chamber of Secrets",
		SortTitle: "harry potter and the chamber of secrets", Language: "eng",
		Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary",
	}
	stub := &stubMetaProvider{
		name: "openlibrary",
		works: []models.Book{
			{ForeignID: "OL82537W", Title: "Harry Potter and the Chamber of Secrets", SortTitle: "harry potter and the chamber of secrets", Language: "spa", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			{ForeignID: "OLJUNK1W", Title: "J. K. Rowling", SortTitle: "j. k. rowling", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
			{ForeignID: "OL82563W", Title: "Harry Potter and the Prisoner of Azkaban", SortTitle: "harry potter and the prisoner of azkaban", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
		getBookByID: map[string]*models.Book{
			"OL82537W": requested,
		},
	}
	agg := metadata.NewAggregator(stub)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, nil, profileRepo, nil)

	// A prior catalogue sync ran: the allowed sibling is created, the
	// language-filtered work and the junk-titled work are skipped. This is
	// the library state the bug report's deployment was stuck in.
	h.FetchAuthorBooks(author, false, "")
	if b, _ := bookRepo.GetByForeignID(ctx, "OL82537W"); b != nil {
		t.Fatalf("precondition: sync should have language-skipped OL82537W, got %+v", b)
	}
	if b, _ := bookRepo.GetByForeignID(ctx, "OLJUNK1W"); b != nil {
		t.Fatalf("precondition: sync should have junk-skipped OLJUNK1W, got %+v", b)
	}
	if b, _ := bookRepo.GetByForeignID(ctx, "OL82563W"); b == nil {
		t.Fatal("precondition: sync should have created the allowed sibling OL82563W")
	}

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL82537W",
		"foreignAuthorId": "OL23919A",
		"authorName":      "J. K. Rowling",
		"mediaType":       models.MediaTypeEbook,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	// 201 (not 404) proves the direct insert now also covers existing
	// authors — before the fix this polled 15 s for a row nothing would
	// create and 404'd on every retry, forever.
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := bookRepo.GetByForeignID(ctx, "OL82537W")
	if err != nil || got == nil {
		t.Fatalf("book not persisted: err=%v got=%v", err, got)
	}
	if got.AuthorID != author.ID {
		t.Errorf("book should link to the existing author %d, got %d", author.ID, got.AuthorID)
	}
	if !got.Monitored {
		t.Error("book should be Monitored=true after AddBook success")
	}
	if got.MediaType != models.MediaTypeEbook {
		t.Errorf("explicit media type should win, got %q", got.MediaType)
	}
	// Tenancy (#1457): the direct-inserted row inherits the author's owner.
	// Asserted against the literal seeded owner, not just author.OwnerUserID,
	// so this cannot go vacuous again if the fixture's owner regresses to 0.
	if got.OwnerUserID != owner.ID {
		t.Errorf("book owner = %d, want the author's owner %d", got.OwnerUserID, owner.ID)
	}
	if got.OwnerUserID != author.OwnerUserID {
		t.Errorf("book owner = %d, author owner = %d", got.OwnerUserID, author.OwnerUserID)
	}

	// The explicit add must not resurrect anything the user did NOT pick:
	// the junk-titled work stays out, and no duplicate author row appeared.
	if b, _ := bookRepo.GetByForeignID(ctx, "OLJUNK1W"); b != nil {
		t.Errorf("junk-titled work must remain skipped, got %+v", b)
	}
	authors, err := authorRepo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(authors) != 1 {
		t.Errorf("expected 1 author (no duplicate), got %d", len(authors))
	}
}

// TestAddBook_DirectFetchErrorFallsBackToSyncPoll pins the failure mode of
// the (now unconditional, #1612) direct insert: when the metadata provider
// errors on the direct fetch, AddBook must log-and-continue into the poll —
// NOT fail the request — so a row produced by the catalogue sync (simulated
// here while GetBook is in flight) still completes the add.
func TestAddBook_DirectFetchErrorFallsBackToSyncPoll(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL23919A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 1)
	gate := make(chan struct{})
	stub := &stubMetaProvider{
		name:           "openlibrary",
		getBookErrByID: map[string]error{"OL82537W": errors.New("openlibrary: upstream 502")},
		getBookEntered: entered,
		getBookGate:    gate,
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, nil)

	// While the direct fetch is in flight (so strictly AFTER AddBook's
	// existing-row check saw nothing), the async catalogue sync lands the
	// row. The gate makes the interleaving deterministic — no sleeps.
	go func() {
		<-entered
		if err := bookRepo.Create(context.Background(), &models.Book{
			ForeignID: "OL82537W", AuthorID: author.ID,
			Title: "Harry Potter and the Chamber of Secrets", SortTitle: "harry potter and the chamber of secrets",
			Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook,
			Genres: []string{}, MetadataProvider: "openlibrary",
		}); err != nil {
			t.Error(err)
		}
		close(gate)
	}()

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL82537W",
		"foreignAuthorId": "OL23919A",
		"authorName":      "J. K. Rowling",
		"mediaType":       models.MediaTypeEbook,
	})
	rec := httptest.NewRecorder()
	h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 despite direct-fetch error, got %d: %s", rec.Code, rec.Body.String())
	}
	got, err := bookRepo.GetByForeignID(ctx, "OL82537W")
	if err != nil || got == nil {
		t.Fatalf("book not persisted: err=%v got=%v", err, got)
	}
	if !got.Monitored {
		t.Error("book should be Monitored=true after AddBook success")
	}
}

// TestAddBook_DirectInsertToleratesConcurrentSyncRow reproduces the race the
// direct-insert block documents: the async catalogue sync creates the row
// between AddBook's existing-row check and its books.Create, so the insert
// fails with a UNIQUE constraint. That collision must be silently tolerated —
// the poll picks up the sync's row and the request still succeeds with
// exactly one row. The stub's returned record carries an empty Status to also
// pin the wanted-status default applied before the insert attempt.
func TestAddBook_DirectInsertToleratesConcurrentSyncRow(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL23919A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{}, 1)
	gate := make(chan struct{})
	stub := &stubMetaProvider{
		name: "openlibrary",
		getBookByID: map[string]*models.Book{
			"OL82537W": {
				ForeignID: "OL82537W", Title: "Harry Potter and the Chamber of Secrets",
				SortTitle: "harry potter and the chamber of secrets", Language: "eng",
				Status: "", Genres: []string{}, MetadataProvider: "openlibrary",
			},
		},
		getBookEntered: entered,
		getBookGate:    gate,
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, nil)

	// The sync's row lands while the direct fetch is in flight — after the
	// existing-row check (which saw nothing), before books.Create (which
	// must now collide and tolerate it).
	go func() {
		<-entered
		if err := bookRepo.Create(context.Background(), &models.Book{
			ForeignID: "OL82537W", AuthorID: author.ID,
			Title: "Harry Potter and the Chamber of Secrets", SortTitle: "harry potter and the chamber of secrets",
			Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook,
			Genres: []string{}, MetadataProvider: "openlibrary",
		}); err != nil {
			t.Error(err)
		}
		close(gate)
	}()

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL82537W",
		"foreignAuthorId": "OL23919A",
		"authorName":      "J. K. Rowling",
		"mediaType":       models.MediaTypeEbook,
	})
	rec := httptest.NewRecorder()
	h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 after tolerated UNIQUE collision, got %d: %s", rec.Code, rec.Body.String())
	}
	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("expected exactly 1 row after collision, got %d", len(books))
	}
	if !books[0].Monitored {
		t.Error("book should be Monitored=true after AddBook success")
	}
}

func TestAddBook_DirectInsertHydratesMatchedHardcoverEditions(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	editionRepo := db.NewEditionRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()
	enableHardcoverFeatureForTest(t, ctx, settingsRepo)

	primaryBook := &models.Book{
		ForeignID:          "OL-TWILIGHT-W",
		Title:              "Twilight",
		SortTitle:          "Twilight",
		Language:           "eng",
		Status:             models.BookStatusWanted,
		Genres:             []string{},
		MetadataProvider:   "openlibrary",
		MediaType:          models.MediaTypeAudiobook,
		HardcoverForeignID: "hc:twilight",
	}
	primary := &stubMetaProvider{
		name:  "openlibrary",
		works: nil,
		getBookByID: map[string]*models.Book{
			"OL-TWILIGHT-W": primaryBook,
		},
	}
	audioASIN := "B000TWILIT"
	hardcover := &stubMetaProvider{
		name: "hardcover",
		editionsByBook: map[string][]models.Edition{
			"hc:twilight": {{
				ForeignID: "hc:twilight-audio",
				Title:     "Twilight",
				ASIN:      &audioASIN,
				Format:    "Audiobook",
				Monitored: true,
			}},
		},
	}
	agg := metadata.NewAggregator(primary, hardcover).WithAudnexClient(nil)
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil).
		WithHardcoverFeatureSettings(settingsRepo, true).
		WithEditionHydration(editionRepo)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL-TWILIGHT-W",
		"foreignAuthorId": "OL1391085A",
		"authorName":      "Stephenie Meyer",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	h.AddBook(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(hardcover.editionCalls) != 1 || hardcover.editionCalls[0] != "hc:twilight" {
		t.Fatalf("hardcover edition calls = %+v, want [hc:twilight]", hardcover.editionCalls)
	}
	got, err := bookRepo.GetByForeignID(ctx, "OL-TWILIGHT-W")
	if err != nil || got == nil {
		t.Fatalf("book not persisted: err=%v got=%v", err, got)
	}
	if got.ASIN != audioASIN {
		t.Fatalf("book ASIN = %q, want %q", got.ASIN, audioASIN)
	}
	editions, err := editionRepo.ListByBook(ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(editions) != 1 || editions[0].ForeignID != "hc:twilight-audio" {
		t.Fatalf("expected hydrated edition, got %+v", editions)
	}
}

// TestAddBook_MediaTypePinIsForwardedToHydration is the #2768 regression for
// the add path. The direct insert forwards an explicit request format to
// hydration as a pin, so an "ebook" the user named stays ebook even though the
// work has an audio edition; a format the provider supplied (no request value)
// is still a guess and hydration may widen it to "both" — the behaviour #1732
// and #1802 added the pin to keep for unpinned rows.
func TestAddBook_MediaTypePinIsForwardedToHydration(t *testing.T) {
	cases := []struct {
		name        string
		requestType string
		want        string
		wantASIN    string
	}{
		{
			name:        "explicit ebook is pinned",
			requestType: models.MediaTypeEbook,
			want:        models.MediaTypeEbook,
		},
		{
			name:     "provider ebook with no request value still widens",
			want:     models.MediaTypeBoth,
			wantASIN: "B2768DIRECT",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database, err := db.OpenMemory()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			database.SetMaxOpenConns(1)

			authorRepo := db.NewAuthorRepo(database)
			bookRepo := db.NewBookRepo(database)
			editionRepo := db.NewEditionRepo(database)
			settingsRepo := db.NewSettingsRepo(database)
			profileRepo := db.NewMetadataProfileRepo(database)
			ctx := context.Background()
			enableHardcoverFeatureForTest(t, ctx, settingsRepo)

			primaryBook := &models.Book{
				ForeignID:          "OL-PIN-W",
				Title:              "Pinned Book",
				SortTitle:          "Pinned Book",
				Language:           "eng",
				Status:             models.BookStatusWanted,
				Genres:             []string{},
				MetadataProvider:   "openlibrary",
				MediaType:          models.MediaTypeEbook,
				HardcoverForeignID: "hc:pinned-book",
			}
			primary := &stubMetaProvider{
				name: "openlibrary",
				getBookByID: map[string]*models.Book{
					"OL-PIN-W": primaryBook,
				},
			}
			audioASIN := "B2768DIRECT"
			hardcover := &stubMetaProvider{
				name: "hardcover",
				editionsByBook: map[string][]models.Edition{
					"hc:pinned-book": {{
						ForeignID: "hc:pinned-book-audio",
						Title:     "Pinned Book",
						ASIN:      &audioASIN,
						Format:    "Audiobook",
						Monitored: true,
					}},
				},
			}
			agg := metadata.NewAggregator(primary, hardcover).WithAudnexClient(nil)
			h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, agg, settingsRepo, profileRepo, nil).
				WithHardcoverFeatureSettings(settingsRepo, true).
				WithEditionHydration(editionRepo)

			body := map[string]any{
				"foreignBookId":   "OL-PIN-W",
				"foreignAuthorId": "OL2768A",
				"authorName":      "Pin Author",
			}
			if tc.requestType != "" {
				body["mediaType"] = tc.requestType
			}
			raw, _ := json.Marshal(body)
			rec := httptest.NewRecorder()
			h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(raw)))
			if rec.Code != http.StatusCreated {
				t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
			}

			got, err := bookRepo.GetByForeignID(ctx, "OL-PIN-W")
			if err != nil || got == nil {
				t.Fatalf("book not persisted: err=%v got=%v", err, got)
			}
			if got.MediaType != tc.want {
				t.Fatalf("MediaType = %q, want %q", got.MediaType, tc.want)
			}
			if got.ASIN != tc.wantASIN {
				t.Fatalf("ASIN = %q, want %q", got.ASIN, tc.wantASIN)
			}
			// Hydration still ran in both cases, so the media type holding is
			// the pin and not a skipped hydration.
			editions, err := editionRepo.ListByBook(ctx, got.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(editions) != 1 || editions[0].ForeignID != "hc:pinned-book-audio" {
				t.Fatalf("expected hydrated edition, got %+v", editions)
			}
		})
	}
}

// TestAddBook_DirectInsertDedupesAgainstCalibreStub pins the #1613 review
// finding: the direct insert must run the same title dedup the catalogue sync
// does, or a Calibre-imported library gets a second row for a book it already
// has. The Calibre stub is adopted (its foreign id upgraded) so the caller's
// poll finds it, exactly as the sync's dedup arm does.
func TestAddBook_DirectInsertDedupesAgainstCalibreStub(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL23919A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	// The library already holds the work, imported from Calibre, so its
	// foreign id is a calibre: stub and the requested OL id has no row.
	stubRow := &models.Book{
		ForeignID: "calibre:book:7", AuthorID: author.ID,
		Title: "Harry Potter and the Chamber of Secrets", SortTitle: "harry potter and the chamber of secrets",
		Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "calibre",
		MediaType: models.MediaTypeEbook,
	}
	if err := bookRepo.Create(ctx, stubRow); err != nil {
		t.Fatal(err)
	}

	meta := &stubMetaProvider{
		name: "openlibrary",
		getBookByID: map[string]*models.Book{
			"OL82537W": {
				ForeignID: "OL82537W", Title: "Harry Potter and the Chamber of Secrets",
				SortTitle: "harry potter and the chamber of secrets", Language: "eng",
				Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary",
				MediaType: models.MediaTypeEbook,
			},
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(meta), nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignAuthorId": "OL23919A", "foreignBookId": "OL82537W", "mediaType": "ebook",
	})
	rec := httptest.NewRecorder()
	h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))
	if rec.Code >= 400 {
		t.Fatalf("AddBook = %d: %s", rec.Code, rec.Body.String())
	}

	rows, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		var got []string
		for _, b := range rows {
			got = append(got, b.ForeignID+" "+b.Title)
		}
		t.Fatalf("expected the Calibre row to be adopted, got %d rows: %v", len(rows), got)
	}
	if rows[0].ForeignID != "OL82537W" {
		t.Fatalf("Calibre stub should be upgraded to the requested foreign id, got %q", rows[0].ForeignID)
	}
	if rows[0].ID != stubRow.ID {
		t.Fatalf("adoption must reuse the existing row (id %d), got id %d", stubRow.ID, rows[0].ID)
	}
}

// TestAddBook_DirectInsertRejectsUnusableTitle pins the third review finding:
// a provider record whose title is empty or is just the author's name must not
// become a row, or the library grows folders like "Author Name/Author Name ()".
func TestAddBook_DirectInsertRejectsUnusableTitle(t *testing.T) {
	for _, tc := range []struct{ name, title string }{
		{"empty", "   "},
		{"author name as title", "J. K. Rowling"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database, err := db.OpenMemory()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			database.SetMaxOpenConns(1)

			authorRepo := db.NewAuthorRepo(database)
			bookRepo := db.NewBookRepo(database)
			profileRepo := db.NewMetadataProfileRepo(database)
			ctx := context.Background()

			author := &models.Author{
				ForeignID: "OL23919A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
				MetadataProvider: "openlibrary", Monitored: true,
			}
			if err := authorRepo.Create(ctx, author); err != nil {
				t.Fatal(err)
			}
			meta := &stubMetaProvider{
				name: "openlibrary",
				getBookByID: map[string]*models.Book{
					"OLJUNKW": {
						ForeignID: "OLJUNKW", Title: tc.title, Language: "eng",
						Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary",
					},
				},
			}
			h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(meta), nil, profileRepo, nil)

			body, _ := json.Marshal(map[string]any{
				"foreignAuthorId": "OL23919A", "foreignBookId": "OLJUNKW",
			})
			rec := httptest.NewRecorder()
			h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))

			rows, err := bookRepo.ListByAuthor(ctx, author.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 0 {
				t.Fatalf("unusable title %q must not be inserted, got %d row(s): %q", tc.title, len(rows), rows[0].Title)
			}
		})
	}
}

// ── #1816: adding one book must add one book ────────────────────────────────

// addBookBackCatalogueStub is the provider for the two tests below: the author
// endpoint knows the picked work and three others, which is the shape of the
// report ("War of the Worlds" by H. G. Wells, whose OL catalogue runs to
// hundreds of works).
func addBookBackCatalogueStub(directInsertFails bool) *stubMetaProvider {
	picked := models.Book{
		ForeignID: "OL27482W", Title: "The War of the Worlds", SortTitle: "the war of the worlds",
		Language: "eng", Status: models.BookStatusWanted, Genres: []string{},
		MetadataProvider: "openlibrary",
	}
	works := []models.Book{picked}
	for _, title := range []string{"The Time Machine", "The Invisible Man", "The Island of Doctor Moreau"} {
		works = append(works, models.Book{
			ForeignID: "OL-" + strings.ReplaceAll(title, " ", ""), Title: title,
			SortTitle: strings.ToLower(title), Language: "eng", Status: models.BookStatusWanted,
			Genres: []string{}, MetadataProvider: "openlibrary",
		})
	}
	stub := &stubMetaProvider{name: "openlibrary", works: works}
	if directInsertFails {
		stub.getBookErrByID = map[string]error{"OL27482W": errors.New("openlibrary: upstream 502")}
	} else {
		stub.getBookByID = map[string]*models.Book{"OL27482W": &picked}
	}
	return stub
}

// TestAddBook_DoesNotImportTheAuthorsBackCatalogue is the #1816 repro:
// Authors → Add Book → pick one title by an author who isn't in the library
// yet, and the author's entire bibliography arrived alongside it ("my
// collection just went from 75 imported books to over 500"). The reporter's
// comparison is the right one — adding a film to Radarr does not import the
// director's filmography.
func TestAddBook_DoesNotImportTheAuthorsBackCatalogue(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	// Hold the direct fetch of the picked book open, so the author row exists
	// with NO books while a catalogue sync would be running — the live
	// ordering (GetBook is a network call; the reporter's flood landed two
	// minutes after the add) and the one where a back-catalogue import is
	// unopposed. Anything a speculative sync inserts lands inside this window.
	stub := addBookBackCatalogueStub(false)
	entered := make(chan struct{}, 1)
	gate := make(chan struct{})
	stub.getBookEntered, stub.getBookGate = entered, gate

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(stub), nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL27482W",
		"foreignAuthorId": "OL39307A",
		"authorName":      "H. G. Wells",
	})
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))
	}()

	<-entered
	time.Sleep(250 * time.Millisecond) // window for a catalogue sync to land rows
	close(gate)
	<-done

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	author, err := authorRepo.GetByForeignID(ctx, "OL39307A")
	if err != nil || author == nil {
		t.Fatalf("author not created: err=%v author=%v", err, author)
	}

	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("adding one book created %d rows, want 1: %v", len(books), bookTitles(books))
	}
	if books[0].ForeignID != "OL27482W" {
		t.Errorf("wrong book created: %q (%s)", books[0].Title, books[0].ForeignID)
	}
}

// The direct insert can still fail — a provider 502 on the book endpoint is
// #1612's case — and the request then falls back to the author works endpoint.
// That fallback must create the picked work and nothing else: it is the path
// that used to be a full catalogue sync.
func TestAddBook_WorksFallbackCreatesOnlyTheRequestedBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL39307A", Name: "H. G. Wells", SortName: "Wells, H. G.",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(addBookBackCatalogueStub(true)), nil, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL27482W",
		"foreignAuthorId": "OL39307A",
		"authorName":      "H. G. Wells",
	})
	rec := httptest.NewRecorder()
	h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 via the works fallback, got %d: %s", rec.Code, rec.Body.String())
	}
	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("fallback created %d rows, want 1: %v", len(books), bookTitles(books))
	}
	if books[0].ForeignID != "OL27482W" {
		t.Errorf("wrong book created: %q (%s)", books[0].Title, books[0].ForeignID)
	}
}

// The single-work fallback stands in for AddBook's direct insert, and #1612
// settled what that means: "an explicit add of one specific work must not be
// vetoed by catalogue-sync heuristics". Routing it through the create loop put
// the strict media-type clamp and the allowed-languages filter back in front of
// it — with a single-format default and strict on, an explicitly-picked
// audiobook is dropped by the clamp; a work whose language falls outside the
// profile is dropped by the filter. Either way the poll spends 15s, returns
// 404 "try again shortly", and the orphan cleanup deletes the author the
// request just created: precisely the failure #1612 was filed for.
func TestAddBook_WorksFallbackIgnoresCatalogueFilters(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	settingsRepo := db.NewSettingsRepo(database)
	ctx := context.Background()

	// Strict policy on, single-format (ebook) default: the clamp is armed.
	if err := settingsRepo.Set(ctx, SettingDefaultMediaType, models.MediaTypeEbook); err != nil {
		t.Fatal(err)
	}
	if err := settingsRepo.Set(ctx, SettingDefaultMediaTypeStrict, "true"); err != nil {
		t.Fatal(err)
	}

	author := &models.Author{
		ForeignID: "OL39307A", Name: "H. G. Wells", SortName: "Wells, H. G.",
		MetadataProvider: "openlibrary", Monitored: true,
		MonitorMode: models.AuthorMonitorModeAll,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// The picked work carries no format of its own — the request's audiobook
	// choice is what makes it the wrong format under the clamp — and a language
	// the default profile does not allow. Both filters would drop it.
	picked := models.Book{
		ForeignID: "OL27482W", Title: "La Guerre des mondes", SortTitle: "la guerre des mondes",
		Language: "fre", Status: models.BookStatusWanted,
		Genres: []string{}, MetadataProvider: "openlibrary",
	}
	stub := &stubMetaProvider{name: "openlibrary", works: []models.Book{picked}}
	stub.getBookErrByID = map[string]error{"OL27482W": errors.New("openlibrary: upstream 502")}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(stub), settingsRepo, profileRepo, nil)

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL27482W",
		"foreignAuthorId": "OL39307A",
		"authorName":      "H. G. Wells",
		"mediaType":       models.MediaTypeAudiobook,
	})
	rec := httptest.NewRecorder()
	h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 via the works fallback, got %d: %s", rec.Code, rec.Body.String())
	}
	books, err := bookRepo.ListByAuthor(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(books) != 1 {
		t.Fatalf("fallback created %d rows, want 1: %v", len(books), bookTitles(books))
	}
	// The request's explicit choice is still what the row ends up with.
	if books[0].MediaType != models.MediaTypeAudiobook {
		t.Errorf("created book mediaType = %q, want the requested audiobook", books[0].MediaType)
	}
}

// A single-work run must leave the author itself alone. It now fires for
// authors that already existed (the old speculative sync only ran for
// just-created ones), so a provider 502 on one Add Book would otherwise
// rewrite the author's profile fields and overwrite the author page's
// last-sync numbers with "1 work, 1 added" — hiding a real catalogue sync's
// skip notice behind an accounting of a single book.
func TestAddBook_WorksFallbackLeavesTheAuthorAlone(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	author := &models.Author{
		ForeignID: "OL39307A", Name: "H. G. Wells", SortName: "Wells, H. G.",
		Description: "The description the user curated", MetadataProvider: "openlibrary",
		Monitored: true, MonitorMode: models.AuthorMonitorModeAll,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	stub := addBookBackCatalogueStub(true)
	// The provider would happily overwrite the author's profile if asked.
	stub.author = &models.Author{
		ForeignID: "OL39307A", Name: "H. G. Wells", SortName: "Wells, H. G.",
		Description: "Provider blurb", ImageURL: "https://covers.example/wells.jpg",
		MetadataProvider: "openlibrary",
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil,
		metadata.NewAggregator(stub), nil, profileRepo, nil)
	// A real catalogue sync ran earlier and reported works it filtered out.
	h.syncSummaries.record(author.ID, models.AuthorSyncSummary{
		CompletedAt: time.Now().UTC().Add(-time.Hour), Total: 40, Added: 12, SkippedLanguage: 28,
	})

	body, _ := json.Marshal(map[string]any{
		"foreignBookId":   "OL27482W",
		"foreignAuthorId": "OL39307A",
		"authorName":      "H. G. Wells",
	})
	rec := httptest.NewRecorder()
	h.AddBook(rec, httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}

	if got := h.syncSummaries.get(author.ID); got == nil || got.Total != 40 || got.SkippedLanguage != 28 {
		t.Errorf("the one-book fallback overwrote the author's last-sync summary: %+v", got)
	}
	stored, err := authorRepo.GetByID(ctx, author.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Description != "The description the user curated" || stored.ImageURL != "" {
		t.Errorf("the one-book fallback rewrote the author profile: %+v", stored)
	}
}

// TestAddBook_RefusesBookAlreadyOwned covers #1227. Re-adding a book the
// requesting user already owns used to reuse the row and force it back to
// monitored. Now it answers 409 with the existing row, before any author
// creation or upstream fetch, and leaves the row untouched (monitored stays
// false). Another user's copy of the same foreign id is not a library
// conflict for this user, but the guard after the poll still refuses to touch
// or expose it.
func TestAddBook_RefusesBookAlreadyOwned(t *testing.T) {
	// Tenancy on: the conflict gate is scoped to the caller, so bob's request
	// gets past it and exercises the post poll guard instead.
	auth.SetEnforceTenancyForTests(t, true)
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatal(err)
	}
	bob, err := users.Create(ctx, "bob", "h2")
	if err != nil {
		t.Fatal(err)
	}
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	author := &models.Author{
		ForeignID: "OL-ALICE", Name: "Alice Author", SortName: "Author, Alice",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.CreateForUser(ctx, author, alice.ID); err != nil {
		t.Fatal(err)
	}
	owned := &models.Book{
		ForeignID: "OL-BOOK-OWNED", Title: "Owned", SortTitle: "Owned", AuthorID: author.ID,
		Status: models.BookStatusImported, Monitored: false, Genres: []string{},
		MetadataProvider: "openlibrary", OwnerUserID: alice.ID,
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}

	// Buffered so the stub's non-blocking send lands when GetBook is entered;
	// an empty channel after the request proves no upstream fetch happened.
	entered := make(chan struct{}, 1)
	provider := &stubMetaProvider{getBookEntered: entered}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(provider), nil, profileRepo, nil)

	// No foreignAuthorId: the pre-#1227 handler would have gone straight to
	// the provider to resolve the author. The conflict must come first.
	body, _ := json.Marshal(map[string]any{"foreignBookId": "OL-BOOK-OWNED"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).
		WithContext(auth.WithUserID(context.Background(), alice.ID))
	rec := httptest.NewRecorder()
	h.AddBook(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("alice re-add: expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var conflict struct {
		Error          string       `json:"error"`
		ExistingBookID int64        `json:"existingBookId"`
		ExistingBook   *models.Book `json:"existingBook"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.ExistingBookID != owned.ID || conflict.ExistingBook == nil || conflict.ExistingBook.ID != owned.ID {
		t.Fatalf("conflict body = %+v, want existingBookId %d", conflict, owned.ID)
	}
	if conflict.Error == "" {
		t.Fatalf("conflict body has no error message")
	}
	select {
	case <-entered:
		t.Fatalf("conflict path reached the metadata provider")
	default:
	}
	after, err := bookRepo.GetByID(ctx, owned.ID)
	if err != nil || after == nil {
		t.Fatalf("owned book after conflict = %+v err=%v", after, err)
	}
	if after.Monitored {
		t.Fatalf("conflict flipped the owned book to monitored")
	}
	if after.Status != models.BookStatusImported {
		t.Fatalf("conflict changed status to %q", after.Status)
	}
	if n, _ := authorRepo.ListByUser(ctx, alice.ID); len(n) != 1 {
		t.Fatalf("conflict created an author row: %d authors", len(n))
	}

	// Bob does not own that book, so the library scoped gate does not fire
	// for him. books.foreign_id is UNIQUE across users though, so the poll
	// finds alice's row; the guard after it must refuse without touching or
	// exposing that row.
	body, _ = json.Marshal(map[string]any{
		"foreignBookId": "OL-BOOK-OWNED", "foreignAuthorId": "OL-BOB-AUTHOR", "authorName": "Bob Author",
	})
	parent, cancel := context.WithTimeout(auth.WithUserID(context.Background(), bob.ID), 200*time.Millisecond)
	defer cancel()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).WithContext(parent)
	rec = httptest.NewRecorder()
	h.AddBook(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("bob adding alice's book: expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var held map[string]any
	if err := json.NewDecoder(rec.Body).Decode(&held); err != nil {
		t.Fatal(err)
	}
	if held["error"] != "book is held by another user" {
		t.Fatalf("bob conflict error = %v", held["error"])
	}
	if _, leaked := held["existingBook"]; leaked {
		t.Fatalf("bob's 409 carries alice's row: %v", held)
	}
	if _, leaked := held["existingBookId"]; leaked {
		t.Fatalf("bob's 409 carries alice's book id: %v", held)
	}
	// Compare against the row as read back before bob's request, not the
	// fixture struct: Create fills defaults (media type) the struct lacks.
	beforeBob := *after
	after, err = bookRepo.GetByID(ctx, owned.ID)
	if err != nil || after == nil {
		t.Fatalf("alice's book after bob's add = %+v err=%v", after, err)
	}
	if after.Monitored || after.Status != beforeBob.Status || after.MediaType != beforeBob.MediaType || after.OwnerUserID != alice.ID || !after.UpdatedAt.Equal(beforeBob.UpdatedAt) {
		t.Fatalf("bob's add changed alice's row: monitored=%v status=%q mediaType=%q owner=%d updatedAt=%v (before %v)", after.Monitored, after.Status, after.MediaType, after.OwnerUserID, after.UpdatedAt, beforeBob.UpdatedAt)
	}
	// The author row bob's request created is rolled back by the orphan
	// cleanup defer, since no book was created for it.
	if bobAuthors, _ := authorRepo.ListByUser(ctx, bob.ID); len(bobAuthors) != 0 {
		t.Fatalf("bob's refused add left %d author row(s) behind: %+v", len(bobAuthors), bobAuthors)
	}
}

// TestAddBook_RefusesNullOwnedBookForLoggedInUser: with tenancy off, a logged
// in user re-adding a row with no owner (what any local only or API key
// request creates) must hit the same conflict. The gate is scoped like the
// library list, where that row is visible, not by strict owner equality.
func TestAddBook_RefusesNullOwnedBookForLoggedInUser(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, false)
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatal(err)
	}
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	author := &models.Author{
		ForeignID: "OL-NOBODY", Name: "Nobody Author", SortName: "Author, Nobody",
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	unowned := &models.Book{
		ForeignID: "OL-BOOK-NULL", Title: "Unowned", SortTitle: "Unowned", AuthorID: author.ID,
		Status: models.BookStatusImported, Monitored: false, Genres: []string{},
		MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, unowned); err != nil {
		t.Fatal(err)
	}
	if got, _ := bookRepo.GetByID(ctx, unowned.ID); got == nil || got.OwnerUserID != 0 {
		t.Fatalf("fixture book should have no owner, got %+v", got)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(&stubMetaProvider{}), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignBookId": "OL-BOOK-NULL", "foreignAuthorId": "OL-NOBODY", "authorName": "Nobody Author",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).
		WithContext(auth.WithUserID(context.Background(), alice.ID))
	rec := httptest.NewRecorder()
	h.AddBook(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var conflict struct {
		ExistingBookID int64 `json:"existingBookId"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.ExistingBookID != unowned.ID {
		t.Fatalf("existingBookId = %d, want %d", conflict.ExistingBookID, unowned.ID)
	}
	after, err := bookRepo.GetByID(ctx, unowned.ID)
	if err != nil || after == nil {
		t.Fatalf("book after conflict = %+v err=%v", after, err)
	}
	if after.Monitored {
		t.Fatalf("conflict flipped the unowned book to monitored")
	}
}

// TestAddBook_AdminGetsConflictForOtherUsersBook: with tenancy on, an admin
// sees every row in the library list, so re-adding another user's book is a
// library conflict (409 with the row), not a silent 201 that re monitors it.
func TestAddBook_AdminGetsConflictForOtherUsersBook(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	ctx := context.Background()
	users := db.NewUserRepo(database)
	alice, err := users.Create(ctx, "alice", "h1")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := users.Create(ctx, "admin", "h2")
	if err != nil {
		t.Fatal(err)
	}
	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	author := &models.Author{
		ForeignID: "OL-ALICE", Name: "Alice Author", SortName: "Author, Alice",
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.CreateForUser(ctx, author, alice.ID); err != nil {
		t.Fatal(err)
	}
	owned := &models.Book{
		ForeignID: "OL-BOOK-OWNED", Title: "Owned", SortTitle: "Owned", AuthorID: author.ID,
		Status: models.BookStatusImported, Monitored: false, Genres: []string{},
		MetadataProvider: "openlibrary", OwnerUserID: alice.ID,
	}
	if err := bookRepo.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(&stubMetaProvider{}), nil, profileRepo, nil)
	body, _ := json.Marshal(map[string]any{
		"foreignBookId": "OL-BOOK-OWNED", "foreignAuthorId": "OL-ALICE", "authorName": "Alice Author",
	})
	adminCtx := auth.WithUserRole(auth.WithUserID(context.Background(), admin.ID), "admin")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/author/book", bytes.NewReader(body)).WithContext(adminCtx)
	rec := httptest.NewRecorder()
	h.AddBook(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("admin re-add: expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var conflict struct {
		ExistingBookID int64 `json:"existingBookId"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.ExistingBookID != owned.ID {
		t.Fatalf("existingBookId = %d, want %d", conflict.ExistingBookID, owned.ID)
	}
	after, err := bookRepo.GetByID(ctx, owned.ID)
	if err != nil || after == nil {
		t.Fatalf("book after conflict = %+v err=%v", after, err)
	}
	if after.Monitored {
		t.Fatalf("admin re-add flipped alice's book to monitored")
	}
}
