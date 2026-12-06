package db

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// TestWithTxRoutesWritesThroughTransaction checks the WithTx clones that
// calibre.Rollback composes: writes made through them land only when the
// transaction commits, and a rollback leaves every table as it was.
func TestWithTxRoutesWritesThroughTransaction(t *testing.T) {
	t.Parallel()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()

	authors := NewAuthorRepo(database)
	books := NewBookRepo(database)
	series := NewSeriesRepo(database)
	editions := NewEditionRepo(database)
	runs := NewCalibreImportRunRepo(database)
	prov := NewCalibreProvenanceRepo(database)

	author := mkAuthor(t, authors, ctx, "OL-TX-A")
	book := mkBook(t, books, ctx, author.ID, "OL-TX-1", "Tx Book", models.BookStatusWanted)
	s := &models.Series{ForeignID: "OL-TX-S", Title: "Tx Series"}
	if err := series.Create(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := series.LinkBook(ctx, s.ID, book.ID, "1", true); err != nil {
		t.Fatal(err)
	}
	ed := &models.Edition{ForeignID: "OL-TX-E", BookID: book.ID, Title: "Tx Edition", Format: "epub"}
	if err := editions.Upsert(ctx, ed); err != nil {
		t.Fatal(err)
	}
	run := &models.CalibreImportRun{LibraryPath: "/cal", Status: "completed"}
	if err := runs.Create(ctx, run); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*models.CalibreProvenance{
		{EntityType: "book", ExternalID: "cal-b1", LocalID: book.ID, ImportRunID: &run.ID},
		{EntityType: "author", ExternalID: "cal-a1", LocalID: author.ID, ImportRunID: &run.ID},
	} {
		if err := prov.Upsert(ctx, p); err != nil {
			t.Fatal(err)
		}
	}

	mutate := func(txAuthors *AuthorRepo, txSeries *SeriesRepo, txEditions *EditionRepo, txRuns *CalibreImportRunRepo, txProv *CalibreProvenanceRepo) {
		t.Helper()
		if err := txRuns.UpdateStatus(ctx, run.ID, "rolled_back"); err != nil {
			t.Fatal(err)
		}
		got, err := txProv.ListByLocal(ctx, "book", book.ID)
		if err != nil || len(got) != 1 {
			t.Fatalf("ListByLocal inside tx = %+v, %v", got, err)
		}
		if p, err := txProv.GetByExternal(ctx, "default", "author", "cal-a1"); err != nil || p == nil {
			t.Fatalf("GetByExternal inside tx = %+v, %v", p, err)
		}
		if n, err := txProv.DeleteByLocal(ctx, "book", book.ID); err != nil || n != 1 {
			t.Fatalf("DeleteByLocal inside tx = %d, %v", n, err)
		}
		if err := txProv.DeleteByExternal(ctx, "default", "author", "cal-a1"); err != nil {
			t.Fatal(err)
		}
		if err := txSeries.UnlinkBook(ctx, s.ID, book.ID); err != nil {
			t.Fatal(err)
		}
		if err := txEditions.Delete(ctx, ed.ID); err != nil {
			t.Fatal(err)
		}
		a := *author
		a.Name = "Renamed In Tx"
		if err := txAuthors.Update(ctx, &a); err != nil {
			t.Fatal(err)
		}
	}

	// Rollback: nothing sticks.
	tx, err := runs.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	mutate(authors.WithTx(tx), series.WithTx(tx), editions.WithTx(tx), runs.WithTx(tx), prov.WithTx(tx))
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if r, _ := runs.GetByID(ctx, run.ID); r == nil || r.Status != "completed" {
		t.Fatalf("run after rollback = %+v; want completed", r)
	}
	if got, _ := prov.ListByLocal(ctx, "book", book.ID); len(got) != 1 {
		t.Fatalf("book provenance after rollback = %+v", got)
	}
	if ids, _ := series.GetSeriesIDsForBook(ctx, book.ID); len(ids) != 1 || ids[0] != s.ID {
		t.Fatalf("series link after rollback = %v", ids)
	}
	if e, _ := editions.GetByID(ctx, ed.ID); e == nil {
		t.Fatal("edition gone after rollback")
	}
	if a, _ := authors.GetByID(ctx, author.ID); a == nil || a.Name != author.Name {
		t.Fatalf("author after rollback = %+v", a)
	}

	// Commit: everything sticks.
	tx, err = runs.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	mutate(authors.WithTx(tx), series.WithTx(tx), editions.WithTx(tx), runs.WithTx(tx), prov.WithTx(tx))
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if r, _ := runs.GetByID(ctx, run.ID); r == nil || r.Status != "rolled_back" {
		t.Fatalf("run after commit = %+v; want rolled_back", r)
	}
	if got, _ := prov.ListByLocal(ctx, "book", book.ID); len(got) != 0 {
		t.Fatalf("book provenance after commit = %+v", got)
	}
	if ids, _ := series.GetSeriesIDsForBook(ctx, book.ID); len(ids) != 0 {
		t.Fatalf("series link after commit = %v", ids)
	}
	if e, _ := editions.GetByID(ctx, ed.ID); e != nil {
		t.Fatalf("edition after commit = %+v", e)
	}
	if a, _ := authors.GetByID(ctx, author.ID); a == nil || a.Name != "Renamed In Tx" {
		t.Fatalf("author after commit = %+v", a)
	}

	// Author delete through a tx also removes its identifier rows.
	if err := books.Delete(ctx, book.ID); err != nil {
		t.Fatal(err)
	}
	tx, err = runs.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := authors.WithTx(tx).Delete(ctx, author.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if a, _ := authors.GetByID(ctx, author.ID); a != nil {
		t.Fatalf("author after tx delete = %+v", a)
	}
	var idents int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM author_identifiers WHERE author_id = ?`, author.ID).Scan(&idents); err != nil {
		t.Fatal(err)
	}
	if idents != 0 {
		t.Fatalf("author_identifiers left after delete: %d", idents)
	}
}
