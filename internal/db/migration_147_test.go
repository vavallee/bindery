package db

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// restorePre147Requests puts back the requests table as 145 left it: kind is
// book or author only.
func restorePre147Requests(t *testing.T, database *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		`DROP TABLE request_auto_approvals`,
		`DROP TABLE requests`,
		`CREATE TABLE requests (
		    id INTEGER PRIMARY KEY AUTOINCREMENT,
		    owner_user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		    kind TEXT NOT NULL CHECK (kind IN ('book', 'author')),
		    foreign_id TEXT NOT NULL,
		    media_type TEXT NOT NULL DEFAULT '',
		    title TEXT NOT NULL DEFAULT '',
		    author_name TEXT NOT NULL DEFAULT '',
		    payload_json TEXT NOT NULL DEFAULT '{}',
		    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approving', 'approved', 'declined')),
		    decline_reason TEXT NOT NULL DEFAULT '',
		    decided_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
		    result_book_id INTEGER REFERENCES books(id) ON DELETE SET NULL,
		    result_author_id INTEGER REFERENCES authors(id) ON DELETE SET NULL,
		    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		    decided_at DATETIME,
		    claimed_at INTEGER,
		    claim_token TEXT,
		    created_via TEXT NOT NULL DEFAULT '' CHECK (created_via IN ('', 'api_key', 'admin')),
		    created_by_user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
		    language TEXT NOT NULL DEFAULT '',
		    UNIQUE (owner_user_id, kind, foreign_id))`,
		`CREATE INDEX idx_requests_status_created ON requests (status, created_at)`,
	} {
		mustExec(t, database, stmt)
	}
}

func rerunMigration147(t *testing.T, database *sql.DB) {
	t.Helper()
	v := migrationVersionForTest(t, "147_request_removal_kind.sql")
	if _, err := database.Exec(`DELETE FROM schema_migrations WHERE version = ?`, v); err != nil {
		t.Fatal(err)
	}
	if err := migrate(database); err != nil {
		t.Fatalf("rerun migration 147: %v", err)
	}
}

// TestMigrate147WidensRequestKindAndKeepsRows: the rebuild that lets a request
// be a book removal must carry every existing request across unchanged, keep
// the status index and the id high water mark, and still refuse a kind nobody
// defined.
func TestMigrate147WidensRequestKindAndKeepsRows(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()

	users := NewUserRepo(database)
	owner, err := users.Create(ctx, "m147-owner", "x")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := users.Create(ctx, "m147-admin", "x")
	if err != nil {
		t.Fatal(err)
	}
	author := mkAuthor(t, NewAuthorRepo(database), ctx, "OL-M147-A")
	book := &models.Book{
		ForeignID: "OL-M147-1", AuthorID: author.ID, Title: "b", SortTitle: "b",
		Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := NewBookRepo(database).Create(ctx, book); err != nil {
		t.Fatal(err)
	}

	restorePre147Requests(t, database)
	if _, err := database.ExecContext(ctx, `
		INSERT INTO requests (id, owner_user_id, kind, foreign_id, media_type, title, author_name, payload_json,
		    status, decline_reason, decided_by, result_book_id, result_author_id, created_at, updated_at, decided_at,
		    created_via, created_by_user_id, language)
		VALUES (41, ?, 'book', 'OL-M147-1', 'audiobook', 'Title', 'Author', '{"kind":"book"}',
		    'approved', '', ?, ?, ?, '2026-01-02 03:04:05', '2026-01-02 03:04:06', '2026-01-02 03:04:07',
		    'admin', ?, 'fre')`, owner.ID, admin.ID, book.ID, author.ID, admin.ID); err != nil {
		t.Fatal(err)
	}
	// A later request that was withdrawn: its id must not be handed out again.
	mustExec(t, database, `INSERT INTO requests (id, owner_user_id, kind, foreign_id) VALUES (57, ?, 'author', 'OL-GONE')`, owner.ID)
	mustExec(t, database, `DELETE FROM requests WHERE id = 57`)

	rerunMigration147(t, database)

	repo := NewRequestRepo(database)
	got, err := repo.GetByID(ctx, 41)
	if err != nil || got == nil {
		t.Fatalf("row lost by the rebuild: %+v, %v", got, err)
	}
	if got.OwnerUserID != owner.ID || got.Kind != models.RequestKindBook || got.ForeignID != "OL-M147-1" ||
		got.MediaType != "audiobook" || got.Title != "Title" || got.AuthorName != "Author" ||
		got.PayloadJSON != `{"kind":"book"}` || got.Status != models.RequestStatusApproved ||
		got.DecidedBy == nil || *got.DecidedBy != admin.ID || got.ResultBookID == nil || *got.ResultBookID != book.ID ||
		got.ResultAuthorID == nil || *got.ResultAuthorID != author.ID || got.DecidedAt == nil ||
		got.CreatedVia != models.RequestCreatedViaAdmin || got.CreatedByUserID == nil || *got.CreatedByUserID != admin.ID ||
		got.Language != "fre" || got.CreatedAt.Format("2006-01-02 15:04:05") != "2026-01-02 03:04:05" {
		t.Errorf("row mangled by the rebuild: %+v", got)
	}

	var n int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_requests_status_created'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Error("idx_requests_status_created is missing after the rebuild")
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('requests_new', 'requests_old')`).Scan(&n); err != nil || n != 0 {
		t.Errorf("leftover rebuild tables = %d, %v", n, err)
	}

	// A request approved before the migration is not recorded as having
	// brought its book in: nothing said whether it had, so it does not count.
	if got.CreatedBook {
		t.Error("a request approved before the migration is marked as having created its book")
	}
	if mine, err := repo.OwnerRequestCreatedBook(ctx, owner.ID, book.ID); err != nil || mine {
		t.Errorf("OwnerRequestCreatedBook for a pre migration approval = %v, %v; want false", mine, err)
	}
	// It was approved by an admin, so it is not in the automatic approval log.
	if err := database.QueryRow(`SELECT COUNT(*) FROM request_auto_approvals`).Scan(&n); err != nil || n != 0 {
		t.Errorf("automatic approval log = %d rows, %v; want none", n, err)
	}

	removal := &models.LibraryRequest{OwnerUserID: owner.ID, Kind: models.RequestKindBookRemoval, ForeignID: "OL-M147-1", Title: "Title"}
	if err := repo.Create(ctx, removal, 0); err != nil {
		t.Fatalf("a removal request for a book the owner also requested: %v", err)
	}
	if removal.ID <= 57 {
		t.Errorf("new request id = %d, want above the withdrawn request's 57", removal.ID)
	}
	if _, err := database.ExecContext(ctx,
		`INSERT INTO requests (owner_user_id, kind, foreign_id) VALUES (?, 'series_removal', 'x')`, owner.ID); err == nil {
		t.Error("a kind nobody defined was accepted")
	}
}

// TestMigrate147SurvivesDanglingRequestRows: rows left dangling while foreign
// keys were off would fail the copy into a table that enforces them and stop
// Bindery from starting. The copy applies each key's own delete rule instead.
func TestMigrate147SurvivesDanglingRequestRows(t *testing.T) {
	database, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	ctx := context.Background()

	owner, err := NewUserRepo(database).Create(ctx, "m147-kept", "x")
	if err != nil {
		t.Fatal(err)
	}
	restorePre147Requests(t, database)
	mustExec(t, database, `PRAGMA foreign_keys = OFF`)
	if _, err := database.ExecContext(ctx, `
		INSERT INTO requests (id, owner_user_id, kind, foreign_id, status, decided_by, result_book_id, result_author_id, created_via, created_by_user_id)
		VALUES (61, ?, 'book', 'OL-KEPT', 'approved', 987651, 987652, 987653, 'admin', 987654),
		       (62, 987655, 'book', 'OL-ORPHAN', 'pending', NULL, NULL, NULL, '', NULL)`, owner.ID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, database, `PRAGMA foreign_keys = ON`)

	// An automatic approval from earlier today, to be carried into the log.
	mustExec(t, database, `INSERT INTO requests (id, owner_user_id, kind, foreign_id, status, decided_at)
		VALUES (63, ?, 'author', 'OL-AUTO', 'approved', ?)`, owner.ID, time.Now().UTC())

	rerunMigration147(t, database)

	var logged int
	if err := database.QueryRow(`SELECT COUNT(*) FROM request_auto_approvals WHERE owner_user_id = ?`, owner.ID).Scan(&logged); err != nil || logged != 1 {
		t.Errorf("automatic approvals carried into the log = %d, %v; want the one with no deciding admin and a decision time", logged, err)
	}
	fresh := &models.LibraryRequest{OwnerUserID: owner.ID, Kind: models.RequestKindBook, ForeignID: "OL-AFTER"}
	if err := NewRequestRepo(database).Create(ctx, fresh, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRequestRepo(database).ClaimAutoApprove(ctx, fresh.ID, owner.ID, time.Now().UTC().Add(-time.Hour), 1); !errors.Is(err, ErrRequestAutoApproveQuota) {
		t.Errorf("automatic approval right after the upgrade: err = %v, want today's earlier one to count", err)
	}

	repo := NewRequestRepo(database)
	kept, err := repo.GetByID(ctx, 61)
	if err != nil || kept == nil {
		t.Fatalf("request with a living owner lost: %+v, %v", kept, err)
	}
	if kept.DecidedBy != nil || kept.ResultBookID != nil || kept.ResultAuthorID != nil || kept.CreatedByUserID != nil {
		t.Errorf("dangling references kept: %+v", kept)
	}
	if kept.Status != models.RequestStatusApproved || kept.CreatedVia != models.RequestCreatedViaAdmin {
		t.Errorf("row mangled: %+v", kept)
	}
	if orphan, err := repo.GetByID(ctx, 62); err != nil || orphan != nil {
		t.Errorf("request whose owner is gone = %+v, %v; want it dropped", orphan, err)
	}
}
