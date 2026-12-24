package importer

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// A handed off download (StateImportExternal) has no timeout on purpose: calling
// it imported without proof made the wanted sweep re-grab it forever (#706). The
// proof is a library scan matching a file that arrived after the hand off to the
// same book and format, and this retires the row on that proof only (#4257).

// arrivedFile is one file a scan pass attached to a book.
type arrivedFile struct {
	path       string // the file the scan matched
	registered string // what book_files records: the file, or an audiobook's folder
}

// arrivedFiles groups the files one scan pass attached by book and format.
type arrivedFiles map[bookFormatClaim][]arrivedFile

func (a arrivedFiles) note(bookID int64, format, path, registered string) {
	key := bookFormatClaim{bookID, models.BookFileFormatFor(registered, format)}
	a[key] = append(a[key], arrivedFile{path: path, registered: registered})
}

// recordHandOffStart stamps the earliest moment the external tool could have had
// dl's files. Best effort: without the stamp the row is never retired.
func (s *Scanner) recordHandOffStart(ctx context.Context, dl *models.Download, at time.Time) {
	if err := s.downloads.SetHandedOffAt(ctx, dl.ID, at); err != nil {
		slog.Warn("external import: could not record when the download was handed off", "title", dl.Title, "error", err)
	}
}

// recordHandOffFormat stamps the format that was handed off on a download that
// carries none. A grab is stamped when it is made, but a manual import's row is
// not, and retireHandOffs leaves a row without a format alone (#4649). Best
// effort, like the hand off stamp.
func (s *Scanner) recordHandOffFormat(ctx context.Context, dl *models.Download, format string) {
	if dl.MediaType != "" || (format != models.MediaTypeEbook && format != models.MediaTypeAudiobook) {
		return
	}
	stamped, err := s.downloads.StampMediaTypeIfUnset(ctx, dl.ID, format)
	if err != nil {
		slog.Warn("external import: could not record the format that was handed off", "title", dl.Title, "format", format, "error", err)
		return
	}
	if stamped {
		dl.MediaType = format
	}
}

// completedAt is when dl's download completed, or now when that is not recorded.
// The row is re-read because the caller's copy can predate the completion.
func (s *Scanner) completedAt(ctx context.Context, dl *models.Download) time.Time {
	if row, err := s.downloads.GetByID(ctx, dl.ID); err == nil && row != nil && row.CompletedAt != nil {
		return *row.CompletedAt
	}
	return time.Now()
}

// retireHandOffs marks as imported every handed off download that a file this
// scan attached answers: same book, the format stamped on the download, and a
// file that changed on disk after the hand off. A download with no format stamp
// or no hand off stamp is left alone, as is a held one (StateImportHeld), whose
// files have not been handed to anything yet. Matching is by book ID, so a file
// attached to one user's book never retires a download of another's.
//
// One History row is written per book, format and owner. Several downloads can
// be waiting on one slot (the duplicates of #4257) and nothing says which of
// them the file came from, so the release GUID, which History's Reject import
// blocklists, is recorded only when there is exactly one.
func (s *Scanner) retireHandOffs(ctx context.Context, arrived arrivedFiles) {
	if s.downloads == nil || len(arrived) == 0 {
		return
	}
	rows, err := s.downloads.ListByStatus(ctx, models.StateImportExternal)
	if err != nil {
		slog.Warn("library scan: could not list handed off downloads", "error", err)
		return
	}
	if len(rows) == 0 {
		return
	}
	var dropFolders []string
	for _, format := range []string{models.MediaTypeEbook, models.MediaTypeAudiobook} {
		if folder := s.dropFolderFor(ctx, format); folder != "" {
			dropFolders = append(dropFolders, folder)
		}
	}

	type slot struct {
		bookFormatClaim
		owner int64
	}
	type retirement struct {
		rows  []models.Download
		paths []string
	}
	var order []slot
	retired := make(map[slot]*retirement)
	for i := range rows {
		dl := &rows[i]
		if dl.BookID == nil || dl.HandedOffAt == nil ||
			(dl.MediaType != models.MediaTypeEbook && dl.MediaType != models.MediaTypeAudiobook) {
			continue
		}
		claim := bookFormatClaim{*dl.BookID, dl.MediaType}
		paths := arrivedSince(arrived[claim], dl, dropFolders)
		if len(paths) == 0 {
			continue
		}
		if err := s.downloads.UpdateStatus(ctx, dl.ID, models.StateImported); err != nil {
			slog.Warn("library scan: could not retire a handed off download", "download_id", dl.ID, "error", err)
			continue
		}
		slog.Info("library scan: the handed off file arrived, download imported",
			"title", dl.Title, "bookID", *dl.BookID, "format", dl.MediaType, "path", paths[0])
		key := slot{claim, dl.OwnerUserID}
		r := retired[key]
		if r == nil {
			r = &retirement{}
			retired[key] = r
			order = append(order, key)
		}
		r.rows = append(r.rows, *dl)
		for _, p := range paths {
			if !slices.Contains(r.paths, p) {
				r.paths = append(r.paths, p)
			}
		}
	}

	for _, key := range order {
		r := retired[key]
		dl := &r.rows[0]
		data := map[string]any{"mode": "external", "format": key.format, "path": r.paths[0], "paths": r.paths}
		if len(r.rows) == 1 {
			data = importHistoryProvenance(dl, data)
		}
		s.createHistoryEventData(ctx, models.HistoryEventBookImported, dl.Title, dl.BookID, dl.OwnerUserID, data)
	}
}

// arrivedSince returns the registered paths of the files that can be dl's hand
// off arriving. A file already on disk before the hand off does not count, even
// if this is the first scan to match it, and neither does one of the sources
// the download handed off or a file still sitting in a drop folder.
func arrivedSince(files []arrivedFile, dl *models.Download, dropFolders []string) []string {
	var out []string
	sources := dl.HandedOffSources()
	for _, f := range files {
		if slices.Contains(sources, f.path) || slices.ContainsFunc(dropFolders, func(dir string) bool { return pathUnderDir(f.path, dir) }) {
			continue
		}
		if changed, ok := fileChangeTime(f.path); ok && changed.After(*dl.HandedOffAt) {
			out = append(out, f.registered)
		}
	}
	return out
}
