package api

import (
	"context"
	"log/slog"
)

// bookDeleteResult says what deleteBookCore did to the book's files. Both
// counts are zero when files were not asked to be deleted, or the book had
// none.
type bookDeleteResult struct {
	// FilesRemoved counts tracked paths the delete went through for.
	FilesRemoved int
	// FilesKept counts tracked paths still on disk although deleteFiles was
	// set: outside every library root, still tracked by another book, or the
	// removal failed. Each one is in the log.
	FilesKept int
}

// note records the outcome of one path's removal.
func (r *bookDeleteResult) note(skipped bool, err error) {
	if skipped || err != nil {
		r.FilesKept++
		return
	}
	r.FilesRemoved++
}

// deleteBookCore removes one book record, and with deleteFiles its files too.
// It is everything DELETE /book/{id} does after its ownership check, split out
// so an approved removal request (requests_removal.go) deletes through the
// same code and there is one deletion path. The caller has already decided
// that the account acting may delete this book: nothing here checks ownership.
//
// It deletes the book row and nothing else by id. The author, the series and
// every other book are left alone; book_files rows and series memberships go
// with the row through their foreign keys.
//
// deleteFiles also removes every on-disk file tracked in book_files before
// dropping the record. Each path is first run through the library-root
// containment check (Wave 1 / Bundle B) so a tampered or mis-imported
// `file_path` outside any configured root cannot redirect the on-disk delete.
// Skipped paths are WARN-logged; the DB delete below still proceeds — the row
// is going away regardless, and a loud refusal is better than silently
// walking outside the library. The result says how many paths that was, so a
// caller that tells a person "the files were deleted" can tell the truth.
func (h *BookHandler) deleteBookCore(ctx context.Context, id int64, deleteFiles bool) (bookDeleteResult, error) {
	var result bookDeleteResult
	if deleteFiles {
		files, _ := h.books.ListFiles(ctx, id)
		for _, f := range files {
			skipped, err := safeRemoveBookPath(ctx, h.roots, h.books, id, f.Path, "", "id", id)
			if err != nil {
				slog.Warn("book delete: failed to remove file", "id", id, "path", f.Path, "error", err)
			}
			result.note(skipped, err)
		}
		// Fallback for books imported before the book_files migration. This book
		// has no book_files rows, so safeRemoveBookPath's ownership guard (exclude
		// this id) skips any legacy path another book still tracks — a stale
		// legacy column left by a mis-detached reassign must not take out the file
		// the target now needs (#1368).
		if len(files) == 0 {
			if book, _ := h.books.GetByID(ctx, id); book != nil {
				for _, p := range []string{book.EbookFilePath, book.AudiobookFilePath, book.FilePath} {
					if p == "" {
						continue
					}
					skipped, err := safeRemoveBookPath(ctx, h.roots, h.books, id, p, "", "id", id)
					if err != nil {
						slog.Warn("book delete: failed to remove legacy file", "id", id, "path", p, "error", err)
					}
					result.note(skipped, err)
				}
			}
		}
		// Clean up any pending/completed download records for this book so the
		// queue does not show stale entries after a full book deletion.
		if h.downloads != nil {
			if err := h.downloads.DeleteByBook(ctx, id); err != nil {
				slog.Warn("book delete: failed to clean download records", "id", id, "error", err)
			}
		}
	}
	return result, h.books.Delete(ctx, id)
}
