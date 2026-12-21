// Package api contains the HTTP handlers served under /api/v1 by the
// chi router. Each file groups handlers for a single resource.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/backup"
	"github.com/vavallee/bindery/internal/db"
)

// backupFilenameRe matches files produced by Create: the timestamp name
// "bindery_YYYYMMDD_HHMMSS.db" and the optional-label form
// "bindery_YYYYMMDD_HHMMSS_<label>.db". The charset is restricted to
// [A-Za-z0-9_-] with a fixed prefix and suffix, so Restore/Delete reject any
// path-traversal trick ("..%2Fetc") or unrelated file — the name can contain no
// slash, backslash, or dot other than the ".db" extension. Matching a manually
// renamed backup that stays within this shape is intentional: List shows those
// files, so Restore/Delete must be able to act on them too.
var backupFilenameRe = regexp.MustCompile(`^bindery_[A-Za-z0-9_-]+\.db$`)

// maxBackupLabelLen caps a sanitized backup label so the filename stays a sane
// length.
const maxBackupLabelLen = 40

type BackupHandler struct {
	store   *backup.Store
	dbPath  string
	dataDir string
}

// NewBackupHandler wires the backup endpoints.
func NewBackupHandler(database *sql.DB, dbPath, dataDir string) *BackupHandler {
	return &BackupHandler{store: backup.NewStore(database, dbPath, dataDir), dbPath: dbPath, dataDir: dataDir}
}

func (h *BackupHandler) backupDir() string {
	return h.store.Dir()
}

// sanitizeBackupLabel reduces a user-supplied backup label to the safe charset
// allowed inside a backup filename ([A-Za-z0-9_-]): every other character (space,
// slash, dot, unicode) becomes '-', runs of separators collapse, leading and
// trailing separators are trimmed, and the result is capped at maxBackupLabelLen.
// Returns "" when nothing usable remains, in which case the backup keeps its
// plain timestamp name. This is what keeps a label from smuggling a path
// separator or ".." into the filename.
func sanitizeBackupLabel(raw string) string {
	raw = strings.TrimSpace(raw)
	var b strings.Builder
	lastSep := false
	for _, r := range raw {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastSep = false
		case r == '_' || r == '-':
			if !lastSep {
				b.WriteRune(r)
				lastSep = true
			}
		default:
			if !lastSep {
				b.WriteByte('-')
				lastSep = true
			}
		}
	}
	out := strings.Trim(b.String(), "_-")
	if len(out) > maxBackupLabelLen {
		out = strings.Trim(out[:maxBackupLabelLen], "_-")
	}
	return out
}

// List returns all backup files in the backup directory.
func (h *BackupHandler) List(w http.ResponseWriter, r *http.Request) {
	dir := h.backupDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, []map[string]any{})
			return
		}
		writeServerError(w, r, err)
		return
	}

	type backupFile struct {
		Name    string    `json:"name"`
		Size    int64     `json:"size"`
		ModTime time.Time `json:"modTime"`
	}

	var files []backupFile
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".db") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, backupFile{
			Name:    e.Name(),
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
	}
	if files == nil {
		files = []backupFile{}
	}
	writeJSON(w, http.StatusOK, files)
}

// Create writes a WAL-consistent snapshot of the live SQLite database into
// the backups directory (see backup.Store.Create, which the scheduled backup
// of #4425 uses too).
func (h *BackupHandler) Create(w http.ResponseWriter, r *http.Request) {
	label := ""
	if r.Body != nil {
		// Optional {"label": "..."} body — a user-supplied tag folded into the
		// filename so backups can be recognised at a glance (e.g. "pre-import").
		// A missing/empty/malformed body is fine: the backup keeps its plain
		// timestamp name. Cap the read so a huge body can't be forced through.
		var body struct {
			Label string `json:"label"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err == nil {
			label = sanitizeBackupLabel(body.Label)
		}
	}

	snap, err := h.CreateSnapshot(r.Context(), label)
	if err != nil {
		if errors.Is(err, backup.ErrDir) {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create backup directory"})
			return
		}
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"name":       snap.Name,
		"size":       snap.Size,
		"modTime":    time.Now().UTC(),
		"durationMs": snap.Duration.Milliseconds(),
	})
}

// BackupSnapshot describes a backup file CreateSnapshot wrote.
type BackupSnapshot = backup.Snapshot

// CreateSnapshot writes a backup the way the Backup endpoint does. label is
// already sanitised (sanitizeBackupLabel) or empty.
func (h *BackupHandler) CreateSnapshot(ctx context.Context, label string) (BackupSnapshot, error) {
	return h.store.Create(ctx, label)
}

// Restore stages a backup file to be swapped in at the next start. Dangerous,
// so it requires the X-Confirm-Restore: true header.
//
// It does NOT write the live database. Bindery runs SQLite in WAL mode
// (internal/db setPragmas), so the live database is the main file plus
// <db>-wal and <db>-shm. The previous implementation copied the backup
// straight over the main file while this process still held the pool open,
// which truncated the file underneath open connections and left the old WAL
// intact. SQLite validates WAL frames against the WAL header's salt rather
// than against the main file, so those stale frames stayed valid and were
// replayed over the restored pages at the next checkpoint. An admin was told
// the restore succeeded and then got back a blend of the backup and whatever
// was live, or a file that failed integrity_check.
//
// Instead: verify the backup opens read-only and passes integrity_check and
// quick_check, copy it to <dbPath>.restore-pending, and let
// db.ApplyPendingRestore swap it in on the next start, when there is provably
// no open connection. The response says so, so nobody assumes the running
// process is already serving the restored data.
func (h *BackupHandler) Restore(w http.ResponseWriter, r *http.Request) {
	filename := chi.URLParam(r, "filename")
	if !backupFilenameRe.MatchString(filename) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid backup filename"})
		return
	}

	if r.Header.Get("X-Confirm-Restore") != "true" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "set X-Confirm-Restore: true header to confirm restore",
		})
		return
	}

	srcPath := filepath.Join(h.backupDir(), filename)
	if _, err := os.Stat(srcPath); os.IsNotExist(err) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "backup file not found"})
		return
	}

	// Validate before staging, so a corrupt backup is rejected while the admin
	// is still looking at the response rather than on a restart they may not
	// connect to the restore. db.ApplyPendingRestore re-checks at startup: this
	// file sits on disk in between and the check there is what keeps a bad
	// file away from the live database.
	//
	// CheckRestorable opens the file with SQLite, which also reads a -wal
	// beside it, while only the main file is staged. Refuse such a backup so
	// the state checked is the state staged.
	if err := db.RefuseNonEmptyWAL(srcPath, filename); err != nil {
		slog.Warn("restore refused: backup has a write ahead log beside it", "file", filename, "path", srcPath, "error", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if _, err := db.CheckRestorable(r.Context(), srcPath); err != nil {
		var newer *db.NewerSchemaError
		switch {
		case errors.As(err, &newer):
			slog.Warn("restore refused: backup is from a newer Bindery", "file", filename, "found", newer.Found, "known", newer.Known)
			writeJSON(w, http.StatusConflict, map[string]string{
				"error": fmt.Sprintf("this backup was made by a newer Bindery: its schema version is %d and this Bindery only knows up to %d. "+
					"Restoring it would leave this instance unable to start. Start the newer version, or choose a backup made by this version or older",
					newer.Found, newer.Known),
			})
		case errors.Is(err, db.ErrNotBinderyDatabase):
			slog.Warn("restore refused: backup has no schema_migrations", "file", filename)
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "this file is a SQLite database but has no schema_migrations table, so it is not a Bindery backup, refusing to restore it",
			})
		default:
			slog.Warn("restore refused: backup failed its integrity check", "file", filename, "error", err)
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "backup file is not a valid SQLite database, refusing to restore it",
			})
		}
		return
	}

	// Stage under a .tmp name and rename, the same shape Create uses: a
	// process death mid-copy would otherwise leave a half-written pending
	// file that the next start would try to apply.
	start := time.Now()
	pendingPath := db.PendingRestorePath(h.dbPath)
	slog.Info("database restore staging started", "path", srcPath, "pending", pendingPath)
	failed := func(msg string, err error) {
		slog.Error(msg, "path", srcPath, "pending", pendingPath, "duration_ms", time.Since(start).Milliseconds(), "error", err)
	}
	// A log left beside the staging name by an earlier refusal would be read at
	// the next start as the log of this file.
	if err := db.ParkPendingRestoreLog(h.dbPath); err != nil {
		failed("restore staging could not set aside a stray write ahead log", err)
		writeServerError(w, r, err)
		return
	}
	tmpPath := pendingPath + ".tmp"
	_ = os.Remove(tmpPath)
	if err := copyFile(srcPath, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		failed("restore staging failed", err)
		writeServerError(w, r, err)
		return
	}
	// Match the live DB file's mode: the staged copy carries the same bcrypt
	// hashes, session secrets and API key.
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		failed("restore staging chmod failed", err)
		writeServerError(w, r, err)
		return
	}
	if err := os.Rename(tmpPath, pendingPath); err != nil {
		_ = os.Remove(tmpPath)
		failed("restore staging rename failed", err)
		writeServerError(w, r, err)
		return
	}
	// The note goes in after the file and is tied to it by size and time. If it
	// cannot be written the file is withdrawn, so a staged restore never lacks
	// its expiry.
	if err := db.WritePendingRestoreMeta(h.dbPath, filename, time.Now()); err != nil {
		_, _ = db.CancelPendingRestore(h.dbPath)
		failed("restore staging note failed", err)
		writeServerError(w, r, err)
		return
	}

	var size int64
	if info, err := os.Stat(pendingPath); err == nil {
		size = info.Size()
	}
	slog.Warn("database restore staged", "file", filename, "path", srcPath, "pending", pendingPath,
		"size", size, "duration_ms", time.Since(start).Milliseconds())
	writeJSON(w, http.StatusOK, map[string]string{
		"message": "restore staged: restart the server to swap this backup in. A restart more than 7 days from now discards it. Cancel it with DELETE /api/v1/backup/pending-restore",
	})
}

// PendingRestore reports the restore waiting for the next start: which backup,
// when it was staged, when it stops being applied, and whether the next start
// would refuse it. Admin only, like the rest of the backup routes.
func (h *BackupHandler) PendingRestore(w http.ResponseWriter, r *http.Request) {
	p, err := db.StatPendingRestore(h.dbPath)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if p == nil {
		writeJSON(w, http.StatusOK, map[string]any{"pending": false})
		return
	}
	out := map[string]any{
		"pending":            true,
		"source":             p.Source,
		"stagedAt":           p.StagedAt.UTC(),
		"sizeBytes":          p.SizeBytes,
		"schemaVersion":      p.SchemaVersion,
		"knownSchemaVersion": p.KnownSchemaVersion,
		"problem":            p.Problem,
	}
	if !p.ExpiresAt.IsZero() {
		out["expiresAt"] = p.ExpiresAt.UTC()
	}
	writeJSON(w, http.StatusOK, out)
}

// CancelPendingRestore removes a staged restore so the next start keeps the
// live database. The backup it was staged from is not touched.
func (h *BackupHandler) CancelPendingRestore(w http.ResponseWriter, r *http.Request) {
	ok, err := db.CancelPendingRestore(h.dbPath)
	if err != nil {
		slog.Error("cancel pending restore failed", "error", err)
		writeServerError(w, r, err)
		return
	}
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no restore is waiting"})
		return
	}
	slog.Warn("pending database restore cancelled", "pending", db.PendingRestorePath(h.dbPath))
	w.WriteHeader(http.StatusNoContent)
}

// Delete removes a backup file.
func (h *BackupHandler) Delete(w http.ResponseWriter, r *http.Request) {
	filename := chi.URLParam(r, "filename")
	if !backupFilenameRe.MatchString(filename) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid backup filename"})
		return
	}

	path := filepath.Join(h.backupDir(), filename)
	var size int64
	if info, err := os.Stat(path); err == nil {
		size = info.Size()
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "backup file not found"})
			return
		}
		slog.Error("backup delete failed", "path", path, "error", err)
		writeServerError(w, r, err)
		return
	}
	slog.Info("backup deleted", "path", path, "size", size)
	w.WriteHeader(http.StatusNoContent)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return fmt.Errorf("create destination: %w", err)
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	return out.Sync()
}
