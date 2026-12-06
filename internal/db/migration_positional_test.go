package db

import (
	"database/sql"
	"maps"
	"slices"
	"testing"
)

// applyUpTo applies every migration file numbered 1..last except those in skip.
func applyUpTo(t *testing.T, database *sql.DB, last int, skip ...int) {
	t.Helper()
	if _, err := database.Exec(`CREATE TABLE schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatal(err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		v, err := migrationVersion(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if v > last || slices.Contains(skip, v) {
			continue
		}
		content, err := migrationsFS.ReadFile("migrations/" + entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		if err := applyMigration(database, v, entry.Name(), string(content)); err != nil {
			t.Fatal(err)
		}
	}
}

// applyCalibreSyncAsFile10 runs what v0.14.0 had as 010_calibre_sync.sql. The
// same statements are 018_calibre_sync.sql today, and file 10 is now a no-op.
func applyCalibreSyncAsFile10(t *testing.T, database *sql.DB) {
	t.Helper()
	content, err := migrationsFS.ReadFile("migrations/018_calibre_sync.sql")
	if err != nil {
		t.Fatal(err)
	}
	statements, _ := parseMigration(string(content))
	for _, stmt := range statements {
		if _, err := database.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// recordPositions rewrites schema_migrations to 1..n, as the positional runner
// wrote it.
func recordPositions(t *testing.T, database *sql.DB, n int) {
	t.Helper()
	if _, err := database.Exec("DELETE FROM schema_migrations"); err != nil {
		t.Fatal(err)
	}
	for v := 1; v <= n; v++ {
		if _, err := database.Exec("INSERT INTO schema_migrations (version) VALUES (?)", v); err != nil {
			t.Fatal(err)
		}
	}
}

func schemaObjects(t *testing.T, database *sql.DB) map[string]string {
	t.Helper()
	rows, err := database.Query("SELECT type || ' ' || name, COALESCE(sql, '') FROM sqlite_master")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			t.Fatal(err)
		}
		out[name] = ddl
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// migrateAndCompare migrates database and requires the schema and recorded
// versions of a fresh one, with the seeded author still there.
func migrateAndCompare(t *testing.T, database *sql.DB) {
	t.Helper()
	// Migration 025 refuses to run over authors without a user.
	if _, err := database.Exec(`INSERT INTO users (username, password_hash) VALUES ('admin', 'x')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO authors (foreign_id, name, sort_name) VALUES ('OL1A', 'Kept', 'Kept')`); err != nil {
		t.Fatal(err)
	}
	if err := migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	fresh, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	want, got := schemaObjects(t, fresh), schemaObjects(t, database)
	if !maps.Equal(want, got) {
		for name := range want {
			if got[name] != want[name] {
				t.Errorf("%s: got %q, want %q", name, got[name], want[name])
			}
		}
		t.Errorf("schema has %d objects, fresh has %d", len(got), len(want))
	}
	wantVersions, err := readRecordedVersions(fresh)
	if err != nil {
		t.Fatal(err)
	}
	gotVersions, err := readRecordedVersions(database)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gotVersions, wantVersions) {
		t.Errorf("versions = %v, want %v", gotVersions, wantVersions)
	}
	var authors int
	if err := database.QueryRow("SELECT COUNT(*) FROM authors WHERE foreign_id = 'OL1A'").Scan(&authors); err != nil {
		t.Fatal(err)
	}
	if authors != 1 {
		t.Errorf("seeded authors = %d, want 1", authors)
	}
}

// TestMigratePositionalHistory covers #4355. A positional runner recorded 1..n
// after applying the files up to n+1 (one number in that range had no file), so
// n+1 must not run again.
func TestMigratePositionalHistory(t *testing.T) {
	for _, tc := range []struct {
		release string
		n       int
		skip    []int // files the release did not have
	}{
		{"v0.14.0", 16, []int{14}},
		{"v0.19.0", 21, nil},
		{"v0.19.2 to v0.22.0", 22, nil},
		{"v1.0.0 to v1.1.7", 24, nil},
		{"v1.2.0, v1.2.2 to v1.2.7", 27, nil},
		{"v1.12.0 to v1.12.3", 39, nil},
	} {
		t.Run(tc.release, func(t *testing.T) {
			database, err := openMemoryConn()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			applyUpTo(t, database, tc.n+1, tc.skip...)
			if tc.release == "v0.14.0" {
				applyCalibreSyncAsFile10(t, database)
			}
			recordPositions(t, database, tc.n)
			migrateAndCompare(t, database)
		})

		// A first boot of a current build that stopped after file n records the
		// same 1..n, and file n+1 still has to run.
		t.Run("interrupted first boot "+tc.release, func(t *testing.T) {
			database, err := openMemoryConn()
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			applyUpTo(t, database, tc.n)
			migrateAndCompare(t, database)
		})
	}
}

// A failed lookup or insert has to stop the boot, not fall through to the apply
// loop.
func TestRecordPositionalTailErrors(t *testing.T) {
	database, err := openMemoryConn()
	if err != nil {
		t.Fatal(err)
	}
	recorded := make([]int, 16)
	for i := range recorded {
		recorded[i] = i + 1
	}

	// The object file 17 creates exists, but there is nowhere to record it.
	if _, err := database.Exec(`CREATE TABLE downloads (torrent_id TEXT);
		CREATE INDEX idx_downloads_torrent_id ON downloads (torrent_id)`); err != nil {
		t.Fatal(err)
	}
	if err := recordPositionalTail(database, recorded); err == nil {
		t.Error("no error without a schema_migrations table")
	}

	database.Close()
	if err := recordPositionalTail(database, recorded); err == nil {
		t.Error("no error on a closed database")
	}
}
