package db

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// TestUnmatchedUnitHelpers_Coverage covers the fingerprint, ignore and
// cross-reference helpers Undo relies on.
func TestUnmatchedUnitHelpers_Coverage(t *testing.T) {
	t.Parallel()
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	repo := NewUnmatchedUnitRepo(database)
	authors := NewAuthorRepo(database)
	books := NewBookRepo(database)
	author := mkAuthor(t, authors, ctx, "OL-UU-A")
	book := mkBook(t, books, ctx, author.ID, "OL-UU-1", "Unit Book", models.BookStatusWanted)

	if got, err := repo.Get(ctx, 999999); err != nil || got != nil {
		t.Fatalf("Get(missing) = %+v, %v", got, err)
	}

	unit := func(path, folder string) UnmatchedUnitScan {
		return UnmatchedUnitScan{
			UnitPath: path, UnitKind: UnmatchedKindFile, Format: "ebook", FileCount: 1, SizeBytes: 1,
			RootPath: "/uu", RelPath: path[len("/uu/"):], AuthorFolder: folder, ParsedTitle: path,
			Reason: "no_title_match", MemberPaths: []string{path},
		}
	}
	if _, err := repo.ReconcileScan(ctx, []UnmatchedUnitScan{
		unit("/uu/A/1.epub", "A"), unit("/uu/A/2.epub", "A"), unit("/uu/B/3.epub", "B"), unit("/uu/B/4.epub", "B"),
	}, ReconcileScanOptions{SkipDeletion: true}); err != nil {
		t.Fatal(err)
	}
	idOf := func(path string) int64 {
		t.Helper()
		var id int64
		if err := database.QueryRowContext(ctx, `SELECT id FROM unmatched_units WHERE unit_path = ?`, path).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	stateOf := func(path string) string {
		t.Helper()
		u, err := repo.Get(ctx, idOf(path))
		if err != nil || u == nil {
			t.Fatalf("Get(%s) = %+v, %v", path, u, err)
		}
		return u.State
	}

	// IgnorePending: no selector is a no-op; by id; by author folder.
	if n, err := repo.IgnorePending(ctx, nil, ""); err != nil || n != 0 {
		t.Fatalf("IgnorePending(no selector) = %d, %v", n, err)
	}
	if n, err := repo.IgnorePending(ctx, []int64{idOf("/uu/A/1.epub"), 999999}, ""); err != nil || n != 1 {
		t.Fatalf("IgnorePending(ids) = %d, %v; want 1", n, err)
	}
	if stateOf("/uu/A/1.epub") != UnmatchedStateIgnored || stateOf("/uu/A/2.epub") != UnmatchedStatePending {
		t.Fatal("IgnorePending(ids) touched the wrong rows")
	}
	if n, err := repo.IgnorePending(ctx, nil, "B"); err != nil || n != 2 {
		t.Fatalf("IgnorePending(folder B) = %d, %v; want 2", n, err)
	}
	// An already ignored row is not counted again.
	if n, err := repo.IgnorePending(ctx, []int64{idOf("/uu/A/1.epub")}, ""); err != nil || n != 0 {
		t.Fatalf("IgnorePending(already ignored) = %d, %v; want 0", n, err)
	}

	// Cross references.
	u1, u2 := idOf("/uu/A/1.epub"), idOf("/uu/A/2.epub")
	if _, err := database.ExecContext(ctx, `UPDATE unmatched_units SET book_id = ?, created_author_id = ? WHERE id = ?`, book.ID, author.ID, u1); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.BookReferencedElsewhere(ctx, book.ID, u1); err != nil || ok {
		t.Fatalf("BookReferencedElsewhere(except holder) = %v, %v; want false", ok, err)
	}
	if ok, err := repo.BookReferencedElsewhere(ctx, book.ID, u2); err != nil || !ok {
		t.Fatalf("BookReferencedElsewhere(except other) = %v, %v; want true", ok, err)
	}
	if ok, err := repo.AuthorReferencedElsewhere(ctx, author.ID, u1); err != nil || ok {
		t.Fatalf("AuthorReferencedElsewhere(except holder) = %v, %v; want false", ok, err)
	}
	if ok, err := repo.AuthorReferencedElsewhere(ctx, author.ID, u2); err != nil || !ok {
		t.Fatalf("AuthorReferencedElsewhere(except other) = %v, %v; want true", ok, err)
	}

	// BookFingerprint: empty for a missing book, stable while untouched, and
	// moves when something hangs off the book.
	if fp, err := repo.BookFingerprint(ctx, 999999); err != nil || fp != "" {
		t.Fatalf("BookFingerprint(missing) = %q, %v", fp, err)
	}
	fp1, err := repo.BookFingerprint(ctx, book.ID)
	if err != nil || fp1 == "" {
		t.Fatalf("BookFingerprint = %q, %v", fp1, err)
	}
	if again, _ := repo.BookFingerprint(ctx, book.ID); again != fp1 {
		t.Fatalf("fingerprint not stable: %q vs %q", fp1, again)
	}
	bid := book.ID
	if err := NewHistoryRepo(database).Create(ctx, &models.HistoryEvent{BookID: &bid, EventType: models.HistoryEventGrabbed, SourceTitle: "x"}); err != nil {
		t.Fatal(err)
	}
	fp2, err := repo.BookFingerprint(ctx, book.ID)
	if err != nil || fp2 == fp1 {
		t.Fatalf("fingerprint after a history event = %q (was %q), %v; want it to change", fp2, fp1, err)
	}
}
