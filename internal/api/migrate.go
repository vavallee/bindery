package api

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/jobs"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/migrate"
	"github.com/vavallee/bindery/internal/models"
)

// allowedUploadCT are the Content-Type values the migrate endpoints accept.
// Browsers commonly send application/octet-stream for .db files; curl defaults
// to application/x-sqlite3 or application/vnd.sqlite3 for readarr.db.
var allowedUploadCT = map[string]bool{
	"text/csv":                 true,
	"application/csv":          true,
	"application/octet-stream": true,
	"application/x-sqlite3":    true,
	"application/vnd.sqlite3":  true,
	"application/x-sqlite":     true,
	"":                         true, // some multipart clients omit Content-Type per-part
}

// uploadTempDir returns a directory under the data root for short-lived upload
// spools, falling back to os.TempDir() only when no data dir is configured.
// The sticky /tmp default is OK on Linux, but putting spools next to the DB
// keeps them on the same volume (avoids cross-FS rename) and inherits whatever
// ownership/perms the operator set on the data dir.
func uploadTempDir() string {
	p := strings.TrimSpace(os.Getenv("BINDERY_DB_PATH"))
	if p == "" {
		return ""
	}
	// BINDERY_DB_PATH is operator-controlled via env/secret, not request
	// input — gosec taint analysis can't distinguish the two.
	dir := filepath.Clean(filepath.Join(filepath.Dir(p), "tmp"))
	if err := os.MkdirAll(dir, 0o700); err != nil { // #nosec
		return ""
	}
	return dir
}

// MigrateHandler exposes bulk-import endpoints under /api/v1/migrate.
type MigrateHandler struct {
	authors   *db.AuthorRepo
	indexers  *db.IndexerRepo
	clients   *db.DownloadClientRepo
	blocklist *db.BlocklistRepo
	books     *db.BookRepo
	settings  *db.SettingsRepo
	meta      *metadata.Aggregator

	// onNewAuthor fires in a goroutine for each newly-imported author so
	// the book-fetch-on-add behaviour from the AddAuthor flow is preserved.
	onNewAuthor func(author *models.Author)

	// readarrImporter manages async Readarr DB imports so the HTTP handler
	// can return 202 immediately instead of blocking for minutes while
	// each author is resolved against the metadata providers.
	readarrImporter *migrate.ReadarrImporter

	// csvImporter runs the author list CSV import in the background.
	csvImporter *migrate.CSVImporter

	// goodreadsImporter coordinates the two-step Goodreads CSV import:
	// a dry-run preview followed by a commit of the resolved books.
	goodreadsImporter *migrate.GoodreadsImporter
}

func NewMigrateHandler(
	authors *db.AuthorRepo,
	indexers *db.IndexerRepo,
	clients *db.DownloadClientRepo,
	blocklist *db.BlocklistRepo,
	books *db.BookRepo,
	settings *db.SettingsRepo,
	meta *metadata.Aggregator,
	onNewAuthor func(author *models.Author),
) *MigrateHandler {
	return &MigrateHandler{
		authors: authors, indexers: indexers, clients: clients,
		blocklist: blocklist, books: books, settings: settings, meta: meta,
		onNewAuthor: onNewAuthor,
		readarrImporter: migrate.NewReadarrImporter(
			authors, indexers, clients, blocklist, settings, meta, onNewAuthor,
		),
		csvImporter:       migrate.NewCSVImporter(authors, settings, meta, onNewAuthor),
		goodreadsImporter: migrate.NewGoodreadsImporter(authors, settings, books, meta),
	}
}

// ImportCSV accepts a multipart form with a "file" field containing either
// a newline-separated list of author names or a CSV (name[,monitored]). Each
// name is searched across the configured primary metadata provider and its
// fallbacks, and the first match carrying a provider id is chosen, subject to
// the primary provider guard (#2332). A third column, if present, is ignored
// for backward compatibility (#966).
//
// A long list takes minutes, so the import runs in the background (#4427): this
// answers 202 and the caller polls ImportCSVStatus.
func (h *MigrateHandler) ImportCSV(w http.ResponseWriter, r *http.Request) {
	file, err := acceptUpload(w, r, 5<<20) // 5 MB cap — CSV of names is tiny
	if err != nil {
		writeUploadError(w, r, err)
		return
	}
	defer file.Close()

	// The job outlives the request.
	userID := auth.UserIDFromContext(r.Context())
	err = h.csvImporter.Start(context.WithoutCancel(r.Context()), userID, file)
	switch {
	case errors.Is(err, migrate.ErrCSVRunning):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case err != nil:
		writeMigrateError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, h.csvImporter.Status(userID))
}

// ImportCSVStatus answers GET /migrate/csv with the caller's own import job.
// Another user's result is never included.
func (h *MigrateHandler) ImportCSVStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.csvImporter.Status(auth.UserIDFromContext(r.Context())))
}

// CancelCSVImport answers DELETE /migrate/csv: it stops the caller's running
// import. With ?dismiss=true it instead forgets the caller's finished one, and
// with ?other=true it stops another admin's running import. Stopping and
// dismissing are separate so that a stop which arrives just after the run ended
// does not throw the result away.
func (h *MigrateHandler) CancelCSVImport(w http.ResponseWriter, r *http.Request) {
	userID := auth.UserIDFromContext(r.Context())
	switch q := r.URL.Query(); {
	case q.Get("other") == "true":
		h.csvImporter.CancelOthers(userID)
	case q.Get("dismiss") == "true":
		h.csvImporter.Dismiss(userID)
	default:
		h.csvImporter.Cancel(userID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ImportReadarr accepts a multipart form with a "file" field containing
// readarr.db (SQLite). The file is spooled to a temp path and the import
// is kicked off asynchronously so the HTTP connection is not held open for
// the duration — large libraries with many authors require one or more
// metadata provider round trips per author and can easily exceed server write
// timeouts, producing a silent "NetworkError" in the browser.
//
// Returns 202 Accepted with an initial progress snapshot. The UI must poll
// GET /api/v1/migrate/readarr/status to track completion.
func (h *MigrateHandler) ImportReadarr(w http.ResponseWriter, r *http.Request) {
	file, err := acceptUpload(w, r, 1<<30) // 1 GB cap — readarr.db is usually < 100 MB
	if err != nil {
		slog.Error("readarr import: upload rejected", "error", err)
		writeUploadError(w, r, err)
		return
	}
	defer file.Close()

	tmp, err := os.CreateTemp(uploadTempDir(), "readarr-*.db")
	if err != nil {
		slog.Error("readarr import: create temp file failed", "error", err)
		writeServerError(w, r, err)
		return
	}
	tmpPath := tmp.Name()

	if _, err := io.Copy(tmp, file); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		slog.Error("readarr import: spool upload failed", "error", err)
		writeServerError(w, r, err)
		return
	}
	if err := tmp.Close(); err != nil {
		slog.Error("readarr import: close temp file failed", "path", tmpPath, "error", err)
		_ = os.Remove(tmpPath)
		writeServerError(w, r, err)
		return
	}

	// context.WithoutCancel ensures the import goroutine is not cancelled
	// when the HTTP response is sent — same pattern as calibre/import.
	err = h.readarrImporter.Start(context.WithoutCancel(r.Context()), tmpPath)
	switch {
	case errors.Is(err, migrate.ErrAlreadyRunning):
		// Clean up the spool file we just wrote since the import won't run.
		_ = os.Remove(tmpPath)
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case err != nil:
		_ = os.Remove(tmpPath)
		slog.Error("readarr import: failed to start", "error", err)
		writeServerError(w, r, err)
		return
	}

	writeJSON(w, http.StatusAccepted, h.readarrImporter.Progress())
}

// ImportReadarrStatus returns the current progress of an in-flight or
// recently completed Readarr import. Cheap stateless poll — callers may
// hit this as frequently as they like.
func (h *MigrateHandler) ImportReadarrStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, h.readarrImporter.Progress())
}

// acceptUpload reads a multipart "file" field with a size cap, returning
// the file reader. Caller must Close. The body is wrapped in MaxBytesReader, so
// a body past maxBytes surfaces as a *http.MaxBytesError from the parse below
// (MaxBytesReader does not write a response itself; w only lets it close the
// connection). writeUploadError maps that error to 413.
func acceptUpload(w http.ResponseWriter, r *http.Request, maxBytes int64) (io.ReadCloser, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return nil, err
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		return nil, err
	}
	ct := ""
	if hdr != nil {
		ct = strings.ToLower(strings.TrimSpace(hdr.Header.Get("Content-Type")))
		if i := strings.IndexByte(ct, ';'); i >= 0 {
			ct = strings.TrimSpace(ct[:i])
		}
	}
	if !allowedUploadCT[ct] {
		_ = f.Close()
		return nil, fmt.Errorf("%w %q; expected text/csv or sqlite binary", errUploadType, ct)
	}
	return f, nil
}

// WithJobs drains a running CSV import or Goodreads preview on shutdown.
func (h *MigrateHandler) WithJobs(g *jobs.Group) *MigrateHandler {
	h.csvImporter.WithJobs(g)
	h.goodreadsImporter.WithJobs(g)
	return h
}

// ImportGoodreadsPreview accepts a multipart form with a "file" field holding
// a Goodreads library CSV export and an optional "shelves" field (a
// comma-separated subset of to-read,read,currently-reading; defaults to
// to-read). It parses the CSV, starts resolving every in-scope row against the
// metadata providers WITHOUT writing anything, and answers 202.
//
// Resolution takes minutes for a large export (#4403), so it runs in the
// background: the UI polls ImportGoodreadsStatus for progress and the finished
// preview, then POSTs its token to /migrate/goodreads/commit.
func (h *MigrateHandler) ImportGoodreadsPreview(w http.ResponseWriter, r *http.Request) {
	file, err := acceptUpload(w, r, 20<<20) // 20 MB cap — a big Goodreads export
	if err != nil {
		writeUploadError(w, r, err)
		return
	}
	defer file.Close()

	rows, err := migrate.ParseGoodreadsCSV(file)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(rows) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no usable rows found in the Goodreads CSV"})
		return
	}

	// acceptUpload already wrapped the body in MaxBytesReader and parsed the
	// multipart form, so read from the parsed form directly rather than via
	// FormValue (which would re-trigger the body-reading parse path).
	opts := migrate.GoodreadsImportOptions{Shelves: parseShelfFilter(r.Form.Get("shelves"))}

	// The job outlives the request.
	userID := auth.UserIDFromContext(r.Context())
	err = h.goodreadsImporter.Start(context.WithoutCancel(r.Context()), userID, rows, opts)
	switch {
	case errors.Is(err, migrate.ErrGoodreadsRunning):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	case err != nil:
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, h.goodreadsImporter.Status(userID))
}

// ImportGoodreadsStatus answers GET /migrate/goodreads/preview with the
// caller's own preview job. Another user's preview is never included.
func (h *MigrateHandler) ImportGoodreadsStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.goodreadsImporter.Status(auth.UserIDFromContext(r.Context())))
}

// CancelGoodreadsPreview answers DELETE /migrate/goodreads/preview: it stops
// the caller's running preview or discards a finished one. With ?other=true it
// instead stops another admin's running preview.
func (h *MigrateHandler) CancelGoodreadsPreview(w http.ResponseWriter, r *http.Request) {
	userID := auth.UserIDFromContext(r.Context())
	if r.URL.Query().Get("other") == "true" {
		h.goodreadsImporter.CancelOthers(userID)
	} else {
		h.goodreadsImporter.Cancel(userID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ImportGoodreadsCommit persists the resolved books from a preview token. The
// JSON body is {"token": "..."}. The preview is consumed on commit so a
// token cannot double-add.
func (h *MigrateHandler) ImportGoodreadsCommit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	body.Token = strings.TrimSpace(body.Token)
	if body.Token == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "token is required"})
		return
	}

	result, err := h.goodreadsImporter.Commit(context.WithoutCancel(r.Context()), auth.UserIDFromContext(r.Context()), body.Token)
	if err != nil {
		if errors.Is(err, migrate.ErrGoodreadsPreviewNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		slog.Error("goodreads import: commit failed", "error", err)
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// parseShelfFilter splits a comma-separated "shelves" form value into a slice
// of Goodreads Exclusive Shelf names. Unknown values are dropped; an empty or
// all-invalid input yields nil, which the importer treats as "to-read only".
func parseShelfFilter(raw string) []string {
	valid := map[string]bool{
		migrate.GoodreadsShelfToRead:           true,
		migrate.GoodreadsShelfRead:             true,
		migrate.GoodreadsShelfCurrentlyReading: true,
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.ToLower(strings.TrimSpace(part))
		if valid[part] {
			out = append(out, part)
		}
	}
	return out
}

// errUploadType marks an upload whose part Content-Type is not one of
// allowedUploadCT. The message names only what the caller sent.
var errUploadType = errors.New("unsupported content-type")

// writeUploadError answers an error from acceptUpload. Multipart parsing
// reports its own failures in words that name temp files and syscalls, so
// only the cases a caller can act on keep their text: a body past the cap is
// 413, a refused content type says which type was refused, a storage fault
// (the temp file could not be written) is a generic 500, and everything else
// is the same fixed 400 about the shape of the upload.
func writeUploadError(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	var pathErr *fs.PathError
	switch {
	case errors.As(err, &tooLarge):
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "upload too large"})
	case errors.Is(err, errUploadType):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.As(err, &pathErr):
		writeServerError(w, r, err)
	default:
		slog.Debug("migrate: upload rejected", "error", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid upload: send a multipart form with a file field"})
	}
}

// writeMigrateError answers an error from a migration import. Two kinds of
// text are safe and useful to the caller: a provider hold (a daily quota or a
// rejected token, written by Bindery with the reset time) and a CSV syntax
// error, which names a line and column of the caller's own file. Anything else
// is a storage or I/O fault and gets the generic 500.
func writeMigrateError(w http.ResponseWriter, r *http.Request, err error) {
	var parseErr *csv.ParseError
	if metadata.ProviderHold(err) != nil || errors.As(err, &parseErr) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeServerError(w, r, err)
}
