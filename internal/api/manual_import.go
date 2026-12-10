package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/importer"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/models"
)

type manualImportScanner interface {
	Lookup(ctx context.Context, path string) (importer.LookupResult, error)
	LookupBatchLayout(ctx context.Context, root string, paths []string) ([]importer.LookupResult, error)
	ImportFromPath(ctx context.Context, dl *models.Download, path, formatHint string)
	// ImportFilesFromPath imports several files as one unit: an audiobook's
	// loose tracks submitted as separate batch rows (#2935).
	ImportFilesFromPath(ctx context.Context, dl *models.Download, dir string, files []string, formatHint string)
	// PreviewImportDestination reports where importing a path against a book
	// would place the file, without touching disk (#2055).
	PreviewImportDestination(ctx context.Context, bookID int64, srcPath, formatHint string) (importer.DestinationPreview, error)
	// RelinkFile moves a tracked file's book_files row to another book
	// without touching the file on disk: Fix match's correct-match-only
	// mode (#2055).
	RelinkFile(ctx context.Context, bookID int64, paths []string, formatHint string) (importer.RelinkResult, error)
	// FolderRelocationRefusal reports why importing a folder against a book
	// would carry another book's file away with it, or "" (#3556). Fix match
	// asks before detaching the source so a refusal leaves its row intact.
	FolderRelocationRefusal(ctx context.Context, bookID int64, srcPath, formatHint string, viewerUserID int64) (string, error)
}

// ManualImportHandler serves the manual-import lookup and trigger endpoints.
type ManualImportHandler struct {
	scanner   manualImportScanner
	downloads *db.DownloadRepo
	books     *db.BookRepo
	roots     *LibraryRoots
	// jobs tracks the batch-import and reassign goroutines so shutdown can
	// drain them before the database closes (#1458, #2371). Optional: without
	// it they run untracked, which is what tests and non-wired callers get.
	jobs *jobs.Group
	// trackedCache holds Scan's already-tracked index, rebuilt only when
	// book_files changes (see trackedFileIndex, #2480).
	trackedCache trackedFileCache
	// excluded are folders Scan does not enter below the folder being
	// imported: the download folders, as in the library scan. Cleaned and
	// symlink-resolved at setup (see WithExcludedDirs).
	excluded []string
	// match holds the "Match all" runs (#4200); nil until WithMatchAll.
	match *matchAllRuns
	// proposedMu is held for reading while a batch picks its books and creates
	// their downloads, and for writing while a failed proposal's book is
	// removed, so a book is never removed under a request that is taking it.
	proposedMu sync.RWMutex
}

// WithExcludedDirs sets folders folder import leaves out when they sit inside
// the folder being imported, as the library scan does: the download folders.
// Each is stored cleaned and, when it resolves, as its real path too, so the
// walk, which runs on a symlink-resolved folder, compares plain strings. The
// folder being imported is never left out, so importing a download folder
// itself still works.
func (h *ManualImportHandler) WithExcludedDirs(dirs ...string) *ManualImportHandler {
	h.excluded = nil
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		dir = filepath.Clean(dir)
		h.excluded = append(h.excluded, dir)
		if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
			h.excluded = append(h.excluded, resolved)
		}
	}
	return h
}

func NewManualImportHandler(scanner manualImportScanner, downloads *db.DownloadRepo, books *db.BookRepo) *ManualImportHandler {
	return &ManualImportHandler{scanner: scanner, downloads: downloads, books: books}
}

// WithJobs registers the process-wide background-jobs group so the batch-import
// fan-out and the reassign move are tracked and drained on shutdown before the
// database closes, mirroring Scanner.WithJobs (#1458, #2371). Both move files
// as well as writing rows, so a SIGTERM mid-flight leaves state on disk that
// the DB does not describe.
func (h *ManualImportHandler) WithJobs(g *jobs.Group) *ManualImportHandler {
	h.jobs = g
	return h
}

// goBackground runs fn as a tracked background job when a jobs group is wired,
// and as a bare goroutine on fallbackCtx otherwise. It reports whether the work
// was started: false means the group is already draining, which is the
// documented Go contract callers must not ignore (#2372).
func (h *ManualImportHandler) goBackground(name string, fallbackCtx context.Context, fn func(ctx context.Context)) bool {
	if h.jobs != nil {
		return h.jobs.Go(name, fn)
	}
	go fn(fallbackCtx)
	return true
}

// WithRoots attaches the shared library-root containment checker. Both Lookup
// and Import reject paths that don't resolve under a configured root.
func (h *ManualImportHandler) WithRoots(r *LibraryRoots) *ManualImportHandler {
	h.roots = r
	return h
}

// outsideRootsMessage is the 403 body for a path that does not resolve inside a
// configured library root. The flat sentence it replaces told the user what was
// wrong and nothing about what would be right, so a folder scan was a dead end:
// naming the roots shows what a valid path looks like.
//
// Every manual-import route is behind RequireAdmin, and the only thing added is
// the operator's own root folder configuration, which the same admin can read
// on the Root Folders tab. Nothing else about the filesystem is disclosed.
func (h *ManualImportHandler) outsideRootsMessage(ctx context.Context) string {
	const base = "path is outside the configured library roots"
	roots := h.roots.Configured(ctx)
	if len(roots) == 0 {
		return base + "; no library root is configured yet, so add one in Settings, Root Folders"
	}
	return base + ": " + strings.Join(roots, ", ")
}

// unreadableMessage is the answer for a path that is written inside a library
// root but cannot be resolved. Claiming it is "outside the library" while
// listing the root that contains it sent a reporter chasing a configuration
// fault that was really a missing file (#3332). Only the file's own name is
// echoed, which the caller already supplied; the directory stays out of it.
func unreadableMessage(path string) string {
	return "Bindery cannot read this file: " + filepath.Base(path) +
		". It may have been moved, renamed or the drive may be unmounted. " +
		"Check the file exists at this path inside the container."
}

// containFailure maps a refused containment check to the status and message
// the manual-import routes return. A real escape stays 403 with the roots
// listed; an in-root path that cannot be read is 404 with a plain explanation.
func (h *ManualImportHandler) containFailure(ctx context.Context, path string, res ContainResult) (int, string) {
	if res == ContainUnreadable {
		return http.StatusNotFound, unreadableMessage(path)
	}
	return http.StatusForbidden, h.outsideRootsMessage(ctx)
}

// pathNotAccessible logs why path could not be stat'ed and returns the fixed
// client-facing text. The os error names the full path and the errno, so it
// stays in the log. The path has already resolved inside a library root by the
// time this runs, so reaching it takes a race or a permission change.
func pathNotAccessible(path string, err error) string {
	slog.Warn("manual import: path not accessible", "path", path, "error", err)
	return "path not accessible"
}

// Lookup handles GET /api/v1/queue/manual-import/lookup?path=...
// It parses the filename, searches the local catalogue, and returns a match
// result along with the auto-detected format. No state is modified.
func (h *ManualImportHandler) Lookup(w http.ResponseWriter, r *http.Request) {
	path := filepath.Clean(r.URL.Query().Get("path"))
	if path == "" || path == "." {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path parameter required"})
		return
	}
	if !filepath.IsAbs(path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path must be absolute"})
		return
	}
	resolved, res := h.roots.CheckContained(r.Context(), path)
	if res != ContainOK {
		status, msg := h.containFailure(r.Context(), path, res)
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	// Operate on the symlink-resolved path so the containment check and the
	// catalogue lookup act on the same bytes (a symlink inside a root that
	// points outside it is rejected by ResolveContained above).
	path = resolved
	if _, err := os.Stat(path); err != nil { //nolint:gosec // #nosec G304 -- path is symlink-resolved and confirmed inside a configured library root; RequireAdmin middleware enforced at route level
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": pathNotAccessible(path, err)})
		return
	}
	result, err := h.scanner.Lookup(r.Context(), path)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	// The catalogue book is a library row, so its stored cover goes through
	// the proxy like every other book answer (#3146).
	result.Book = proxiedBook(result.Book)
	result.Candidates = proxiedBooks(result.Candidates)
	writeJSON(w, http.StatusOK, result)
}

type manualImportRequest struct {
	Path   string `json:"path"`
	BookID int64  `json:"bookId"`
	// Format is optional. When omitted, the format is auto-detected from file
	// extensions. Accepted values: "ebook", "audiobook".
	Format string `json:"format"`
}

// prepareImport validates a single (path, bookId, format) request, resolves the
// path inside a library root, confirms the book exists, and creates the
// synthetic Download record. On success it returns the record and the
// symlink-resolved path. On failure it returns an HTTP status and a message.
// It is the shared core of Import (one item) and ImportBatch (many).
func (h *ManualImportHandler) prepareImport(ctx context.Context, rawPath string, bookID int64, format string) (*models.Download, string, int, string) {
	path, book, status, msg := h.validateImport(ctx, rawPath, bookID, format)
	if book == nil {
		return nil, "", status, msg
	}
	dl, status, msg := h.createManualDownload(ctx, book)
	if dl == nil {
		return nil, "", status, msg
	}
	return dl, path, 0, ""
}

// validateImport is prepareImport's validation half: it resolves rawPath
// inside a library root and loads the book, creating nothing. On failure the
// book is nil and status and message describe why.
func (h *ManualImportHandler) validateImport(ctx context.Context, rawPath string, bookID int64, format string) (string, *models.Book, int, string) {
	path, status, msg := h.resolveImportPath(ctx, rawPath)
	if path == "" {
		return "", nil, status, msg
	}
	if bookID <= 0 {
		return "", nil, http.StatusBadRequest, "bookId is required"
	}
	if status, msg = checkImportFile(path, format); status != 0 {
		return "", nil, status, msg
	}
	book, err := h.books.GetByID(ctx, bookID)
	if err != nil {
		slog.Error("manual import: book lookup failed", "book", bookID, "error", err)
		return "", nil, http.StatusInternalServerError, "internal server error"
	}
	if book == nil {
		return "", nil, http.StatusBadRequest, "book not found"
	}
	return path, book, 0, ""
}

// resolveImportPath resolves rawPath inside a library root. On failure the
// returned path is empty and status and message describe why.
func (h *ManualImportHandler) resolveImportPath(ctx context.Context, rawPath string) (string, int, string) {
	path := filepath.Clean(rawPath)
	if path == "" || path == "." {
		return "", http.StatusBadRequest, "path is required"
	}
	if !filepath.IsAbs(path) {
		return "", http.StatusBadRequest, "path must be absolute"
	}
	// Resolve symlinks and confirm containment so a symlink inside a root that
	// points outside it can't redirect the read/move to an arbitrary file.
	resolved, res := h.roots.CheckContained(ctx, path)
	if res != ContainOK {
		status, msg := h.containFailure(ctx, path, res)
		return "", status, msg
	}
	return resolved, 0, ""
}

// checkImportFile checks the format and file of a path resolveImportPath
// returned. A zero status means both are fine.
func checkImportFile(path, format string) (int, string) {
	if format != "" && format != models.MediaTypeEbook && format != models.MediaTypeAudiobook {
		return http.StatusBadRequest, "format must be \"ebook\" or \"audiobook\""
	}
	info, err := os.Stat(path) //nolint:gosec // #nosec G304 -- path is symlink-resolved and confirmed inside a configured library root; RequireAdmin middleware enforced at route level
	if err != nil {
		return http.StatusBadRequest, pathNotAccessible(path, err)
	}
	if !info.IsDir() && !importer.IsBookFile(path) {
		return http.StatusBadRequest, "path is not a recognised book file"
	}
	return 0, ""
}

// createManualDownload creates the synthetic Download record a manual import
// of book runs under. On failure it returns nil with a status and message.
func (h *ManualImportHandler) createManualDownload(ctx context.Context, book *models.Book) (*models.Download, int, string) {
	bookID := book.ID
	now := time.Now().UTC()
	dl := &models.Download{
		GUID:   importer.ManualDownloadGUIDPrefix + uuid.New().String(),
		BookID: &bookID,
		Title:  book.Title,
		Status: models.StateCompleted,
		// Tenancy (#1457): downloads use the strict owner scope, so an
		// unstamped row is invisible to its own non-admin creator. Stamp
		// from the request identity, falling back to the book's owner for
		// API-key callers (uid 0).
		OwnerUserID: downloadOwnerForRequest(ctx, book.OwnerUserID),
	}
	dl.CompletedAt = &now
	if err := h.downloads.Create(ctx, dl); err != nil {
		return nil, http.StatusInternalServerError, "failed to create import record"
	}
	return dl, 0, ""
}

// Import handles POST /api/v1/queue/manual-import
// It validates the path and book, creates a synthetic Download record, and
// kicks off the import asynchronously. Returns 202 with the new record.
func (h *ManualImportHandler) Import(w http.ResponseWriter, r *http.Request) {
	var req manualImportRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	dl, path, status, msg := h.prepareImport(r.Context(), req.Path, req.BookID, req.Format)
	if dl == nil {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	go h.scanner.ImportFromPath(context.WithoutCancel(r.Context()), dl, path, req.Format)
	writeJSON(w, http.StatusAccepted, dl)
}

// reassignRequest moves a single already-imported file to a different book
// ("Fix Match", #1238) when the importer attached it to the wrong one.
type reassignRequest struct {
	// Path is the current on-disk path of the mis-matched file (book_files.path).
	Path string `json:"path"`
	// TargetBookID is the book the file should belong to.
	TargetBookID int64 `json:"targetBookId"`
	// Format is optional; auto-detected when empty. "ebook" or "audiobook".
	Format string `json:"format"`
	// Relocate chooses what Fix match does on disk (#2055). false corrects
	// which book the file belongs to and leaves the file exactly where it is.
	// true runs the full import against the target, which moves the file into
	// its folder and renames it from the naming template. Absent means true,
	// the behaviour this endpoint always had, so existing API callers are
	// unchanged; the web UI always sends it and defaults to false.
	Relocate *bool `json:"relocate,omitempty"`
}

// reassignLinkResponse is Reassign's answer in correct-match-only mode. The
// work is done by the time it is sent, so it is 200 rather than 202.
type reassignLinkResponse struct {
	Relocated    bool   `json:"relocated"`
	TargetBookID int64  `json:"targetBookId"`
	FromBookID   int64  `json:"fromBookId,omitempty"`
	Path         string `json:"path"`
	Format       string `json:"format"`
	Unchanged    bool   `json:"unchanged,omitempty"`
}

// Reassign handles POST /api/v1/queue/manual-import/reassign.
//
// It detaches the file from whatever book currently owns it and re-imports it
// against TargetBookID, reusing the manual-import move/attach path so the file
// is renamed into the correct book's library folder rather than just re-pointed
// in the database. Returns 202 with the synthetic Download record that drives
// the async import.
func (h *ManualImportHandler) Reassign(w http.ResponseWriter, r *http.Request) {
	var req reassignRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path is required"})
		return
	}
	if req.Relocate != nil && !*req.Relocate {
		h.relink(w, r, req)
		return
	}
	// Validate path containment and confirm the target book exists. Nothing is
	// mutated on failure.
	path, book, status, msg := h.validateImport(r.Context(), req.Path, req.TargetBookID, req.Format)
	if book == nil {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	// Refuse before creating or detaching anything (#3556). An audiobook
	// folder moved whole while it holds a file another book tracks would carry
	// that file off, so the import refuses it. Refusing only there, after the
	// detach below, left the folder tracked by no book at all; refusing after
	// the synthetic download exists would leave a completed download behind
	// that boot recovery keeps requeueing.
	if reason, err := h.scanner.FolderRelocationRefusal(r.Context(), req.TargetBookID, path, req.Format, auth.UserIDFromContext(r.Context())); err != nil {
		slog.Error("reassign: check the source folder for other books' files", "path", path, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check the source folder"})
		return
	} else if reason != "" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "audiobook move refused: " + reason})
		return
	}
	dl, status, msg := h.createManualDownload(r.Context(), book)
	if dl == nil {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	// Detach the stale association from the book that currently owns this path.
	// RemoveBookFile is status-aware (flips a now-fileless source book back to
	// "wanted"). book_files stores the path exactly as recorded at import time,
	// which differs from prepareImport's EvalSymlinks-resolved `path` when the
	// library is reached through a symlink (#1368). A silent no-op here leaves
	// the source book still referencing a file the reassign is about to move
	// away, so a later delete of the "empty-looking" source removes the target's
	// file. Detach against the caller's raw path (what the frontend read from the
	// DB) first, then fall back to the resolved form.
	source := h.detachSourceFile(r.Context(), req.Path, path)
	if source == nil {
		slog.Warn("reassign: source file not tracked under raw or resolved path; source book may retain a stale reference",
			"rawPath", req.Path, "resolvedPath", path)
	}
	// Moving the file is what Fix match asks for, so tell the import: it
	// records the move in history, and if the source path is somehow still
	// held by another book it moves that row instead of refusing (#2937).
	fm := importer.FixMatch{SourcePaths: []string{filepath.Clean(req.Path), path}}
	if source != nil {
		fm.FromBookID, fm.FromTitle = source.ID, source.Title
	}
	ctx := context.WithoutCancel(r.Context())
	targetID := req.TargetBookID
	// Snapshot the target's existing files so removeStaleSource can tell whether
	// THIS import actually placed a new file for the target, rather than treating
	// a pre-existing unrelated file as proof of a successful move (#1368).
	preexisting := h.targetFilePaths(ctx, targetID)
	if !h.goBackground("manual-import-reassign", ctx, func(ctx context.Context) {
		// Marked here rather than on the outer ctx: with a jobs group wired
		// the job runs on the group's context, not the one passed above.
		h.scanner.ImportFromPath(importer.WithFixMatch(ctx, fm), dl, path, req.Format)
		h.removeStaleSource(ctx, path, targetID, preexisting)
	}) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server is shutting down"})
		return
	}
	writeJSON(w, http.StatusAccepted, dl)
}

// relink is Reassign with relocate=false (#2055): the same validation as the
// import path, then the book_files row moves to the target book and nothing on
// disk changes. Synchronous, because there is no file operation to wait on.
func (h *ManualImportHandler) relink(w http.ResponseWriter, r *http.Request, req reassignRequest) {
	path, book, status, msg := h.validateImport(r.Context(), req.Path, req.TargetBookID, req.Format)
	if book == nil {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	res, err := h.scanner.RelinkFile(r.Context(), book.ID, []string{filepath.Clean(req.Path), path}, req.Format)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reassignLinkResponse{
		Relocated:    false,
		TargetBookID: book.ID,
		FromBookID:   res.FromBookID,
		Path:         res.Path,
		Format:       res.Format,
		Unchanged:    res.Unchanged,
	})
}

// reassignPreviewResponse is the read-only answer to "where would this file end
// up if I reassigned it to that book?" (#2055).
type reassignPreviewResponse struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
	Format      string `json:"format"`
	Status      string `json:"status"`
	Message     string `json:"message,omitempty"`
}

// ReassignPreview handles
// GET /api/v1/queue/manual-import/reassign/preview?path=...&targetBookId=N&format=...
//
// Fix Match runs the full import pipeline, so it moves and renames the file into
// the target book's templated location. Reassign is asynchronous (202 plus a
// background goroutine), so by the time the user sees the result there is
// nothing to undo against. This endpoint lets the modal name the destination
// before the user commits (#2055).
//
// Read-only: it stats paths and reads the naming settings, and modifies nothing.
// Admin-gated with the rest of the manual-import group, since the response
// discloses server filesystem paths.
func (h *ManualImportHandler) ReassignPreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := filepath.Clean(q.Get("path"))
	if path == "" || path == "." {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path parameter required"})
		return
	}
	if !filepath.IsAbs(path) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "path must be absolute"})
		return
	}
	bookID, err := strconv.ParseInt(q.Get("targetBookId"), 10, 64)
	if err != nil || bookID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "targetBookId parameter required"})
		return
	}
	format := q.Get("format")
	if format != "" && format != models.MediaTypeEbook && format != models.MediaTypeAudiobook {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "format must be \"ebook\" or \"audiobook\""})
		return
	}
	// Same containment rules as Lookup: resolve symlinks and confirm the path
	// sits under a configured library root before reporting anything about it.
	resolved, res := h.roots.CheckContained(r.Context(), path)
	if res != ContainOK {
		status, msg := h.containFailure(r.Context(), path, res)
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	path = resolved
	if _, statErr := os.Stat(path); statErr != nil { //nolint:gosec // #nosec G304 -- path is symlink-resolved and confirmed inside a configured library root; RequireAdmin middleware enforced at route level
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": pathNotAccessible(path, statErr)})
		return
	}
	preview, err := h.scanner.PreviewImportDestination(r.Context(), bookID, path, format)
	switch {
	case errors.Is(err, importer.ErrPreviewBookNotFound):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "book not found"})
		return
	case err != nil:
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reassignPreviewResponse{
		Source:      preview.Source,
		Destination: preview.Destination,
		Format:      preview.Format,
		Status:      preview.Status,
		Message:     preview.Message,
	})
}

// detachSourceFile removes the book_files association for the file being
// reassigned and returns the book it was removed from (nil when no row was
// removed). book_files stores the path exactly as recorded at import time,
// which for a symlinked library differs from the EvalSymlinks-resolved path
// prepareImport produces (#1368).
// Try the caller's raw (un-resolved) path — the string the frontend read back
// from the DB — then the resolved path, so the source is reliably emptied
// regardless of which form the row holds.
func (h *ManualImportHandler) detachSourceFile(ctx context.Context, rawPath, resolvedPath string) *models.Book {
	raw := filepath.Clean(rawPath)
	removed, err := h.books.RemoveBookFile(ctx, raw)
	if err != nil {
		slog.Warn("reassign: detach source book file", "path", raw, "error", err)
	}
	if removed != nil {
		return removed
	}
	if resolvedPath == raw {
		return nil
	}
	removed, err = h.books.RemoveBookFile(ctx, resolvedPath)
	if err != nil {
		slog.Warn("reassign: detach source book file", "path", resolvedPath, "error", err)
	}
	return removed
}

// targetFilePaths returns the set of on-disk paths currently tracked for the
// target book. Captured before the async import so removeStaleSource can
// distinguish a file THIS reassign placed from one the target already had (#1368).
func (h *ManualImportHandler) targetFilePaths(ctx context.Context, bookID int64) map[string]bool {
	set := map[string]bool{}
	files, err := h.books.ListBookFiles(ctx, bookID)
	if err != nil {
		slog.Warn("reassign: snapshot target files", "bookID", bookID, "error", err)
		return set
	}
	for _, f := range files {
		set[f.Path] = true
	}
	return set
}

// removeStaleSource deletes the original mis-filed copy after a successful
// reassign. The import places the file under the target book (by hardlink or
// copy), leaving the original where it was — which a later library scan would
// re-attach to the wrong book. We remove it, but only once we can confirm the
// import actually put the file somewhere else: the target must now have a file
// that (a) is not the source path, (b) was not already present before this
// reassign (preexisting), and (c) exists on disk. Counting a pre-existing
// unrelated file (e.g. an ebook the target already had) as proof of a move
// would delete the source even when this import placed nothing — data loss
// (#1368). If the import failed (no new file) or resolved to the same path, the
// source is left untouched so a file is never lost.
func (h *ManualImportHandler) removeStaleSource(ctx context.Context, src string, targetID int64, preexisting map[string]bool) {
	files, err := h.books.ListBookFiles(ctx, targetID)
	if err != nil {
		slog.Warn("reassign cleanup: list target files", "error", err)
		return
	}
	moved := false
	for _, f := range files {
		if f.Path == src {
			return // target ended up at the same path; nothing to clean up
		}
		if preexisting[f.Path] {
			continue // already there before this reassign — not proof of a move
		}
		if _, statErr := os.Stat(f.Path); statErr == nil {
			moved = true
		}
	}
	if !moved {
		return // import did not place a new file; leave the source in place
	}
	// Never delete src while a book still tracks it in book_files — another
	// record may legitimately own this exact path. Fail safe on error (#1368).
	if owned, err := pathGuardedByOtherBook(ctx, h.books, 0, src); err != nil {
		slog.Warn("reassign cleanup: could not verify source ownership; leaving file in place", "path", src, "error", err)
		return
	} else if owned {
		slog.Warn("reassign cleanup: source path still tracked by a book, or inside a folder one tracks; leaving file in place", "path", src)
		return
	}
	if err := os.Remove(src); err != nil {
		slog.Warn("reassign cleanup: remove stale source file", "path", src, "error", err)
		return
	}
	_ = os.Remove(filepath.Dir(src)) // best-effort: prune the now-empty folder
}

// fileMatchesTracked reports whether path is another directory entry for a
// file already registered in book_files. Imports may hard-link the source into
// its canonical library destination, so comparing path strings alone is not
// sufficient to keep a repeated scan from presenting the same file again.
//
// tracked comes from a cache (trackedFileIndex) that is only rebuilt when
// book_files changes, and os.SameFile compares device and inode alone. When a
// tracked file is deleted outside Bindery its row stays, the cache keeps its
// old FileInfo, and ext4 hands the freed inode straight to the next new file,
// so a fresh download could be hidden as already imported. A genuine hardlink
// shares the inode's size and mtime too, so those must also agree. A tracked
// file modified in place since the cache was built then shows as importable,
// which is the safe way to be wrong.
func fileMatchesTracked(path string, tracked []os.FileInfo) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	for _, trackedInfo := range tracked {
		if os.SameFile(info, trackedInfo) &&
			info.Size() == trackedInfo.Size() &&
			info.ModTime().Equal(trackedInfo.ModTime()) {
			return true
		}
	}
	return false
}

// directoryMatchesTracked reports whether every importable file below path is
// already registered in book_files. Directory units represent either a
// multi-format ebook or a folder audiobook, so checking only the directory's
// own path cannot identify an already-imported unit. A directory with even one
// untracked ebook/audio file remains eligible for import.
func directoryMatchesTracked(path string, tracked map[string]struct{}, trackedFiles []os.FileInfo) bool {
	found := false
	allTracked := true
	_ = filepath.WalkDir(path, func(p string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			allTracked = false
			return nil
		}
		if entry.IsDir() || (!importer.IsEbookFile(p) && !importer.IsAudioFile(p)) {
			return nil
		}
		found = true
		if _, ok := tracked[filepath.Clean(p)]; !ok && !fileMatchesTracked(p, trackedFiles) {
			allTracked = false
		}
		return nil
	})
	return found && allTracked
}

// bookHasImportedFormat reports whether the matched book already has an
// on-disk file or directory for format. Read book_files directly rather than
// relying on the hydrated compatibility fields on models.Book: LookupBatchLayout
// may receive a book value from a catalogue projection where those fields are
// empty even though the tracking row exists. This must match the importer's
// idempotency guard, or a copied manual-import source will keep reappearing.
//
// For an ebook unit the guard is per extension, close to the importer's per
// path guard: an AZW3 imported for a book that has an EPUB lands next to it
// as another format (#1357), so only a tracked file with unitPath's own
// extension counts.
// unitPath is empty for a folder unit, which counts any tracked file of
// format.
func bookHasImportedFormat(book *models.Book, format, unitPath string, files []models.BookFile) bool {
	if book == nil {
		return false
	}
	unitExt := ""
	if format == models.MediaTypeEbook {
		unitExt = strings.ToLower(filepath.Ext(unitPath))
	}
	for _, file := range files {
		if file.Format != format {
			continue
		}
		if unitExt != "" && strings.ToLower(filepath.Ext(file.Path)) != unitExt {
			continue
		}
		if _, err := os.Stat(file.Path); err == nil {
			return true
		}
	}
	return false
}

// ScanItem is one candidate book unit discovered under a folder during Scan.
type ScanItem struct {
	Path           string `json:"path"`
	Name           string `json:"name"`
	Match          string `json:"match"` // "confident" | "ambiguous" | "none"
	ParsedTitle    string `json:"parsedTitle"`
	ParsedAuthor   string `json:"parsedAuthor"`
	DetectedFormat string `json:"detectedFormat"`
	// ASIN is an audiobook unit's ASIN, from its tags or name, for the
	// online lookup when the book is not in the library (#4200).
	ASIN       string        `json:"asin,omitempty"`
	Book       *models.Book  `json:"book,omitempty"`
	Candidates []models.Book `json:"candidates,omitempty"`
	// AlreadyImported reports whether this unit is already tracked in
	// book_files (directly, as a hardlink of a tracked file, or as a
	// confident catalogue match whose book already has that format on disk).
	// Such units are excluded by default; includeImported=true surfaces them
	// instead, labelled, so a corrupt file or one needing a relink can still
	// be found through this scan (#2480).
	//
	// A unit that was handed off to an external import tool (HandedOff) is
	// reported as AlreadyImported too, so every client that leaves an already
	// imported unit out of a bulk import leaves it out as well.
	AlreadyImported bool `json:"alreadyImported"`
	// HandedOff reports that this source was handed off to an external import
	// tool by a download still waiting on it (see handedOffIndex), and is not
	// otherwise in the library yet. It implies AlreadyImported and only says
	// which of the two labels the unit gets.
	HandedOff bool `json:"handedOff,omitempty"`
}

// ScanResponse is the result of scanning a folder for importable book units.
type ScanResponse struct {
	Items     []ScanItem `json:"items"`
	Truncated bool       `json:"truncated"`
}

// maxScanEntries caps how many book units a single Scan returns so pointing at
// an enormous tree can't produce an unbounded response or stall the request.
const maxScanEntries = 1000

// maxScanRounds bounds how many times Scan re-walks the tree to refill the
// page after the already-imported filters drop some of a round's candidates
// (#2480). enumerateImportUnits has no way to resume mid-tree, so each round
// re-walks from the root; the cap bounds the worst case — a library that has
// already been entirely re-imported — to a small constant multiple of a
// single walk's cost, consistent with the existing maxWalkEntries/maxWalkDepth
// guards.
const maxScanRounds = 4

// resolveImportFolder validates the user-selected scan folder and returns the
// symlink-resolved path that is safe for subsequent filesystem operations.
// The caller may select any configured library subfolder, but the raw query
// value must never reach the filesystem before ResolveContained approves it.
func (h *ManualImportHandler) resolveImportFolder(ctx context.Context, rawPath string) (string, int, string) {
	path := filepath.Clean(rawPath)
	if path == "" || path == "." {
		return "", http.StatusBadRequest, "path parameter required"
	}
	if !filepath.IsAbs(path) {
		return "", http.StatusBadRequest, "path must be absolute"
	}
	resolved, res := h.roots.CheckContained(ctx, path)
	if res != ContainOK {
		status, msg := h.containFailure(ctx, path, res)
		return "", status, msg
	}
	info, err := os.Stat(resolved) //nolint:gosec // #nosec G304 -- resolved by ResolveContained after symlink-aware root containment; route requires admin
	if err != nil {
		return "", http.StatusBadRequest, pathNotAccessible(resolved, err)
	}
	if !info.IsDir() {
		return "", http.StatusBadRequest, "path must be a folder; use lookup for a single book"
	}
	return resolved, 0, ""
}

// ImportFolderResponse is one level of the manual-import folder browser. The
// server returns only configured roots and directories that still resolve
// beneath them, so selecting a directory cannot expand manual import's
// filesystem access.
type ImportFolderResponse struct {
	Path        string   `json:"path,omitempty"`
	Parent      string   `json:"parent,omitempty"`
	Directories []string `json:"directories"`
	// Truncated is set when the folder holds more subfolders than
	// maxBrowseDirectories; the UI says so and the path box still accepts any
	// contained folder typed by hand.
	Truncated bool `json:"truncated,omitempty"`
}

// maxBrowseDirectories keeps a path with millions of entries from producing an
// oversized response. The user can still descend into any returned directory.
const maxBrowseDirectories = 1000

// BrowseFolders handles GET /api/v1/queue/manual-import/folders?path=... .
// With no path it returns readable configured roots. With a path it returns
// the immediate child directories, after applying the same symlink-aware
// containment check as Scan. This is deliberately a shallow browser: it keeps
// response size bounded and never lets a client enumerate outside roots that
// manual import could already read.
func (h *ManualImportHandler) BrowseFolders(w http.ResponseWriter, r *http.Request) {
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		roots := h.roots.Configured(r.Context())
		directories := make([]string, 0, len(roots))
		for _, root := range roots {
			resolved, status, _ := h.resolveImportFolder(r.Context(), root)
			if status == 0 {
				directories = append(directories, resolved)
			}
		}
		sort.Strings(directories)
		writeJSON(w, http.StatusOK, ImportFolderResponse{Directories: directories})
		return
	}

	path, status, message := h.resolveImportFolder(r.Context(), rawPath)
	if status != 0 {
		writeJSON(w, status, map[string]string{"error": message})
		return
	}
	folder, err := os.Open(path) //nolint:gosec // #nosec G304 -- path is resolved and containment-checked above; route requires admin
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": pathNotAccessible(path, err)})
		return
	}
	defer func() { _ = folder.Close() }()
	// Read in batches so files, which are skipped, never use up the budget:
	// an intake folder can hold thousands of files beside a few subfolders.
	directories := make([]string, 0, 64)
	truncated := false
	for !truncated {
		entries, err := folder.ReadDir(256)
		for _, entry := range entries {
			candidate := filepath.Join(path, entry.Name())
			switch {
			case entry.IsDir():
				// A plain subfolder of a folder that already resolved inside
				// a root is inside it too; no per entry root lookup needed.
			case entry.Type()&os.ModeSymlink != 0:
				// A link may point anywhere, so it is checked like a typed
				// path. It is listed under its own name, not its target, so
				// two links to one folder stay two rows.
				resolved, result := h.roots.CheckContained(r.Context(), candidate)
				if result != ContainOK {
					continue // skips dangling and escaping symlinks without disclosing them
				}
				info, statErr := os.Stat(resolved) //nolint:gosec // #nosec G304 -- resolved by CheckContained above
				if statErr != nil || !info.IsDir() {
					continue
				}
			default:
				continue // files, sockets and devices are never import folders
			}
			if len(directories) == maxBrowseDirectories {
				truncated = true
				break
			}
			directories = append(directories, candidate)
		}
		if errors.Is(err, io.EOF) || (err == nil && len(entries) == 0) {
			break
		}
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": pathNotAccessible(path, err)})
			return
		}
	}
	sort.Strings(directories)

	response := ImportFolderResponse{Path: path, Directories: directories, Truncated: truncated}
	if parent, result := h.roots.CheckContained(r.Context(), filepath.Dir(path)); result == ContainOK && parent != path {
		response.Parent = parent
	}
	writeJSON(w, http.StatusOK, response)
}

// isAlreadyTracked reports whether path (a file or, when isDir, a directory
// unit) is already present in book_files, either at the exact path (tracked)
// or as a hardlink of one (trackedFiles, via fileMatchesTracked /
// directoryMatchesTracked).
func isAlreadyTracked(path string, isDir bool, tracked map[string]struct{}, trackedFiles []os.FileInfo) bool {
	if isDir {
		return directoryMatchesTracked(path, tracked, trackedFiles)
	}
	if _, ok := tracked[filepath.Clean(path)]; ok {
		return true
	}
	return fileMatchesTracked(path, trackedFiles)
}

// Scan handles GET /api/v1/queue/manual-import/scan?path=...&includeImported=...
// It walks a folder RECURSIVELY (issue #1434), enumerating individual ebook
// files as units at whatever depth they live while keeping a genuine
// folder-based audiobook as a single unit, and runs one catalogue-backed batch
// lookup — matching by embedded EPUB metadata and folder-derived author, not the
// filename alone — returning a per-unit match list to review and bulk-import. No
// state is modified.
//
// Units already tracked in book_files (directly, via a hardlink, or as a
// confident match whose book already has that format on disk) are filtered
// out during the walk itself rather than after enumerateImportUnits' 1000-unit
// cap — filtering the capped result let an already-imported folder starve the
// cap and come back empty even though untracked files existed further down
// the tree (#2480). When the post-lookup format check still drops units from
// a round, Scan re-walks (bounded by maxScanRounds) to refill the page rather
// than return a short page while truncated is still true.
//
// Units whose source was handed off to an external import tool by a download
// still waiting on it are filtered the same way (handedOffIndex): copy
// placement keeps the source, so without this a rescan offered it as a fresh,
// ticked match and a click dropped a second copy.
//
// includeImported=true disables these filters and labels each unit's
// AlreadyImported (and HandedOff) status instead of excluding it, so an
// already-imported file that's corrupt or needs a relink can still be found
// here.
func (h *ManualImportHandler) Scan(w http.ResponseWriter, r *http.Request) {
	path, status, message := h.resolveImportFolder(r.Context(), r.URL.Query().Get("path"))
	if status != 0 {
		writeJSON(w, status, map[string]string{"error": message})
		return
	}
	includeImported := r.URL.Query().Get("includeImported") == "true"
	start := time.Now()

	tracked, trackedFiles, err := h.trackedFileIndex(r.Context(), path)
	if err != nil {
		slog.Error("bulk folder import scan failed to load tracked files", "path", path, "error", err)
		writeServerError(w, r, err)
		return
	}
	handedOff, err := h.handedOffSources(r.Context())
	if err != nil {
		slog.Error("bulk folder import scan failed to load handed off downloads", "path", path, "error", err)
		writeServerError(w, r, err)
		return
	}

	slog.Info("bulk folder import scan started", "path", path, "includeImported", includeImported)

	// Enumerate importable units by walking the tree RECURSIVELY (issue #1434):
	// individual ebook files become units at whatever depth they live, while a
	// genuine folder-based audiobook (loose tracks or disc subfolders) stays one
	// unit. The old immediate-children scan collapsed an Author/Books/Title.epub
	// layout into a single row and silently dropped every file but the one Lookup
	// happened to match. A single catalogue-backed batch lookup then matches them
	// all at once — the per-item full-table scan that stalled large scans past the
	// server WriteTimeout stays fixed (issue #1473).
	items := make([]ScanItem, 0, maxScanEntries)
	matched := 0
	truncated := false
	alreadyConsumed := 0
	roundsRun := 0

	for round := 0; round < maxScanRounds; round++ {
		remaining := maxScanEntries - len(items)
		if remaining <= 0 {
			break
		}
		roundsRun++
		seen := 0
		skipToOffset := alreadyConsumed
		roundSkip := func(p string, isDir bool) bool {
			if !includeImported && (isAlreadyTracked(p, isDir, tracked, trackedFiles) || handedOff.coversUnit(p, isDir)) {
				return true
			}
			seen++
			return seen <= skipToOffset
		}
		cands, roundTruncated := enumerateImportUnits(path, remaining, roundSkip, h.excluded)
		truncated = roundTruncated
		alreadyConsumed += len(cands)
		if len(cands) == 0 {
			break
		}

		roundPaths := make([]string, len(cands))
		for i, c := range cands {
			roundPaths[i] = c.path
		}
		results, err := h.scanner.LookupBatchLayout(r.Context(), path, roundPaths)
		if err != nil {
			slog.Error("bulk folder import scan failed to load catalogue", "path", path, "error", err)
			writeServerError(w, r, err)
			return
		}

		// Batch the confident matches' book_files lookup into one query instead
		// of one round trip per match (#2480).
		bookIDs := make([]int64, 0, len(results))
		seenBookIDs := make(map[int64]bool, len(results))
		for _, res := range results {
			if res.Match == "confident" && res.Book != nil && !seenBookIDs[res.Book.ID] {
				seenBookIDs[res.Book.ID] = true
				bookIDs = append(bookIDs, res.Book.ID)
			}
		}
		filesByBook, err := h.books.ListFilesForBooks(r.Context(), bookIDs)
		if err != nil {
			slog.Warn("bulk folder import scan could not verify matched book files; retaining candidates",
				"path", path, "error", err)
			filesByBook = map[int64][]models.BookFile{}
		}

		for i, res := range results {
			c := cands[i]
			// roundSkip (above) already dropped every isAlreadyTracked unit
			// from cands when includeImported is off, so re-running it here
			// would just recompute false for every survivor — only worth the
			// call when includeImported means roundSkip did NOT do that
			// filtering (#2480 review: this ran for every unit, in both
			// modes, doubling the warm-cache stat count for no reason).
			alreadyImported := includeImported && isAlreadyTracked(c.path, c.isDir, tracked, trackedFiles)
			unitFile := c.path
			if c.isDir {
				unitFile = ""
			}
			if !alreadyImported && res.Match == "confident" && res.Book != nil &&
				bookHasImportedFormat(res.Book, res.DetectedFormat, unitFile, filesByBook[res.Book.ID]) {
				alreadyImported = true
			}
			// Without includeImported, roundSkip already dropped handed off
			// units, so this only runs to label them.
			unitHandedOff := includeImported && !alreadyImported && handedOff.coversUnit(c.path, c.isDir)
			if unitHandedOff {
				alreadyImported = true
			}
			if alreadyImported && !includeImported {
				continue
			}
			if res.Match == "confident" {
				matched++
			}
			items = append(items, ScanItem{
				Path:            c.path,
				Name:            c.name,
				Match:           res.Match,
				ParsedTitle:     res.ParsedTitle,
				ParsedAuthor:    res.ParsedAuthor,
				ASIN:            res.ASIN,
				DetectedFormat:  res.DetectedFormat,
				Book:            proxiedBook(res.Book),
				Candidates:      proxiedBooks(res.Candidates),
				AlreadyImported: alreadyImported,
				HandedOff:       unitHandedOff,
			})
		}

		if !roundTruncated {
			break // tree exhausted; nothing more to find regardless of round budget
		}
	}

	resp := ScanResponse{Items: items, Truncated: truncated}
	slog.Info("bulk folder import scan complete",
		"path", path,
		"duration", time.Since(start),
		"items", len(resp.Items),
		"matched", matched,
		"rounds", roundsRun,
		"truncated", truncated)
	writeJSON(w, http.StatusOK, resp)
}

// BatchImportItem is one (path, bookId, format) pair in a batch import.
type BatchImportItem struct {
	Path   string `json:"path"`
	BookID int64  `json:"bookId"`
	Format string `json:"format"`
	// Proposal, sent in place of BookID, is a "Match all" proposal the person
	// confirmed: the book is added first, then imported into (#4200).
	Proposal *batchProposal `json:"proposal,omitempty"`
}

type batchProposal struct {
	ForeignBookID   string `json:"foreignBookId"`
	ForeignAuthorID string `json:"foreignAuthorId"`
	AuthorName      string `json:"authorName"`
}

// BatchImportResult reports the per-item outcome of validation. The actual
// import runs asynchronously after a successful validation (Accepted=true).
type BatchImportResult struct {
	Path       string `json:"path"`
	Accepted   bool   `json:"accepted"`
	Error      string `json:"error,omitempty"`
	DownloadID int64  `json:"downloadId,omitempty"`
}

// BatchImportResponse summarizes a batch import submission.
type BatchImportResponse struct {
	Results  []BatchImportResult `json:"results"`
	Accepted int                 `json:"accepted"`
	Failed   int                 `json:"failed"`
}

const (
	// maxBatchItems caps a single batch so one request can't enqueue an
	// unbounded number of imports.
	maxBatchItems = 1000
	// batchImportConcurrency bounds how many imports run at once in the
	// background, so a 500-item batch doesn't fan out 500 concurrent file moves.
	batchImportConcurrency = 4
)

// ImportBatch handles POST /api/v1/queue/manual-import/batch
// Body: a JSON array of {path, bookId, format}. Each item is validated and gets
// a Download record synchronously; the file imports then run in the background
// with bounded concurrency. Returns 202 with the per-item validation results.
func (h *ManualImportHandler) ImportBatch(w http.ResponseWriter, r *http.Request) {
	var items []BatchImportItem
	if !decodeJSON(w, r, &items) {
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no items to import"})
		return
	}
	if len(items) > maxBatchItems {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("too many items (max %d)", maxBatchItems)})
		return
	}

	type job struct {
		dl     *models.Download
		path   string
		files  []string // set for a group of tracks; path is then their folder
		format string
	}
	type validItem struct {
		idx  int
		path string
		book *models.Book
	}
	results := make([]BatchImportResult, len(items))
	var jobs []job
	var singles []validItem
	// Audiobook tracks submitted as separate rows for the same book (#2935).
	// Each used to run as its own single file audiobook, so the tracks raced
	// each other into "Title" and "Title (2)" folders, overwrote one another
	// under the file template, and every one after the first was marked
	// imported without being moved. They are one audiobook, so they import as
	// one: a single job over all of them, the shape a grabbed multi file
	// download takes.
	tracksByBook := make(map[int64][]validItem)
	var trackBooks []int64
	resp := BatchImportResponse{}
	proposed := map[string]bool{}
	for _, it := range items {
		if it.Proposal != nil && it.BookID <= 0 {
			proposed[it.Proposal.ForeignBookID] = true
		}
	}
	if len(proposed) > maxProposedBooksPerBatch {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("too many new books in one request (max %d)", maxProposedBooksPerBatch)})
		return
	}
	// One add per proposed book, however many rows carry it.
	added := map[string]*proposedAdd{}
	h.proposedMu.RLock()
	unlock := sync.OnceFunc(h.proposedMu.RUnlock)
	defer unlock()
	for i, it := range items {
		var path, msg string
		var book *models.Book
		if it.Proposal != nil && it.BookID <= 0 {
			path, book, msg = h.addForProposal(r.Context(), it, added)
		} else {
			path, book, _, msg = h.validateImport(r.Context(), it.Path, it.BookID, it.Format)
		}
		if book == nil {
			results[i] = BatchImportResult{Path: it.Path, Accepted: false, Error: msg}
			resp.Failed++
			continue
		}
		v := validItem{idx: i, path: path, book: book}
		if isAudiobookTrack(path, it.Format) {
			if _, seen := tracksByBook[book.ID]; !seen {
				trackBooks = append(trackBooks, book.ID)
			}
			tracksByBook[book.ID] = append(tracksByBook[book.ID], v)
			continue
		}
		singles = append(singles, v)
	}
	accept := func(members []validItem, dl *models.Download) {
		for _, m := range members {
			results[m.idx] = BatchImportResult{Path: items[m.idx].Path, Accepted: true, DownloadID: dl.ID}
			resp.Accepted++
		}
	}
	reject := func(members []validItem, msg string) {
		for _, m := range members {
			results[m.idx] = BatchImportResult{Path: items[m.idx].Path, Accepted: false, Error: msg}
			resp.Failed++
		}
	}
	for _, bookID := range trackBooks {
		members := tracksByBook[bookID]
		if len(members) == 1 {
			singles = append(singles, members[0])
			continue
		}
		dl, _, msg := h.createManualDownload(r.Context(), members[0].book)
		if dl == nil {
			reject(members, msg)
			continue
		}
		files := make([]string, len(members))
		for i, m := range members {
			files[i] = m.path
		}
		jobs = append(jobs, job{dl: dl, path: deepestCommonDir(files), files: files, format: models.MediaTypeAudiobook})
		accept(members, dl)
	}
	for _, v := range singles {
		dl, _, msg := h.createManualDownload(r.Context(), v.book)
		if dl == nil {
			reject([]validItem{v}, msg)
			continue
		}
		jobs = append(jobs, job{dl: dl, path: v.path, format: items[v.idx].Format})
		accept([]validItem{v}, dl)
	}
	resp.Results = results
	unlock()
	// A book added for rows that then got no download record is removed.
	for id, a := range added {
		if a.res.Book != nil && !slices.ContainsFunc(jobs, func(j job) bool { return *j.dl.BookID == a.res.Book.ID }) {
			h.removeIfUnused(context.WithoutCancel(r.Context()), a, nil)
			delete(added, id)
		}
	}

	if len(jobs) > 0 {
		started := h.goBackground("manual-batch-import", context.WithoutCancel(r.Context()), func(ctx context.Context) {
			sem := make(chan struct{}, batchImportConcurrency)
			var wg sync.WaitGroup
			for _, j := range jobs {
				sem <- struct{}{}
				wg.Add(1)
				go func(j job) {
					defer wg.Done()
					defer func() { <-sem }()
					if len(j.files) > 0 {
						h.scanner.ImportFilesFromPath(ctx, j.dl, j.path, j.files, j.format)
						return
					}
					h.scanner.ImportFromPath(ctx, j.dl, j.path, j.format)
				}(j)
			}
			wg.Wait()
			if len(added) > 0 {
				downloads := make([]*models.Download, len(jobs))
				for i, j := range jobs {
					downloads[i] = j.dl
				}
				h.undoFailedProposals(ctx, added, downloads)
			}
		})
		if !started {
			h.undoFailedProposals(r.Context(), added, nil)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "server is shutting down"})
			return
		}
	}

	writeJSON(w, http.StatusAccepted, resp)
}

// proposedAdd is the outcome of adding one proposed book.
type proposedAdd struct {
	res  addBookResult
	book *models.Book
	msg  string
}

// addForProposal validates a proposal row's path and adds its book, once per
// proposed record. Nothing is added for a path that cannot be imported.
func (h *ManualImportHandler) addForProposal(ctx context.Context, it BatchImportItem, added map[string]*proposedAdd) (string, *models.Book, string) {
	if h.match == nil {
		return "", nil, "adding books is not available"
	}
	if it.Format == "" {
		return "", nil, "format is required for a proposed book"
	}
	path, _, msg := h.resolveImportPath(ctx, it.Path)
	if path == "" {
		return "", nil, msg
	}
	if status, msg := checkImportFile(path, it.Format); status != 0 {
		return "", nil, msg
	}
	id := strings.TrimSpace(it.Proposal.ForeignBookID)
	a := added[id]
	if a == nil {
		a = &proposedAdd{}
		added[id] = a
		// The add finishes even if the page is closed, so it is never left
		// half done.
		addCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), proposedAddTimeout)
		defer cancel()
		res, err := h.match.books.addProposedBook(addCtx, addBookParams{
			ForeignBookID:   id,
			ForeignAuthorID: strings.TrimSpace(it.Proposal.ForeignAuthorID),
			AuthorName:      strings.TrimSpace(it.Proposal.AuthorName),
			MediaType:       it.Format,
		})
		var inLibrary *bookInLibraryError
		switch {
		case errors.As(err, &inLibrary):
			a.book = inLibrary.Book
		case err != nil:
			a.msg = proposalAddMessage(id, err)
		default:
			a.res, a.book = res, res.Book
		}
	}
	return path, a.book, a.msg
}

// proposalAddMessage is the row's error for a proposed book that could not be
// added, without relaying a provider's or the database's own words.
func proposalAddMessage(foreignID string, err error) string {
	slog.Warn("manual import: could not add a proposed book", "foreignBookId", foreignID, "error", err)
	var lookup *addBookLookupError
	if errors.As(err, &lookup) {
		return upstreamErrorMessage(lookup.Err)
	}
	for _, r := range addBookErrorResponses {
		if errors.Is(err, r.err) {
			return r.body
		}
	}
	return "could not add the book"
}

// undoFailedProposals removes each book added for this batch whose imports all
// failed, or never ran. A download handed off or held keeps its book.
func (h *ManualImportHandler) undoFailedProposals(ctx context.Context, added map[string]*proposedAdd, downloads []*models.Download) {
	ctx = context.WithoutCancel(ctx)
	for _, a := range added {
		if a.res.Book == nil {
			continue
		}
		failed := true
		for _, dl := range downloads {
			if dl.BookID == nil || *dl.BookID != a.res.Book.ID {
				continue
			}
			now, err := h.downloads.GetByGUID(ctx, dl.GUID)
			if err != nil || now == nil || (now.Status != models.StateImportFailed && now.Status != models.StateImportBlocked) {
				failed = false
			}
		}
		if failed {
			h.removeIfUnused(ctx, a, downloads)
		}
	}
}

// removeIfUnused removes a proposal's book unless a download other than this
// batch's own, still live, points at it: another request is importing into it.
func (h *ManualImportHandler) removeIfUnused(ctx context.Context, a *proposedAdd, own []*models.Download) {
	h.proposedMu.Lock()
	defer h.proposedMu.Unlock()
	all, err := h.downloads.List(ctx)
	if err != nil {
		slog.Warn("manual import: could not check for other imports; keeping the proposed book", "bookID", a.res.Book.ID, "error", err)
		return
	}
	for _, d := range all {
		if d.BookID == nil || *d.BookID != a.res.Book.ID ||
			d.Status == models.StateImportFailed || d.Status == models.StateImportBlocked ||
			slices.ContainsFunc(own, func(o *models.Download) bool { return o.ID == d.ID }) {
			continue
		}
		return
	}
	h.match.books.removeProposedBook(ctx, a.res)
}

// isAudiobookTrack reports whether a validated batch path is one audio file
// of an audiobook, as opposed to a folder or an ebook: the rows ImportBatch
// gathers into one import per book (#2935).
func isAudiobookTrack(path, format string) bool {
	if format == models.MediaTypeEbook {
		return false
	}
	if format != models.MediaTypeAudiobook && !importer.IsAudioFile(path) {
		return false
	}
	info, err := os.Stat(path) //nolint:gosec // #nosec G304 -- path came back from validateImport, symlink-resolved inside a library root
	return err == nil && !info.IsDir()
}

// deepestCommonDir returns the deepest folder that contains every one of
// files, which are absolute, cleaned paths.
func deepestCommonDir(files []string) string {
	common := filepath.Dir(files[0])
	for _, f := range files[1:] {
		dir := filepath.Dir(f)
		for common != dir && !strings.HasPrefix(dir, common+string(filepath.Separator)) {
			parent := filepath.Dir(common)
			if parent == common {
				break
			}
			common = parent
		}
	}
	return common
}

// downloadOwnerForRequest resolves the owner to stamp on a download created
// by an HTTP request (#1457): the authenticated user when there is one,
// otherwise (API-key / disabled-auth callers, uid 0) the owner of the book
// the download belongs to, so the row stays visible to that library's user.
func downloadOwnerForRequest(ctx context.Context, bookOwner int64) int64 {
	if uid := auth.UserIDFromContext(ctx); uid != 0 {
		return uid
	}
	return bookOwner
}

type matchDownloadRequest struct {
	DownloadID int64 `json:"downloadId"`
	BookID     int64 `json:"bookId"`
}

// MatchDownload handles POST /api/v1/queue/manual-import/match.
//
// It resolves an unmatched, import-failed download (#1589): the auto-matcher
// couldn't tie the completed files to a book, so they sat in the queue with no
// way forward. The user picks an existing book here; we attach the download to
// it and import the already-downloaded files against it.
//
// When the scanner recorded where the files are (import_path, set when the
// unmatched-import failed with valid files present), we import them directly and
// synchronously — the state flips to imported and the file is attached to the
// book immediately. When there's no recorded path (a client-grabbed download
// whose location is only known live), we reset the import retry so the scanner
// re-imports against the now-assigned book on its next poll.
func (h *ManualImportHandler) MatchDownload(w http.ResponseWriter, r *http.Request) {
	var req matchDownloadRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.DownloadID <= 0 || req.BookID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "downloadId and bookId are required"})
		return
	}
	ctx := r.Context()
	dl, err := h.downloads.GetByID(ctx, req.DownloadID)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if dl == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "download not found"})
		return
	}
	// Recoverable failures only: an unmatched import that failed (importFailed)
	// or one the scanner terminally blocked after exhausting its retry budget
	// (importBlocked — the "stuck after three attempts" case, #1589). Any other
	// state has no files waiting to be matched.
	if dl.Status != models.StateImportFailed && dl.Status != models.StateImportBlocked {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "download is not in a recoverable import-failed state"})
		return
	}
	book, err := h.books.GetByID(ctx, req.BookID)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if book == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "book not found"})
		return
	}
	// Attach the chosen book so whichever import path runs targets it.
	if err := h.downloads.SetBookID(ctx, req.DownloadID, req.BookID); err != nil {
		writeServerError(w, r, err)
		return
	}
	dl.BookID = &req.BookID

	// Preferred path: the scanner recorded the files' location on the unmatched
	// failure, so import them directly against the book. Runs in the background
	// (a large audiobook copy can take a while) — the queue page polls and shows
	// the state flip to imported.
	if dl.ImportPath != "" {
		if resolved, ok := h.roots.ResolveContained(ctx, dl.ImportPath); ok {
			if _, statErr := os.Stat(resolved); statErr == nil { //nolint:gosec // #nosec G304 -- symlink-resolved and confirmed inside a configured library root; RequireAdmin enforced at route level
				go h.scanner.ImportFromPath(context.WithoutCancel(ctx), dl, resolved, "")
				writeJSON(w, http.StatusAccepted, map[string]any{"imported": true})
				return
			}
		}
		slog.Warn("manual match: recorded import path missing or outside roots; falling back to retry",
			"downloadID", req.DownloadID, "path", dl.ImportPath)
	}

	// Fallback: no usable recorded path. If a download client still owns this
	// download, reset the retry so the next poll re-derives the location and
	// re-imports against the now-assigned book. With no client there is nothing
	// to re-poll and no recorded files — the book is assigned, but we can't
	// import automatically, so say so rather than promising a retry that will
	// never fire (a source of "stuck on import failed" confusion, #1589).
	if dl.DownloadClientID != nil {
		accepted, _, err := h.downloads.ResetImportRetry(ctx, req.DownloadID)
		if err != nil {
			writeServerError(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"imported": false, "retryQueued": accepted})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"imported": false, "retryQueued": false, "located": false})
}
