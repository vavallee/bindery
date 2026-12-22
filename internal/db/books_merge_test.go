package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

func mergeTestBook(t *testing.T, repo *BookRepo, authorID int64, foreignID, title string) *models.Book {
	t.Helper()
	b := &models.Book{
		ForeignID: foreignID, AuthorID: authorID, Title: title, SortTitle: title,
		Monitored: true, Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook,
	}
	if err := repo.Create(context.Background(), b); err != nil {
		t.Fatalf("create book %q: %v", title, err)
	}
	return b
}

func mergeExec(t *testing.T, d *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.Exec(q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func mergeCount(t *testing.T, d *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := d.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", q, err)
	}
	return n
}

// seedLoserRows gives book id one row in every table bookMergeRefs names, so a
// merge that forgets a table leaves a row behind for the test to find.
func seedLoserRows(t *testing.T, d *sql.DB, id int64, tag string) {
	t.Helper()
	mergeExec(t, d, `INSERT INTO editions (foreign_id, book_id, title) VALUES (?, ?, ?)`, "ed-"+tag, id, "Edition "+tag)
	mergeExec(t, d, `INSERT INTO series (foreign_id, title) VALUES (?, ?)`, "ser-"+tag, "Series "+tag)
	mergeExec(t, d, `INSERT INTO series_books (series_id, book_id, position_in_series) SELECT id, ?, '2' FROM series WHERE foreign_id = ?`, id, "ser-"+tag)
	mergeExec(t, d, `INSERT INTO history (book_id, event_type) VALUES (?, 'grabbed')`, id)
	mergeExec(t, d, `INSERT INTO blocklist (book_id, guid, title) VALUES (?, ?, 'bl')`, id, "bl-"+tag)
	mergeExec(t, d, `INSERT INTO downloads (guid, book_id, title, nzb_url) VALUES (?, ?, 'dl', 'http://x')`, "dl-"+tag, id)
	mergeExec(t, d, `INSERT INTO pending_releases (book_id, title, guid, protocol, reason, release_json) VALUES (?, 'pr', ?, 'torrent', 'r', '{}')`, id, "pr-"+tag)
	mergeExec(t, d, `INSERT INTO book_search_holds (book_id, until_at) VALUES (?, '2999-01-01T00:00:00Z')`, id)
	mergeExec(t, d, `INSERT INTO book_series_exclusions (book_id, series_foreign_id) VALUES (?, ?)`, id, "ex-"+tag)
	mergeExec(t, d, `INSERT INTO drop_placements (path, book_id) VALUES (?, ?)`, "/drop/"+tag, id)
	mergeExec(t, d, `INSERT INTO unmatched_units (unit_path, unit_kind, format, book_id, created_book_id, first_seen_at, last_seen_at, updated_at)
		VALUES (?, 'file', 'ebook', ?, ?, 'x', 'x', 'x')`, "/u/"+tag, id, id)
	mergeExec(t, d, `INSERT INTO users (username, password_hash) VALUES (?, 'x')`, "u-"+tag)
	mergeExec(t, d, `INSERT INTO requests (owner_user_id, kind, foreign_id, result_book_id) SELECT id, 'book', ?, ? FROM users WHERE username = ?`, "rq-"+tag, id, "u-"+tag)
	mergeExec(t, d, `INSERT INTO grimmory_pushes (book_id, file_path) VALUES (?, ?)`, id, "/g/"+tag)
	mergeExec(t, d, `INSERT INTO abs_provenance (library_id, entity_type, external_id, local_id) VALUES ('lib', 'book', ?, ?)`, "abs-"+tag, id)
	mergeExec(t, d, `INSERT INTO calibre_provenance (entity_type, external_id, local_id) VALUES ('book', ?, ?)`, "cal-"+tag, id)
	mergeExec(t, d, `INSERT INTO abs_metadata_conflicts (entity_type, local_id, field_name, created_at, updated_at) VALUES ('book', ?, 'title', 'x', 'x')`, id)
	mergeExec(t, d, `INSERT INTO book_identifiers (book_id, provider, foreign_id) VALUES (?, 'hardcover', ?)`, id, "hc:"+tag)
	mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', ?)`, id, "/lib/"+tag+".epub")
	mergeExec(t, d, `INSERT INTO calibre_deliveries (book_id, book_file_id, file_path) SELECT ?, id, path FROM book_files WHERE book_id = ?`, id, id)
}

func TestMergeBooks_MovesEveryReferenceAndTombstonesTheLoser(t *testing.T) {
	d, author, winner := openTestDB(t)
	ctx := context.Background()
	repo := NewBookRepo(d)
	loser := mergeTestBook(t, repo, author.ID, "OL-LOSER-W", "Loser Title")
	seedLoserRows(t, d, loser.ID, "a")
	mergeExec(t, d, `UPDATE books SET calibre_id = 77 WHERE id = ?`, loser.ID)

	plan, err := repo.MergeBooks(ctx, winner.ID, loser.ID, BookMergeOptions{ActorUserID: 0})
	if err != nil {
		t.Fatalf("MergeBooks: %v", err)
	}

	if got := mergeCount(t, d, `SELECT COUNT(*) FROM books WHERE id = ?`, loser.ID); got != 0 {
		t.Fatalf("loser row still exists")
	}
	for _, ref := range bookMergeRefs {
		where := ref.column + " = ?"
		if ref.where != "" {
			where += " AND " + ref.where
		}
		left := mergeCount(t, d, "SELECT COUNT(*) FROM "+ref.table+" WHERE "+where, loser.ID)
		switch ref.kind {
		case mergeLeave:
			continue
		case mergeDrop:
			if left != 0 {
				t.Errorf("%s.%s: %d rows still name the loser", ref.table, ref.column, left)
			}
		default:
			if left != 0 {
				t.Errorf("%s.%s: %d rows still name the loser", ref.table, ref.column, left)
			}
			if ref.table == "merged_books" {
				continue
			}
			if got := mergeCount(t, d, "SELECT COUNT(*) FROM "+ref.table+" WHERE "+where, winner.ID); got == 0 {
				t.Errorf("%s.%s: nothing reached the winner", ref.table, ref.column)
			}
		}
	}

	// Winner is intact and picked up the loser's file and status.
	got, err := repo.GetByID(ctx, winner.ID)
	if err != nil || got == nil {
		t.Fatalf("winner: %v %v", got, err)
	}
	if got.Title != "Test Book" {
		t.Errorf("winner title = %q", got.Title)
	}
	if got.EbookFilePath != "/lib/a.epub" || got.Status != models.BookStatusImported {
		t.Errorf("winner file/status = %q %q, want the loser's file and imported", got.EbookFilePath, got.Status)
	}
	if got.CalibreID == nil || *got.CalibreID != 77 {
		t.Errorf("winner calibre_id = %v, want 77 adopted", got.CalibreID)
	}
	if !got.IsFieldLocked(models.BookFieldTitle) {
		t.Errorf("winner title not locked")
	}

	// Tombstones for the primary id and the identifier.
	for _, id := range []string{"OL-LOSER-W", "hc:a"} {
		if m, _ := repo.IsMergedAway(ctx, 0, id); !m {
			t.Errorf("%s not tombstoned", id)
		}
	}
	recs, err := repo.ListMergedInto(ctx, winner.ID)
	if err != nil || len(recs) != 2 || recs[0].LoserTitle != "Loser Title" || recs[0].LoserBookID != loser.ID {
		t.Errorf("merge record = %+v, %v", recs, err)
	}
	if len(plan.Tombstoned) != 2 {
		t.Errorf("plan.Tombstoned = %v", plan.Tombstoned)
	}
	// History entry on the winner.
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM history WHERE book_id = ? AND event_type = ?`, winner.ID, models.HistoryEventBookMerged); n != 1 {
		t.Errorf("bookMerged history events = %d, want 1", n)
	}
}

// Every table that holds a book id must be named in bookMergeRefs, so a table
// added later cannot be forgotten by a merge.
func TestBookMergeRefsCoverEveryBookReference(t *testing.T) {
	d, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{}
	for _, ref := range bookMergeRefs {
		known[ref.table+"."+ref.column] = true
	}
	tables := mergeStrings(t, d, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)

	// Columns that look like a book id but are not one, with the reason.
	notBookIDs := map[string]string{
		"merged_books.loser_book_id":        "listed as mergeLeave",
		"grimmory_pushes.grimmory_book_id":  "listed as mergeLeave",
		"abs_review_queue.resolved_book_id": "none",
	}
	for _, tbl := range tables {
		// Declared foreign keys onto books.
		for _, col := range mergeStrings(t, d, fmt.Sprintf(`SELECT "from" FROM pragma_foreign_key_list('%s') WHERE "table" = 'books'`, tbl)) {
			if !known[tbl+"."+col] {
				t.Errorf("%s.%s references books(id) but a merge does not handle it: add it to bookMergeRefs", tbl, col)
			}
		}
		// Undeclared references, found by name.
		for _, col := range mergeStrings(t, d, fmt.Sprintf(`SELECT name FROM pragma_table_info('%s')`, tbl)) {
			if (strings.HasSuffix(col, "book_id") || col == "local_id") && !known[tbl+"."+col] {
				if _, ok := notBookIDs[tbl+"."+col]; !ok {
					t.Errorf("%s.%s looks like a book id and a merge does not handle it: add it to bookMergeRefs", tbl, col)
				}
			}
		}
	}
}

// mergeStrings runs a one column query and returns the values.
func mergeStrings(t *testing.T, d *sql.DB, q string) []string {
	t.Helper()
	rows, err := d.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMergeBooks_Refusals(t *testing.T) {
	ctx := context.Background()
	// One database for every case, each with its own author and books: opening
	// a database applies every migration, which is slow under the race detector.
	d, _, _ := openTestDB(t)
	repo := NewBookRepo(d)
	n := 0
	setup := func(t *testing.T) (*sql.DB, *BookRepo, *models.Author, *models.Book, *models.Book) {
		n++
		author := &models.Author{ForeignID: fmt.Sprintf("OL-RA-%d", n), Name: fmt.Sprintf("Author %d", n),
			SortName: fmt.Sprintf("Author %d", n), MetadataProvider: "openlibrary", Monitored: true}
		if err := NewAuthorRepo(d).Create(ctx, author); err != nil {
			t.Fatal(err)
		}
		a := mergeTestBook(t, repo, author.ID, fmt.Sprintf("OL-RA-%d-A", n), "Winner")
		b := mergeTestBook(t, repo, author.ID, fmt.Sprintf("OL-RA-%d-B", n), "Other")
		return d, repo, author, a, b
	}
	cases := []struct {
		name string
		code string
		prep func(t *testing.T, d *sql.DB, repo *BookRepo, author *models.Author, a, b *models.Book) (winner, loser int64)
	}{
		{"self", MergeRefusalSameBook, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			return a.ID, a.ID
		}},
		{"missing loser", MergeRefusalNotFound, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			return a.ID, 99999
		}},
		{"missing winner", MergeRefusalNotFound, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			return 99999, a.ID
		}},
		{"excluded", MergeRefusalExcluded, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			mergeExec(t, d, `UPDATE books SET excluded = 1 WHERE id = ?`, b.ID)
			return a.ID, b.ID
		}},
		{"different author", MergeRefusalAuthor, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			au := &models.Author{ForeignID: "OL2A", Name: "Second", SortName: "Second", Monitored: true}
			if err := NewAuthorRepo(d).Create(ctx, au); err != nil {
				t.Fatal(err)
			}
			mergeExec(t, d, `UPDATE books SET author_id = ? WHERE id = ?`, au.ID, b.ID)
			return a.ID, b.ID
		}},
		{"different owner", MergeRefusalOwner, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			mergeExec(t, d, `INSERT OR IGNORE INTO users (id, username, password_hash) VALUES (7, 'alice', 'x'), (8, 'bob', 'x')`)
			mergeExec(t, d, `UPDATE books SET owner_user_id = 7 WHERE id = ?`, a.ID)
			mergeExec(t, d, `UPDATE books SET owner_user_id = 8 WHERE id = ?`, b.ID)
			return a.ID, b.ID
		}},
		{"owned and unowned", MergeRefusalOwner, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			mergeExec(t, d, `INSERT OR IGNORE INTO users (id, username, password_hash) VALUES (7, 'alice', 'x')`)
			mergeExec(t, d, `UPDATE books SET owner_user_id = 7 WHERE id = ?`, a.ID)
			return a.ID, b.ID
		}},
		{"both have files", MergeRefusalBothHaveFiles, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/a.epub'), (?, 'audiobook', '/b')`, a.ID, b.ID)
			return a.ID, b.ID
		}},
		{"different language", MergeRefusalLanguage, func(t *testing.T, d *sql.DB, repo *BookRepo, _ *models.Author, a, b *models.Book) (int64, int64) {
			mergeExec(t, d, `UPDATE books SET language = 'eng' WHERE id = ?`, a.ID)
			mergeExec(t, d, `UPDATE books SET language = 'ita' WHERE id = ?`, b.ID)
			return a.ID, b.ID
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, repo, author, a, b := setup(t)
			w, l := tc.prep(t, d, repo, author, a, b)
			before := mergeCount(t, d, `SELECT COUNT(*) FROM books`)
			tombstones := mergeCount(t, d, `SELECT COUNT(*) FROM merged_books`)

			plan, err := repo.MergeBooks(ctx, w, l, BookMergeOptions{})
			var refused *MergeRefusedError
			if !errors.As(err, &refused) || !errors.Is(err, ErrMergeRefused) {
				t.Fatalf("err = %v, want a MergeRefusedError", err)
			}
			found := false
			for _, r := range plan.Refusals {
				if r.Code == tc.code {
					found = true
				}
			}
			if !found {
				t.Errorf("refusals %+v lack %s", plan.Refusals, tc.code)
			}
			if got := mergeCount(t, d, `SELECT COUNT(*) FROM books`); got != before {
				t.Errorf("books %d -> %d, a refused merge changed data", before, got)
			}
			if got := mergeCount(t, d, `SELECT COUNT(*) FROM merged_books`); got != tombstones {
				t.Errorf("a refused merge left %d tombstones", got-tombstones)
			}

			// A dry run reports the same refusal without an error.
			dry, err := repo.MergeBooks(ctx, w, l, BookMergeOptions{DryRun: true})
			if err != nil || len(dry.Refusals) == 0 {
				t.Errorf("dry run = %+v, %v; want refusals and no error", dry, err)
			}
		})
	}
}

func TestMergeBooks_LanguageConfirmLiftsOnlyTheLanguageRefusal(t *testing.T) {
	ctx := context.Background()
	d, author, a := openTestDB(t)
	repo := NewBookRepo(d)
	b := mergeTestBook(t, repo, author.ID, "OL-B-W", "Libro")
	mergeExec(t, d, `UPDATE books SET language = 'eng' WHERE id = ?`, a.ID)
	mergeExec(t, d, `UPDATE books SET language = 'ita' WHERE id = ?`, b.ID)

	if _, err := repo.MergeBooks(ctx, a.ID, b.ID, BookMergeOptions{ConfirmLanguage: true}); err != nil {
		t.Fatalf("confirmed merge: %v", err)
	}
	got, _ := repo.GetByID(ctx, a.ID)
	if got.Language != "eng" {
		t.Errorf("winner language = %q, want eng kept", got.Language)
	}

	// Confirm does not lift a different refusal.
	c := mergeTestBook(t, repo, author.ID, "OL-C-W", "Third")
	mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/a.epub'), (?, 'ebook', '/c.epub')`, a.ID, c.ID)
	if _, err := repo.MergeBooks(ctx, a.ID, c.ID, BookMergeOptions{ConfirmLanguage: true}); !errors.Is(err, ErrMergeRefused) {
		t.Errorf("both-files merge with confirm: err = %v, want refused", err)
	}
}

func TestMergeBooks_KeepsWinnerMonitoredAndHandlesCollisions(t *testing.T) {
	ctx := context.Background()
	d, author, winner := openTestDB(t)
	repo := NewBookRepo(d)
	loser := mergeTestBook(t, repo, author.ID, "OL-L-W", "Loser")
	mergeExec(t, d, `UPDATE books SET monitored = 0 WHERE id = ?`, loser.ID)
	// Both books in the same series, the winner without a position.
	mergeExec(t, d, `INSERT INTO series (id, foreign_id, title) VALUES (5, 's5', 'Shared')`)
	mergeExec(t, d, `INSERT INTO series_books (series_id, book_id, position_in_series) VALUES (5, ?, ''), (5, ?, '3')`, winner.ID, loser.ID)
	// The same pending release, hold and exclusion on both.
	for _, id := range []int64{winner.ID, loser.ID} {
		mergeExec(t, d, `INSERT INTO pending_releases (book_id, title, guid, protocol, reason, release_json) VALUES (?, 'p', 'same', 'torrent', 'r', '{}')`, id)
		mergeExec(t, d, `INSERT INTO book_search_holds (book_id, until_at) VALUES (?, '2999-01-01T00:00:00Z')`, id)
		mergeExec(t, d, `INSERT INTO book_series_exclusions (book_id, series_foreign_id) VALUES (?, 'x')`, id)
	}
	mergeExec(t, d, `INSERT INTO abs_metadata_conflicts (entity_type, local_id, field_name, created_at, updated_at) VALUES ('book', ?, 'title', 'x', 'x'), ('book', ?, 'title', 'y', 'y')`, winner.ID, loser.ID)

	if _, err := repo.MergeBooks(ctx, winner.ID, loser.ID, BookMergeOptions{}); err != nil {
		t.Fatalf("MergeBooks: %v", err)
	}
	got, _ := repo.GetByID(ctx, winner.ID)
	if !got.Monitored {
		t.Errorf("winner monitored = false, want the winner's state kept")
	}
	var pos string
	if err := d.QueryRow(`SELECT position_in_series FROM series_books WHERE series_id = 5 AND book_id = ?`, winner.ID).Scan(&pos); err != nil || pos != "3" {
		t.Errorf("series position = %q, %v; want the loser's 3 carried over", pos, err)
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM series_books WHERE series_id = 5`); n != 1 {
		t.Errorf("series_books rows = %d, want 1", n)
	}
	for _, tbl := range []string{"pending_releases", "book_search_holds", "book_series_exclusions"} {
		if n := mergeCount(t, d, `SELECT COUNT(*) FROM `+tbl+` WHERE book_id = ?`, winner.ID); n != 1 {
			t.Errorf("%s rows on winner = %d, want 1", tbl, n)
		}
	}
	var upd string
	_ = d.QueryRow(`SELECT created_at FROM abs_metadata_conflicts WHERE local_id = ?`, winner.ID).Scan(&upd)
	if upd != "x" {
		t.Errorf("the winner's own conflict was replaced: %q", upd)
	}
}

func TestMergeBooks_IsAtomic(t *testing.T) {
	ctx := context.Background()
	d, author, winner := openTestDB(t)
	repo := NewBookRepo(d)
	loser := mergeTestBook(t, repo, author.ID, "OL-L-W", "Loser")
	seedLoserRows(t, d, loser.ID, "z")
	winnerBefore := map[string]int{}
	for _, ref := range bookMergeRefs {
		if ref.kind != mergeLeave && ref.table != "merged_books" {
			winnerBefore[ref.table+"."+ref.column] = mergeCount(t, d, "SELECT COUNT(*) FROM "+ref.table+" WHERE "+ref.column+" = ?"+andWhere(ref), winner.ID)
		}
	}
	// The merge ends by writing the history event. Failing that write fails
	// the merge after every row has moved and the loser has been deleted.
	mergeExec(t, d, `CREATE TRIGGER fail_merge_history BEFORE INSERT ON history
		WHEN NEW.event_type = 'bookMerged' BEGIN SELECT RAISE(ABORT, 'boom'); END`)

	if _, err := repo.MergeBooks(ctx, winner.ID, loser.ID, BookMergeOptions{}); err == nil {
		t.Fatal("merge succeeded, want the injected failure")
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM books WHERE id = ?`, loser.ID); n != 1 {
		t.Errorf("loser row gone after a failed merge")
	}
	for _, ref := range bookMergeRefs {
		if ref.kind == mergeLeave || ref.table == "merged_books" {
			continue
		}
		where := ref.column + " = ?"
		if ref.where != "" {
			where += " AND " + ref.where
		}
		if n := mergeCount(t, d, "SELECT COUNT(*) FROM "+ref.table+" WHERE "+where, loser.ID); n == 0 {
			t.Errorf("%s.%s: the loser's rows moved although the merge failed", ref.table, ref.column)
		}
		if n := mergeCount(t, d, "SELECT COUNT(*) FROM "+ref.table+" WHERE "+where, winner.ID); n != winnerBefore[ref.table+"."+ref.column] {
			t.Errorf("%s.%s: the winner's rows went %d -> %d although the merge failed", ref.table, ref.column, winnerBefore[ref.table+"."+ref.column], n)
		}
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM merged_books`); n != 0 {
		t.Errorf("tombstones = %d after a failed merge", n)
	}
	got, _ := repo.GetByID(ctx, winner.ID)
	if got.IsFieldLocked(models.BookFieldTitle) {
		t.Errorf("winner title lock kept after a failed merge")
	}
}

func TestMergeBooks_DryRunChangesNothing(t *testing.T) {
	ctx := context.Background()
	d, author, winner := openTestDB(t)
	repo := NewBookRepo(d)
	loser := mergeTestBook(t, repo, author.ID, "OL-L-W", "Loser")
	seedLoserRows(t, d, loser.ID, "d")

	plan, err := repo.MergeBooks(ctx, winner.ID, loser.ID, BookMergeOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Refusals) != 0 || len(plan.Moved) == 0 || len(plan.Tombstoned) == 0 {
		t.Errorf("dry run plan = %+v, want moves and tombstones and no refusals", plan)
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM books WHERE id = ?`, loser.ID); n != 1 {
		t.Error("dry run deleted the loser")
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM merged_books`); n != 0 {
		t.Error("dry run wrote tombstones")
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM editions WHERE book_id = ?`, winner.ID); n != 0 {
		t.Error("dry run moved editions")
	}
}

// The Mortal Engines shape from #1358: three works of one author, one edition
// each, that the provider never joined.
func TestMergeBooks_MortalEnginesThreeSingleEditionBooks(t *testing.T) {
	ctx := context.Background()
	d, author, _ := openTestDB(t)
	repo := NewBookRepo(d)
	w := mergeTestBook(t, repo, author.ID, "OL5826863W", "Mortal Engines")
	b := mergeTestBook(t, repo, author.ID, "OL20100217W", "Mortal Engines")
	c := mergeTestBook(t, repo, author.ID, "OL5826864W", "Mortal Engines")
	for i, id := range []int64{w.ID, b.ID, c.ID} {
		mergeExec(t, d, `INSERT INTO editions (foreign_id, book_id, title) VALUES (?, ?, 'Mortal Engines')`, fmt.Sprintf("OLM%d", i), id)
	}

	if _, err := repo.MergeBooks(ctx, w.ID, b.ID, BookMergeOptions{}); err != nil {
		t.Fatalf("first merge: %v", err)
	}
	// Merging the winner of a past merge into a third book repoints its
	// tombstones, so removing the final book later cannot drop them.
	if _, err := repo.MergeBooks(ctx, c.ID, w.ID, BookMergeOptions{}); err != nil {
		t.Fatalf("second merge: %v", err)
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM editions WHERE book_id = ?`, c.ID); n != 3 {
		t.Errorf("editions on the survivor = %d, want 3", n)
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM books WHERE author_id = ?`, author.ID); n != 2 { // survivor plus the fixture book
		t.Errorf("books of the author = %d, want 2", n)
	}
	for _, fid := range []string{"OL5826863W", "OL20100217W"} {
		if m, _ := repo.IsMergedAway(ctx, 0, fid); !m {
			t.Errorf("%s not tombstoned", fid)
		}
		again := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: "Mortal Engines", Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook}
		if err := repo.Create(ctx, again); !errors.Is(err, ErrBookMergedAway) {
			t.Errorf("Create(%s) = %v, want ErrBookMergedAway", fid, err)
		}
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM merged_books WHERE winner_book_id = ?`, c.ID); n != 2 {
		t.Errorf("tombstones pointing at the survivor = %d, want 2", n)
	}
}

func TestMergedBookTombstoneIsScopedToItsOwner(t *testing.T) {
	ctx := context.Background()
	d, author, a := openTestDB(t)
	repo := NewBookRepo(d)
	mergeExec(t, d, `INSERT INTO users (id, username, password_hash) VALUES (7, 'alice', 'x'), (8, 'bob', 'x')`)
	mergeExec(t, d, `UPDATE books SET owner_user_id = 7 WHERE id = ?`, a.ID)
	b := &models.Book{ForeignID: "OL-SHARED-W", AuthorID: author.ID, Title: "Dup", Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, OwnerUserID: 7}
	if err := repo.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.MergeBooks(ctx, a.ID, b.ID, BookMergeOptions{ActorUserID: 7}); err != nil {
		t.Fatalf("merge: %v", err)
	}
	for owner, wantBlocked := range map[int64]bool{7: true, 8: false, 0: false} {
		again := &models.Book{ForeignID: "OL-SHARED-W", AuthorID: author.ID, Title: "Dup", Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, OwnerUserID: owner}
		err := repo.Create(ctx, again)
		if blocked := errors.Is(err, ErrBookMergedAway); blocked != wantBlocked {
			t.Errorf("owner %d: Create err = %v, blocked = %v, want %v", owner, err, blocked, wantBlocked)
		}
	}
}

func TestMergedBookTombstoneIsForgottenWhenTheWinnerIsDeleted(t *testing.T) {
	ctx := context.Background()
	d, author, a := openTestDB(t)
	repo := NewBookRepo(d)
	b := mergeTestBook(t, repo, author.ID, "OL-GONE-W", "Dup")
	if _, err := repo.MergeBooks(ctx, a.ID, b.ID, BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := repo.IsMergedAway(ctx, 0, "OL-GONE-W"); m {
		t.Error("tombstone outlived its winner, the id can never be fetched again")
	}
}

func TestMergeBooks_ConcurrentMergesApplyOnce(t *testing.T) {
	ctx := context.Background()
	d, author, a := openTestDB(t)
	repo := NewBookRepo(d)
	b := mergeTestBook(t, repo, author.ID, "OL-B-W", "B")
	mergeExec(t, d, `INSERT INTO editions (foreign_id, book_id, title) VALUES ('ea', ?, 'A'), ('eb', ?, 'B')`, a.ID, b.ID)

	// A into B and B into A at once, many times over fresh pairs: exactly one
	// wins and no edition is lost.
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, pair := range [][2]int64{{a.ID, b.ID}, {b.ID, a.ID}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = repo.MergeBooks(ctx, pair[0], pair[1], BookMergeOptions{})
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrMergeRefused) {
			t.Errorf("loser of the race got %v, want a refusal", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d merges succeeded, want exactly 1 (%v)", ok, results)
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM books WHERE author_id = ?`, author.ID); n != 1 {
		t.Errorf("books left = %d, want 1", n)
	}
	if n := mergeCount(t, d, `SELECT COUNT(*) FROM editions`); n != 2 {
		t.Errorf("editions = %d, want both kept", n)
	}
}

func andWhere(ref mergeRef) string {
	if ref.where == "" {
		return ""
	}
	return " AND " + ref.where
}

func TestMergeRefusedError_NamesEveryReason(t *testing.T) {
	err := &MergeRefusedError{Refusals: []BookMergeRefusal{
		{Code: MergeRefusalAuthor, Message: "the books belong to different authors"},
		{Code: MergeRefusalOwner, Message: "the books belong to different users"},
	}}
	want := "book merge refused: the books belong to different authors; the books belong to different users"
	if err.Error() != want || !errors.Is(err, ErrMergeRefused) {
		t.Errorf("Error() = %q, is refused = %v", err.Error(), errors.Is(err, ErrMergeRefused))
	}
}

func TestMergedWinnerVisibleTo(t *testing.T) {
	ctx := context.Background()
	d, author, a := openTestDB(t)
	repo := NewBookRepo(d)
	mergeExec(t, d, `INSERT INTO users (id, username, password_hash) VALUES (7, 'alice', 'x'), (8, 'bob', 'x')`)
	mergeExec(t, d, `UPDATE books SET owner_user_id = 7 WHERE id = ?`, a.ID)
	b := &models.Book{ForeignID: "OL-MV-W", AuthorID: author.ID, Title: "Dup", Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, OwnerUserID: 7}
	if err := repo.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.MergeBooks(ctx, a.ID, b.ID, BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}

	if got, err := repo.MergedWinnerVisibleTo(ctx, "OL-MV-W", 7); err != nil || got == nil || got.ID != a.ID {
		t.Errorf("alice: %+v, %v; want the winner", got, err)
	}
	for _, tc := range []struct {
		name string
		id   string
		user int64
	}{{"another user", "OL-MV-W", 8}, {"an unknown id", "OL-NOPE", 7}, {"a blank id", "  ", 7}} {
		if got, err := repo.MergedWinnerVisibleTo(ctx, tc.id, tc.user); err != nil || got != nil {
			t.Errorf("%s: %+v, %v; want nothing", tc.name, got, err)
		}
	}
	if m, err := repo.IsMergedAway(ctx, 7, "", "  ", "OL-NOPE"); err != nil || m {
		t.Errorf("IsMergedAway on blank and unknown ids = %v, %v", m, err)
	}
}

// A book whose only file is in the stored path columns (a row from before
// book_files) still counts as having a file.
func TestMergeBooks_LegacyFilePathCountsAsAFile(t *testing.T) {
	ctx := context.Background()
	d, author, a := openTestDB(t)
	repo := NewBookRepo(d)
	b := mergeTestBook(t, repo, author.ID, "OL-LEG-W", "Legacy")
	mergeExec(t, d, `UPDATE books SET ebook_file_path = '/lib/a.epub' WHERE id = ?`, a.ID)
	mergeExec(t, d, `INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/lib/b.epub')`, b.ID)
	if _, err := repo.MergeBooks(ctx, a.ID, b.ID, BookMergeOptions{}); !errors.Is(err, ErrMergeRefused) {
		t.Errorf("err = %v, want both_have_files", err)
	}
}

// Whatever statement of a merge fails, nothing is kept: the loser and every
// row it owns stay where they were.
func TestMergeBooks_AnyFailingStatementRollsEverythingBack(t *testing.T) {
	ctx := context.Background()
	d, author, winner := openTestDB(t)
	repo := NewBookRepo(d)
	loser := mergeTestBook(t, repo, author.ID, "OL-L-W", "Loser")
	seedLoserRows(t, d, loser.ID, "f")
	// Leftover rows give the collision deletes something to delete.
	mergeExec(t, d, `INSERT INTO series_books (series_id, book_id, position_in_series) SELECT series_id, ?, '' FROM series_books WHERE book_id = ?`, winner.ID, loser.ID)
	mergeExec(t, d, `INSERT INTO book_search_holds (book_id, until_at) VALUES (?, '2999-01-01T00:00:00Z')`, winner.ID)
	mergeExec(t, d, `INSERT INTO book_series_exclusions (book_id, series_foreign_id) VALUES (?, 'ex-f')`, winner.ID)
	mergeExec(t, d, `INSERT INTO pending_releases (book_id, title, guid, protocol, reason, release_json) VALUES (?, 'pr', 'pr-f', 'torrent', 'r', '{}')`, winner.ID)
	mergeExec(t, d, `INSERT INTO abs_metadata_conflicts (entity_type, local_id, field_name, created_at, updated_at) VALUES ('book', ?, 'title', 'w', 'w')`, winner.ID)
	// An earlier merge into the loser, whose record must follow it.
	mergeExec(t, d, `INSERT INTO merged_books (loser_foreign_id, loser_book_id, winner_book_id) VALUES ('OL-OLD-W', 999, ?)`, loser.ID)

	type stmt struct{ event, table string }
	stmts := []stmt{
		{"INSERT", "merged_books"}, {"UPDATE", "books"}, {"DELETE", "books"}, {"INSERT", "history"},
	}
	for _, ref := range bookMergeRefs {
		switch ref.kind {
		case mergeMove, mergeMoveOrDrop:
			stmts = append(stmts, stmt{"UPDATE", ref.table})
			if ref.kind == mergeMoveOrDrop {
				stmts = append(stmts, stmt{"DELETE", ref.table})
			}
		case mergeDrop:
			stmts = append(stmts, stmt{"DELETE", ref.table})
		}
	}
	snapshot := func() string {
		var out []string
		for _, ref := range bookMergeRefs {
			out = append(out, fmt.Sprintf("%s.%s=%d", ref.table, ref.column,
				mergeCount(t, d, "SELECT COUNT(*) FROM "+ref.table+" WHERE "+ref.column+" = ?"+andWhere(ref), loser.ID)))
		}
		return strings.Join(out, " ") + fmt.Sprintf(" books=%d tombstones=%d", mergeCount(t, d, `SELECT COUNT(*) FROM books`), mergeCount(t, d, `SELECT COUNT(*) FROM merged_books`))
	}
	before := snapshot()
	for _, st := range stmts {
		name := fmt.Sprintf("%s_%s", st.event, st.table)
		mergeExec(t, d, fmt.Sprintf(`CREATE TRIGGER fail_%s BEFORE %s ON %s BEGIN SELECT RAISE(ABORT, 'boom'); END`, name, st.event, st.table))
		_, err := repo.MergeBooks(ctx, winner.ID, loser.ID, BookMergeOptions{})
		mergeExec(t, d, `DROP TRIGGER fail_`+name)
		if err == nil {
			// The statement never ran for this data, nothing to prove: the merge
			// must then have really merged, which the next iteration cannot
			// repeat on the same fixture.
			t.Fatalf("%s: merge succeeded although the statement was made to fail", name)
		}
		if got := snapshot(); got != before {
			t.Errorf("%s: a failed merge changed data\n before %s\n after  %s", name, before, got)
		}
	}
}
