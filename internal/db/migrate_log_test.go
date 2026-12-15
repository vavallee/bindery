package db

import (
	"bytes"
	"database/sql"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
)

// captureLog redirects the default logger into a buffer for one test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func openLogged(t *testing.T, path string) (string, error) {
	t.Helper()
	buf := captureLog(t)
	database, err := Open(path, WithBackupDir("/config/backups"))
	if err == nil {
		database.Close()
	}
	return buf.String(), err
}

func wantLines(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("log lacks %q:\n%s", w, got)
		}
	}
}

// buildSchemaAt writes a database holding only the migrations up to last.
func buildSchemaAt(t *testing.T, path string, last int) {
	t.Helper()
	database, err := sql.Open("sqlite", path+connectionPragmaDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)
	if _, err := database.Exec(`CREATE TABLE schema_migrations (
		version INTEGER PRIMARY KEY, applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		v, err := migrationVersion(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if v > last {
			continue
		}
		content, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := applyMigration(database, v, e.Name(), string(content)); err != nil {
			t.Fatal(err)
		}
	}
}

func execAt(t *testing.T, path, query string) {
	t.Helper()
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if _, err := database.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func TestOpenLog_NewThenNothingPending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindery.db")

	got, err := openLogged(t, path)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, got, "new database, creating the schema", "database migrations finished",
		`msg="database ready"`, "new_database=true")
	if strings.Contains(got, "no backup is taken") {
		t.Errorf("a new database has nothing to back up:\n%s", got)
	}

	got, err = openLogged(t, path)
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, got, `msg="database ready"`, "schema_version=")
	if n := strings.Count(got, "\n"); n != 1 {
		t.Errorf("a restart with nothing to do logged %d lines, want 1:\n%s", n, got)
	}
}

func TestOpenLog_Pending(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindery.db")
	buildSchemaAt(t, path, 142)

	got, err := openLogged(t, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("upgrade log:\n%s", got)
	wantLines(t, got,
		`msg="database migrations pending"`, "from_version=142",
		`level=WARN msg="no backup is taken automatically before migrating`, "backup_dir=/config/backups",
		`msg="applied migration" version=143 file=143_notification_deliveries.sql duration_ms=`,
		`msg="database migrations finished"`, "previous_schema_version=142")
	if strings.Index(got, "no backup is taken") > strings.Index(got, `msg="applied migration"`) {
		t.Errorf("the warning must come before the first migration:\n%s", got)
	}
}

func TestOpenLog_FailedMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindery.db")
	if _, err := openLogged(t, path); err != nil {
		t.Fatal(err)
	}
	// Forgetting a migration that added a column makes it fail on reapply.
	execAt(t, path, "DELETE FROM schema_migrations WHERE version = 145")

	got, err := openLogged(t, path)
	if err == nil {
		t.Fatal("expected the migration to fail")
	}
	wantLines(t, got, `level=ERROR msg="database migration failed" version=145 file=145_request_language.sql`,
		"applied_before_failure=0", "duration_ms=", "no other was applied", "error=")
}

func TestOpenLog_FailedMigrationAfterOthersApplied(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindery.db")
	buildSchemaAt(t, path, 142)
	// 145 adds requests.language, so having it already makes 145 fail after
	// 143 and 144 have been applied.
	execAt(t, path, "ALTER TABLE requests ADD COLUMN language TEXT NOT NULL DEFAULT ''")

	got, err := openLogged(t, path)
	if err == nil {
		t.Fatal("expected the migration to fail")
	}
	wantLines(t, got, `msg="database migration failed" version=145`, "applied_before_failure=2", "duration_ms=",
		"the earlier ones stay applied", "will not start", "restore a backup taken before the upgrade")
	if strings.Contains(got, "no other was applied") {
		t.Errorf("wrong advice for a run that applied migrations:\n%s", got)
	}
}

func TestOpenLog_NewerDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindery.db")
	if _, err := openLogged(t, path); err != nil {
		t.Fatal(err)
	}
	execAt(t, path, "INSERT INTO schema_migrations (version) VALUES (999)")

	_, err := openLogged(t, path)
	if err == nil {
		t.Fatal("expected a refusal")
	}
	wantLines(t, err.Error(), "schema_migrations contains version 999", "written by a newer Bindery",
		"/config/backups", path+RestorePendingSuffix)
}
