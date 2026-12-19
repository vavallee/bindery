package importer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// FixMatch describes a Fix match (Reassign, #1238): the user said a file
// tracked on one book really belongs to another. The handler detaches the
// file from FromBookID before the import runs; the importer uses this to
// record the move in history and, should the source path still be held by
// another book when the import records it, to move that row deliberately
// instead of refusing (#2937).
type FixMatch struct {
	// FromBookID and FromTitle name the book the file was detached from. Zero
	// when the handler found no row to detach.
	FromBookID int64
	FromTitle  string
	// SourcePaths are the spellings of the file being reassigned (the path
	// the client sent and its symlink-resolved form, #1368). Only these paths
	// may be moved off another book; any other owned path still fails.
	SourcePaths []string
}

type fixMatchKey struct{}

// WithFixMatch marks ctx as a Fix match import. ImportFromPath keeps the
// value, so the Reassign handler sets it on the context it hands the import.
func WithFixMatch(ctx context.Context, fm FixMatch) context.Context {
	return context.WithValue(ctx, fixMatchKey{}, &fm)
}

func fixMatchFrom(ctx context.Context) *FixMatch {
	fm, _ := ctx.Value(fixMatchKey{}).(*FixMatch)
	return fm
}

// covers reports whether path is one of the files the user reassigned.
func (fm *FixMatch) covers(path string) bool {
	clean := filepath.Clean(path)
	for _, p := range fm.SourcePaths {
		if p != "" && filepath.Clean(p) == clean {
			return true
		}
	}
	return false
}

// recordImportedFile writes the book_files row for a file this import placed.
//
// book_files.path is unique and used to be inserted OR IGNORE, so a path
// another book already tracked recorded nothing while the import carried on
// to report success (#2937). AddBookFile now refuses with *db.PathOwnedError,
// and this turns that into a reason the user can act on, naming the book that
// holds the file. The one exception is a Fix match of that very file, where
// moving the row is what the user asked for: the row moves and the move is
// recorded in history once the import completes.
//
// The reason lands on dl, which its owner reads in the queue. With tenancy on,
// a holding book another user owns is not named (see pathOwnedReason).
func (s *Scanner) recordImportedFile(ctx context.Context, dl *models.Download, book *models.Book, format, path string) error {
	err := s.books.AddBookFile(ctx, book.ID, format, path)
	var owned *db.PathOwnedError
	if !errors.As(err, &owned) {
		return err
	}
	fm := fixMatchFrom(ctx)
	if fm == nil || !fm.covers(path) {
		return s.pathOwnedReason(ctx, dl, book, owned)
	}
	prev, err := s.books.MoveBookFile(ctx, path, book.ID, format)
	if err != nil {
		return fmt.Errorf("fix match: move book file: %w", err)
	}
	slog.Info("fix match: moved a tracked file to the chosen book",
		"path", path, "fromBookID", prev, "toBookID", book.ID)
	if fm.FromBookID == 0 {
		fm.FromBookID, fm.FromTitle = owned.OwnerBookID, owned.OwnerTitle
	}
	return nil
}

// refreshAfterCommit re-derives the paths a book renders once a staged file
// has really been promoted to destPath (#4142).
//
// recordImportedFile runs before commit on purpose (see the staging comment in
// the ebook import loop), and the refresh inside AddBookFile only counts rows
// whose file exists on disk. So at that refresh the file being imported is
// never a candidate: each one sees only the files committed before it, and the
// format imported last could not become the rendered ebook path, even when it
// was the most preferred one. Importing pdf, azw3, mobi, epub left the AZW3
// rendered until the next library scan.
//
// It runs after every commit rather than once after the loop so the rendered
// path is right at each step: the per-file work that follows a commit (cover
// fill, Calibre and library pushes) and anything reading the book while a
// large download is still copying see the best of the files that have landed,
// and so does a process that stops midway through the loop.
//
// A failure is logged and not returned. The file and its row are both in
// place, so the import succeeded; the worst outcome is the old one, a less
// preferred format rendered until the next library scan re-derives it.
func (s *Scanner) refreshAfterCommit(ctx context.Context, bookID int64, destPath string) {
	if err := s.books.RefreshBookStatus(ctx, bookID); err != nil {
		slog.Warn("failed to refresh book paths after import; the next library scan will re-derive them",
			"bookID", bookID, "path", destPath, "error", err)
	}
}

// pathOwnedReason is the error recordImportedFile returns when another book
// already tracks path. It still matches *db.PathOwnedError through errors.As,
// which is how the import decides to block rather than retry.
//
// The usual text names the holding book's title and id. With tenancy on, when
// that book's owner is not the download's owner (or cannot be read), the
// reason says only that another book in the library uses the path: the
// download's owner cannot open that book, and its title and id are another
// user's data.
//
// The hint after the owner is worded for the download's owner: Fix match is
// admin only, so a non admin is told to ask an admin rather than pointed at
// an action they cannot take (#3560).
func (s *Scanner) pathOwnedReason(ctx context.Context, dl *models.Download, book *models.Book, owned *db.PathOwnedError) error {
	if auth.EnforceTenancy() {
		var dlOwner int64
		if dl != nil {
			dlOwner = dl.OwnerUserID
		}
		holder, err := s.books.GetByID(ctx, owned.OwnerBookID)
		if err != nil || holder == nil || holder.OwnerUserID != dlOwner {
			return &pathOwnedElsewhereError{owned: owned}
		}
	}
	switch s.downloadOwnerRole(ctx, dl) {
	case ownerAdmin:
		return fmt.Errorf("%w; if the file is really %q, use Fix match on that book to move it here", owned, book.Title)
	case ownerNotAdmin:
		// Fix match sits behind RequireAdmin (#3560): pointing a plain user
		// at it leaves them with an action they cannot take.
		return fmt.Errorf("%w; if the file is really %q, ask an admin to use Fix match on that book to move it here", owned, book.Title)
	default:
		return fmt.Errorf("%w; if the file is really %q, an admin can use Fix match on that book to move it here", owned, book.Title)
	}
}

type ownerRole int

const (
	ownerRoleUnknown ownerRole = iota
	ownerAdmin
	ownerNotAdmin
)

// downloadOwnerRole reports whether the user who reads dl's block reason
// in their queue can run Fix match, which is admin only (stored role; an auth
// mode that elevates everyone is not visible to the importer). The reason is
// written for the download's owner, not for whoever triggered this import
// (an admin's Fix match can leave a reason on another user's download).
// Unknown when there is no owner recorded, no user repository wired, or the
// owner cannot be read; the caller then words the hint so it is true for
// either role.
func (s *Scanner) downloadOwnerRole(ctx context.Context, dl *models.Download) ownerRole {
	if dl == nil || dl.OwnerUserID == 0 || s.users == nil {
		return ownerRoleUnknown
	}
	u, err := s.users.GetByID(ctx, dl.OwnerUserID)
	if err != nil || u == nil {
		return ownerRoleUnknown
	}
	if u.IsAdmin() {
		return ownerAdmin
	}
	return ownerNotAdmin
}

// uniqueEbookDestination returns an unused filename for a normal ebook import.
//
// Naming templates intentionally allow two distinct books to render to the
// same path: provider duplicates, two authors with the same displayed name,
// and editions that share a title are all legitimate library states. Both a
// normal import and a Fix match preserve both books by adding the same
// " (2)" suffix audiobook folders already use. A Fix match differs only in
// keeping its requested path when that path is free or is srcFile itself. Both the database and the
// filesystem participate: an untracked file must never be replaced, and a
// tracked file must not be claimed from its current book.
func (s *Scanner) uniqueEbookDestination(ctx context.Context, book *models.Book, srcFile, dest string) (string, error) {
	if book == nil {
		return dest, nil
	}
	if fixMatchFrom(ctx) != nil {
		// A Fix match keeps its requested destination when nothing is there,
		// when the file being relocated already is, or when another book
		// tracks the path (recordImportedFile then refuses the import before
		// anything is placed, and that refusal is what the user is told). An
		// untracked file there is one the match must not replace, so it falls
		// through to the suffix search below, which never returns an existing
		// untracked path.
		if _, err := os.Lstat(dest); os.IsNotExist(err) || s.sameFilePath(srcFile, dest) {
			return dest, nil
		}
		owner, err := s.books.GetByTrackedPath(ctx, dest)
		if err != nil {
			return "", fmt.Errorf("look up ebook destination owner: %w", err)
		}
		if owner != nil && owner.ID != book.ID {
			return dest, nil
		}
	}
	ext := filepath.Ext(dest)
	stem := strings.TrimSuffix(dest, ext)
	for n := 1; n < 1000; n++ {
		candidate := dest
		if n > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, n, ext)
		}
		owner, err := s.books.GetByTrackedPath(ctx, candidate)
		if err != nil {
			return "", fmt.Errorf("look up ebook destination owner: %w", err)
		}
		if owner != nil && owner.ID != book.ID {
			continue
		}
		if owner != nil {
			return candidate, nil
		}
		if _, err := os.Lstat(candidate); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", fmt.Errorf("check ebook destination %q: %w", candidate, err)
		}
		return candidate, nil
	}
	return "", fmt.Errorf("no available ebook destination for %q after 999 attempts", dest)
}

// folderHoldsOtherBooksFiles reports whether a live book other than bookID
// tracks a path below dir (#3556). A folder is moved or claimed whole (an
// audiobook row covers everything under it), so a folder holding such a file
// cannot be moved or taken over without carrying that file away from its own
// row. Rows left by deleted books do not count, so they cannot hold a folder
// in place for good. Matching ignores ASCII case, which can only make the
// answer more cautious.
func (s *Scanner) folderHoldsOtherBooksFiles(ctx context.Context, dir string, bookID int64) (bool, error) {
	paths, err := s.books.LivePathsUnderForOtherBooks(ctx, dir, bookID)
	if err != nil {
		return false, err
	}
	return len(paths) > 0, nil
}

// heldFolderReason returns why dir cannot be moved whole, or "" when no live
// book other than bookID tracks a file below it (#3556). The reason is
// written for viewerUserID. It names the held file so the reader knows what
// to move out, except under tenancy when every held file belongs to a book
// another user owns: that path is another user's data, so the reason then
// only says that such a file exists.
func (s *Scanner) heldFolderReason(ctx context.Context, dir string, bookID, viewerUserID int64) (string, error) {
	paths, err := s.books.LivePathsUnderForOtherBooks(ctx, dir, bookID)
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	named := ""
	for _, p := range paths {
		if !auth.EnforceTenancy() {
			named = p
			break
		}
		holder, err := s.books.GetByTrackedPath(ctx, p)
		if err == nil && holder != nil && holder.OwnerUserID == viewerUserID {
			named = p
			break
		}
	}
	if named == "" {
		return folderHoldsOtherBooksFilesMsg, nil
	}
	return fmt.Sprintf("this folder also holds %s, which another book tracks, so moving the folder would carry that file away from its book. "+
		"Move that file out of the folder first (or use Forget this file on the book it belongs to)", named), nil
}

// folderHoldsOtherBooksFilesMsg explains a refused folder move without naming
// the held file: with tenancy on, the book tracking it belongs to another user.
const folderHoldsOtherBooksFilesMsg = "this folder also holds a file another book tracks, so moving it would carry that file away from its book. " +
	"Move that file out of the folder first (or use Forget this file on the book it belongs to)"

// FolderRelocationRefusal reports why importing srcPath for bookID would carry
// a file another book tracks away from it, or "" when it would not (#3556).
// That happens only for an audiobook FOLDER placed in move mode: the folder is
// moved whole, so everything in it goes. Copy and hardlink leave the source,
// and every file in it, where it was.
//
// Fix match calls this before detaching the file from its current book, so a
// refusal leaves that book's row in place rather than leaving the folder
// tracked by nobody. The import runs the same check as a backstop. The mode
// is resolved with the inputs tryImportInternal uses for a manual import.
func (s *Scanner) FolderRelocationRefusal(ctx context.Context, bookID int64, srcPath, formatHint string, viewerUserID int64) (string, error) {
	info, err := os.Stat(srcPath)
	if err != nil || !info.IsDir() {
		return "", nil
	}
	if previewFormat(ctx, srcPath, formatHint) != models.MediaTypeAudiobook {
		return "", nil
	}
	book, err := s.books.GetByID(ctx, bookID)
	if err != nil || book == nil {
		return "", err
	}
	var author *models.Author
	if a, aerr := s.authors.GetByID(ctx, book.AuthorID); aerr == nil {
		author = a
	}
	configured := effectiveConfiguredMode(s.downloadImportMode(ctx, srcPath, formatHint, nil), "")
	if s.resolveImportMode(configured, srcPath, s.effectiveAudiobookDir(ctx, author)) != "move" {
		return "", nil
	}
	return s.heldFolderReason(ctx, srcPath, bookID, viewerUserID)
}

// pathOwnedElsewhereError is a *db.PathOwnedError whose text leaves out the
// book that holds the path.
type pathOwnedElsewhereError struct{ owned *db.PathOwnedError }

func (e *pathOwnedElsewhereError) Error() string {
	return fmt.Sprintf("%s: the destination path is already used by another book in the library", e.owned.Path)
}

func (e *pathOwnedElsewhereError) Unwrap() error { return e.owned }

// recordFixMatchMove writes the bookFileMoved history row for a Fix match
// whose import completed, naming the book the file came from. dest is where
// the file now lives. A plain import, or a Fix match that found nothing to
// detach, writes nothing.
func (s *Scanner) recordFixMatchMove(ctx context.Context, book *models.Book, dest string) {
	fm := fixMatchFrom(ctx)
	if fm == nil || book == nil || fm.FromBookID == 0 || fm.FromBookID == book.ID {
		return
	}
	source := ""
	if len(fm.SourcePaths) > 0 {
		source = fm.SourcePaths[0]
	}
	s.createHistoryEvent(ctx, models.HistoryEventBookFileMoved, book.Title, &book.ID, book.OwnerUserID, map[string]string{
		"path":       dest,
		"sourcePath": source,
		"fromBookId": strconv.FormatInt(fm.FromBookID, 10),
		"fromTitle":  fm.FromTitle,
		"message":    fmt.Sprintf("Fix match moved this file from %q (id %d)", fm.FromTitle, fm.FromBookID),
	})
}

// RelinkResult describes what RelinkFile did.
type RelinkResult struct {
	// Path is the book_files path that now belongs to the target book. The
	// file itself is wherever it was.
	Path   string
	Format string
	// FromBookID is the book the row was taken from, 0 when the path was not
	// tracked before.
	FromBookID int64
	// Unchanged is true when the path already belonged to the target book.
	Unchanged bool
}

// RelinkFile is Fix match's "correct the match only" mode (#2055): it makes
// bookID the owner of the tracked file without touching the file on disk. No
// import runs, so nothing is moved, renamed or deleted, which is what the *arr
// apps' fix match does and what a library imported in place expects.
//
// paths are the spellings of the file the user picked (the path the client
// sent and its symlink-resolved form, #1368); the first one book_files tracks
// is the row relinked, keeping the stored spelling. An untracked file is
// recorded under the first spelling. formatHint wins over the stored format,
// which wins over detection from the path.
func (s *Scanner) RelinkFile(ctx context.Context, bookID int64, paths []string, formatHint string) (RelinkResult, error) {
	if len(paths) == 0 {
		return RelinkResult{}, fmt.Errorf("relink: no path")
	}
	book, err := s.books.GetByID(ctx, bookID)
	if err != nil {
		return RelinkResult{}, fmt.Errorf("relink: load book %d: %w", bookID, err)
	}
	if book == nil {
		return RelinkResult{}, fmt.Errorf("relink: book %d not found", bookID)
	}
	var stored *models.BookFile
	for _, p := range paths {
		if p == "" {
			continue
		}
		f, err := s.books.FileByPath(ctx, filepath.Clean(p))
		if err != nil {
			return RelinkResult{}, fmt.Errorf("relink: %w", err)
		}
		if f != nil {
			stored = f
			break
		}
	}
	res := RelinkResult{Path: filepath.Clean(paths[0]), Format: formatHint}
	if stored != nil {
		res.Path = stored.Path
		if res.Format == "" {
			res.Format = stored.Format
		}
	}
	if res.Format == "" {
		res.Format = lookupDetectFormat(filepath.Clean(paths[len(paths)-1]))
	}
	if stored != nil && stored.BookID == bookID {
		res.Unchanged = true
		return res, nil
	}
	prev, err := s.books.MoveBookFile(ctx, res.Path, bookID, res.Format)
	if err != nil {
		return RelinkResult{}, fmt.Errorf("relink: move book file: %w", err)
	}
	res.FromBookID = prev
	slog.Info("fix match: linked a file to the chosen book without moving it",
		"path", res.Path, "fromBookID", prev, "toBookID", bookID)
	if prev == bookID {
		return res, nil
	}
	data := map[string]string{
		"path":       res.Path,
		"sourcePath": res.Path,
		"message":    "Fix match linked this file, which no book tracked, and left it where it was",
	}
	if prev != 0 {
		fromTitle := ""
		if from, err := s.books.GetByID(ctx, prev); err == nil && from != nil {
			fromTitle = from.Title
		}
		data["fromBookId"] = strconv.FormatInt(prev, 10)
		data["fromTitle"] = fromTitle
		data["message"] = fmt.Sprintf("Fix match linked this file from %q (id %d) and left it where it was", fromTitle, prev)
	}
	// Written for an untracked file too, so the link never appears on a
	// book's History without a trace of where it came from.
	s.createHistoryEvent(ctx, models.HistoryEventBookFileMoved, book.Title, &book.ID, book.OwnerUserID, data)
	return res, nil
}
