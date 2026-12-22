package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// A book can hold its file only in the legacy path columns, with no book_files
// row (a row from before migration 028). A merge must carry that path and the
// imported state to the winner, or the winner is searched and downloaded again
// with the file still on disk (#1358 review).
func TestMergeBooks_LegacyPathShapes(t *testing.T) {
	ctx := context.Background()
	d, author, _ := openTestDB(t)
	repo := NewBookRepo(d)
	n := 0
	pair := func(t *testing.T) (w, l *models.Book) {
		n++
		w = mergeTestBook(t, repo, author.ID, "OL-LP-W-"+string(rune('a'+n)), "Winner")
		l = mergeTestBook(t, repo, author.ID, "OL-LP-L-"+string(rune('a'+n)), "Loser")
		return w, l
	}
	legacy := func(t *testing.T, b *models.Book, ebook, audio, file string) {
		mergeExec(t, d, `UPDATE books SET status = 'imported', ebook_file_path = ?, audiobook_file_path = ?, file_path = ? WHERE id = ?`,
			ebook, audio, file, b.ID)
	}
	rowCount := func(id int64) int {
		return mergeCount(t, d, `SELECT COUNT(*) FROM book_files WHERE book_id = ?`, id)
	}

	t.Run("loser ebook path only", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, l, "/lib/l.epub", "", "")
		if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); err != nil {
			t.Fatal(err)
		}
		got, _ := repo.GetByID(ctx, w.ID)
		if got.EbookFilePath != "/lib/l.epub" || got.Status != models.BookStatusImported || rowCount(w.ID) != 1 {
			t.Errorf("winner = path %q status %q files %d; want the loser's path, imported, 1 tracked file", got.EbookFilePath, got.Status, rowCount(w.ID))
		}
	})
	t.Run("loser audiobook path only", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, l, "", "/lib/l-audio", "")
		if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); err != nil {
			t.Fatal(err)
		}
		got, _ := repo.GetByID(ctx, w.ID)
		if got.AudiobookFilePath != "/lib/l-audio" || rowCount(w.ID) != 1 {
			t.Errorf("winner = audiobook path %q files %d; want the loser's path and 1 tracked file", got.AudiobookFilePath, rowCount(w.ID))
		}
	})
	t.Run("loser untyped file_path only", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, l, "", "", "/lib/untyped.epub")
		if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); err != nil {
			t.Fatal(err)
		}
		got, _ := repo.GetByID(ctx, w.ID)
		if got.EbookFilePath != "/lib/untyped.epub" || got.Status != models.BookStatusImported {
			t.Errorf("winner = path %q status %q; want the untyped path kept as an ebook, imported", got.EbookFilePath, got.Status)
		}
	})
	t.Run("winner legacy path only keeps its file", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, w, "/lib/w.epub", "", "")
		if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); err != nil {
			t.Fatal(err)
		}
		got, _ := repo.GetByID(ctx, w.ID)
		if got.EbookFilePath != "/lib/w.epub" || got.Status != models.BookStatusImported {
			t.Errorf("winner = path %q status %q; want its own path kept, imported", got.EbookFilePath, got.Status)
		}
	})
	t.Run("loser legacy path and winner tracked file is refused", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, l, "/lib/l2.epub", "", "")
		mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/lib/w2.epub')`, w.ID)
		_, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{})
		var refused *MergeRefusedError
		if !errors.As(err, &refused) || refused.Refusals[0].Code != MergeRefusalBothHaveFiles {
			t.Errorf("err = %v, want both_have_files", err)
		}
		if mergeCount(t, d, `SELECT COUNT(*) FROM books WHERE id = ?`, l.ID) != 1 {
			t.Error("a refused merge deleted the loser")
		}
	})
	t.Run("a path tracked by a third book is refused and shown in the dry run", func(t *testing.T) {
		w, l := pair(t)
		third := mergeTestBook(t, repo, author.ID, "OL-LP-T-"+string(rune('a'+n)), "Third")
		legacy(t, l, "/lib/shared.epub", "", "")
		mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/lib/shared.epub')`, third.ID)
		for _, dry := range []bool{true, false} {
			plan, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{DryRun: dry})
			var found bool
			if plan != nil {
				for _, rf := range plan.Refusals {
					found = found || rf.Code == MergeRefusalPathTaken
				}
			}
			if !found || (!dry && !errors.Is(err, ErrMergeRefused)) {
				t.Errorf("dry=%v: plan %+v err %v, want the %s refusal", dry, plan, err, MergeRefusalPathTaken)
			}
		}
		if mergeCount(t, d, `SELECT COUNT(*) FROM books WHERE id = ?`, l.ID) != 1 {
			t.Error("a refused merge deleted the loser")
		}
	})
	t.Run("a book with tracked files does not get its stale legacy paths added", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, l, "/lib/stale.epub", "", "")
		mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/lib/tracked.epub')`, l.ID)
		if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); err != nil {
			t.Fatal(err)
		}
		if got := rowCount(w.ID); got != 1 {
			t.Errorf("winner has %d tracked files, want only the loser's tracked one", got)
		}
		if mergeCount(t, d, `SELECT COUNT(*) FROM book_files WHERE path = '/lib/stale.epub'`) != 0 {
			t.Error("the stale legacy path was tracked")
		}
	})
	t.Run("untyped file_path is ignored when the audiobook path is set", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, l, "", "/lib/only-audio", "/lib/untyped.bin")
		if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); err != nil {
			t.Fatal(err)
		}
		if mergeCount(t, d, `SELECT COUNT(*) FROM book_files WHERE path = '/lib/untyped.bin'`) != 0 || rowCount(w.ID) != 1 {
			t.Errorf("winner has %d files, the untyped path must not become an ebook next to the audiobook", rowCount(w.ID))
		}
	})
	t.Run("both legacy paths is refused", func(t *testing.T) {
		w, l := pair(t)
		legacy(t, w, "/lib/w3.epub", "", "")
		legacy(t, l, "/lib/l3.epub", "", "")
		if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); !errors.Is(err, ErrMergeRefused) {
			t.Errorf("err = %v, want a refusal", err)
		}
	})
}

// Everything the loser held that a person would look for after the merge: its
// history, its edition ISBNs and edition ids move; its provider ids stop
// resolving to a book and become tombstones; the audit trail names who merged.
func TestMergeBooks_HistoryEditionsIdentifiersAndActor(t *testing.T) {
	ctx := context.Background()
	d, author, winner := openTestDB(t)
	repo := NewBookRepo(d)
	loser := mergeTestBook(t, repo, author.ID, "OL-HX-L", "Loser")
	seedLoserRows(t, d, loser.ID, "h")
	mergeExec(t, d, `UPDATE editions SET isbn_13 = '9780606330695' WHERE book_id = ?`, loser.ID)
	var actor int64
	if err := d.QueryRow(`SELECT id FROM users WHERE username = 'u-h'`).Scan(&actor); err != nil {
		t.Fatal(err)
	}

	if _, err := repo.MergeBooks(ctx, winner.ID, loser.ID, BookMergeOptions{ActorUserID: actor}); err != nil {
		t.Fatal(err)
	}
	if mergeCount(t, d, `SELECT COUNT(*) FROM history WHERE book_id = ? AND event_type = 'grabbed'`, winner.ID) != 1 {
		t.Error("the loser's history did not move to the winner")
	}
	if mergeCount(t, d, `SELECT COUNT(*) FROM book_identifiers WHERE foreign_id IN ('hc:h', 'OL-HX-L')`) != 0 {
		t.Error("the loser's identifier rows were kept, a refresh could match them onto the winner")
	}
	// A file that carries the loser's ISBN is found on the winner's editions.
	var onBook int64
	if err := d.QueryRow(`SELECT book_id FROM editions WHERE isbn_13 = '9780606330695'`).Scan(&onBook); err != nil || onBook != winner.ID {
		t.Errorf("edition with the loser's ISBN is on book %d (%v), want the winner %d", onBook, err, winner.ID)
	}
	if ed, err := NewEditionRepo(d).GetByForeignID(ctx, "ed-h"); err != nil || ed == nil || ed.BookID != winner.ID {
		t.Errorf("loser's edition id resolves to %+v, %v; want the winner's edition", ed, err)
	}
	// Actor on the tombstone and in the history event, which outlives the winner.
	var by int64
	if err := d.QueryRow(`SELECT merged_by_user_id FROM merged_books WHERE loser_foreign_id = 'OL-HX-L'`).Scan(&by); err != nil || by != actor {
		t.Errorf("merged_by_user_id = %d (%v), want %d", by, err, actor)
	}
	var data string
	if err := d.QueryRow(`SELECT data FROM history WHERE book_id = ? AND event_type = 'bookMerged'`, winner.ID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, fmt.Sprintf(`"mergedByUserId":%d,`, actor)) || !strings.Contains(data, `"mergedByName":"u-h"`) {
		t.Errorf("history data %s lacks the actor id and name", data)
	}
}

// Create and Add Book use one rule: a tombstone from the shared scope blocks
// every user, a tombstone from one user's scope blocks only that user.
func TestMergedBookTombstoneScopeIsTheSameForCreateAndAddBook(t *testing.T) {
	ctx := context.Background()
	d, author, a := openTestDB(t)
	repo := NewBookRepo(d)
	mergeExec(t, d, `INSERT INTO users (id, username, password_hash) VALUES (7, 'alice', 'x'), (8, 'bob', 'x')`)
	b := mergeTestBook(t, repo, author.ID, "OL-SH-W", "Shared dup") // unowned: the shared scope
	if _, err := repo.MergeBooks(ctx, a.ID, b.ID, BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []int64{0, 7, 8} {
		merged, err := repo.IsMergedAway(ctx, owner, "OL-SH-W")
		if err != nil || !merged {
			t.Errorf("owner %d: IsMergedAway = %v, %v; want blocked by the shared tombstone", owner, merged, err)
		}
		w, err := repo.MergedWinnerVisibleTo(ctx, "OL-SH-W", owner)
		if err != nil || w == nil || w.ID != a.ID {
			t.Errorf("owner %d: MergedWinnerVisibleTo = %+v, %v; want the winner", owner, w, err)
		}
		again := &models.Book{ForeignID: "OL-SH-W", AuthorID: author.ID, Title: "x", Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, OwnerUserID: owner}
		if err := repo.Create(ctx, again); !errors.Is(err, ErrBookMergedAway) {
			t.Errorf("owner %d: Create = %v, want ErrBookMergedAway", owner, err)
		}
	}
}

// foreign_keys is connection state (#1727), so a merge cannot lean on ON DELETE
// CASCADE to remove what it drops: with the pragma off, no row may be left
// naming the deleted loser.
func TestMergeBooks_DoesNotRelyOnForeignKeyCascade(t *testing.T) {
	ctx := context.Background()
	d, author, winner := openTestDB(t)
	repo := NewBookRepo(d)
	loser := mergeTestBook(t, repo, author.ID, "OL-FK-L", "Loser")
	seedLoserRows(t, d, loser.ID, "k")
	mergeExec(t, d, `PRAGMA foreign_keys = OFF`)

	if _, err := repo.MergeBooks(ctx, winner.ID, loser.ID, BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}
	// Named, not read from bookMergeRefs, so changing a table's disposition
	// there cannot also change what this test checks.
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM book_identifiers WHERE book_id = ?`, loser.ID); n != 0 {
		t.Errorf("%d identifier rows still name the deleted loser", n)
	}
	for _, ref := range bookMergeRefs {
		if ref.kind == mergeLeave {
			continue
		}
		if n := mergeCount(t, d, "SELECT COUNT(*) FROM "+ref.table+" WHERE "+ref.column+" = ?"+andWhere(ref), loser.ID); n != 0 {
			t.Errorf("%s.%s: %d rows still name the deleted loser", ref.table, ref.column, n)
		}
	}
}

// The path-taken refusal covers both sides: a legacy path of the winner that a
// third book tracks would be blanked by the status refresh just as the loser's
// would be given away (#1358).
func TestMergeBooks_WinnerLegacyPathTrackedElsewhereIsRefused(t *testing.T) {
	ctx := context.Background()
	d, author, w := openTestDB(t)
	repo := NewBookRepo(d)
	l := mergeTestBook(t, repo, author.ID, "OL-WT-L", "Loser")
	third := mergeTestBook(t, repo, author.ID, "OL-WT-T", "Third")
	mergeExec(t, d, `UPDATE books SET status = 'imported', ebook_file_path = '/lib/w-shared.epub' WHERE id = ?`, w.ID)
	mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/lib/w-shared.epub')`, third.ID)

	plan, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, rf := range plan.Refusals {
		found = found || rf.Code == MergeRefusalPathTaken
	}
	if !found {
		t.Errorf("refusals = %+v, want %s for the winner's path", plan.Refusals, MergeRefusalPathTaken)
	}
	if _, err := repo.MergeBooks(ctx, w.ID, l.ID, BookMergeOptions{}); !errors.Is(err, ErrMergeRefused) {
		t.Errorf("err = %v, want a refusal", err)
	}
}
