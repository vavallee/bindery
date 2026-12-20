package api

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strconv"
)

// bookDeleteResult says what deleteBookCore did to the book's tracked paths.
// Every tracked path lands in exactly one count.
type bookDeleteResult struct {
	// FilesRemoved counts paths that were on disk and the delete went
	// through for.
	FilesRemoved int
	// FilesKept counts paths still on disk although deleteFiles was set:
	// outside every library root, still tracked by another book, or the
	// removal failed. Each one is in the log.
	FilesKept int
	// FilesMissing counts paths that were already gone from disk, so there
	// was nothing to delete or to leave.
	FilesMissing int
	// FilesLeft counts paths on disk that stayed because deleteFiles was not
	// set.
	FilesLeft int
	// FilesUnknown: deleteFiles was not set and the tracked paths could not
	// be read, so the counts are all zero and say nothing about the disk.
	FilesUnknown bool
}

// trackedBookPath is one path deleteBookCore acts on.
type trackedBookPath struct {
	path   string
	legacy bool // from the pre book_files columns
}

// trackedPaths lists the paths a book's files are tracked under: its
// book_files rows, or for a book imported before that table the legacy path
// columns. This book has no book_files rows in that case, so
// safeRemoveBookPath's ownership guard (exclude this id) skips any legacy
// path another book still tracks: a stale legacy column left by a mis-detached
// reassign must not take out the file the target now needs (#1368).
func (h *BookHandler) trackedPaths(ctx context.Context, id int64) ([]trackedBookPath, error) {
	files, err := h.books.ListFiles(ctx, id)
	if err != nil {
		return nil, err
	}
	paths := make([]trackedBookPath, 0, len(files))
	for _, f := range files {
		paths = append(paths, trackedBookPath{path: f.Path})
	}
	if len(files) > 0 {
		return paths, nil
	}
	book, err := h.books.GetByID(ctx, id)
	if err != nil || book == nil {
		return nil, err
	}
	for _, p := range []string{book.EbookFilePath, book.AudiobookFilePath, book.FilePath} {
		if p != "" {
			paths = append(paths, trackedBookPath{path: p, legacy: true})
		}
	}
	return paths, nil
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
//
// The tracked paths are read before anything is touched. With deleteFiles,
// when they cannot be read nothing is deleted and the error is returned:
// going on would drop the row, take the book_files rows with it and leave
// files on disk that nothing points at, although the caller asked for them to
// go. Without deleteFiles the paths are only wanted for the counts, so a read
// error is logged, FilesUnknown is set and the record is deleted as it always
// was: a book whose book_files rows cannot be read (one bad created_at is
// enough) must still be removable.
func (h *BookHandler) deleteBookCore(ctx context.Context, id int64, deleteFiles bool) (bookDeleteResult, error) {
	var result bookDeleteResult
	paths, err := h.trackedPaths(ctx, id)
	if err != nil {
		if deleteFiles {
			return result, fmt.Errorf("read the files of book %d before deleting it: %w", id, err)
		}
		slog.Warn("book delete: could not read the book's tracked files; deleting the record only", "id", id, "error", err)
		result.FilesUnknown = true
	}
	for _, p := range paths {
		_, statErr := os.Lstat(p.path)
		missing := errors.Is(statErr, fs.ErrNotExist)
		if !deleteFiles {
			if missing {
				result.FilesMissing++
			} else {
				result.FilesLeft++
			}
			continue
		}
		// Run for a missing path too: it also sweeps what sits beside it.
		skipped, err := safeRemoveBookPath(ctx, h.roots, h.books, id, p.path, "", "id", id)
		if err != nil {
			slog.Warn("book delete: failed to remove file", "id", id, "path", p.path, "legacy", p.legacy, "error", err)
		}
		switch {
		case missing:
			result.FilesMissing++
		case skipped || err != nil:
			result.FilesKept++
		default:
			result.FilesRemoved++
		}
	}
	if deleteFiles && h.downloads != nil {
		// Clean up any pending/completed download records for this book so the
		// queue does not show stale entries after a full book deletion.
		if err := h.downloads.DeleteByBook(ctx, id); err != nil {
			slog.Warn("book delete: failed to clean download records", "id", id, "error", err)
		}
	}
	return result, h.books.Delete(ctx, id)
}

// filesKeptHeader names the response header that says how many tracked paths a
// delete left on disk although it was asked to remove them: outside the
// library roots, owned by another book, or a folder that may hold other books
// (#4555). The status and body of the delete are unchanged, so a client that
// ignores the header sees what it saw before. The log says why for each path.
const filesKeptHeader = "X-Bindery-Files-Kept"

func setFilesKeptHeader(w http.ResponseWriter, kept int) {
	if kept > 0 {
		w.Header().Set(filesKeptHeader, strconv.Itoa(kept))
	}
}
