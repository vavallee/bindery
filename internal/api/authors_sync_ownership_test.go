package api

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// --- reparenting mis-attached books during author sync (#1405) ---

// reparentFixture creates the author being synced plus an existing book row
// attached to a different owner, then runs FetchAuthorBooks with a stub work
// matching that book's foreign id. Returns the synced author and the book row
// re-read after the sync.
func reparentFixture(t *testing.T, ownerForeignID string, credited []string) (*models.Author, *models.Book) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	synced := &models.Author{
		ForeignID: "OL500A", Name: "Real Author", SortName: "Author, Real",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, synced); err != nil {
		t.Fatal(err)
	}

	// The current owner of the book row. (A truly orphaned owner row can't be
	// fabricated here: books.author_id is FK-enforced in-memory — the
	// owner==nil branch in reparentMisattachedBook is defensive cover for
	// legacy databases that predate FK enforcement.)
	owner := &models.Author{
		ForeignID: ownerForeignID, Name: "Other Author", SortName: "Author, Other",
		MetadataProvider: "openlibrary", Monitored: false,
	}
	if err := authorRepo.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	ownerID := owner.ID

	book := &models.Book{
		ForeignID: "OL501W", AuthorID: ownerID, Title: "Elantris", SortTitle: "elantris",
		Language: "eng", Status: models.BookStatusWanted, Monitored: true,
		Genres: []string{}, MetadataProvider: "openlibrary",
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		works: []models.Book{{
			ForeignID: "OL501W", Title: "Elantris", SortTitle: "elantris",
			Language: "eng", Status: models.BookStatusWanted, Genres: []string{},
			MetadataProvider: "openlibrary", CreditedAuthorForeignIDs: credited,
		}},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, &searcherSpy{})
	h.FetchAuthorBooks(synced, false, "")

	got, err := bookRepo.GetByForeignID(ctx, "OL501W")
	if err != nil || got == nil {
		t.Fatalf("re-read book: %v (nil=%v)", err, got == nil)
	}
	return synced, got
}

// A row sitting under an author who is NOT credited on the work (duplicate OL
// author record, wrong link) is re-linked to the author being synced, making
// it visible on that author's page again.
func TestFetchAuthorBooks_ReparentsMisattachedBook(t *testing.T) {
	synced, got := reparentFixture(t, "OL777A", []string{"OL500A"})
	if got.AuthorID != synced.ID {
		t.Errorf("book should be re-linked to synced author %d, still under %d", synced.ID, got.AuthorID)
	}
}

// A co-authored work (current owner IS credited) must stay put — otherwise it
// would ping-pong between its authors on alternating syncs.
func TestFetchAuthorBooks_KeepsCoauthoredBook(t *testing.T) {
	synced, got := reparentFixture(t, "OL777A", []string{"OL500A", "OL777A"})
	if got.AuthorID == synced.ID {
		t.Error("co-authored book must not be stolen from its credited owner")
	}
}

// Without a credited-author list the attachment cannot be verified, so the
// row stays where it is (conservative default).
func TestFetchAuthorBooks_KeepsBookWithUnknownAuthorship(t *testing.T) {
	synced, got := reparentFixture(t, "OL777A", nil)
	if got.AuthorID == synced.ID {
		t.Error("book with unknown authorship must not be moved")
	}
}

// With tenancy on, a catalogue sync must not re-link a book into a different
// owner's library. books.foreign_id is unique across users, so bob's sync of
// an author whose catalogue lists a work alice holds finds alice's row, and
// before the fix moved it under bob's author. No owner counts as an owner of
// its own here: a shared author's sync must not take alice's book out from
// under her author, and a shared book must not move under bob's private
// author. Only a shared book under a shared author still moves, and tenancy
// off keeps the re-link everywhere.
func TestFetchAuthorBooks_TenancyKeepsAnotherUsersBook(t *testing.T) {
	for _, tc := range []struct {
		name         string
		tenancy      bool
		syncedShared bool
		bookShared   bool
		wantMoved    bool
	}{
		{"tenancy on", true, false, false, false},
		{"tenancy off", false, false, false, true},
		{"tenancy on, shared author syncs alice's book", true, true, false, false},
		{"tenancy on, bob's author syncs a shared book", true, false, true, false},
		{"tenancy on, shared author syncs a shared book", true, true, true, true},
		{"tenancy off, shared author syncs alice's book", false, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth.SetEnforceTenancyForTests(t, tc.tenancy)
			database, err := db.OpenMemory()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { database.Close() })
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

			synced := &models.Author{
				ForeignID: "OL500A", Name: "Real Author", SortName: "Author, Real",
				MetadataProvider: "openlibrary", Monitored: true,
			}
			syncedOwner, bookOwner := bob.ID, alice.ID
			if tc.syncedShared {
				syncedOwner = 0
			}
			if tc.bookShared {
				bookOwner = 0
			}
			if err := authorRepo.CreateForUser(ctx, synced, syncedOwner); err != nil {
				t.Fatal(err)
			}
			aliceAuthor := &models.Author{
				ForeignID: "OL777A", Name: "Other Author", SortName: "Author, Other",
				MetadataProvider: "openlibrary",
			}
			if err := authorRepo.CreateForUser(ctx, aliceAuthor, bookOwner); err != nil {
				t.Fatal(err)
			}
			book := &models.Book{
				ForeignID: "OL501W", AuthorID: aliceAuthor.ID, Title: "Elantris", SortTitle: "elantris",
				Language: "eng", Status: models.BookStatusWanted, Monitored: true,
				Genres: []string{}, MetadataProvider: "openlibrary", OwnerUserID: bookOwner,
			}
			if err := bookRepo.Create(ctx, book); err != nil {
				t.Fatal(err)
			}
			stub := &stubMetaProvider{works: []models.Book{{
				ForeignID: "OL501W", Title: "Elantris", SortTitle: "elantris",
				Language: "eng", Status: models.BookStatusWanted, Genres: []string{},
				MetadataProvider: "openlibrary", CreditedAuthorForeignIDs: []string{"OL500A"},
			}}}
			h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil,
				db.NewMetadataProfileRepo(database), &searcherSpy{})
			h.FetchAuthorBooks(synced, false, "")

			got, err := bookRepo.GetByID(ctx, book.ID)
			if err != nil || got == nil {
				t.Fatalf("re-read alice's book: %+v err=%v", got, err)
			}
			if moved := got.AuthorID == synced.ID; moved != tc.wantMoved {
				t.Fatalf("alice's book author = %d (bob's synced author %d, alice's %d), want moved=%v",
					got.AuthorID, synced.ID, aliceAuthor.ID, tc.wantMoved)
			}
			if got.OwnerUserID != bookOwner {
				t.Fatalf("book owner = %d, want %d", got.OwnerUserID, bookOwner)
			}
		})
	}
}

// TestFetchAuthorBooks_NewBooksInheritThePersistedOwner is the production-facing
// half of #1872.
//
// The reported symptom was books vanishing from an owned author's catalogue,
// blamed on the allowed-languages filter. The filter is innocent. The author
// snapshot handed to the sync carried the wrong owner, because
// AuthorRepo.CreateForUser wrote owner_user_id to the row but never reflected
// it back onto the struct — so `b.OwnerUserID = author.OwnerUserID` in the
// insert loop stamped 0 onto every new book.
//
// Zero means NULL means "shared" to every per-user query in the codebase, so a
// multi-user install silently published one user's whole catalogue to all the
// others.
//
// This pins the end-to-end invariant, not one layer's mechanism: the fix has a
// write-back in CreateForUser AND an owner re-read in FetchAuthorBooks, and
// either alone satisfies this test. TestAuthorCreateForUser_ReflectsPersistedOwner
// pins the write-back on its own; the stale-snapshot test below pins the re-read.
func TestFetchAuthorBooks_NewBooksInheritThePersistedOwner(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	ctx := context.Background()
	owner, err := db.NewUserRepo(database).Create(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	author := &models.Author{
		ForeignID: "OL23919A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.CreateForUser(ctx, author, owner.ID); err != nil {
		t.Fatal(err)
	}

	stub := &stubMetaProvider{
		name: "openlibrary",
		works: []models.Book{
			{ForeignID: "OL82563W", Title: "Harry Potter and the Prisoner of Azkaban", SortTitle: "harry potter and the prisoner of azkaban", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, nil)
	h.FetchAuthorBooks(author, false, "")

	got, err := bookRepo.GetByForeignID(ctx, "OL82563W")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("the catalogue sync created no book at all")
	}
	if got.OwnerUserID != owner.ID {
		t.Fatalf("book owner = %d, want the author's owner %d — a 0 here is a NULL-owned row every user on the install can see",
			got.OwnerUserID, owner.ID)
	}
}

// TestFetchAuthorBooks_AdoptsPersistedOwnerOverStaleSnapshot covers the second
// half of the #1872 fix, independently of who wrote the snapshot.
//
// FetchAuthorBooks already re-reads the author row before its insert loop (to
// abort when the row was deleted mid-fetch) but used only the nil check and
// discarded the row. Any snapshot whose owner disagrees with the row — a stale
// copy, a re-owned author, or the CreateForUser gap above — therefore stamped
// the wrong owner on every book.
//
// The wrong owner is not merely mislabelled. books.owner_user_id is
// `REFERENCES users(id)`, so a snapshot naming a user that does not exist makes
// every insert fail the foreign key: the sync logs one WARN per work, adds
// nothing, and the catalogue looks empty for reasons the log line about the
// language filter does not explain. That is exactly the failure #1843 hit.
func TestFetchAuthorBooks_AdoptsPersistedOwnerOverStaleSnapshot(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	ctx := context.Background()
	owner, err := db.NewUserRepo(database).Create(ctx, "owner", "hash")
	if err != nil {
		t.Fatal(err)
	}

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	author := &models.Author{
		ForeignID: "OL23919A", Name: "J. K. Rowling", SortName: "Rowling, J. K.",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.CreateForUser(ctx, author, owner.ID); err != nil {
		t.Fatal(err)
	}

	// The snapshot names a user id that was never created. Before the fix this
	// reached books.Create verbatim and every insert died on the FK.
	stale := *author
	stale.OwnerUserID = owner.ID + 999

	stub := &stubMetaProvider{
		name: "openlibrary",
		works: []models.Book{
			{ForeignID: "OL82563W", Title: "Harry Potter and the Prisoner of Azkaban", SortTitle: "harry potter and the prisoner of azkaban", Language: "eng", Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary"},
		},
	}
	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, metadata.NewAggregator(stub), nil, profileRepo, nil)
	h.FetchAuthorBooks(&stale, false, "")

	got, err := bookRepo.GetByForeignID(ctx, "OL82563W")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("no book created — the stale owner failed the books.owner_user_id foreign key")
	}
	if got.OwnerUserID != owner.ID {
		t.Fatalf("book owner = %d, want the author row's persisted owner %d", got.OwnerUserID, owner.ID)
	}
}
