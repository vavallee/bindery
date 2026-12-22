package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/vavallee/bindery/internal/models"
)

// Manual book merge (#1358).
//
// MergeBooks folds one book (the loser) into another (the winner) in a single
// transaction and deletes the loser row. It is a hand operation: nothing in
// the code base proposes or performs a merge by itself, and nothing compares
// titles.
//
// The loser's upstream ids are written to merged_books (migration 149) so the
// next refresh, add book, series fill or import does not mint the loser again.
// BookRepo.Create consults that table, which is the one place every
// book-creating path passes through.
//
// A merge cannot be undone. The tombstone rows keep the loser's title, ids,
// time and actor for audit, and the winner gets a history event, but the loser
// row itself is gone.

// Refusal codes returned by MergeBooks and its dry run.
const (
	MergeRefusalNotFound      = "not_found"
	MergeRefusalSameBook      = "same_book"
	MergeRefusalExcluded      = "excluded"
	MergeRefusalAuthor        = "different_author"
	MergeRefusalOwner         = "different_owner"
	MergeRefusalBothHaveFiles = "both_have_files"
	MergeRefusalLanguage      = "different_language"
	MergeRefusalPathTaken     = "file_tracked_elsewhere"
)

// ErrMergeRefused is matched with errors.Is against the error MergeBooks
// returns when it refused, *MergeRefusedError carries the reasons.
var ErrMergeRefused = errors.New("book merge refused")

// ErrBookMergedAway is returned by BookRepo.Create when the foreign id was
// merged into another book by hand. Callers that loop over a provider catalogue
// treat it as a skip.
var ErrBookMergedAway = errors.New("book was merged into another book")

// BookMergeRefusal is one reason a merge cannot go ahead. Confirmable refusals are
// lifted by BookMergeOptions.ConfirmLanguage, the rest are not.
type BookMergeRefusal struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	Confirmable bool   `json:"confirmable,omitempty"`
}

// MergeRefusedError is the error form of a set of unmet refusals.
type MergeRefusedError struct {
	Refusals []BookMergeRefusal
}

func (e *MergeRefusedError) Error() string {
	msgs := make([]string, 0, len(e.Refusals))
	for _, r := range e.Refusals {
		msgs = append(msgs, r.Message)
	}
	return "book merge refused: " + strings.Join(msgs, "; ")
}

func (e *MergeRefusedError) Unwrap() error { return ErrMergeRefused }

// BookMergeOptions tunes one MergeBooks call.
type BookMergeOptions struct {
	// ConfirmLanguage lifts the different_language refusal.
	ConfirmLanguage bool
	// ActorUserID is stored on the tombstones and the history event.
	ActorUserID int64
	// DryRun computes the plan and rolls the transaction back.
	DryRun bool
}

// BookMergeMoved counts the rows one table gave to the winner.
type BookMergeMoved struct {
	Table string `json:"table"`
	Rows  int64  `json:"rows"`
}

// BookMergePlan is what a merge did, or in a dry run what it would do.
type BookMergePlan struct {
	WinnerID    int64              `json:"winnerId"`
	LoserID     int64              `json:"loserId"`
	WinnerTitle string             `json:"winnerTitle,omitempty"`
	LoserTitle  string             `json:"loserTitle,omitempty"`
	Moved       []BookMergeMoved   `json:"moved,omitempty"`
	Tombstoned  []string           `json:"tombstonedForeignIds,omitempty"`
	Refusals    []BookMergeRefusal `json:"refusals,omitempty"`
}

// mergeKind says what a merge does with the rows of one book reference.
type mergeKind int

const (
	// mergeMove repoints every row at the winner.
	mergeMove mergeKind = iota
	// mergeMoveOrDrop repoints the rows that do not collide with a row the
	// winner already has, then deletes the loser's remaining rows.
	mergeMoveOrDrop
	// mergeDrop deletes the loser's rows.
	mergeDrop
	// mergeLeave keeps the rows as they are. Only for ledgers that name a
	// book by id without a foreign key and must keep naming the loser.
	mergeLeave
)

// mergeRef is one place a book id is stored.
type mergeRef struct {
	table  string
	column string
	// where narrows the rows, for tables that hold ids of several entities.
	where string
	kind  mergeKind
	why   string
}

// bookMergeRefs lists every table column that holds a books.id. A test walks
// PRAGMA foreign_key_list and the column names of every table, and fails when
// one is missing here, so a table added later cannot be forgotten by a merge.
var bookMergeRefs = []mergeRef{
	{table: "editions", column: "book_id", kind: mergeMove},
	{table: "book_files", column: "book_id", kind: mergeMove},
	{table: "calibre_deliveries", column: "book_id", kind: mergeMove},
	{table: "history", column: "book_id", kind: mergeMove},
	{table: "blocklist", column: "book_id", kind: mergeMove},
	{table: "downloads", column: "book_id", kind: mergeMove},
	{table: "pending_releases", column: "book_id", kind: mergeMoveOrDrop},
	{table: "book_search_holds", column: "book_id", kind: mergeMoveOrDrop},
	{table: "book_series_exclusions", column: "book_id", kind: mergeMoveOrDrop},
	{table: "drop_placements", column: "book_id", kind: mergeMove},
	{table: "series_books", column: "book_id", kind: mergeMoveOrDrop},
	{table: "unmatched_units", column: "book_id", kind: mergeMove},
	{table: "unmatched_units", column: "created_book_id", kind: mergeMove},
	{table: "requests", column: "result_book_id", kind: mergeMove},
	{table: "grimmory_pushes", column: "book_id", kind: mergeMove},
	{table: "abs_provenance", column: "local_id", where: "entity_type = 'book'", kind: mergeMove},
	{table: "calibre_provenance", column: "local_id", where: "entity_type = 'book'", kind: mergeMove},
	{table: "abs_metadata_conflicts", column: "local_id", where: "entity_type = 'book'", kind: mergeMoveOrDrop},
	{table: "merged_books", column: "winner_book_id", kind: mergeMove},
	{table: "book_identifiers", column: "book_id", kind: mergeDrop,
		why: "the loser's ids become tombstones, so a refresh cannot match them back onto the winner and overwrite it"},
	{table: "abs_import_run_entities", column: "local_id", where: "entity_type = 'book'", kind: mergeLeave,
		why: "run ledger used to roll an import back, must keep naming the book that run created"},
	{table: "calibre_entity_snapshots", column: "local_id", where: "entity_type = 'book'", kind: mergeLeave,
		why: "import rollback snapshots, same reason"},
	{table: "merged_books", column: "loser_book_id", kind: mergeLeave,
		why: "the id of a book that no longer exists, kept for audit"},
	{table: "grimmory_pushes", column: "grimmory_book_id", kind: mergeLeave,
		why: "an id in Grimmory, not in Bindery"},
}

// MergeBooks merges loserID into winnerID. See the file comment. When refused
// it returns the plan with Refusals set and a *MergeRefusedError. A dry run
// returns the plan and a nil error even when it holds refusals.
func (r *BookRepo) MergeBooks(ctx context.Context, winnerID, loserID int64, opts BookMergeOptions) (*BookMergePlan, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin merge books: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rt := r.WithTx(tx)

	plan := &BookMergePlan{WinnerID: winnerID, LoserID: loserID}
	winner, loser, refusals, err := rt.checkMerge(ctx, plan, winnerID, loserID, opts)
	if err != nil {
		return nil, err
	}
	plan.Refusals = refusals
	unmet := false
	for _, ref := range refusals {
		if !ref.Confirmable || !opts.ConfirmLanguage {
			unmet = true
		}
	}
	if unmet {
		if opts.DryRun {
			return plan, nil
		}
		return plan, &MergeRefusedError{Refusals: refusals}
	}

	if err := rt.applyMerge(ctx, plan, winner, loser, opts); err != nil {
		return nil, err
	}
	if opts.DryRun {
		return plan, nil
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit merge books: %w", err)
	}
	return plan, nil
}

// checkMerge loads both books and returns every refusal that applies.
func (r *BookRepo) checkMerge(ctx context.Context, plan *BookMergePlan, winnerID, loserID int64, opts BookMergeOptions) (winner, loser *models.Book, refusals []BookMergeRefusal, err error) {
	if winnerID == loserID {
		return nil, nil, []BookMergeRefusal{{Code: MergeRefusalSameBook, Message: "a book cannot be merged into itself"}}, nil
	}
	if winner, err = r.GetByID(ctx, winnerID); err != nil {
		return nil, nil, nil, err
	}
	if loser, err = r.GetByID(ctx, loserID); err != nil {
		return nil, nil, nil, err
	}
	if winner == nil {
		refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalNotFound, Message: fmt.Sprintf("the book to keep (%d) does not exist", winnerID)})
	}
	if loser == nil {
		refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalNotFound, Message: fmt.Sprintf("the book to merge (%d) does not exist", loserID)})
	}
	if winner == nil || loser == nil {
		return nil, nil, refusals, nil
	}
	plan.WinnerTitle, plan.LoserTitle = winner.Title, loser.Title

	if winner.Excluded || loser.Excluded {
		refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalExcluded, Message: "an excluded book cannot be merged, restore it first"})
	}
	if winner.AuthorID != loser.AuthorID {
		refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalAuthor, Message: "the books belong to different authors"})
	}
	if winner.OwnerUserID != loser.OwnerUserID {
		refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalOwner, Message: "the books belong to different users"})
	}
	wFiles, err := r.mergeFileCount(ctx, winner)
	if err != nil {
		return nil, nil, nil, err
	}
	lFiles, err := r.mergeFileCount(ctx, loser)
	if err != nil {
		return nil, nil, nil, err
	}
	if wFiles > 0 && lFiles > 0 {
		refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalBothHaveFiles,
			Message: "both books have files attached, delete the files of one of them first"})
	}
	// book_files.path is unique: a legacy path another book already tracks
	// cannot be given to the winner, which would end up with no file.
	for _, b := range []*models.Book{winner, loser} {
		paths, err := r.legacyFilePaths(ctx, b)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, f := range paths {
			var taken int
			if err := r.exec.QueryRowContext(ctx, `SELECT COUNT(*) FROM book_files WHERE path = ? AND book_id <> ?`, f.path, b.ID).Scan(&taken); err != nil {
				return nil, nil, nil, fmt.Errorf("check path of book %d: %w", b.ID, err)
			}
			if taken > 0 {
				refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalPathTaken,
					Message: fmt.Sprintf("the file %q of book %d is already tracked by another book, fix that first", f.path, b.ID)})
			}
		}
	}
	wl, ll := models.NormalizeLanguageCode(winner.Language), models.NormalizeLanguageCode(loser.Language)
	if wl != "" && ll != "" && wl != ll {
		refusals = append(refusals, BookMergeRefusal{Code: MergeRefusalLanguage, Confirmable: true,
			Message: fmt.Sprintf("the books have different languages (%s and %s), confirm to merge them anyway", wl, ll)})
	}
	return winner, loser, refusals, nil
}

// mergeFileCount counts the files a book has, from book_files and from the
// stored path columns that older rows still rely on.
func (r *BookRepo) mergeFileCount(ctx context.Context, b *models.Book) (int, error) {
	var n int
	if err := r.exec.QueryRowContext(ctx, `SELECT COUNT(*) FROM book_files WHERE book_id = ?`, b.ID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count files of book %d: %w", b.ID, err)
	}
	if n == 0 && (b.EbookFilePath != "" || b.AudiobookFilePath != "" || b.FilePath != "") {
		n = 1
	}
	return n, nil
}

// applyMerge moves the loser's rows to the winner, records the tombstones and
// deletes the loser. It runs inside the caller's transaction.
func (r *BookRepo) applyMerge(ctx context.Context, plan *BookMergePlan, winner, loser *models.Book, opts BookMergeOptions) error {
	var owner any
	if loser.OwnerUserID != 0 {
		owner = loser.OwnerUserID
	}
	var actor any
	if opts.ActorUserID != 0 {
		actor = opts.ActorUserID
	}

	// A book whose file is only in the legacy path columns has no book_files
	// row, and the status refresh at the end derives paths from book_files
	// alone. Give both books their rows first, or the path and the imported
	// state are lost and the book is searched again with the file on disk.
	for _, b := range []*models.Book{winner, loser} {
		if err := r.materializeLegacyFiles(ctx, b); err != nil {
			return err
		}
	}

	// Tombstones first: they need the loser's identifiers, which are dropped
	// below. One row per distinct id, the primary foreign_id included.
	ids, err := r.mergeLoserIdentities(ctx, loser)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := r.exec.ExecContext(ctx, `
			INSERT INTO merged_books (loser_foreign_id, loser_book_id, loser_title, winner_book_id, owner_user_id, merged_by_user_id)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (COALESCE(owner_user_id, 0), loser_foreign_id)
			DO UPDATE SET loser_book_id = excluded.loser_book_id, loser_title = excluded.loser_title,
			              winner_book_id = excluded.winner_book_id, merged_by_user_id = excluded.merged_by_user_id,
			              merged_at = CURRENT_TIMESTAMP`,
			id, loser.ID, loser.Title, winner.ID, owner, actor); err != nil {
			return fmt.Errorf("record merged book id %q: %w", id, err)
		}
	}
	plan.Tombstoned = ids

	// The series position is read before series_books rows move: a winner row
	// with no position takes the loser's.
	if _, err := r.exec.ExecContext(ctx, `
		UPDATE series_books
		SET position_in_series = (SELECT l.position_in_series FROM series_books l
		                          WHERE l.book_id = ? AND l.series_id = series_books.series_id)
		WHERE book_id = ? AND position_in_series = ''
		  AND EXISTS (SELECT 1 FROM series_books l
		              WHERE l.book_id = ? AND l.series_id = series_books.series_id AND l.position_in_series <> '')`,
		loser.ID, winner.ID, loser.ID); err != nil {
		return fmt.Errorf("carry series position: %w", err)
	}

	// Where a row would collide with one the winner has (the same series, the
	// same pending release), the winner's row is kept.
	for _, ref := range bookMergeRefs {
		moved, err := r.mergeApplyRef(ctx, ref, winner.ID, loser.ID)
		if err != nil {
			return err
		}
		if moved > 0 && ref.kind != mergeDrop && ref.kind != mergeLeave {
			plan.Moved = append(plan.Moved, BookMergeMoved{Table: ref.table + "." + ref.column, Rows: moved})
		}
	}

	// Winner keeps its own identity. Only a link the winner lacks is adopted
	// from the loser, and the title is locked so the loser's provider cannot
	// rename the winner on the next refresh.
	if _, err := r.exec.ExecContext(ctx, `
		UPDATE books SET
		  calibre_id = COALESCE(calibre_id, ?),
		  selected_edition_id = COALESCE(selected_edition_id, ?)
		WHERE id = ?`,
		nullInt64(loser.CalibreID), nullInt64(loser.SelectedEditionID), winner.ID); err != nil {
		return fmt.Errorf("adopt loser links: %w", err)
	}
	winner.LockField(models.BookFieldTitle)
	locked, err := json.Marshal(lockedOrEmpty(winner.LockedFields))
	if err != nil {
		return fmt.Errorf("marshal locked fields: %w", err)
	}
	if _, err := r.exec.ExecContext(ctx, `UPDATE books SET locked_fields = ? WHERE id = ?`, string(locked), winner.ID); err != nil {
		return fmt.Errorf("lock winner title: %w", err)
	}

	if _, err := r.exec.ExecContext(ctx, `DELETE FROM books WHERE id = ?`, loser.ID); err != nil {
		return fmt.Errorf("delete merged book %d: %w", loser.ID, err)
	}

	// Files may have moved, so the winner's stored paths and status are
	// derived again from book_files.
	if err := r.refreshBookStatus(ctx, winner.ID); err != nil {
		return err
	}

	// The actor goes in the event as well as on the tombstones: the event
	// stays with the book's history, the tombstones go when the winner does.
	var actorName string
	if opts.ActorUserID != 0 {
		if err := r.exec.QueryRowContext(ctx, `SELECT username FROM users WHERE id = ?`, opts.ActorUserID).Scan(&actorName); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("look up the user who merged: %w", err)
		}
	}
	data, err := json.Marshal(map[string]any{
		"loserBookId":    loser.ID,
		"loserTitle":     loser.Title,
		"foreignIds":     ids,
		"mergedByUserId": opts.ActorUserID,
		"mergedByName":   actorName,
		"message":        fmt.Sprintf("Merged %q into this book. This cannot be undone.", loser.Title),
	})
	if err != nil {
		return fmt.Errorf("marshal merge history: %w", err)
	}
	ev := &models.HistoryEvent{
		BookID:      &winner.ID,
		EventType:   models.HistoryEventBookMerged,
		SourceTitle: winner.Title,
		Data:        string(data),
		OwnerUserID: winner.OwnerUserID,
	}
	return insertHistoryEvent(ctx, r.exec, ev)
}

// materializeLegacyFiles writes a book_files row for each path the book holds
// only in ebook_file_path, audiobook_file_path or the untyped file_path, when
// the book has no book_files rows. file_path counts only when the typed
// columns are empty, as migration 028 treats it. A path another book already
// tracks is left alone, since book_files.path is unique.
func (r *BookRepo) materializeLegacyFiles(ctx context.Context, b *models.Book) error {
	paths, err := r.legacyFilePaths(ctx, b)
	if err != nil {
		return err
	}
	for _, f := range paths {
		if _, err := r.exec.ExecContext(ctx,
			`INSERT OR IGNORE INTO book_files (book_id, format, path) VALUES (?, ?, ?)`, b.ID, f.format, f.path); err != nil {
			return fmt.Errorf("track legacy %s path of book %d: %w", f.format, b.ID, err)
		}
	}
	return nil
}

type legacyFilePath struct{ format, path string }

// legacyFilePaths lists the paths a book holds only in the legacy columns:
// none when it has book_files rows, otherwise ebook then audiobook, with the
// untyped file_path standing in as the ebook only when both typed columns are
// empty (migration 028).
func (r *BookRepo) legacyFilePaths(ctx context.Context, b *models.Book) ([]legacyFilePath, error) {
	var rows int
	if err := r.exec.QueryRowContext(ctx, `SELECT COUNT(*) FROM book_files WHERE book_id = ?`, b.ID).Scan(&rows); err != nil {
		return nil, fmt.Errorf("count files of book %d: %w", b.ID, err)
	}
	if rows > 0 {
		return nil, nil
	}
	var ebook, audio, file string
	if err := r.exec.QueryRowContext(ctx,
		`SELECT COALESCE(ebook_file_path,''), COALESCE(audiobook_file_path,''), COALESCE(file_path,'') FROM books WHERE id = ?`, b.ID).
		Scan(&ebook, &audio, &file); err != nil {
		return nil, fmt.Errorf("read stored paths of book %d: %w", b.ID, err)
	}
	if ebook == "" && audio == "" {
		ebook = file
	}
	var out []legacyFilePath
	for _, f := range []legacyFilePath{{models.MediaTypeEbook, ebook}, {models.MediaTypeAudiobook, audio}} {
		if f.path != "" {
			out = append(out, f)
		}
	}
	return out, nil
}

// mergeApplyRef performs one mergeRef and returns the rows moved.
func (r *BookRepo) mergeApplyRef(ctx context.Context, ref mergeRef, winnerID, loserID int64) (int64, error) {
	where := ref.column + " = ?"
	if ref.where != "" {
		where += " AND " + ref.where
	}
	switch ref.kind {
	case mergeLeave:
		return 0, nil
	case mergeDrop:
		if _, err := r.exec.ExecContext(ctx, "DELETE FROM "+ref.table+" WHERE "+where, loserID); err != nil {
			return 0, fmt.Errorf("merge drop %s.%s: %w", ref.table, ref.column, err)
		}
		return 0, nil
	}
	verb := "UPDATE "
	if ref.kind == mergeMoveOrDrop {
		verb = "UPDATE OR IGNORE "
	}
	res, err := r.exec.ExecContext(ctx, verb+ref.table+" SET "+ref.column+" = ? WHERE "+where, winnerID, loserID)
	if err != nil {
		return 0, fmt.Errorf("merge move %s.%s: %w", ref.table, ref.column, err)
	}
	moved, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("merge move %s.%s: %w", ref.table, ref.column, err)
	}
	if ref.kind == mergeMoveOrDrop {
		// Rows that collided with one the winner has stay behind. Deleted
		// here rather than left to a foreign key cascade, which depends on a
		// pragma that is connection state (#1727).
		if _, err := r.exec.ExecContext(ctx, "DELETE FROM "+ref.table+" WHERE "+where, loserID); err != nil {
			return 0, fmt.Errorf("merge drop leftovers %s.%s: %w", ref.table, ref.column, err)
		}
	}
	return moved, nil
}

// mergeLoserIdentities returns the loser's primary foreign_id and every id in
// book_identifiers, without blanks or repeats.
func (r *BookRepo) mergeLoserIdentities(ctx context.Context, loser *models.Book) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	add(loser.ForeignID)
	rows, err := r.exec.QueryContext(ctx, `SELECT foreign_id FROM book_identifiers WHERE book_id = ? ORDER BY foreign_id`, loser.ID)
	if err != nil {
		return nil, fmt.Errorf("list identifiers of book %d: %w", loser.ID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan identifier: %w", err)
		}
		add(id)
	}
	return out, rows.Err()
}

// IsMergedAway reports whether any of the foreign ids was merged into another
// book in a scope that covers ownerUserID: the shared scope (no owner) covers
// everyone, and a user's own scope covers that user only. Add Book uses the
// same rule through MergedWinnerVisibleTo, so the two cannot disagree.
func (r *BookRepo) IsMergedAway(ctx context.Context, ownerUserID int64, foreignIDs ...string) (bool, error) {
	for _, id := range foreignIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		var one int
		err := r.exec.QueryRowContext(ctx,
			`SELECT 1 FROM merged_books WHERE loser_foreign_id = ? AND (owner_user_id IS NULL OR owner_user_id = ?) LIMIT 1`,
			id, ownerUserID).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("check merged book id %q: %w", id, err)
		}
		return true, nil
	}
	return false, nil
}

// MergedBookRecord is one tombstone row.
type MergedBookRecord struct {
	ForeignID    string
	LoserBookID  int64
	LoserTitle   string
	WinnerBookID int64
	OwnerUserID  int64
	MergedByUser int64
}

// ListMergedInto returns the tombstones that point at the winner.
func (r *BookRepo) ListMergedInto(ctx context.Context, winnerID int64) ([]MergedBookRecord, error) {
	rows, err := r.exec.QueryContext(ctx, `
		SELECT loser_foreign_id, loser_book_id, loser_title, winner_book_id,
		       COALESCE(owner_user_id, 0), COALESCE(merged_by_user_id, 0)
		FROM merged_books WHERE winner_book_id = ? ORDER BY id`, winnerID)
	if err != nil {
		return nil, fmt.Errorf("list merged books: %w", err)
	}
	defer rows.Close()
	var out []MergedBookRecord
	for rows.Next() {
		var m MergedBookRecord
		if err := rows.Scan(&m.ForeignID, &m.LoserBookID, &m.LoserTitle, &m.WinnerBookID, &m.OwnerUserID, &m.MergedByUser); err != nil {
			return nil, fmt.Errorf("scan merged book: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func nullInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

// MergedWinnerVisibleTo returns the book a foreign id was merged into, when
// the id was merged in a scope the user can see: the user's own, or the shared
// one (userID 0 sees only the shared scope). It returns nil for an id that was
// not merged away. Add book uses it to answer "already in your library" with
// the surviving book instead of creating the loser again.
func (r *BookRepo) MergedWinnerVisibleTo(ctx context.Context, foreignID string, userID int64) (*models.Book, error) {
	foreignID = strings.TrimSpace(foreignID)
	if foreignID == "" {
		return nil, nil
	}
	var winnerID int64
	err := r.exec.QueryRowContext(ctx, `
		SELECT winner_book_id FROM merged_books
		WHERE loser_foreign_id = ? AND (owner_user_id IS NULL OR owner_user_id = ?)
		ORDER BY id DESC LIMIT 1`, foreignID, userID).Scan(&winnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("look up merged book id %q: %w", foreignID, err)
	}
	return r.GetByID(ctx, winnerID)
}
