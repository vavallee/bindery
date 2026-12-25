package calibre

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

func seedExistingAuthorAndBook(t *testing.T, authorRepo *db.AuthorRepo, bookRepo *db.BookRepo, authorName, authorFID, bookFID, title string, calibreID *int64) (*models.Author, *models.Book) {
	t.Helper()
	ctx := context.Background()
	author := &models.Author{
		ForeignID:        authorFID,
		Name:             authorName,
		SortName:         authorName,
		Monitored:        true,
		MetadataProvider: "openlibrary",
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatalf("create author %q: %v", authorName, err)
	}
	book := &models.Book{
		ForeignID:        bookFID,
		AuthorID:         author.ID,
		Title:            title,
		SortTitle:        title,
		Monitored:        true,
		Status:           models.BookStatusImported,
		AnyEditionOK:     true,
		MediaType:        models.MediaTypeEbook,
		MetadataProvider: "openlibrary",
		FilePath:         filepath.Join("/lib", title+".epub"),
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatalf("create book %q: %v", title, err)
	}
	if calibreID != nil {
		if err := bookRepo.SetCalibreID(ctx, book.ID, *calibreID); err != nil {
			t.Fatalf("set calibre_id %d: %v", *calibreID, err)
		}
		id := *calibreID
		book.CalibreID = &id
	}
	return author, book
}

func TestImporter_ReimportPath1_MultiAuthorPreservesAuthorAndNoOrphan(t *testing.T) {
	imp, fr, authorRepo, bookRepo, _, runsRepo, _, provRepo := newRollbackFixture(t)
	ctx := context.Background()

	cid := int64(42)
	authorB, existing := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Neil Gaiman", "ol:neil-gaiman", "ol:good-omens", "Good Omens", &cid)

	fr.books = []CalibreBook{{
		CalibreID: cid,
		Title:     "Good Omens (Revised)",
		SortTitle: "Good Omens (Revised)",
		Authors: []CalibreAuthor{
			{CalibreID: 101, Name: "Terry Pratchett", Sort: "Pratchett, Terry"},
			{CalibreID: 102, Name: "Neil Gaiman", Sort: "Gaiman, Neil"},
		},
		Formats: []CalibreFormat{
			{Format: "EPUB", FileName: "good-omens", AbsolutePath: filepath.Join("/lib", "Good Omens.epub")},
		},
	}}

	stats, err := imp.Run(ctx, "/lib")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stats.BooksUpdated != 1 || stats.BooksAdded != 0 || stats.Skipped != 0 {
		t.Fatalf("books stats = updated:%d added:%d skipped:%d; want 1/0/0", stats.BooksUpdated, stats.BooksAdded, stats.Skipped)
	}
	if stats.AuthorsAdded != 0 || stats.AuthorsLinked != 0 {
		t.Errorf("author stats = added:%d linked:%d; want 0/0 on Path 1 re-import", stats.AuthorsAdded, stats.AuthorsLinked)
	}

	authors, err := authorRepo.List(ctx)
	if err != nil {
		t.Fatalf("list authors: %v", err)
	}
	if len(authors) != 1 || authors[0].ID != authorB.ID {
		t.Fatalf("authors = %+v; want only existing author %d (%q)", authors, authorB.ID, authorB.Name)
	}

	reloaded, err := bookRepo.GetByID(ctx, existing.ID)
	if err != nil || reloaded == nil {
		t.Fatalf("reload book: %v / %v", err, reloaded)
	}
	if reloaded.AuthorID != authorB.ID {
		t.Errorf("book AuthorID = %d, want %d", reloaded.AuthorID, authorB.ID)
	}
	if reloaded.Title != "Good Omens (Revised)" {
		t.Errorf("book Title = %q, want %q", reloaded.Title, "Good Omens (Revised)")
	}

	if prov, err := provRepo.GetByExternal(ctx, defaultSourceID, entityTypeAuthor, "author:101"); err != nil {
		t.Fatalf("get author provenance: %v", err)
	} else if prov != nil {
		t.Errorf("unexpected author provenance written for uncreated first author: %+v", prov)
	}

	runs, err := runsRepo.ListRecent(ctx, 5)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %d (%v), want 1", len(runs), err)
	}
	runID := runs[0].ID

	preview, err := imp.PreviewRollback(ctx, runID)
	if err != nil {
		t.Fatalf("PreviewRollback: %v", err)
	}
	if preview.Stats.Failed != 0 {
		t.Errorf("PreviewRollback Failed = %d, want 0", preview.Stats.Failed)
	}
	for _, a := range preview.Actions {
		if a.EntityType == entityTypeAuthor {
			t.Errorf("unexpected author action in re-import rollback preview: %+v", a)
		}
	}

	rb, err := imp.Rollback(ctx, runID)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if rb.Stats.Failed != 0 || !rb.Applied {
		t.Fatalf("Rollback applied=%v failed=%d; want true/0", rb.Applied, rb.Stats.Failed)
	}

	afterAuthor, err := authorRepo.GetByID(ctx, authorB.ID)
	if err != nil || afterAuthor == nil {
		t.Fatalf("existing author missing after rollback: %v / %v", err, afterAuthor)
	}
	afterBook, err := bookRepo.GetByID(ctx, existing.ID)
	if err != nil || afterBook == nil {
		t.Fatalf("existing book missing after rollback: %v / %v", err, afterBook)
	}
	if afterBook.AuthorID != authorB.ID {
		t.Errorf("after rollback AuthorID = %d, want %d", afterBook.AuthorID, authorB.ID)
	}
	if afterBook.Title != "Good Omens" {
		t.Errorf("after rollback Title = %q, want %q", afterBook.Title, "Good Omens")
	}
}

func TestImporter_ReimportPath1_ChangedAuthorRespectsLockedFieldsAndRollsBack(t *testing.T) {
	origDate := time.Date(1990, 5, 1, 0, 0, 0, 0, time.UTC)
	newDate := time.Date(2006, 11, 28, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name           string
		locks          []string
		initialLang    string
		wantTitle      string
		wantDate       time.Time
		wantLang       string
		afterRollTitle string
		afterRollDate  time.Time
		afterRollLang  string
	}{
		{
			name:           "all three fields locked",
			locks:          []string{models.BookFieldTitle, models.BookFieldReleaseDate, models.BookFieldLanguage},
			initialLang:    "",
			wantTitle:      "Locked Title",
			wantDate:       origDate,
			wantLang:       "",
			afterRollTitle: "Locked Title",
			afterRollDate:  origDate,
			afterRollLang:  "",
		},
		{
			name:           "title locked while date and language unlocked",
			locks:          []string{models.BookFieldTitle},
			initialLang:    "",
			wantTitle:      "Locked Title",
			wantDate:       newDate,
			wantLang:       "eng",
			afterRollTitle: "Locked Title",
			afterRollDate:  origDate,
			afterRollLang:  "",
		},
		{
			name:           "all unlocked",
			locks:          nil,
			initialLang:    "",
			wantTitle:      "Calibre Updated Title",
			wantDate:       newDate,
			wantLang:       "eng",
			afterRollTitle: "Locked Title",
			afterRollDate:  origDate,
			afterRollLang:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			imp, fr, authorRepo, bookRepo, _, runsRepo, _, _ := newRollbackFixture(t)
			ctx := context.Background()

			cid := int64(43)
			authorB, existing := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Author B", "ol:author-b", "ol:book-43", "Locked Title", &cid)
			existing.ReleaseDate = &origDate
			existing.Language = tc.initialLang
			existing.LockedFields = tc.locks
			if err := bookRepo.Update(ctx, existing); err != nil {
				t.Fatalf("update seed book: %v", err)
			}

			fr.books = []CalibreBook{{
				CalibreID:   cid,
				Title:       "Calibre Updated Title",
				SortTitle:   "Calibre Updated Title",
				PublishDate: &newDate,
				Language:    "eng",
				Authors:     []CalibreAuthor{{CalibreID: 201, Name: "Brand New First Author", Sort: "Author, Brand New First"}},
				Formats: []CalibreFormat{
					{Format: "EPUB", FileName: "book43", AbsolutePath: filepath.Join("/lib", "book43-new.epub")},
				},
			}}

			stats, err := imp.Run(ctx, "/lib")
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if stats.AuthorsAdded != 0 || stats.AuthorsLinked != 0 || stats.BooksUpdated != 1 {
				t.Errorf("stats = authorsAdded:%d authorsLinked:%d booksUpdated:%d; want 0/0/1", stats.AuthorsAdded, stats.AuthorsLinked, stats.BooksUpdated)
			}

			authors, err := authorRepo.List(ctx)
			if err != nil {
				t.Fatalf("list authors: %v", err)
			}
			if len(authors) != 1 || authors[0].ID != authorB.ID {
				t.Fatalf("authors = %+v; want only %q", authors, authorB.Name)
			}

			got, err := bookRepo.GetByID(ctx, existing.ID)
			if err != nil || got == nil {
				t.Fatalf("GetByID: %v / %v", err, got)
			}
			if got.AuthorID != authorB.ID {
				t.Errorf("AuthorID = %d, want %d", got.AuthorID, authorB.ID)
			}
			if got.Title != tc.wantTitle {
				t.Errorf("Title = %q, want %q", got.Title, tc.wantTitle)
			}
			if got.ReleaseDate == nil || !got.ReleaseDate.Equal(tc.wantDate) {
				t.Errorf("ReleaseDate = %v, want %v", got.ReleaseDate, tc.wantDate)
			}
			if got.Language != tc.wantLang {
				t.Errorf("Language = %q, want %q", got.Language, tc.wantLang)
			}

			runs, _ := runsRepo.ListRecent(ctx, 5)
			rb, err := imp.Rollback(ctx, runs[0].ID)
			if err != nil || rb.Stats.Failed != 0 {
				t.Fatalf("Rollback err=%v failed=%d", err, rb.Stats.Failed)
			}
			after, err := bookRepo.GetByID(ctx, existing.ID)
			if err != nil || after == nil {
				t.Fatalf("GetByID after rollback: %v / %v", err, after)
			}
			if after.Title != tc.afterRollTitle {
				t.Errorf("after rollback Title = %q, want %q", after.Title, tc.afterRollTitle)
			}
			if after.ReleaseDate == nil || !after.ReleaseDate.Equal(tc.afterRollDate) {
				t.Errorf("after rollback ReleaseDate = %v, want %v", after.ReleaseDate, tc.afterRollDate)
			}
			if after.Language != tc.afterRollLang {
				t.Errorf("after rollback Language = %q, want %q", after.Language, tc.afterRollLang)
			}
		})
	}
}

func TestImporter_ReimportPath2_ForeignIDPreservesAuthorAndHandlesCalibreID(t *testing.T) {
	t.Run("calibre_id nil stamps id and rolls back fields", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, runsRepo, _, _ := newRollbackFixture(t)
		ctx := context.Background()

		authorB, existing := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Ursula K. Le Guin", "ol:leguin", "calibre:book:51", "A Wizard of Earthsea", nil)

		fr.books = []CalibreBook{{
			CalibreID: 51,
			Title:     "A Wizard of Earthsea (Illustrated)",
			SortTitle: "Wizard of Earthsea (Illustrated)",
			Authors:   []CalibreAuthor{{CalibreID: 301, Name: "Unrelated New Author", Sort: "Author, Unrelated New"}},
			Formats: []CalibreFormat{
				{Format: "EPUB", FileName: "earthsea", AbsolutePath: filepath.Join("/lib", "earthsea.epub")},
			},
		}}

		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.BooksUpdated != 1 || stats.BooksAdded != 0 || stats.AuthorsAdded != 0 || stats.AuthorsLinked != 0 {
			t.Errorf("stats = booksUpdated:%d booksAdded:%d authorsAdded:%d authorsLinked:%d; want 1/0/0/0",
				stats.BooksUpdated, stats.BooksAdded, stats.AuthorsAdded, stats.AuthorsLinked)
		}

		authors, _ := authorRepo.List(ctx)
		if len(authors) != 1 || authors[0].ID != authorB.ID {
			t.Fatalf("authors = %+v; want only existing author %q", authors, authorB.Name)
		}

		got, err := bookRepo.GetByID(ctx, existing.ID)
		if err != nil || got == nil {
			t.Fatalf("GetByID: %v / %v", err, got)
		}
		if got.AuthorID != authorB.ID {
			t.Errorf("AuthorID = %d, want %d", got.AuthorID, authorB.ID)
		}
		if got.CalibreID == nil || *got.CalibreID != 51 {
			t.Fatalf("CalibreID = %v, want 51", got.CalibreID)
		}

		runs, _ := runsRepo.ListRecent(ctx, 5)
		rb, err := imp.Rollback(ctx, runs[0].ID)
		if err != nil || rb.Stats.Failed != 0 {
			t.Fatalf("Rollback err=%v failed=%d", err, rb.Stats.Failed)
		}
		after, _ := bookRepo.GetByID(ctx, existing.ID)
		if after == nil {
			t.Fatal("book missing after rollback")
		}
		if after.Title != "A Wizard of Earthsea" {
			t.Errorf("after rollback Title = %q, want %q", after.Title, "A Wizard of Earthsea")
		}
		if after.AuthorID != authorB.ID {
			t.Errorf("after rollback AuthorID = %d, want %d", after.AuthorID, authorB.ID)
		}
	})

	t.Run("calibre_id already set skips SetCalibreID and creates no orphan", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, _, _, _ := newRollbackFixture(t)
		ctx := context.Background()

		existingCID := int64(999)
		authorB, existing := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Frank Herbert", "ol:herbert", "calibre:book:52", "Dune", &existingCID)

		fr.books = []CalibreBook{{
			CalibreID: 52,
			Title:     "Dune (Deluxe)",
			SortTitle: "Dune (Deluxe)",
			Authors:   []CalibreAuthor{{CalibreID: 302, Name: "Ghost Author 52", Sort: "Author, Ghost 52"}},
			Formats: []CalibreFormat{
				{Format: "EPUB", FileName: "dune", AbsolutePath: filepath.Join("/lib", "dune.epub")},
			},
		}}

		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.BooksUpdated != 1 || stats.BooksAdded != 0 || stats.AuthorsAdded != 0 || stats.AuthorsLinked != 0 {
			t.Errorf("stats = booksUpdated:%d booksAdded:%d authorsAdded:%d authorsLinked:%d; want 1/0/0/0",
				stats.BooksUpdated, stats.BooksAdded, stats.AuthorsAdded, stats.AuthorsLinked)
		}

		authors, _ := authorRepo.List(ctx)
		if len(authors) != 1 || authors[0].ID != authorB.ID {
			t.Fatalf("authors = %+v; want only existing author %q", authors, authorB.Name)
		}

		got, _ := bookRepo.GetByID(ctx, existing.ID)
		if got == nil {
			t.Fatal("book missing")
		}
		if got.CalibreID == nil || *got.CalibreID != existingCID {
			t.Errorf("CalibreID = %v, want preserved %d", got.CalibreID, existingCID)
		}
		if got.AuthorID != authorB.ID {
			t.Errorf("AuthorID = %d, want %d", got.AuthorID, authorB.ID)
		}
		if got.Title != "Dune (Deluxe)" {
			t.Errorf("Title = %q, want %q", got.Title, "Dune (Deluxe)")
		}
	})
}

func TestImporter_ReimportMergedAway_NoOrphanAuthor(t *testing.T) {
	t.Run("unowned tombstone skips before resolveAuthor", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, _, _ := newImporterFixture(t)
		ctx := context.Background()

		fr.books = []CalibreBook{
			sampleCalibreBook(61, "Mortal Engines", "Philip Reeve"),
			sampleCalibreBook(62, "Macchine mortali", "Philip Reeve"),
		}
		if _, err := imp.Run(ctx, "/lib"); err != nil {
			t.Fatalf("initial Run: %v", err)
		}

		winner, _ := bookRepo.GetByCalibreID(ctx, 61)
		loser, _ := bookRepo.GetByCalibreID(ctx, 62)
		if winner == nil || loser == nil {
			t.Fatalf("setup: winner=%v loser=%v", winner, loser)
		}
		files, _ := bookRepo.ListFiles(ctx, loser.ID)
		for _, f := range files {
			if _, err := bookRepo.RemoveBookFile(ctx, f.Path); err != nil {
				t.Fatalf("RemoveBookFile: %v", err)
			}
		}
		if _, err := bookRepo.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
			t.Fatalf("MergeBooks: %v", err)
		}

		fr.books = []CalibreBook{{
			CalibreID: 62,
			Title:     "Macchine mortali",
			SortTitle: "Macchine mortali",
			Authors:   []CalibreAuthor{{CalibreID: 401, Name: "Brand New Ghost Author", Sort: "Author, Brand New Ghost"}},
			Formats: []CalibreFormat{
				{Format: "EPUB", FileName: "macchine", AbsolutePath: filepath.Join("/lib", "macchine.epub")},
			},
		}}

		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("re-import Run: %v", err)
		}
		if stats.MergedAway != 1 || stats.Skipped != 0 || stats.BooksAdded != 0 || stats.AuthorsAdded != 0 || stats.AuthorsLinked != 0 {
			t.Errorf("stats = mergedAway:%d skipped:%d booksAdded:%d authorsAdded:%d authorsLinked:%d; want 1/0/0/0/0",
				stats.MergedAway, stats.Skipped, stats.BooksAdded, stats.AuthorsAdded, stats.AuthorsLinked)
		}

		authors, err := authorRepo.List(ctx)
		if err != nil {
			t.Fatalf("list authors: %v", err)
		}
		if len(authors) != 1 || authors[0].Name != "Philip Reeve" {
			t.Fatalf("authors = %+v; want only Philip Reeve (no orphan author)", authors)
		}
	})

	t.Run("tenant-owned tombstone hits ErrBookMergedAway on Path 4", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, _, _, _, database := newRollbackFixtureWithDB(t)
		ctx := context.Background()

		if _, err := database.ExecContext(ctx, `INSERT INTO users (id, username, password_hash) VALUES (7, 'alice', 'x')`); err != nil {
			t.Fatalf("seed user: %v", err)
		}
		author := &models.Author{
			ForeignID:        "calibre:author:63",
			OwnerUserID:      7,
			Name:             "Octavia E. Butler",
			SortName:         "Butler, Octavia E.",
			Monitored:        true,
			MetadataProvider: "calibre",
		}
		if err := authorRepo.CreateForUser(ctx, author, 7); err != nil {
			t.Fatalf("create tenant author: %v", err)
		}
		winner := &models.Book{
			ForeignID:        "calibre:book:63",
			AuthorID:         author.ID,
			OwnerUserID:      7,
			Title:            "Kindred",
			SortTitle:        "Kindred",
			Monitored:        true,
			Status:           models.BookStatusWanted,
			MediaType:        models.MediaTypeEbook,
			MetadataProvider: "calibre",
		}
		loser := &models.Book{
			ForeignID:        "calibre:book:64",
			AuthorID:         author.ID,
			OwnerUserID:      7,
			Title:            "Parable of the Sower",
			SortTitle:        "Parable of the Sower",
			Monitored:        true,
			Status:           models.BookStatusWanted,
			MediaType:        models.MediaTypeEbook,
			MetadataProvider: "calibre",
		}
		if err := bookRepo.Create(ctx, winner); err != nil {
			t.Fatalf("create winner: %v", err)
		}
		if err := bookRepo.SetCalibreID(ctx, winner.ID, 63); err != nil {
			t.Fatalf("set winner calibre_id: %v", err)
		}
		if err := bookRepo.Create(ctx, loser); err != nil {
			t.Fatalf("create loser: %v", err)
		}
		if err := bookRepo.SetCalibreID(ctx, loser.ID, 64); err != nil {
			t.Fatalf("set loser calibre_id: %v", err)
		}
		if _, err := bookRepo.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{ActorUserID: 7}); err != nil {
			t.Fatalf("MergeBooks: %v", err)
		}

		// Sanity: unowned check (ownerUserID=0) does not see tenant-owned tombstone.
		if unownedMerged, err := bookRepo.IsMergedAway(ctx, 0, "calibre:book:64"); err != nil || unownedMerged {
			t.Fatalf("IsMergedAway(0) = %v, %v; want false, nil", unownedMerged, err)
		}

		fr.books = []CalibreBook{{
			CalibreID: 64,
			Title:     "Parable of the Sower",
			SortTitle: "Parable of the Sower",
			Authors:   []CalibreAuthor{{CalibreID: 63, Name: "Octavia E. Butler", Sort: "Butler, Octavia E."}},
			Formats: []CalibreFormat{
				{Format: "EPUB", FileName: "parable", AbsolutePath: filepath.Join("/lib", "parable.epub")},
			},
		}}

		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.MergedAway != 1 || stats.Skipped != 0 || stats.BooksAdded != 0 {
			t.Errorf("stats = mergedAway:%d skipped:%d booksAdded:%d; want 1/0/0", stats.MergedAway, stats.Skipped, stats.BooksAdded)
		}
		authors, _ := authorRepo.List(ctx)
		if len(authors) != 1 || authors[0].ID != author.ID {
			t.Fatalf("authors = %+v; want only existing tenant author", authors)
		}
		books, _ := bookRepo.ListByAuthorIncludingExcluded(ctx, author.ID)
		if len(books) != 1 || books[0].ID != winner.ID {
			t.Fatalf("books = %+v; want only winner", books)
		}
	})
}

func TestImporter_ReimportPath1_PathOwnedBookFileDoesNotStealOrOrphanAuthor(t *testing.T) {
	imp, fr, authorRepo, bookRepo, _, _, _, provRepo := newRollbackFixture(t)
	ctx := context.Background()

	cidA := int64(71)
	authorB, bookA := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Author B", "ol:author-71", "ol:book-71", "Original Title A", &cidA)
	_, bookC := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Author C", "ol:author-72", "ol:book-72", "Owner Book C", nil)

	sharedPath := filepath.Join("/lib", "shared-conflict.epub")
	if _, err := bookRepo.AddBookFileIfMissing(ctx, bookC.ID, models.MediaTypeEbook, sharedPath); err != nil {
		t.Fatalf("seed book_file on bookC: %v", err)
	}

	fr.books = []CalibreBook{{
		CalibreID: cidA,
		Title:     "Updated Title A",
		SortTitle: "Updated Title A",
		Authors:   []CalibreAuthor{{CalibreID: 501, Name: "Ghost Author 71", Sort: "Author, Ghost 71"}},
		Formats: []CalibreFormat{
			{Format: "EPUB", FileName: "shared-conflict", AbsolutePath: sharedPath},
		},
	}}

	stats, err := imp.Run(ctx, "/lib")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stats.BooksUpdated != 1 || stats.AuthorsAdded != 0 || stats.AuthorsLinked != 0 || stats.Skipped != 0 {
		t.Errorf("stats = booksUpdated:%d authorsAdded:%d authorsLinked:%d skipped:%d; want 1/0/0/0",
			stats.BooksUpdated, stats.AuthorsAdded, stats.AuthorsLinked, stats.Skipped)
	}

	authors, _ := authorRepo.List(ctx)
	if len(authors) != 2 {
		t.Fatalf("authors count = %d (%+v); want 2 (no orphan author)", len(authors), authors)
	}

	reloadedA, _ := bookRepo.GetByID(ctx, bookA.ID)
	if reloadedA == nil || reloadedA.AuthorID != authorB.ID || reloadedA.Title != "Updated Title A" {
		t.Fatalf("bookA = %+v; want AuthorID=%d Title=%q", reloadedA, authorB.ID, "Updated Title A")
	}

	filesA, _ := bookRepo.ListFiles(ctx, bookA.ID)
	if len(filesA) != 0 {
		t.Errorf("bookA stole book_files: %+v", filesA)
	}
	filesC, _ := bookRepo.ListFiles(ctx, bookC.ID)
	if len(filesC) != 1 || filesC[0].Path != sharedPath {
		t.Errorf("bookC lost book_file ownership: %+v", filesC)
	}
	if prov, _ := provRepo.GetByExternal(ctx, defaultSourceID, entityTypeBookFile, calibreBookFileExternalID(sharedPath)); prov != nil {
		t.Errorf("unexpected book_file provenance claimed on PathOwnedError: %+v", prov)
	}
}

func TestImporter_Path3Path4AndErrorBranches(t *testing.T) {
	t.Run("Path 3 author+title match links author and rolls back", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, runsRepo, _, provRepo := newRollbackFixture(t)
		ctx := context.Background()

		author, existing := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Susanna Clarke", "ol:clarke", "ol:piranesi", "Piranesi", nil)

		fr.books = []CalibreBook{{
			CalibreID: 81,
			Title:     "Piranesi (Calibre Edition)",
			SortTitle: "Piranesi (Calibre Edition)",
			Authors:   []CalibreAuthor{{CalibreID: 601, Name: "Susanna Clarke", Sort: "Clarke, Susanna"}},
			Formats: []CalibreFormat{
				{Format: "EPUB", FileName: "piranesi", AbsolutePath: filepath.Join("/lib", "piranesi.epub")},
			},
		}}

		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.AuthorsAdded != 0 || stats.AuthorsLinked != 1 || stats.BooksUpdated != 1 || stats.DuplicatesMerged != 1 {
			t.Errorf("stats = authorsAdded:%d authorsLinked:%d booksUpdated:%d dupMerged:%d; want 0/1/1/1",
				stats.AuthorsAdded, stats.AuthorsLinked, stats.BooksUpdated, stats.DuplicatesMerged)
		}

		got, _ := bookRepo.GetByID(ctx, existing.ID)
		if got == nil || got.CalibreID == nil || *got.CalibreID != 81 || got.AuthorID != author.ID {
			t.Fatalf("Path 3 book = %+v; want calibre_id=81 author_id=%d", got, author.ID)
		}

		runs, _ := runsRepo.ListRecent(ctx, 5)
		rb, err := imp.Rollback(ctx, runs[0].ID)
		if err != nil || rb.Stats.Failed != 0 {
			t.Fatalf("Rollback err=%v failed=%d", err, rb.Stats.Failed)
		}
		after, _ := bookRepo.GetByID(ctx, existing.ID)
		if after == nil || after.Title != "Piranesi" || after.AuthorID != author.ID {
			t.Errorf("after rollback book = %+v; want Title=%q AuthorID=%d", after, "Piranesi", author.ID)
		}
		if prov, _ := provRepo.GetByExternal(ctx, defaultSourceID, entityTypeBook, "book:81"); prov != nil {
			t.Errorf("book provenance not unlinked on rollback: %+v", prov)
		}
	})

	t.Run("Path 4 fresh create creates author and book and rolls back", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, runsRepo, _, _ := newRollbackFixture(t)
		ctx := context.Background()

		fr.books = []CalibreBook{sampleCalibreBook(82, "The Left Hand of Darkness", "Ursula K. Le Guin")}
		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.AuthorsAdded != 1 || stats.BooksAdded != 1 || stats.Skipped != 0 {
			t.Errorf("stats = authorsAdded:%d booksAdded:%d skipped:%d; want 1/1/0",
				stats.AuthorsAdded, stats.BooksAdded, stats.Skipped)
		}

		runs, _ := runsRepo.ListRecent(ctx, 5)
		rb, err := imp.Rollback(ctx, runs[0].ID)
		if err != nil || rb.Stats.Failed != 0 {
			t.Fatalf("Rollback err=%v failed=%d", err, rb.Stats.Failed)
		}
		authors, _ := authorRepo.List(ctx)
		books, _ := bookRepo.List(ctx)
		if len(authors) != 0 || len(books) != 0 {
			t.Errorf("after rollback authors=%d books=%d; want 0/0", len(authors), len(books))
		}
	})

	t.Run("empty authors still skipped without DB writes", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, _, _ := newImporterFixture(t)
		ctx := context.Background()

		fr.books = []CalibreBook{{CalibreID: 83, Title: "Authorless Book"}}
		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Skipped != 1 || stats.AuthorsAdded != 0 || stats.BooksAdded != 0 {
			t.Errorf("stats = skipped:%d authorsAdded:%d booksAdded:%d; want 1/0/0",
				stats.Skipped, stats.AuthorsAdded, stats.BooksAdded)
		}
		authors, _ := authorRepo.List(ctx)
		books, _ := bookRepo.List(ctx)
		if len(authors) != 0 || len(books) != 0 {
			t.Errorf("authors=%d books=%d; want 0/0", len(authors), len(books))
		}
	})

	t.Run("Path 1 applyBookFields error skips without creating orphan author", func(t *testing.T) {
		imp, fr, authorRepo, bookRepo, _, _, _, _, database := newRollbackFixtureWithDB(t)
		ctx := context.Background()

		cid := int64(84)
		authorB, _ := seedExistingAuthorAndBook(t, authorRepo, bookRepo, "Author B", "ol:author-84", "ol:book-84", "Book 84", &cid)
		if _, err := database.ExecContext(ctx, `CREATE TRIGGER fail_book_update BEFORE UPDATE ON books BEGIN SELECT RAISE(ABORT, 'simulated update failure'); END;`); err != nil {
			t.Fatalf("create trigger: %v", err)
		}

		fr.books = []CalibreBook{{
			CalibreID: cid,
			Title:     "Book 84 Updated",
			SortTitle: "Book 84 Updated",
			Authors:   []CalibreAuthor{{CalibreID: 701, Name: "Should Not Be Created", Sort: "Created, Should Not Be"}},
		}}

		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Skipped != 1 || stats.AuthorsAdded != 0 || stats.BooksUpdated != 0 {
			t.Errorf("stats = skipped:%d authorsAdded:%d booksUpdated:%d; want 1/0/0",
				stats.Skipped, stats.AuthorsAdded, stats.BooksUpdated)
		}
		authors, _ := authorRepo.List(ctx)
		if len(authors) != 1 || authors[0].ID != authorB.ID {
			t.Fatalf("authors = %+v; want only %q", authors, authorB.Name)
		}
	})

	t.Run("merged_books lookup error skips without creating orphan author", func(t *testing.T) {
		imp, fr, authorRepo, _, _, _, _, _, database := newRollbackFixtureWithDB(t)
		ctx := context.Background()

		if _, err := database.ExecContext(ctx, `DROP TABLE merged_books`); err != nil {
			t.Fatalf("drop merged_books: %v", err)
		}

		fr.books = []CalibreBook{sampleCalibreBook(85, "Book 85", "Author Should Not Exist")}
		stats, err := imp.Run(ctx, "/lib")
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if stats.Skipped != 1 || stats.AuthorsAdded != 0 || stats.BooksAdded != 0 {
			t.Errorf("stats = skipped:%d authorsAdded:%d booksAdded:%d; want 1/0/0",
				stats.Skipped, stats.AuthorsAdded, stats.BooksAdded)
		}
		authors, _ := authorRepo.List(ctx)
		if len(authors) != 0 {
			t.Fatalf("authors = %+v; want 0 after IsMergedAway DB error", authors)
		}
	})
}
