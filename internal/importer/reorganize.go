package importer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/dirperm"
	"github.com/vavallee/bindery/internal/importer/formatsniff"
	"github.com/vavallee/bindery/internal/models"
)

// Reorganize move statuses (#1181). Every previewed file carries one so the UI
// can show why a file will or will not move before anything touches disk.
const (
	ReorgStatusMove      = "move"      // proposed differs from current; ready to move
	ReorgStatusNoop      = "noop"      // already at the templated location
	ReorgStatusCollision = "collision" // a different file already occupies the proposed path
	ReorgStatusMissing   = "missing"   // the tracked file is not on disk
	ReorgStatusError     = "error"     // the target path could not be computed
	ReorgStatusMoved     = "moved"     // apply: the move completed
	ReorgStatusFailed    = "failed"    // apply: the move failed
)

// ReorganizeMove is a single tracked file's current location and where the
// current naming template says it should live. It is the unit of both the
// preview (proposed moves) and the apply result (with Status updated to
// moved/failed).
type ReorganizeMove struct {
	BookID    int64  `json:"bookId"`
	FileID    int64  `json:"fileId"`
	Format    string `json:"format"`
	BookTitle string `json:"bookTitle"`
	Author    string `json:"author"`
	Current   string `json:"current"`
	Proposed  string `json:"proposed"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	// Sidecar is the metadata.opf action for this file when
	// import.write_opf_sidecar is on (#4008). Preview: "write", "unchanged" or
	// "foreign". Apply: "written", "unchanged", "foreign" or "failed". Empty
	// when the setting is off, the format is in External import mode, or the
	// row is not a file already in place.
	Sidecar        string `json:"sidecar,omitempty"`
	SidecarMessage string `json:"sidecarMessage,omitempty"`
	// Tracks lists the audio files inside a tracked audiobook folder that are
	// renamed in place to naming.audiobook_file_template.
	Tracks []TrackRename `json:"tracks,omitempty"`
}

// TrackRename is one in-place rename inside an audiobook folder, by base name.
type TrackRename struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Sidecar actions on a ReorganizeMove.
const (
	ReorgSidecarWrite     = "write"     // preview: would be written
	ReorgSidecarWritten   = "written"   // apply: written
	ReorgSidecarUnchanged = "unchanged" // Bindery's own file already current
	ReorgSidecarForeign   = "foreign"   // someone else's metadata.opf, left alone
	ReorgSidecarFailed    = "failed"    // apply: the write failed
	ReorgSidecarShared    = "shared"    // the folder holds files of more than one book, nothing written
)

// PreviewReorganizeBook returns the proposed moves for one book's tracked
// files. It never touches disk.
func (s *Scanner) PreviewReorganizeBook(ctx context.Context, bookID int64) ([]ReorganizeMove, error) {
	book, err := s.books.GetByID(ctx, bookID)
	if err != nil {
		return nil, err
	}
	if book == nil {
		return nil, fmt.Errorf("book %d not found", bookID)
	}
	moves, err := s.previewBook(ctx, book)
	s.annotateSidecars(ctx, moves, false)
	return moves, err
}

// PreviewReorganizeAuthor returns the proposed moves for every book by an
// author. It never touches disk.
func (s *Scanner) PreviewReorganizeAuthor(ctx context.Context, authorID int64) ([]ReorganizeMove, error) {
	books, err := s.books.ListByAuthor(ctx, authorID)
	if err != nil {
		return nil, err
	}
	moves, err := s.planBooks(ctx, books)
	s.annotateSidecars(ctx, moves, false)
	return moves, err
}

// PreviewReorganizeLibrary returns the proposed moves for the whole library. It
// never touches disk. On a large library this walks every book once; callers
// should treat it as an admin-triggered, potentially slow read.
func (s *Scanner) PreviewReorganizeLibrary(ctx context.Context) ([]ReorganizeMove, error) {
	books, err := s.books.List(ctx)
	if err != nil {
		return nil, err
	}
	moves, err := s.planBooks(ctx, books)
	s.annotateSidecars(ctx, moves, true)
	return moves, err
}

// planBooks computes the moves for books without the sidecar annotation.
func (s *Scanner) planBooks(ctx context.Context, books []models.Book) ([]ReorganizeMove, error) {
	var moves []ReorganizeMove
	for i := range books {
		if err := ctx.Err(); err != nil {
			return moves, err
		}
		bm, err := s.previewBook(ctx, &books[i])
		if err != nil {
			slog.Warn("reorganize: failed to preview book", "bookID", books[i].ID, "error", err)
			continue
		}
		moves = append(moves, bm...)
	}
	return moves, nil
}

// previewBook computes, for each of a book's tracked files, where the current
// naming template would place it and whether that differs from where it sits.
func (s *Scanner) previewBook(ctx context.Context, book *models.Book) ([]ReorganizeMove, error) {
	files, err := s.books.ListBookFiles(ctx, book.ID)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}

	var author *models.Author
	if a, err := s.authors.GetByID(ctx, book.AuthorID); err != nil {
		slog.Warn("reorganize: failed to load author", "authorID", book.AuthorID, "error", err)
	} else {
		author = a
	}
	authorName := ""
	if author != nil {
		authorName = author.Name
	}
	seriesTitle, seriesNum := s.primarySeriesFor(ctx, book)

	moves := make([]ReorganizeMove, 0, len(files))
	for _, f := range files {
		m := ReorganizeMove{
			BookID:    book.ID,
			FileID:    f.ID,
			Format:    f.Format,
			BookTitle: book.Title,
			Author:    authorName,
			Current:   f.Path,
		}
		proposed, status, msg := s.reorganizePathFor(ctx, book, author, seriesTitle, seriesNum, f)
		m.Proposed = proposed
		m.Tracks, m.Status, m.Message = s.planTrackRenames(ctx, book, author, seriesTitle, seriesNum, f, status, msg)
		moves = append(moves, m)
	}
	return moves, nil
}

// proposedPathFor computes the templated destination for a single tracked file
// and classifies the move. It reuses the exact renamer entrypoints the import
// path uses (DestPath for ebooks, AudiobookDestDir for audiobook folders), so a
// reorganized library matches a freshly-imported one byte-for-byte.
func (s *Scanner) proposedPathFor(ctx context.Context, book *models.Book, author *models.Author, seriesTitle, seriesNum string, f models.BookFile) (proposed, status, msg string) {
	var dest string
	var err error
	audiobook := f.Format == models.MediaTypeAudiobook
	if audiobook {
		root := s.effectiveAudiobookDir(ctx, author)
		dest, err = s.destRenamer(ctx).AudiobookDestDir(root, author, book, seriesTitle, seriesNum)
	} else {
		root := s.effectiveLibraryDir(ctx, author)
		dest, err = s.destRenamer(ctx).DestPath(root, author, book, seriesTitle, seriesNum, s.ebookSourceName(ctx, book.ID, f.Path))
	}
	// An ebook with no extension that cannot get one back is reported after the
	// on-disk check below, so one that is also gone from disk still reads as
	// missing. dest stands in as the current path until then.
	var noExtErr error
	if err != nil {
		if !errors.Is(err, ErrEbookNoExtension) {
			return "", ReorgStatusError, err.Error()
		}
		noExtErr, dest = err, f.Path
	}

	// Mirror the import path's uniqueness handling for audiobook folders. Import
	// runs the templated dir through UniqueDir (scanner.go), so a dual-format
	// book whose audiobook template resolves to the same "Title (Year)" folder
	// its ebook already occupies lands at "Title (Year) (2)". Reorganize must
	// resolve to the same variant — treating this file's OWN current location as
	// available, so an already-correctly-placed audiobook reads as a noop rather
	// than a false collision (or an endless (N)→(N+1) churn).
	//
	// Ebooks are uniquified at import too, but per file (uniqueEbookDestination,
	// #3560): when the rendered name is held by another book or by an untracked
	// file, the import lands at "Name (2).epub". Such a file is already where an
	// import would put it, so it reads as a noop rather than a permanent
	// "destination already exists" collision against the file that holds the
	// base name. Once the base name is free again it is proposed as a normal
	// move back to that name.
	if !audiobook && noExtErr == nil && s.ebookAtCollisionSuffix(ctx, book, f.Path, dest) {
		return f.Path, ReorgStatusNoop, ""
	}
	if audiobook {
		if isSingleFile(f.Path) {
			if flattenedOntoFolderPath(f.Path, dest, s.windowsPaths) {
				return dest, ReorgStatusError, flattenedOntoFolderMsg
			}
			dest = s.singleFileAudiobookDest(ctx, book, author, seriesTitle, seriesNum, dest, f.Path)
		} else {
			dest = uniqueDirExcluding(dest, f.Path, s.windowsPaths)
		}
	}

	// On Windows a stored "H.R.H./x.epub" and a proposed "H.R.H/x.epub", or
	// "WASTE LANDS FLIP" and "Waste Lands Flip", are one file (#3468), so they
	// are a noop rather than a move onto itself or a false collision.
	if noExtErr == nil && s.pathKey(dest) == s.pathKey(f.Path) {
		return dest, ReorgStatusNoop, ""
	}
	// The source must still be on disk to move it.
	if _, err := os.Stat(f.Path); err != nil {
		if os.IsNotExist(err) {
			return dest, ReorgStatusMissing, "tracked file is not on disk"
		}
		return dest, ReorgStatusError, err.Error()
	}
	if noExtErr != nil {
		return "", ReorgStatusError, noExtErr.Error()
	}
	// A destination nested inside the source cannot be moved into: the folder
	// move would have to copy the source into a subdirectory of itself, and the
	// recursive copy walks straight into what it is creating (#1809). Report it
	// instead of offering a move that can only fail.
	if err := checkDestNotInsideSource("move", f.Path, dest); err != nil {
		return dest, ReorgStatusError, err.Error()
	}
	// Never overwrite: if something already occupies the proposed path it is
	// either an untracked file or another book's file. Surface it and skip.
	if _, err := os.Stat(dest); err == nil {
		return dest, ReorgStatusCollision, "destination already exists"
	} else if !os.IsNotExist(err) {
		return dest, ReorgStatusError, err.Error()
	}
	// The destination can be free on disk yet already claimed in the index by a
	// dangling book_files row (a file deleted off disk without clearing its
	// row). book_files.path is UNIQUE, so moving here would land the file but
	// then fail the index update, leaving the row pointing at a now-missing
	// path. Treat an index-level owner as a collision too.
	if owned, err := s.books.PathOwnedByOtherBook(ctx, dest, book.ID); err != nil {
		return dest, ReorgStatusError, err.Error()
	} else if owned {
		return dest, ReorgStatusCollision, "another book already tracks the destination path"
	}
	// A destination below a folder another book tracks (an audiobook row
	// covers its whole folder) is not this book's to move into: a later
	// Reorganize of that folder would carry the file off while this book's
	// row kept the old path (#3599). Import refuses the same destination
	// (#3570), so the Fix match preview, which runs through here, now agrees
	// with it. A row left by a deleted book owns nothing and does not count.
	if under, err := s.books.PathUnderLiveOtherBookDir(ctx, dest, book.ID); err != nil {
		return dest, ReorgStatusError, err.Error()
	} else if under {
		return dest, ReorgStatusCollision, "the destination is inside a folder another book tracks; " +
			"remove the duplicate book or change the naming template so the two books do not share a folder"
	}
	return dest, ReorgStatusMove, ""
}

// reorganizePathFor is proposedPathFor plus the guard only a Reorganize needs.
// Reorganize always moves, and a folder moves whole, so a file inside it that
// another book tracks would go with it while that book's row kept the old
// path (#3556). Such a folder is left where it is with the reason. The Fix
// match preview runs proposedPathFor directly and applies the same guard only
// when the import would really move the folder (FolderRelocationRefusal).
func (s *Scanner) reorganizePathFor(ctx context.Context, book *models.Book, author *models.Author, seriesTitle, seriesNum string, f models.BookFile) (proposed, status, msg string) {
	proposed, status, msg = s.proposedPathFor(ctx, book, author, seriesTitle, seriesNum, f)
	if status != ReorgStatusMove || isSingleFile(f.Path) {
		return proposed, status, msg
	}
	reason, err := s.heldFolderReason(ctx, f.Path, book.ID, book.OwnerUserID)
	if err != nil {
		return proposed, ReorgStatusError, err.Error()
	}
	if reason != "" {
		return proposed, ReorgStatusError, reason
	}
	return proposed, status, msg
}

// A folder already at its templated path whose tracks still need renaming
// becomes a move, so the normal apply path carries it.
func (s *Scanner) planTrackRenames(ctx context.Context, book *models.Book, author *models.Author, seriesTitle, seriesNum string, f models.BookFile, status, msg string) ([]TrackRename, string, string) {
	if f.Format != models.MediaTypeAudiobook || (status != ReorgStatusMove && status != ReorgStatusNoop) {
		return nil, status, msg
	}
	if info, err := os.Stat(f.Path); err != nil || !info.IsDir() {
		return nil, status, msg
	}
	tracks, err := s.trackRenamesFor(ctx, book, author, seriesTitle, seriesNum, f.Path)
	if err != nil {
		return nil, ReorgStatusError, err.Error()
	}
	if len(tracks) == 0 {
		return nil, status, msg
	}
	if status == ReorgStatusNoop {
		reason, err := s.heldFolderReason(ctx, f.Path, book.ID, book.OwnerUserID)
		if err != nil {
			return nil, ReorgStatusError, err.Error()
		}
		if reason != "" {
			return nil, ReorgStatusError, reason
		}
		status = ReorgStatusMove
	}
	return tracks, status, msg
}

// A folder with tracks in subfolders (disc folders) is left alone, since
// renaming in place cannot flatten it.
func (s *Scanner) trackRenamesFor(ctx context.Context, book *models.Book, author *models.Author, seriesTitle, seriesNum, folder string) ([]TrackRename, error) {
	tmpl := s.audiobookFileTemplate(ctx)
	if tmpl == "" {
		return nil, nil
	}
	if leftover, err := filepath.Glob(filepath.Join(folder, trackRenameTempPrefix+"*")); err != nil || len(leftover) > 0 {
		return nil, fmt.Errorf("an interrupted rename left %s files in this folder; restore their names by hand before renaming it again", trackRenameTempPrefix)
	}
	tracks, err := collectFlattenTracks(folder)
	if err != nil {
		return nil, fmt.Errorf("list audiobook tracks: %w", err)
	}
	targets := make(map[string]bool, len(tracks))
	vacated := make(map[string]bool, len(tracks))
	var renames []TrackRename
	for i, tr := range tracks {
		if filepath.Dir(tr.rel) != "." {
			return nil, nil
		}
		to := s.audiobookTrackName(tmpl, author, book, seriesTitle, seriesNum, i, len(tracks), strings.ToLower(filepath.Ext(tr.rel)))
		if to == "" || to == "." || to == ".." || targets[to] {
			return nil, errors.New("the audiobook file template does not give every track its own name")
		}
		targets[to] = true
		if to != tr.rel {
			renames = append(renames, TrackRename{From: tr.rel, To: to})
			vacated[tr.rel] = true
		}
	}
	for _, r := range renames {
		existing, err := os.Lstat(filepath.Join(folder, r.To))
		if err != nil || vacated[r.To] {
			continue
		}
		// A case-insensitive filesystem reports a case-only rename's target as
		// the source itself.
		if source, serr := os.Lstat(filepath.Join(folder, r.From)); serr == nil && os.SameFile(existing, source) {
			continue
		}
		return nil, fmt.Errorf("%q already exists in the audiobook folder", r.To)
	}
	return renames, nil
}

const trackRenameTempPrefix = ".bindery-rename-"

// renameTracksInPlace renames with os.Rename only, so every track keeps its
// inode: Audiobookshelf follows a renamed file inside an item by inode. Each
// track goes through a temporary name first, because one track's new name can
// be another's current one and os.Rename overwrites.
func renameTracksInPlace(dir string, renames []TrackRename) error {
	staged := make([]string, 0, len(renames))
	unstage := func() {
		for i := len(staged) - 1; i >= 0; i-- {
			_ = os.Rename(staged[i], filepath.Join(dir, renames[i].From))
		}
	}
	for i, r := range renames {
		tmp := filepath.Join(dir, fmt.Sprintf("%s%04d%s", trackRenameTempPrefix, i, filepath.Ext(r.From)))
		if _, err := os.Lstat(tmp); !errors.Is(err, os.ErrNotExist) {
			unstage()
			return fmt.Errorf("temporary name %q is already taken", filepath.Base(tmp))
		}
		if err := os.Rename(filepath.Join(dir, r.From), tmp); err != nil {
			unstage()
			return fmt.Errorf("rename track %q: %w", r.From, err)
		}
		staged = append(staged, tmp)
	}
	for i, r := range renames {
		if err := os.Rename(staged[i], filepath.Join(dir, r.To)); err != nil {
			for j := 0; j < i; j++ {
				_ = os.Rename(filepath.Join(dir, renames[j].To), staged[j])
			}
			unstage()
			return fmt.Errorf("rename track %q to %q: %w", r.From, r.To, err)
		}
	}
	return nil
}

// ebookAtCollisionSuffix reports whether cur is dest with the " (N)" suffix
// (N >= 2) uniqueEbookDestination adds before the extension, in the same
// folder, cur is a file this book tracks, and dest itself is still taken: on
// disk, or by another book's row. That is exactly the file an import would
// have placed at cur, so Reorganize leaves it there. Comparison goes through
// pathKey so a Windows library matches regardless of case.
func (s *Scanner) ebookAtCollisionSuffix(ctx context.Context, book *models.Book, cur, dest string) bool {
	ext := filepath.Ext(cur)
	if ext == "" || !strings.EqualFold(ext, filepath.Ext(dest)) {
		return false
	}
	stem := strings.TrimSuffix(cur, ext)
	paren := strings.LastIndex(stem, " (")
	if paren < 0 || !strings.HasSuffix(stem, ")") {
		return false
	}
	n := stem[paren+2 : len(stem)-1]
	if n == "" || n[0] == '0' || len(n) > 3 || strings.Trim(n, "0123456789") != "" || n == "1" {
		return false
	}
	if s.pathKey(stem[:paren]+ext) != s.pathKey(dest) {
		return false
	}
	// Only this book's own tracked file counts. The Fix match destination
	// preview runs through here with a file that is not yet the book's, and
	// Fix match keeps the base name (uniqueEbookDestination skips it), so for
	// that file the base name really is where it would go.
	if !s.alreadyImportedPath(ctx, book, cur) {
		return false
	}
	if _, err := os.Lstat(dest); err == nil {
		return true
	}
	owned, err := s.books.PathOwnedByOtherBook(ctx, dest, book.ID)
	return err == nil && owned
}

// ebookSourceName returns the name DestPath should take the extension from for
// a tracked ebook. Normally that is the path itself. A file that has lost its
// extension (#3217) gets it back from the bookRenamed history, which records
// every Reorganize move as from/to: the extension of the path it was renamed
// from, followed back through earlier renames, is the one it had before the
// loss. History is exact where content is blind (azw3 and cbz look like mobi
// and a bare zip), but content wins where it is conclusive: a file whose bytes
// are a PDF never gets an .epub name because an old row says so. Only ebook
// extensions are taken from history, so a stray .m4b can never be recovered.
func (s *Scanner) ebookSourceName(ctx context.Context, bookID int64, path string) string {
	if filepath.Ext(path) != "" || s.history == nil {
		return path
	}
	hist := s.historyEbookName(ctx, bookID, path)
	if hist == "" {
		return path
	}
	histFormat := formatsniff.FromExtension(hist)
	switch sniffed := sniffContent(path); sniffed {
	case "":
		return hist
	case formatsniff.FormatMOBI:
		// The Palm family: mobi, azw3 and azw all carry the same signature.
		if histFormat == formatsniff.FormatMOBI || histFormat == formatsniff.FormatAZW3 || histFormat == "azw" {
			return hist
		}
	}
	return path
}

// historyEbookName follows the bookRenamed history back from path to the
// earliest rename source that still has an ebook extension, or "" for none.
func (s *Scanner) historyEbookName(ctx context.Context, bookID int64, path string) string {
	events, err := s.history.ListByBook(ctx, bookID)
	if err != nil {
		return ""
	}
	cur := path
	for range events {
		moved := false
		for _, e := range events {
			if e.EventType != models.HistoryEventBookRenamed {
				continue
			}
			var d struct{ From, To string }
			if json.Unmarshal([]byte(e.Data), &d) != nil || d.To != cur || d.From == "" {
				continue
			}
			if ebookExtensionFormats[formatsniff.FromExtension(d.From)] {
				return d.From
			}
			cur, moved = d.From, true
			break
		}
		if !moved {
			break
		}
	}
	return ""
}

func isSingleFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// singleFileAudiobookDest mirrors the single-file import branch: join the
// book's own ebook folder (#2686), otherwise uniquify with the file's current
// folder treated as available so a file already in place stays a noop. The
// file is named the way the import names it (#2900): from the audiobook file
// template when one is set, otherwise its own name.
func (s *Scanner) singleFileAudiobookDest(ctx context.Context, book *models.Book, author *models.Author, seriesTitle, seriesNum, destDir, current string) string {
	if existing, merging := s.existingEbookDir(ctx, book); !merging || s.pathKey(destDir) != s.pathKey(existing) {
		destDir = uniqueDirExcluding(destDir, filepath.Dir(current), s.windowsPaths)
	}
	return filepath.Join(destDir, s.singleAudiobookFileName(ctx, author, book, seriesTitle, seriesNum, current))
}

const flattenedOntoFolderMsg = "this audiobook file sits where its folder belongs and has lost its extension (#2894). " +
	"Move it into a folder and restore its extension, use Forget this file on the book for the old path, then run a library scan"

// flattenedOntoFolderPath reports whether a tracked single audiobook file is
// what Rename files left behind before #2894 was fixed: the file was moved onto
// its templated folder path itself (or the " (N)" variant it uniquified to), so
// it has the folder's name and no audio extension. Older releases read this as
// a noop. Proposing a move from here would bury the extensionless file one
// level down in a " (2)" folder, so it is reported instead and left for the
// manual recovery the message describes.
func flattenedOntoFolderPath(path, destDir string, windows bool) bool {
	if IsAudioFile(path) {
		return false
	}
	p, d := pathKey(path, windows), pathKey(destDir, windows)
	return p == d || strings.HasPrefix(p, d+" (")
}

// uniqueDirExcluding mirrors UniqueDir but treats keep as if it were absent, so
// resolving the destination for a file already parked at a uniquified location
// returns that same location (a noop) instead of bumping to the next suffix.
func uniqueDirExcluding(base, keep string, windows bool) string {
	keep = pathKey(keep, windows)
	if pathKey(base, windows) == keep {
		return base
	}
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base
	}
	for i := 2; i < 1000; i++ {
		candidate := fmt.Sprintf("%s (%d)", base, i)
		if pathKey(candidate, windows) == keep {
			return candidate
		}
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return base
}

// ApplyReorganize moves each of the given tracked files to its templated
// location and updates the book_files index. It recomputes the destination
// itself (it does not trust a client-supplied target), skips anything that is
// no longer a clean move, and returns a result per file. Files not classified
// as a move (noop/collision/missing/error) are reported unchanged, never moved.
//
// Reorganize is always a move within the library — never a copy — so a
// hard-linked file keeps its link and a file is never duplicated.
func (s *Scanner) ApplyReorganize(ctx context.Context, fileIDs []int64) []ReorganizeMove {
	s.reorganizeMu.Lock()
	defer s.reorganizeMu.Unlock()
	results := make([]ReorganizeMove, 0, len(fileIDs))
	idx := s.sidecarIndexForApply(ctx, fileIDs)
	for _, fileID := range fileIDs {
		if err := ctx.Err(); err != nil {
			break
		}
		results = append(results, s.applyOne(ctx, fileID, idx))
	}
	return results
}

func (s *Scanner) applyOne(ctx context.Context, fileID int64, idx *folderIndex) ReorganizeMove {
	book, file, err := s.bookFileByID(ctx, fileID)
	if err != nil {
		return ReorganizeMove{FileID: fileID, Status: ReorgStatusFailed, Message: err.Error()}
	}

	var author *models.Author
	if a, aerr := s.authors.GetByID(ctx, book.AuthorID); aerr == nil {
		author = a
	}
	authorName := ""
	if author != nil {
		authorName = author.Name
	}
	seriesTitle, seriesNum := s.primarySeriesFor(ctx, book)

	proposed, status, msg := s.reorganizePathFor(ctx, book, author, seriesTitle, seriesNum, file)
	tracks, status, msg := s.planTrackRenames(ctx, book, author, seriesTitle, seriesNum, file, status, msg)
	m := ReorganizeMove{
		BookID: book.ID, FileID: fileID, Format: file.Format,
		BookTitle: book.Title, Author: authorName,
		Current: file.Path, Proposed: proposed, Status: status, Message: msg,
		Tracks: tracks,
	}
	// Only a clean, still-valid move is carried out. Anything the recompute now
	// classifies otherwise (a racing collision, a vanished source, a template
	// that no longer resolves) is reported as-is and left on disk.
	if status == ReorgStatusNoop {
		// Already in place: nothing moves, but the sidecar is still refreshed
		// when the feature is on (#4008).
		m.Sidecar, m.SidecarMessage = s.sidecarForNoop(ctx, false, idx, book, author, seriesTitle, seriesNum, file)
		return m
	}
	if status != ReorgStatusMove {
		return m
	}

	if err := renameTracksInPlace(file.Path, tracks); err != nil {
		m.Status = ReorgStatusFailed
		m.Message = err.Error()
		return m
	}

	singleFile := isSingleFile(file.Path)
	if s.pathKey(proposed) != s.pathKey(file.Path) {
		if err := s.moveTrackedFile(ctx, file, proposed); err != nil {
			m.Status = ReorgStatusFailed
			m.Message = err.Error()
			return m
		}

		idx.replan(s, file.ID, book.ID, file.Format, file.Path, proposed)
		if err := s.books.UpdateBookFilePath(ctx, file.ID, book.ID, proposed); err != nil {
			// The file is already at the new path on disk; failing to record it
			// leaves the index pointing at a now-missing location. This is the one
			// genuinely bad outcome, so it is surfaced as a failure with a specific
			// message rather than swallowed.
			slog.Error("reorganize: moved file but failed to update index", "fileID", file.ID, "from", file.Path, "to", proposed, "error", err)
			m.Status = ReorgStatusFailed
			m.Message = "file moved on disk but the library index could not be updated: " + err.Error()
			return m
		}

		// A single file (an ebook, or a lone audiobook file) leaves its
		// metadata.opf behind when it moves out of a folder, which both strands a
		// stale sidecar and blocks the prune below from reclaiming the now-empty
		// folder. An audiobook folder moves whole, so its sidecar travels with it
		// and there is nothing to clean.
		if singleFile {
			removeOrphanedSidecar(filepath.Dir(file.Path), filepath.Dir(proposed))
		}
		pruneEmptyParents(filepath.Dir(file.Path), s.rootsForFormat(ctx, author, file.Format))
	}
	bookID := book.ID
	s.createHistoryEvent(ctx, models.HistoryEventBookRenamed, book.Title, &bookID, book.OwnerUserID, map[string]string{
		"from":   file.Path,
		"to":     proposed,
		"format": file.Format,
		"tracks": strconv.Itoa(len(tracks)),
	})

	// Regenerate the metadata.opf sidecar (when the feature is on) so it
	// reflects the current metadata — this is Reorganize's normal job for
	// folder names, and the sidecar is exactly the same kind of "derived from
	// the DB, stale until something re-derives it" artifact (#1970-adjacent
	// design note: nothing else in the importer auto-refreshes on a plain
	// metadata edit either; Reorganize is the one place that already
	// re-touches disk with current metadata, so it's the natural hook).
	// Gated here as well as inside writeOPFSidecar so resolveCalibreEdition —
	// a per-file editions query — is not paid on every reorganized file for a
	// feature that is off by default.
	if s.opfSidecarEnabled(ctx) {
		m.Sidecar, m.SidecarMessage = s.syncSidecar(ctx, false, idx, book, author, seriesTitle, seriesNum, file.Format, proposed, singleFile)
	}

	m.Status = ReorgStatusMoved
	return m
}

// sidecarForNoop is the metadata.opf action for a file that is already where
// the template puts it. It is skipped when the setting is off, when the
// format's import mode is External (another tool owns that folder, and the
// import path writes no sidecar there either), or when the file is gone.
func (s *Scanner) sidecarForNoop(ctx context.Context, dryRun bool, idx *folderIndex, book *models.Book, author *models.Author, seriesTitle, seriesNum string, f models.BookFile) (string, string) {
	if !s.opfSidecarEnabled(ctx) || s.configuredImportModeFor(ctx, f.Format) == "external" {
		return "", ""
	}
	info, err := os.Stat(f.Path)
	if err != nil {
		return "", ""
	}
	return s.syncSidecar(ctx, dryRun, idx, book, author, seriesTitle, seriesNum, f.Format, f.Path, !info.IsDir())
}

// syncSidecar writes or plans one book's metadata.opf in the folder the
// importer uses: the file's folder for a single file, the folder itself for
// an audiobook folder. It never overwrites a metadata.opf Bindery did not
// write, and never rewrites an identical one. A failure is reported, not
// fatal.
func dirOfSidecar(path string, singleFile bool) string {
	if singleFile {
		return filepath.Dir(path)
	}
	return path
}

func (s *Scanner) syncSidecar(ctx context.Context, dryRun bool, idx *folderIndex, book *models.Book, author *models.Author, seriesTitle, seriesNum, format, path string, singleFile bool) (string, string) {
	dir := path
	if singleFile {
		dir = filepath.Dir(path)
	}
	// A sidecar describes one book, so a folder that also holds another
	// book's files (a flat template such as {Author}/{Title}.{ext}) gets none:
	// two books would rewrite each other's file on every run. Formats of the
	// same book share a folder freely.
	if idx == nil || idx.sharedBy(s, dir, book.ID) {
		// No index means the shared check could not be made, so nothing is
		// written rather than risk two books rewriting one file.
		msg := "folder holds files of more than one book, no metadata.opf written"
		if !dryRun && idx != nil {
			// An earlier run, when the folder held one book, may have left a
			// Bindery sidecar here that now describes only one of them.
			if removed, _ := RemoveBinderySidecar(dirOfSidecar(path, singleFile), s.rootsForFormat(ctx, author, format)); removed {
				msg += "; removed a stale Bindery sidecar"
			}
		}
		return ReorgSidecarShared, msg
	}
	edition := s.resolveCalibreEdition(ctx, nil, book)
	res, err := SyncOPFSidecarFile(dir, s.rootsForFormat(ctx, author, format), dryRun, book, author, edition, seriesTitle, seriesNum)
	if err != nil {
		slog.Warn("reorganize: opf sidecar failed, continuing", "bookID", book.ID, "dir", dir, "error", err)
		if dryRun {
			return "", ""
		}
		return ReorgSidecarFailed, err.Error()
	}
	switch res {
	case SidecarUnchanged:
		return ReorgSidecarUnchanged, ""
	case SidecarForeign:
		return ReorgSidecarForeign, "metadata.opf was not written by Bindery, left as it is"
	case SidecarSymlink:
		return ReorgSidecarForeign, "metadata.opf or its folder is a symlink, left as it is"
	}
	if dryRun {
		return ReorgSidecarWrite, ""
	}
	return ReorgSidecarWritten, ""
}

// dedupeSidecarPreview keeps one "write" per folder so the preview counts
// match what apply does: two formats of one book in a folder write once.
func dedupeSidecarPreview(moves []ReorganizeMove) {
	seen := map[string]bool{}
	for i := range moves {
		if moves[i].Sidecar != ReorgSidecarWrite {
			continue
		}
		dir := moves[i].Current
		if isSingleFile(dir) {
			dir = filepath.Dir(dir)
		}
		if seen[dir] {
			moves[i].Sidecar = ""
			continue
		}
		seen[dir] = true
	}
}

// moveTrackedFile moves an already-imported file (ebook) or folder (audiobook)
// from its current path to dest, creating the parent directory. It reuses the
// import machinery's move primitives: StagedImport for a single ebook file
// (atomic commit + rollback across a same-fs rename or cross-fs copy), and
// MoveDirCtx for an audiobook folder.
func (s *Scanner) moveTrackedFile(ctx context.Context, file models.BookFile, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), dirperm.Library()); err != nil {
		return fmt.Errorf("create destination directory: %w", err)
	}

	info, err := os.Stat(file.Path)
	if err != nil {
		return fmt.Errorf("stat source: %w", err)
	}
	if info.IsDir() {
		// Audiobook folder.
		return MoveDirCtx(ctx, file.Path, dest)
	}

	// Single ebook file: stage → commit for an atomic, rollback-safe move.
	_, commit, rollback, err := StagedImport(ctx, "move", file.Path, dest)
	if err != nil {
		return err
	}
	if err := commit(); err != nil {
		rollback()
		return err
	}
	return nil
}

// bookFileByID resolves a book_files row and its owning book. book_files has no
// single-row getter, so this scans the owner's files for the id.
func (s *Scanner) bookFileByID(ctx context.Context, fileID int64) (*models.Book, models.BookFile, error) {
	bookID, err := s.books.BookIDForFile(ctx, fileID)
	if err != nil {
		return nil, models.BookFile{}, err
	}
	if bookID == 0 {
		return nil, models.BookFile{}, fmt.Errorf("book file %d not found", fileID)
	}
	book, err := s.books.GetByID(ctx, bookID)
	if err != nil {
		return nil, models.BookFile{}, err
	}
	if book == nil {
		return nil, models.BookFile{}, fmt.Errorf("book %d not found", bookID)
	}
	files, err := s.books.ListBookFiles(ctx, bookID)
	if err != nil {
		return nil, models.BookFile{}, err
	}
	for _, f := range files {
		if f.ID == fileID {
			return book, f, nil
		}
	}
	return nil, models.BookFile{}, fmt.Errorf("book file %d not found", fileID)
}

// rootsForFormat returns the library root(s) a file of the given format may
// live under, used to bound empty-directory pruning so it can never walk above
// the library.
func (s *Scanner) rootsForFormat(ctx context.Context, author *models.Author, format string) []string {
	var roots []string
	if format == models.MediaTypeAudiobook {
		roots = append(roots, s.effectiveAudiobookDir(ctx, author), s.audiobookDir)
	} else {
		roots = append(roots, s.effectiveLibraryDir(ctx, author), s.libraryDir)
	}
	out := roots[:0]
	for _, r := range roots {
		if r != "" {
			out = append(out, filepath.Clean(r))
		}
	}
	return out
}

// pruneEmptyParents removes now-empty directories starting at dir and walking
// upward, stopping at (and never removing) any of the given library roots.
// Best-effort: a non-empty directory (ENOTEMPTY) ends the walk, and any other
// error is ignored. Mirrors the import move-cleanup contract.
func pruneEmptyParents(dir string, roots []string) {
	isRoot := func(p string) bool {
		for _, r := range roots {
			if filepath.Clean(p) == r {
				return true
			}
		}
		return false
	}
	underAnyRoot := func(p string) bool {
		for _, r := range roots {
			if p == r || strings.HasPrefix(p, r+string(filepath.Separator)) {
				return true
			}
		}
		return false
	}
	cur := filepath.Clean(dir)
	// Only prune inside the library; never touch a root or anything above it.
	for underAnyRoot(cur) && !isRoot(cur) {
		if err := os.Remove(cur); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				// ENOTEMPTY (siblings remain) or any other error: stop walking up.
				return
			}
		}
		cur = filepath.Dir(cur)
	}
}

// ExternalImportFormats returns the media formats ("ebook", "audiobook") whose
// effective import mode is External, meaning another tool owns that format's
// library layout. It reuses configuredImportModeFor, the same resolver the
// import pipeline uses, so audiobooks follow import.audiobook.mode and fall
// back to import.mode (#3946).
func (s *Scanner) ExternalImportFormats(ctx context.Context) []string {
	var out []string
	for _, f := range []string{models.MediaTypeEbook, models.MediaTypeAudiobook} {
		if s.configuredImportModeFor(ctx, f) == "external" {
			out = append(out, f)
		}
	}
	return out
}

// ReorganizeFileFormats returns the distinct formats of the given tracked
// files. Ids that no longer resolve are skipped; ApplyReorganize reports them
// as failed on its own.
func (s *Scanner) ReorganizeFileFormats(ctx context.Context, fileIDs []int64) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range fileIDs {
		_, f, err := s.bookFileByID(ctx, id)
		if err != nil || seen[f.Format] {
			continue
		}
		seen[f.Format] = true
		out = append(out, f.Format)
	}
	return out
}
