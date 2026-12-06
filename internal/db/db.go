// Package db contains the SQLite connection bootstrap, embedded migrations,
// and per-resource repository types backing the rest of Bindery.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Open creates a new database connection and runs migrations.
func Open(dbPath string) (*sql.DB, error) {
	if err := preflight(dbPath); err != nil {
		return nil, err
	}
	// A backup restore stages its file rather than overwriting the live
	// database, so the swap happens here: before the pool exists and before
	// there is a WAL that could replay over the restored pages. See
	// restore.go for why the naive in-place copy is unsafe.
	if err := ApplyPendingRestore(dbPath); err != nil {
		return nil, err
	}
	// SQLite gives the -wal and -shm files the mode of the main database file
	// at the moment it creates them, and the chmod below runs after the first
	// WAL write, so a file created under a 022 umask left both sidecars 0644
	// beside a 0600 database. Create the file private first.
	if err := precreatePrivate(dbPath); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath+connectionPragmaDSN)
	if err != nil {
		return nil, fmt.Errorf("open database %q: %w", dbPath, err)
	}

	if err := setPragmas(db); err != nil {
		db.Close()
		return nil, annotateCantOpen(dbPath, err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("run migrations: %w", err)
	}

	// The DB file holds auth rows (bcrypt hashes, session secrets, API key).
	// Lock its mode to 0600 defensively — umask might otherwise leave it 0644.
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if err := os.Chmod(p, 0o600); err != nil && !os.IsNotExist(err) {
			slog.Warn("chmod database file", "path", p, "error", err)
		}
	}

	slog.Info("database ready", "path", dbPath)
	return db, nil
}

// OpenMemory creates an in-memory database for testing. Each call returns an
// independent database holding the fully migrated schema.
//
// Running all migrations through modernc's transpiled SQLite costs ~2.5s per
// call under -race, which is paid by hundreds of tests. So the first call
// migrates a template once per process and every call after deserializes a
// copy of it, which is byte-for-byte the state migrate would have produced.
func OpenMemory() (*sql.DB, error) {
	tmplOnce.Do(func() { tmpl, tmplErr = memoryTemplate() })
	if tmplErr != nil {
		return nil, tmplErr
	}
	db, err := openMemoryConn()
	if err != nil {
		return nil, err
	}
	if err := withRawConn(db, func(c memConn) error { return c.Deserialize(tmpl) }); err != nil {
		db.Close()
		return nil, fmt.Errorf("load memory template: %w", err)
	}
	// Some DSN pragmas (synchronous, cache_size) belong to the schema, not the
	// connection, so Deserialize resets them to SQLite's defaults. Set them again.
	for _, p := range connectionPragmas() {
		if _, err := db.Exec("PRAGMA " + p); err != nil {
			db.Close()
			return nil, fmt.Errorf("reapply PRAGMA %s: %w", p, err)
		}
	}
	return db, nil
}

var (
	tmplOnce sync.Once
	tmpl     []byte
	tmplErr  error
)

// memConn is the part of modernc.org/sqlite's driver connection OpenMemory
// uses to copy the template.
type memConn interface {
	Serialize() ([]byte, error)
	Deserialize([]byte) error
}

func memoryTemplate() ([]byte, error) {
	db, err := openMemoryConn()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err := migrate(db); err != nil {
		return nil, fmt.Errorf("run migrations: %w", err)
	}
	var buf []byte
	err = withRawConn(db, func(c memConn) (err error) {
		buf, err = c.Serialize()
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("serialize memory template: %w", err)
	}
	return buf, nil
}

func openMemoryConn() (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:"+connectionPragmaDSN)
	if err != nil {
		return nil, fmt.Errorf("open memory database: %w", err)
	}

	// SQLite in-memory databases are per-connection: a pool with multiple
	// connections would give each goroutine its own empty database. Pin to a
	// single connection so migrations and queries always see the same schema.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := setPragmas(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func withRawConn(db *sql.DB, fn func(memConn) error) error {
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(dc any) error {
		c, ok := dc.(memConn)
		if !ok {
			return fmt.Errorf("sqlite driver conn %T cannot serialize", dc)
		}
		return fn(c)
	})
}

// preflight validates that the directory containing dbPath exists, is a
// directory, and is writable by the current process before handing off to
// SQLite. SQLite's own error for "can't create the file" is cryptic
// (`SQLITE_CANTOPEN` → "unable to open database file (14)"), so we check
// first and emit a much clearer message with the resolved absolute path,
// parent-directory permissions, and ownership.
// precreatePrivate creates dbPath with mode 0600 when it does not exist yet. An
// existing file is left alone (Open chmods it afterwards).
func precreatePrivate(dbPath string) error {
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0o600) // #nosec G304 -- the operator-configured database path
	if err != nil {
		return fmt.Errorf("create database file %q: %w", dbPath, err)
	}
	return f.Close()
}

func preflight(dbPath string) error {
	abs, err := filepath.Abs(dbPath)
	if err != nil {
		abs = dbPath
	}
	parent := filepath.Dir(abs)

	// Accept parent missing: create it so the first-run flow just works when
	// a host operator forgot to mkdir the mount target.
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return fmt.Errorf("create database parent directory %q: %w (check volume is writable by the container user)", parent, err)
	}

	info, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("stat database parent directory %q: %w", parent, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("database parent %q is not a directory", parent)
	}

	// Try a round-trip write to catch read-only mounts / wrong-owner PVCs.
	// os.CreateTemp respects directory permissions and gives us EACCES/EROFS
	// exactly where those errors happen.
	probe, err := os.CreateTemp(parent, ".bindery-write-probe-*")
	if err != nil {
		return fmt.Errorf("database parent directory %q is not writable: %w (%s)", parent, err, describeDir(parent, info))
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)

	slog.Debug("database preflight ok", "path", abs, "parent", parent, "perm", info.Mode().Perm().String())
	return nil
}

// annotateCantOpen wraps SQLite's SQLITE_CANTOPEN with a one-line remediation
// hint so operators don't have to look up error codes.
func annotateCantOpen(dbPath string, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if !strings.Contains(msg, "unable to open database file") &&
		!strings.Contains(msg, "SQLITE_CANTOPEN") &&
		!errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EROFS) {
		return err
	}
	abs, _ := filepath.Abs(dbPath)
	parent := filepath.Dir(abs)
	info, statErr := os.Stat(parent)
	hint := fmt.Sprintf("check that %q exists and is writable by the container user", parent)
	if statErr == nil {
		hint = describeDir(parent, info)
	}
	return fmt.Errorf("open database %q: %w — %s", abs, err, hint)
}

// connectionPragmaDSN carries the per-connection pragmas as DSN parameters so
// the driver re-applies them to EVERY connection it opens, not just the first
// one (#1727).
//
// `foreign_keys` and `busy_timeout` are per-connection state in SQLite. Setting
// them once through db.Exec only reaches whichever pooled connection served
// that call; database/sql discards and replaces a connection whenever the
// driver reports it as bad, and the replacement starts from SQLite's defaults —
// foreign_keys OFF, busy_timeout 0. From that point on every declared
// ON DELETE CASCADE in the schema is silently unenforced for the life of the
// process. SetMaxOpenConns(1) does not prevent this: it bounds how many
// connections exist at once, not whether the one connection is ever replaced.
//
// modernc.org/sqlite runs each `_pragma` value as a PRAGMA on connection open
// (see the driver's package docs), which is the only placement that survives
// replacement. journal_mode stays in setPragmas below because WAL is persisted
// in the database file itself, so it does not need re-applying per connection.
//
// synchronous, temp_store and cache_size are connection state for the same
// reason foreign_keys is, so they belong here rather than in setPragmas:
//
//   - synchronous(1) is NORMAL. Turning on WAL does not change this default,
//     so every commit was still paying an fsync under FULL. NORMAL is the
//     setting SQLite documents as the correct companion to WAL. The trade is
//     real and worth stating: an OS crash or power loss can lose the most
//     recent committed transactions that have not been checkpointed yet. It
//     cannot corrupt the database, and an application crash loses nothing,
//     because WAL recovery replays the log either way. For a library manager
//     that rewrites rows on every scan, import and download poll, losing the
//     last few seconds of status updates to a power cut is a much smaller cost
//     than an fsync per commit for the life of the process.
//   - temp_store(2) is MEMORY, so the ORDER BY and GROUP BY spills the
//     paginated list queries produce stay off disk.
//   - cache_size(-16000) is 16 MB, negative meaning KiB rather than pages.
//     The default is 2 MB, which is small for the JOINs the book and author
//     list endpoints run. SetMaxOpenConns(1) means this is 16 MB in total, not
//     per pooled connection, so it stays modest enough for a Raspberry Pi.
//
// None of the three carries integrity semantics. That is deliberate: widening
// an integrity check beyond what a change actually touched is the shape of
// #1972, where migration 072 ran foreign_key_check across the whole database,
// found pre-existing orphans it had not created, and put instances in a
// restart loop. These are connection tuning only.
const connectionPragmaDSN = "?_pragma=foreign_keys(1)" +
	"&_pragma=busy_timeout(5000)" +
	"&_pragma=synchronous(1)" +
	"&_pragma=temp_store(2)" +
	"&_pragma=cache_size(-16000)"

// connectionPragmas returns the pragmas connectionPragmaDSN sets, in the
// driver's name(value) form.
func connectionPragmas() []string {
	q, _ := url.ParseQuery(strings.TrimPrefix(connectionPragmaDSN, "?"))
	return q["_pragma"]
}

func setPragmas(db *sql.DB) error {
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			return fmt.Errorf("set %s: %w", p, err)
		}
	}
	return nil
}

// migrationVersion parses the canonical version number from a migration
// filename's numeric prefix (e.g. "011_calibre_mode.sql" -> 11). The version
// is the filename number, NOT the position in the sorted slice: the migration
// set has a gap at 010, so index-based numbering would offset every migration
// from 011 onward and silently skip a future 010_*.sql file.
func migrationVersion(filename string) (int, error) {
	prefix, _, ok := strings.Cut(filename, "_")
	if !ok {
		return 0, fmt.Errorf("migration %q has no numeric prefix", filename)
	}
	v, err := strconv.Atoi(prefix)
	if err != nil {
		return 0, fmt.Errorf("migration %q has non-numeric prefix %q: %w", filename, prefix, err)
	}
	return v, nil
}

func migrate(database *sql.DB) error {
	// Create a migrations tracking table
	_, err := database.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}

	// Read all migration files
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}

	// Sort by filename (001_, 002_, etc.)
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	// Refuse to start if two migration files share a numeric prefix. The apply
	// loop keys on version number (SELECT COUNT(*) FROM schema_migrations WHERE
	// version = ?) so a second NNN_*.sql file is silently skipped on any DB
	// that already applied the first — the schema change in the skipped file
	// is lost. This bit the 043 collision incident on 2026-05-26; the fail-
	// loud guard prevents recurrence.
	if err := assertUniqueMigrationVersions(entries); err != nil {
		return err
	}

	// Older Bindery builds recorded schema_migrations.version as the 0-based
	// slice index + 1 instead of the filename number. Reconcile any such DB to
	// filename-based versions exactly once, before the apply loop, so neither
	// scheme re-runs nor skips a migration. See reconcileMigrationVersions.
	if err := reconcileMigrationVersions(database, entries); err != nil {
		return err
	}

	// Whether this database existed before this call. Read before the apply
	// loop, because after it every version is recorded either way. See
	// stampBackfillRevisions for what it is used for.
	fresh, err := isFreshDatabase(database)
	if err != nil {
		return err
	}

	// A database in the #1932 state (014 recorded, books.excluded missing; see
	// ensureBooksExcludedColumn below) must be repaired before the apply loop
	// too: migration 127 indexes books.excluded and fails without it. Only
	// when 014 is recorded, so a database older than 014 still gets the column
	// from 014 itself rather than a duplicate column error.
	var has014 int
	if err := database.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = 14").Scan(&has014); err != nil {
		return fmt.Errorf("check migration 14: %w", err)
	}
	if has014 > 0 {
		if err := ensureBooksExcludedColumn(database); err != nil {
			return fmt.Errorf("repair legacy books.excluded column: %w", err)
		}
	}

	for _, entry := range entries {
		v, err := migrationVersion(entry.Name())
		if err != nil {
			return err
		}

		// Check if already applied
		var count int
		if err := database.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version = ?", v).Scan(&count); err != nil {
			return fmt.Errorf("check migration %d: %w", v, err)
		}
		if count > 0 {
			continue
		}

		// Pre-flight integrity check before the multi-user migration.
		if entry.Name() == "025_multiuser.sql" {
			if err := multiuserPreFlight(database); err != nil {
				return err
			}
		}

		content, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return fmt.Errorf("read migration %s: %w", entry.Name(), err)
		}

		if err := applyMigration(database, v, entry.Name(), string(content)); err != nil {
			return err
		}
		slog.Info("applied migration", "version", v, "file", entry.Name())
	}

	// Older index-based migration runners could mark migration 014 as applied
	// while applying the next file in the sorted list instead. The later 010
	// no-op makes that marker set look filename-valid, so version reconciliation
	// cannot distinguish it safely. Repair the affected column directly; this
	// is idempotent and avoids rewriting ambiguous historical markers (#1932).
	if err := ensureBooksExcludedColumn(database); err != nil {
		return fmt.Errorf("repair legacy books.excluded column: %w", err)
	}

	// A database created by this call has no legacy rows: every row written into
	// it from here on goes through the repositories, which compute each derived
	// key with the current normalizer. So the backfills have nothing to repair,
	// and recording their revisions now is the same answer they would reach
	// after four table scans of an empty schema.
	//
	// This is not a micro-optimisation. Every test in this package opens a fresh
	// database, so scans that can only ever find nothing are paid hundreds of
	// times per run for no result; a fresh install pays them once for the same
	// nothing. It is not enough on its own: the race shard needed its timeout
	// raised as well, because it was already running at 840 to 847 seconds
	// against a 900 second ceiling on main.
	if fresh {
		stampBackfillRevisions(database)
		return nil
	}

	// Post-migration Go-side backfill. Migration 051's SQL backfill is a coarse
	// approximation of indexer.CanonicalDedupKey (SQLite cannot run the Go
	// normalizer); recompute the exact key for any row whose stored key is
	// blank or no longer matches the canonical function (#940). Idempotent, but
	// no longer free: it used to scan the whole books table on every boot just
	// to conclude there was nothing to do, so it now runs only when the stored
	// revision marker disagrees with the normalizer's own (#2346).
	if err := runBackfillOnce(database, backfillRevKeyDedup, indexer.CanonicalDedupKeyRev, backfillBookDedupKeys); err != nil {
		return fmt.Errorf("backfill book dedup keys: %w", err)
	}

	// Migration 058 adds authors.sort_key but SQLite cannot accent-fold, so the
	// column ships empty for existing rows. Populate it from sort_name with the
	// Go folder (#1347). Idempotent: a no-op once every row holds its key, and it
	// re-folds any row whose stored key drifts from authorSortKey (e.g. after a
	// change to the folding rules), which is what bumping authorSortKeyRev
	// tells the marker gate to go and do.
	if err := runBackfillOnce(database, backfillRevKeySortKeys, authorSortKeyRev, backfillAuthorSortKeys); err != nil {
		return fmt.Errorf("backfill author sort keys: %w", err)
	}

	// Migration 083's books.sort_key is the same story as 058's authors.sort_key
	// one table over: SQLite ships the column empty because it cannot fold, and
	// the Books A–Z list needs it populated to stop sorting "Ödland" after "Z"
	// (#1347 was only ever fixed for Authors).
	if err := runBackfillOnce(database, backfillRevKeyBookSortKeys, bookSortKeyRev, backfillBookSortKeys); err != nil {
		return fmt.Errorf("backfill book sort keys: %w", err)
	}

	// Migration 083's three search_key columns, likewise. Until these hold a
	// key the search box matches nothing at all, so this is not an optimisation
	// that can be deferred — it is what makes the feature work on an existing
	// library (#1660).
	if err := runBackfillOnce(database, backfillRevKeySearchKeys, textutil.FoldForSearchRev, backfillSearchKeys); err != nil {
		return fmt.Errorf("backfill search keys: %w", err)
	}

	// The Audiobookshelf import used to store an ASIN with only its whitespace
	// trimmed while every metadata provider upper-cased it, so one book could
	// hold "b08xyz" from ABS and "B08XYZ" from Audible. Both sides now go
	// through isbnutil.NormalizeASIN, but the rows already written have to be
	// brought up to it: an ASIN is compared as an exact string (importer.Lookup
	// matches a filename's ASIN against books.asin with ==), so a stored
	// lowercase one silently matches nothing and would keep doing so until the
	// book happened to be re-imported.
	if err := runBackfillOnce(database, backfillRevKeyASINCase, isbnutil.NormalizeASINRev, backfillASINCase); err != nil {
		return fmt.Errorf("backfill asin case: %w", err)
	}

	// Google Books, the Audiobookshelf import and the book edit API used to
	// store a language exactly as it arrived ("en", "english") while the other
	// write paths stored the ISO 639-2/B code ("eng"), so one author could hold
	// both spellings. Those paths now go through models.NormalizeLanguageCode;
	// this brings the rows they already wrote up to it (#3086).
	if err := runBackfillOnce(database, backfillRevKeyLanguageCode, models.NormalizeLanguageCodeRev, backfillLanguageCodes); err != nil {
		return fmt.Errorf("backfill language codes: %w", err)
	}

	// SetFilePath bound a library file to a book by the book's declared media
	// type, and "both" fell back to ebook, so an .m4b or .mp3 found for such a
	// book was stored as an ebook file (#3474). The writers now label by
	// extension; this repairs the rows they already wrote.
	if err := runBackfillOnce(database, backfillRevKeyBookFileFmt, bookFileFormatRev, backfillBookFileFormats); err != nil {
		return fmt.Errorf("backfill book file formats: %w", err)
	}

	// OpenLibrary's merge queue appends "(Duplicate of OL...)" to the title of
	// a work it has flagged, and author syncs stored that note as part of the
	// book's name. Ingest strips it now; this rewrites the rows already stored.
	if err := runBackfillOnce(database, backfillRevKeyOLDuplicateTitle, olDuplicateTitleRev, backfillOLDuplicateTitles); err != nil {
		return fmt.Errorf("backfill openlibrary duplicate titles: %w", err)
	}

	return nil
}

// ensureBooksExcludedColumn restores the column migration 014 introduced when
// an old positional migration runner recorded its version without applying its
// SQL. It deliberately checks the live schema instead of schema_migrations:
// the marker alone is ambiguous after the 010 no-op filled the former gap.
func ensureBooksExcludedColumn(database *sql.DB) error {
	rows, err := database.Query("PRAGMA table_info(books)")
	if err != nil {
		return fmt.Errorf("inspect books columns: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return fmt.Errorf("scan books column: %w", err)
		}
		if name == "excluded" {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate books columns: %w", err)
	}

	if _, err := database.Exec("ALTER TABLE books ADD COLUMN excluded INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("add books.excluded: %w", err)
	}
	slog.Warn("repaired missing books.excluded column from legacy migration history")
	return nil
}

// Settings keys holding the normalizer revision each startup backfill last
// ran at. See backfillRevisionCurrent.
const (
	backfillRevKeyDedup        = "backfill.dedup_key_rev"
	backfillRevKeySortKeys     = "backfill.sort_key_rev"
	backfillRevKeyBookSortKeys = "backfill.book_sort_key_rev"
	backfillRevKeySearchKeys   = "backfill.search_key_rev"
	backfillRevKeyASINCase     = "backfill.asin_case_rev"
	backfillRevKeyLanguageCode = "backfill.language_code_rev"
	backfillRevKeyBookFileFmt  = "backfill.book_file_format_rev"

	backfillRevKeyOLDuplicateTitle = "backfill.ol_duplicate_title_rev"
)

// olDuplicateTitleRev is the revision of the rule behind
// backfillOLDuplicateTitles (textutil.StripOpenLibraryDuplicateMarker). Bump
// it if that rule changes so stored titles are brought up to it.
const olDuplicateTitleRev = 1

// bookFileFormatRev is the revision of the audio-extension rule behind
// backfillBookFileFormats. Bump it if the set of audio extensions grows.
const bookFileFormatRev = 1

// BackfillRevisionKeys lists the settings keys that hold the normalizer
// revision each startup backfill last ran at. The settings registry in
// internal/api describes each one as Bindery's own bookkeeping, and a test there
// fails when a key in this list has no descriptor, so a new backfill cannot
// turn up on the Advanced tab as an unrecognised key.
func BackfillRevisionKeys() []string {
	return []string{
		backfillRevKeyDedup,
		backfillRevKeySortKeys,
		backfillRevKeyBookSortKeys,
		backfillRevKeySearchKeys,
		backfillRevKeyASINCase,
		backfillRevKeyLanguageCode,
		backfillRevKeyBookFileFmt,
		backfillRevKeyOLDuplicateTitle,
	}
}

// backfillRevisionCurrent reports whether the stored marker for key already
// equals want, i.e. whether the backfill that owns it can be skipped (#2346).
//
// It fails open on purpose: a missing row, an unreadable settings table, or a
// value that does not parse all mean "run the backfill". The marker is a
// shortcut, never a gate — a wrong answer here must cost a table scan, not
// leave rows on a stale key. That is also why this is scoped to the exact
// normalizer output it tracks rather than becoming a general "startup work
// already done" flag: widening a startup check past what a change actually
// touched is the shape of #1972, where migration 072's whole-database
// foreign_key_check found pre-existing orphans and put instances in a restart
// loop.
//
// A migration that rewrites books.title or authors.name / sort_name in bulk
// must DELETE its marker row so the next boot recomputes; the derived key is
// only as fresh as the column it comes from.
func backfillRevisionCurrent(database *sql.DB, key string, want int) bool {
	var raw string
	if err := database.QueryRow("SELECT value FROM settings WHERE key = ?", key).Scan(&raw); err != nil {
		return false
	}
	got, err := strconv.Atoi(strings.TrimSpace(raw))
	return err == nil && got == want
}

// markBackfillRevision records that the backfill owning key has just run at
// revision rev. A write failure is logged and swallowed: the only consequence
// is that the next boot repeats the scan, which is the behaviour that shipped
// before the marker existed.
func markBackfillRevision(database *sql.DB, key string, rev int) {
	_, err := database.Exec(`
		INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		key, strconv.Itoa(rev), time.Now().UTC())
	if err != nil {
		slog.Warn("could not record backfill revision marker", "key", key, "revision", rev, "error", err)
	}
}

// runBackfillOnce runs fn unless its revision marker says the current
// normalizer revision has already been applied, and records the marker after a
// successful run (#2346).
//
// The gate lives here rather than inside each backfill so the backfills stay
// what they were: unconditional, idempotent, directly callable functions that
// bring every row in line with the current normalizer. That is what their tests
// exercise, and what dropping a marker row falls back to.
func runBackfillOnce(database *sql.DB, key string, rev int, fn func(*sql.DB) error) error {
	if backfillRevisionCurrent(database, key, rev) {
		return nil
	}
	if err := fn(database); err != nil {
		return err
	}
	// After the work, never before: a marker written ahead of a failed run
	// would skip the retry on the next boot.
	markBackfillRevision(database, key, rev)
	return nil
}

// backfillAuthorSortKeys recomputes authors.sort_key for every row whose stored
// value differs from authorSortKey(sort_name) — and likewise name_sort_key
// against authorSortKey(name) (migration 079, #2102). It exists so legacy rows
// created before migration 058 (which leaves sort_key empty) get a correct
// accent-folded key, and so a change to the folder re-canonicalizes existing
// rows on the next boot.
//
// It is unconditional and idempotent: every call brings every row in line with
// the current folder. What changed in #2346 is how often it is called —
// migrate() now gates it on the backfill.sort_key_rev marker, so the scan runs
// on a first boot, on the boot after authorSortKeyRev is bumped, and never
// otherwise. Deleting the marker row is always a safe way to force a recompute.
func backfillAuthorSortKeys(database *sql.DB) error {
	type pending struct {
		id      int64
		key     string
		nameKey string
	}
	// Read phase in its own scope so the cursor closes before the write tx opens
	// — holding a read cursor across Begin() risks "database is locked" on SQLite.
	updates, err := func() ([]pending, error) {
		rows, err := database.Query("SELECT id, name, sort_name, COALESCE(sort_key, ''), COALESCE(name_sort_key, '') FROM authors")
		if err != nil {
			return nil, fmt.Errorf("read authors for sort_key backfill: %w", err)
		}
		defer rows.Close()
		var out []pending
		for rows.Next() {
			var id int64
			var name, sortName, stored, storedName string
			if err := rows.Scan(&id, &name, &sortName, &stored, &storedName); err != nil {
				return nil, fmt.Errorf("scan author for sort_key backfill: %w", err)
			}
			want, wantName := authorSortKey(sortName), authorSortKey(name)
			if want != stored || wantName != storedName {
				out = append(out, pending{id: id, key: want, nameKey: wantName})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate authors for sort_key backfill: %w", err)
		}
		return out, nil
	}()
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}

	tx, err := database.Begin()
	if err != nil {
		return fmt.Errorf("begin sort_key backfill tx: %w", err)
	}
	stmt, err := tx.Prepare("UPDATE authors SET sort_key = ?, name_sort_key = ? WHERE id = ?")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare sort_key backfill: %w", err)
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err := stmt.Exec(u.key, u.nameKey, u.id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("update sort_key for author %d: %w", u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sort_key backfill: %w", err)
	}
	slog.Info("backfilled author sort keys", "rows", len(updates))
	return nil
}

// backfillBookDedupKeys recomputes books.dedup_key for every row whose stored
// value differs from indexer.CanonicalDedupKey(title). It exists so that:
//   - legacy rows created before migration 051 get a correct key (the SQL
//     backfill only produced a coarse lowercase/subtitle approximation);
//   - a future change to the canonical normalizer re-canonicalizes existing
//     rows on the next boot rather than leaving them permanently stale.
//
// It deliberately does NOT merge duplicate rows — reconciling existing dupes is
// risky (file ownership, edition links, provenance) and is left as a follow-up.
// Writing keys is safe: at worst two pre-existing dupes now share a key, which
// only makes future imports bind to one of them instead of creating a third.
//
// #2042 changed the normalizer, so the first boot after that upgrade rewrites
// most rows. Two shapes are worth knowing about, and neither needs a migration
// because the key is derived from books.title, which is untouched:
//
//   - Rows that duplicate each other today ("Poseidon's Arrow" beside
//     "Poseidons Arrow") converge onto ONE key. They stay two rows — this
//     function does not merge — but the ABS importer now sees them as an
//     ambiguous pair and routes to review rather than compounding the problem,
//     and no further duplicate is created for that work.
//   - Rows the old truncating key wrongly merged ("Star Wars: A New Hope" and
//     "…The Empire Strikes Back" both keyed "star wars") separate onto distinct
//     keys. That is the correction, not a regression: they were always distinct
//     books, and the shared key is what let an import bind one onto the other.
//
// Repairing libraries already duplicated by the old key is a separate piece of
// work; the fix here stops new duplicates being created.
//
// It is unconditional and idempotent: every call brings every row in line with
// the current normalizer. What changed in #2346 is how often it is called —
// migrate() now gates it on the backfill.dedup_key_rev marker, so the scan runs
// on a first boot, on the boot after indexer.CanonicalDedupKeyRev is bumped,
// and never otherwise. Deleting the marker row is always a safe way to force a
// recompute.
func backfillBookDedupKeys(database *sql.DB) error {
	type pending struct {
		id  int64
		key string
	}
	// Read phase in its own scope so rows is closed (via defer) BEFORE we open
	// the write transaction — holding an open read cursor across Begin() risks
	// a "database is locked" on SQLite.
	updates, err := func() ([]pending, error) {
		rows, err := database.Query("SELECT id, title, COALESCE(dedup_key, '') FROM books")
		if err != nil {
			return nil, fmt.Errorf("read books for dedup backfill: %w", err)
		}
		defer rows.Close()
		var out []pending
		for rows.Next() {
			var id int64
			var title, stored string
			if err := rows.Scan(&id, &title, &stored); err != nil {
				return nil, fmt.Errorf("scan book for dedup backfill: %w", err)
			}
			if want := indexer.CanonicalDedupKey(title); want != stored {
				out = append(out, pending{id: id, key: want})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate books for dedup backfill: %w", err)
		}
		return out, nil
	}()
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}

	tx, err := database.Begin()
	if err != nil {
		return fmt.Errorf("begin dedup backfill tx: %w", err)
	}
	stmt, err := tx.Prepare("UPDATE books SET dedup_key = ? WHERE id = ?")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare dedup backfill: %w", err)
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err := stmt.Exec(u.key, u.id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("update dedup_key for book %d: %w", u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit dedup backfill: %w", err)
	}
	slog.Info("backfilled book dedup keys", "rows", len(updates))
	return nil
}

// reconcileMigrationVersions detects a schema_migrations table that was written
// by the legacy index-based runner and rewrites its rows to filename-based
// versions. The legacy runner stored version = (sorted slice index)+1; the
// current runner stores version = the filename numeric prefix. Because the
// migration set has a gap at 010, the two schemes diverge for every migration
// from 011 onward.
//
// The reconciliation is safe and idempotent:
//   - It only fires when the highest recorded version is consistent with the
//     index scheme (<= migration count) AND inconsistent with the filename
//     scheme (a row exists whose version is not a valid filename number).
//   - The index->filename mapping is the sorted slice itself, so it is exact.
//   - Once rewritten, all versions are valid filename numbers and the guard
//     no longer fires.
//
// A fresh database has no schema_migrations rows and is left untouched.
// assertUniqueMigrationVersions returns an error when two migration files share
// the same numeric prefix. Without this guard the apply loop silently skips
// the second file on any DB that already recorded that version, losing its
// schema change. See the 043 collision incident on 2026-05-26.
func assertUniqueMigrationVersions(entries []os.DirEntry) error {
	byVersion := make(map[int]string, len(entries))
	for _, entry := range entries {
		v, err := migrationVersion(entry.Name())
		if err != nil {
			return err
		}
		if existing, ok := byVersion[v]; ok {
			return fmt.Errorf("duplicate migration version %d: %q and %q share the same numeric prefix; rename one before booting", v, existing, entry.Name())
		}
		byVersion[v] = entry.Name()
	}
	return nil
}

func reconcileMigrationVersions(database *sql.DB, entries []os.DirEntry) error {
	// Build the set of valid filename-based versions, and the index->filename
	// mapping (1-based index, matching the legacy +1 numbering).
	filenameVersions := make(map[int]bool, len(entries))
	indexToFilename := make(map[int]int, len(entries))
	for i, entry := range entries {
		fv, err := migrationVersion(entry.Name())
		if err != nil {
			return err
		}
		filenameVersions[fv] = true
		indexToFilename[i+1] = fv
	}

	// Read in a helper so the result set is fully closed before the rewrite
	// transaction below — the pool is single-connection, so an open query
	// would deadlock database.Begin().
	recorded, err := readRecordedVersions(database)
	if err != nil {
		return err
	}

	if len(recorded) == 0 {
		return nil // fresh DB — nothing to reconcile
	}

	// If every recorded version is already a valid filename number, the DB is
	// either fresh-on-new-runner or already reconciled. Leave it alone.
	allFilenameBased := true
	for _, v := range recorded {
		if !filenameVersions[v] {
			allFilenameBased = false
			break
		}
	}
	if allFilenameBased {
		return recordPositionalTail(database, recorded)
	}

	// At least one row is not a valid filename version. Only treat it as a
	// legacy index-based DB if every recorded version is a valid index
	// (1..len(entries)); otherwise the table is corrupt in a way we must not
	// silently "fix".
	for _, v := range recorded {
		if v < 1 || v > len(entries) {
			return fmt.Errorf(
				"schema_migrations contains version %d that is neither a valid "+
					"migration filename number nor a valid legacy index (1..%d); "+
					"refusing to reconcile a corrupt migrations table",
				v, len(entries))
		}
	}

	// Every row is a valid legacy index. Rewrite them to filename versions in
	// a single transaction. Rewrite in descending order so an intermediate
	// (index, filename) pair can never collide with a not-yet-rewritten row.
	tx, err := database.Begin()
	if err != nil {
		return fmt.Errorf("begin migration-version reconciliation: %w", err)
	}
	for i := len(recorded) - 1; i >= 0; i-- {
		oldV := recorded[i]
		newV := indexToFilename[oldV]
		if newV == oldV {
			continue
		}
		if _, err := tx.Exec(
			"UPDATE schema_migrations SET version = ? WHERE version = ?", newV, oldV,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("reconcile migration version %d -> %d: %w", oldV, newV, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration-version reconciliation: %w", err)
	}
	slog.Info("reconciled schema_migrations to filename-based versions", "rows", len(recorded))
	return nil
}

// readRecordedVersions returns every version in schema_migrations, ascending.
// It exists as a separate function so the result set is closed (via defer)
// before any caller starts a write transaction — the pool is single-connection.
func readRecordedVersions(database *sql.DB) ([]int, error) {
	rows, err := database.Query("SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		return nil, fmt.Errorf("read schema_migrations for reconciliation: %w", err)
	}
	defer rows.Close()
	var recorded []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan schema_migrations version: %w", err)
		}
		recorded = append(recorded, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate schema_migrations: %w", err)
	}
	return recorded, nil
}

// applyMigration runs a single migration's statements and records it in
// schema_migrations, all inside one transaction so a crash or error mid-way
// leaves the database unchanged (no partial DDL, no missing version row).
//
// SQLite cannot change PRAGMA foreign_keys inside a transaction, so migrations
// that need FK enforcement disabled for a table rebuild (007, 034) carry a
// bare `PRAGMA foreign_keys=OFF/ON` line. Those lines are stripped from the
// transactional body; instead FK enforcement is toggled OFF before BEGIN and
// unconditionally restored to ON afterwards via defer — so a failed migration
// can never leave FK enforcement off on the pooled connection.
func applyMigration(database *sql.DB, version int, name, content string) (err error) {
	statements, togglesForeignKeys := parseMigration(content)

	if togglesForeignKeys {
		if _, e := database.Exec("PRAGMA foreign_keys=OFF"); e != nil {
			return fmt.Errorf("migration %d: disable foreign keys: %w", version, e)
		}
		// Restore FK enforcement no matter how this function returns. The
		// pooled connection (MaxOpenConns=1) is shared for the process
		// lifetime, so leaving it OFF would silently disable FK checks.
		defer func() {
			if _, e := database.Exec("PRAGMA foreign_keys=ON"); e != nil && err == nil {
				err = fmt.Errorf("migration %d: restore foreign keys: %w", version, e)
			}
		}()
	}

	tx, err := database.Begin()
	if err != nil {
		return fmt.Errorf("migration %d: begin transaction: %w", version, err)
	}
	// Roll back on any early return. A no-op after a successful Commit.
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	// Snapshot referential integrity BEFORE the rebuild so the post-rebuild
	// gate can tell "this migration broke something" from "this database was
	// already carrying orphan rows" (#1972).
	var fkBefore map[string]int
	if togglesForeignKeys {
		before, e := foreignKeyViolationCounts(tx)
		if e != nil {
			return fmt.Errorf("migration %d: baseline foreign_key_check: %w", version, e)
		}
		fkBefore = before
	}

	for _, stmt := range statements {
		if _, e := tx.Exec(stmt); e != nil {
			return fmt.Errorf("migration %d statement: %w\nSQL: %s", version, e, stmt)
		}
	}

	if togglesForeignKeys {
		// Documented SQLite table-rebuild ordering: verify referential
		// integrity before committing the FK-disabled rebuild.
		after, e := foreignKeyViolationCounts(tx)
		if e != nil {
			return fmt.Errorf("migration %d: foreign_key_check: %w", version, e)
		}
		if e := checkForeignKeyDelta(version, fkBefore, after); e != nil {
			return e
		}
	}

	if _, e := tx.Exec("INSERT INTO schema_migrations (version) VALUES (?)", version); e != nil {
		return fmt.Errorf("record migration %d: %w", version, e)
	}

	if e := tx.Commit(); e != nil {
		return fmt.Errorf("migration %d: commit: %w", version, e)
	}
	return nil
}

// parseMigration splits a migration file's "Up" section into individual
// executable statements. Bare `PRAGMA foreign_keys=ON/OFF` statements are
// removed from the returned slice (they cannot run inside a transaction) and
// reported via the second return value so the caller can toggle the pragma
// outside the transaction.
func parseMigration(content string) (statements []string, togglesForeignKeys bool) {
	sqlStr := content
	if idx := strings.Index(sqlStr, "-- +migrate Down"); idx >= 0 {
		sqlStr = sqlStr[:idx]
	}
	sqlStr = strings.Replace(sqlStr, "-- +migrate Up", "", 1)

	for _, stmt := range splitSQLStatements(sqlStr) {
		// PRAGMA foreign_keys is a no-op inside a transaction; pull it out of
		// the transactional body and signal the caller to handle it.
		if isForeignKeysPragma(stmt) {
			togglesForeignKeys = true
			continue
		}
		statements = append(statements, stmt)
	}
	return statements, togglesForeignKeys
}

// splitSQLStatements splits SQL text on ';' boundaries while respecting `--`
// line comments, `/* */` block comments, and single-quoted string literals
// (including the ” escape). A ';' inside any of those no longer terminates a
// statement — the historical "semicolon gotcha" (#1465) where a semicolon in a
// migration comment split the comment mid-line and glued its tail onto the
// next statement, aborting boot. Comment text is dropped from the returned
// statements; string literals are preserved verbatim.
//
// Known limitation: BEGIN...END trigger bodies still can't be expressed,
// because the ';' terminators inside the body split it. No migration uses
// triggers today; if one ever does, this splitter needs a BEGIN/END depth
// counter.
func splitSQLStatements(sqlStr string) []string {
	var out []string
	var b strings.Builder
	i, n := 0, len(sqlStr)
	for i < n {
		c := sqlStr[i]
		switch {
		case c == '-' && i+1 < n && sqlStr[i+1] == '-':
			// Line comment: skip to (not past) the newline so statements keep
			// their line separation.
			for i < n && sqlStr[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && sqlStr[i+1] == '*':
			// Block comment: skip past the closing */ (or to EOF if unclosed).
			i += 2
			for i < n {
				if sqlStr[i] == '*' && i+1 < n && sqlStr[i+1] == '/' {
					i += 2
					break
				}
				i++
			}
		case c == '\'':
			// String literal: copy verbatim through the closing quote,
			// honouring the '' escape.
			b.WriteByte(c)
			i++
			for i < n {
				b.WriteByte(sqlStr[i])
				if sqlStr[i] == '\'' {
					if i+1 < n && sqlStr[i+1] == '\'' {
						i++
						b.WriteByte(sqlStr[i])
						i++
						continue
					}
					i++
					break
				}
				i++
			}
		case c == ';':
			if s := strings.TrimSpace(b.String()); s != "" {
				out = append(out, s)
			}
			b.Reset()
			i++
		default:
			b.WriteByte(c)
			i++
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		out = append(out, s)
	}
	return out
}

// isForeignKeysPragma reports whether stmt is a bare `PRAGMA foreign_keys=...`
// statement, tolerating case and whitespace variations.
func isForeignKeysPragma(stmt string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(stmt), ""))
	return strings.HasPrefix(normalized, "pragmaforeign_keys=")
}

// multiuserPreFlight checks that the database is in a consistent state before
// the multi-user migration (025) runs. Aborts with a repair hint if data rows
// exist in user-owned tables but there is no user row to own them.
func multiuserPreFlight(database *sql.DB) error {
	// Only check tables that hold exclusively user-created data. quality_profiles
	// and metadata_profiles are seeded by earlier migrations so they may have
	// rows even on a fresh install with no users.
	tables := []string{"authors", "books", "downloads", "root_folders"}
	var userCount int
	if err := database.QueryRow("SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		return fmt.Errorf("pre-flight: count users: %w", err)
	}
	if userCount > 0 {
		return nil // at least one user exists; backfill to id=1 is safe
	}
	for _, tbl := range tables {
		var n int
		//nolint:gosec // table name is a static literal from the slice above
		if err := database.QueryRow("SELECT COUNT(*) FROM " + tbl).Scan(&n); err != nil { //nolint:gosec
			return fmt.Errorf("pre-flight: count %s: %w", tbl, err)
		}
		if n > 0 {
			return fmt.Errorf(
				"025_multiuser.sql pre-flight: table %q has %d row(s) but users table is empty — "+
					"create at least one user before upgrading",
				tbl, n,
			)
		}
	}
	return nil
}

// backfillBookSortKeys recomputes books.sort_key for every row whose stored
// value differs from bookSortKey(sort_title, title). Migration 083 adds the
// column empty because SQLite cannot accent-fold, so without this pass the
// Books A–Z list would order every existing row under the empty string.
//
// Unconditional and idempotent, like its author-side sibling: migrate() gates
// how often it is called on the backfill.book_sort_key_rev marker, and deleting
// that row is always a safe way to force a recompute.
func backfillBookSortKeys(database *sql.DB) error {
	type pending struct {
		id  int64
		key string
	}
	// Read phase in its own scope so the cursor closes before the write tx
	// opens — holding a read cursor across Begin() risks "database is locked".
	updates, err := func() ([]pending, error) {
		rows, err := database.Query("SELECT id, title, COALESCE(sort_title, ''), COALESCE(sort_key, '') FROM books")
		if err != nil {
			return nil, fmt.Errorf("read books for sort_key backfill: %w", err)
		}
		defer rows.Close()
		var out []pending
		for rows.Next() {
			var id int64
			var title, sortTitle, stored string
			if err := rows.Scan(&id, &title, &sortTitle, &stored); err != nil {
				return nil, fmt.Errorf("scan book for sort_key backfill: %w", err)
			}
			if want := bookSortKey(sortTitle, title); want != stored {
				out = append(out, pending{id: id, key: want})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate books for sort_key backfill: %w", err)
		}
		return out, nil
	}()
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}

	tx, err := database.Begin()
	if err != nil {
		return fmt.Errorf("begin book sort_key backfill tx: %w", err)
	}
	stmt, err := tx.Prepare("UPDATE books SET sort_key = ? WHERE id = ?")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare book sort_key backfill: %w", err)
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err := stmt.Exec(u.key, u.id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("update sort_key for book %d: %w", u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit book sort_key backfill: %w", err)
	}
	slog.Info("backfilled book sort keys", "rows", len(updates))
	return nil
}

// backfillSearchKeys populates the three columns migration 083 adds for the
// library search box: books.search_key, authors.search_key and
// author_aliases.search_key, each folded from the text the box used to match
// with `LIKE ? COLLATE NOCASE` (#1660). Migration 114 adds series.search_key,
// which the Books search also matches (#3462).
//
// All of them are folded by the SAME function the query folder uses. That is the
// whole point of the column: the failure this replaces was not that LIKE is
// slow, it was that the row and the query were reduced through different
// alphabets — SQLite's ASCII-only case fold on one side and nothing at all on
// the other — so "Müller" and "muller" could never meet.
//
// Unconditional and idempotent; migrate() gates it on backfill.search_key_rev
// against textutil.FoldForSearchRev, so it runs on the first boot after the
// upgrade, again after that constant is bumped, and never otherwise.
func backfillSearchKeys(database *sql.DB) error {
	// Table and column names are compile-time constants from this file, never
	// user input, so interpolating them is safe; only the values are bound.
	for _, target := range []struct{ table, source string }{
		{"books", "title"},
		{"authors", "name"},
		{"author_aliases", "name"},
		{"series", "title"},
	} {
		n, err := backfillFoldedSearchColumn(database, target.table, target.source)
		if err != nil {
			return err
		}
		if n > 0 {
			slog.Info("backfilled search keys", "table", target.table, "rows", n)
		}
	}
	return nil
}

// backfillASINCase re-normalizes every stored ASIN through
// isbnutil.NormalizeASIN, in books.asin and editions.asin.
//
// It exists because an ASIN is stored data that is compared as an exact string:
// importer.Lookup's first matching tier is `books[i].ASIN == parsed.ASIN`, and
// the parsed side comes from a filename regexp that only ever yields upper
// case. An ASIN written by the Audiobookshelf import before it normalized
// casing therefore matches nothing at all, and normalizing new writes alone
// would leave those rows unreachable until the book was re-imported. Case is
// the only difference at stake, so re-normalizing is safe: it can turn a dead
// identifier into a live one but cannot point an existing match somewhere new.
//
// The recompute runs in Go rather than as `UPDATE … SET asin = UPPER(asin)` so
// it stays exactly what the ingest paths apply, including the trim. It is
// unconditional and idempotent; migrate() gates it on
// backfill.asin_case_rev against isbnutil.NormalizeASINRev.
func backfillASINCase(database *sql.DB) error {
	total := 0
	for _, table := range []string{"books", "editions"} {
		n, err := backfillASINColumn(database, table)
		if err != nil {
			return err
		}
		total += n
	}
	if total > 0 {
		slog.Info("backfilled ASIN casing", "rows", total)
	}
	return nil
}

// backfillASINColumn rewrites <table>.asin for every row whose stored value
// differs from isbnutil.NormalizeASIN of itself, and reports how many rows it
// touched. Table names are compile-time constants from this file, never user
// input, so interpolating them is safe; only the values are bound.
func backfillASINColumn(database *sql.DB, table string) (int, error) {
	type pending struct {
		id   int64
		asin string
	}
	// Read phase in its own scope so the cursor closes before the write tx
	// opens — holding a read cursor across Begin() risks "database is locked".
	updates, err := func() ([]pending, error) {
		rows, err := database.Query(fmt.Sprintf(
			"SELECT id, COALESCE(asin, '') FROM %s WHERE COALESCE(asin, '') != ''", table))
		if err != nil {
			return nil, fmt.Errorf("read %s for asin backfill: %w", table, err)
		}
		defer rows.Close()
		var out []pending
		for rows.Next() {
			var id int64
			var stored string
			if err := rows.Scan(&id, &stored); err != nil {
				return nil, fmt.Errorf("scan %s row for asin backfill: %w", table, err)
			}
			if want := isbnutil.NormalizeASIN(stored); want != stored {
				out = append(out, pending{id: id, asin: want})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate %s for asin backfill: %w", table, err)
		}
		return out, nil
	}()
	if err != nil {
		return 0, err
	}
	if len(updates) == 0 {
		return 0, nil
	}

	tx, err := database.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin %s asin backfill tx: %w", table, err)
	}
	stmt, err := tx.Prepare(fmt.Sprintf("UPDATE %s SET asin = ? WHERE id = ?", table))
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("prepare %s asin backfill: %w", table, err)
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err := stmt.Exec(u.asin, u.id); err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("update asin for %s %d: %w", table, u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit %s asin backfill: %w", table, err)
	}
	return len(updates), nil
}

// backfillLanguageCodes re-normalizes every stored language through
// models.NormalizeLanguageCode, in books.language and editions.language.
//
// Comparisons already normalize both sides (models.IsLanguageAllowed), so a
// stale spelling never changed what the language filter let through. It shows
// wherever the stored value is used as it is: the API response, the OPDS
// feed's dc:language, and anything that groups by language, where "en" and
// "eng" on one author read as two languages (#3086).
//
// A value NormalizeLanguageCode does not recognise comes back lowercased and
// otherwise unchanged, so a language somebody typed by hand is never lost.
//
// Unconditional and idempotent like the other backfills; migrate() gates it on
// backfill.language_code_rev against models.NormalizeLanguageCodeRev.
func backfillLanguageCodes(database *sql.DB) error {
	total := 0
	for _, table := range []string{"books", "editions"} {
		n, err := backfillLanguageColumn(database, table)
		if err != nil {
			return err
		}
		total += n
	}
	if total > 0 {
		slog.Info("backfilled language codes", "rows", total)
	}
	return nil
}

// backfillLanguageColumn rewrites <table>.language for every row whose stored
// value differs from models.NormalizeLanguageCode of itself, and reports how
// many rows it touched. Table names are compile-time constants from this file,
// never user input, so interpolating them is safe; only the values are bound.
func backfillLanguageColumn(database *sql.DB, table string) (int, error) {
	type pending struct {
		id       int64
		language string
	}
	// Read phase in its own scope so the cursor closes before the write tx
	// opens — holding a read cursor across Begin() risks "database is locked".
	updates, err := func() ([]pending, error) {
		rows, err := database.Query(fmt.Sprintf(
			"SELECT id, COALESCE(language, '') FROM %s WHERE COALESCE(language, '') != ''", table))
		if err != nil {
			return nil, fmt.Errorf("read %s for language backfill: %w", table, err)
		}
		defer rows.Close()
		var out []pending
		for rows.Next() {
			var id int64
			var stored string
			if err := rows.Scan(&id, &stored); err != nil {
				return nil, fmt.Errorf("scan %s row for language backfill: %w", table, err)
			}
			if want := models.NormalizeLanguageCode(stored); want != stored {
				out = append(out, pending{id: id, language: want})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate %s for language backfill: %w", table, err)
		}
		return out, nil
	}()
	if err != nil {
		return 0, err
	}
	if len(updates) == 0 {
		return 0, nil
	}

	tx, err := database.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin %s language backfill tx: %w", table, err)
	}
	stmt, err := tx.Prepare(fmt.Sprintf("UPDATE %s SET language = ? WHERE id = ?", table))
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("prepare %s language backfill: %w", table, err)
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err := stmt.Exec(u.language, u.id); err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("update language for %s %d: %w", table, u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit %s language backfill: %w", table, err)
	}
	return len(updates), nil
}

// backfillFoldedSearchColumn rewrites <table>.search_key from <table>.<source>
// for every row where the two disagree, and reports how many rows it touched.
func backfillFoldedSearchColumn(database *sql.DB, table, source string) (int, error) {
	type pending struct {
		id  int64
		key string
	}
	updates, err := func() ([]pending, error) {
		rows, err := database.Query(fmt.Sprintf(
			"SELECT id, COALESCE(%s, ''), COALESCE(search_key, '') FROM %s", source, table))
		if err != nil {
			return nil, fmt.Errorf("read %s for search_key backfill: %w", table, err)
		}
		defer rows.Close()
		var out []pending
		for rows.Next() {
			var id int64
			var text, stored string
			if err := rows.Scan(&id, &text, &stored); err != nil {
				return nil, fmt.Errorf("scan %s for search_key backfill: %w", table, err)
			}
			if want := textutil.FoldForSearch(text); want != stored {
				out = append(out, pending{id: id, key: want})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate %s for search_key backfill: %w", table, err)
		}
		return out, nil
	}()
	if err != nil {
		return 0, err
	}
	if len(updates) == 0 {
		return 0, nil
	}

	tx, err := database.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin %s search_key backfill tx: %w", table, err)
	}
	stmt, err := tx.Prepare(fmt.Sprintf("UPDATE %s SET search_key = ? WHERE id = ?", table))
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("prepare %s search_key backfill: %w", table, err)
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err := stmt.Exec(u.key, u.id); err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("update search_key for %s %d: %w", table, u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit %s search_key backfill: %w", table, err)
	}
	return len(updates), nil
}

// isFreshDatabase reports whether schema_migrations was empty when migrate()
// began, i.e. whether this call is creating the database rather than opening an
// existing one.
//
// It is deliberately conservative about what counts as fresh. A restored backup
// or a downgraded install carries its migration history, so it answers false
// and takes the full backfill path — which is the answer that matters, because
// those are exactly the databases that can hold rows keyed by an older
// normalizer.
func isFreshDatabase(database *sql.DB) (bool, error) {
	var applied int
	if err := database.QueryRow("SELECT COUNT(*) FROM schema_migrations").Scan(&applied); err != nil {
		return false, fmt.Errorf("count applied migrations: %w", err)
	}
	return applied == 0, nil
}

// stampBackfillRevisions records every backfill's current revision without
// running it. Only safe on a database that has just been created; see the call
// site in migrate.
//
// Failures are ignored for the same reason backfillRevisionCurrent fails open:
// a missing marker costs a table scan on the next boot, never a stale key.
func stampBackfillRevisions(database *sql.DB) {
	markBackfillRevision(database, backfillRevKeyDedup, indexer.CanonicalDedupKeyRev)
	markBackfillRevision(database, backfillRevKeySortKeys, authorSortKeyRev)
	markBackfillRevision(database, backfillRevKeyBookSortKeys, bookSortKeyRev)
	markBackfillRevision(database, backfillRevKeySearchKeys, textutil.FoldForSearchRev)
	markBackfillRevision(database, backfillRevKeyASINCase, isbnutil.NormalizeASINRev)
	markBackfillRevision(database, backfillRevKeyLanguageCode, models.NormalizeLanguageCodeRev)
	markBackfillRevision(database, backfillRevKeyBookFileFmt, bookFileFormatRev)
	markBackfillRevision(database, backfillRevKeyOLDuplicateTitle, olDuplicateTitleRev)
}

// backfillBookFileFormats relabels book_files rows that hold an audio file but
// say 'ebook' (#3474), then refreshes the status of each book it touched so the
// stored paths and status follow the corrected inventory. It is unconditional
// and idempotent; migrate() gates it on backfill.book_file_format_rev.
//
// Cost: the refresh does one os.Stat per tracked file of each touched book (see
// derivedFormatPath). Only books with a mislabelled row are touched, normally a
// handful, and the marker makes this a one time pass, so it runs inline rather
// than in the background: a goroutine would compete with startup for the single
// SQLite connection.
func backfillBookFileFormats(database *sql.DB) error {
	var conds []string
	var args []any
	for _, ext := range models.AudioExtensions() {
		conds = append(conds, "LOWER(path) LIKE ?")
		args = append(args, "%"+ext)
	}
	where := "format = 'ebook' AND (" + strings.Join(conds, " OR ") + ")"

	ids, err := func() ([]int64, error) {
		rows, err := database.Query("SELECT DISTINCT book_id FROM book_files WHERE "+where, args...)
		if err != nil {
			return nil, fmt.Errorf("read book_files for format backfill: %w", err)
		}
		defer rows.Close()
		var out []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return nil, fmt.Errorf("scan book_files format backfill: %w", err)
			}
			out = append(out, id)
		}
		return out, rows.Err()
	}()
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	res, err := database.Exec("UPDATE book_files SET format = 'audiobook' WHERE "+where, args...)
	if err != nil {
		return fmt.Errorf("relabel audio book_files: %w", err)
	}
	n, _ := res.RowsAffected()
	books := NewBookRepo(database)
	for _, id := range ids {
		before, _ := books.GetByID(context.Background(), id)
		if err := books.refreshBookStatus(context.Background(), id); err != nil {
			slog.Warn("book file format backfill: refresh book status", "bookID", id, "error", err)
			continue
		}
		after, _ := books.GetByID(context.Background(), id)
		if before != nil && after != nil && before.Status != after.Status {
			slog.Info("book file format backfill changed a book's status",
				"book_id", id, "title", after.Title, "from", before.Status, "to", after.Status)
		}
	}
	slog.Info("relabelled audio files recorded as ebook files", "files", n, "books", len(ids))
	return nil
}

// backfillOLDuplicateTitles strips OpenLibrary's "(Duplicate of OL...)" merge
// queue note from stored book titles, the rows author syncs wrote before
// ingest started removing it. Each rewrite is logged with the old and new
// title so an operator can see exactly what changed.
//
// The derived columns move with the title, computed by the same functions
// BookRepo.Update uses, so the row reads as if ingest had stored the clean
// title in the first place. sort_title follows only when it carried the note
// too. A title the user locked is theirs and is left alone.
//
// Unconditional and idempotent like the other backfills; migrate() gates it on
// backfill.ol_duplicate_title_rev against olDuplicateTitleRev.
func backfillOLDuplicateTitles(database *sql.DB) error {
	type pending struct {
		id               int64
		old, title, sort string
	}
	// Read phase in its own scope so the cursor closes before the write tx
	// opens: holding a read cursor across Begin() risks "database is locked".
	// LIKE only narrows the scan to candidates; the Go rule decides.
	updates, err := func() ([]pending, error) {
		rows, err := database.Query(`SELECT id, title, COALESCE(sort_title, '') FROM books
			WHERE title LIKE '%duplicate of%'
			  AND ? NOT IN (SELECT value FROM json_each(COALESCE(locked_fields, '[]')))`, models.BookFieldTitle)
		if err != nil {
			return nil, fmt.Errorf("read books for duplicate title backfill: %w", err)
		}
		defer rows.Close()
		var out []pending
		for rows.Next() {
			var p pending
			if err := rows.Scan(&p.id, &p.old, &p.sort); err != nil {
				return nil, fmt.Errorf("scan book for duplicate title backfill: %w", err)
			}
			p.title = textutil.StripOpenLibraryDuplicateMarker(p.old)
			if p.title == strings.TrimSpace(p.old) {
				continue
			}
			p.sort = textutil.StripOpenLibraryDuplicateMarker(p.sort)
			out = append(out, p)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("iterate books for duplicate title backfill: %w", err)
		}
		return out, nil
	}()
	if err != nil {
		return err
	}
	if len(updates) == 0 {
		return nil
	}

	tx, err := database.Begin()
	if err != nil {
		return fmt.Errorf("begin duplicate title backfill tx: %w", err)
	}
	stmt, err := tx.Prepare("UPDATE books SET title = ?, sort_title = ?, dedup_key = ?, sort_key = ?, search_key = ? WHERE id = ?")
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare duplicate title backfill: %w", err)
	}
	defer stmt.Close()
	for _, u := range updates {
		if _, err := stmt.Exec(u.title, u.sort, indexer.CanonicalDedupKey(u.title), bookSortKey(u.sort, u.title),
			textutil.FoldForSearch(u.title), u.id); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("update title for book %d: %w", u.id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit duplicate title backfill: %w", err)
	}
	for _, u := range updates {
		slog.Info("removed openlibrary duplicate note from book title", "bookID", u.id, "from", u.old, "to", u.title)
	}
	slog.Info("backfilled openlibrary duplicate titles", "rows", len(updates))
	return nil
}
