package db

import (
	"context"
	"database/sql"
	"slices"
	"testing"
)

func memoryAt(t *testing.T, last int, skip ...int) *sql.DB {
	t.Helper()
	database, err := openMemoryConn()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	applyUpTo(t, database, last, skip...)
	return database
}

func execEach(t *testing.T, database *sql.DB, statements ...string) {
	t.Helper()
	for _, stmt := range statements {
		if _, err := database.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

func queryString(t *testing.T, database *sql.DB, query string) string {
	t.Helper()
	var s string
	if err := database.QueryRow(query).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s
}

const sessionSecretRow = `INSERT INTO settings (key, value) VALUES ('auth.session_secret', 'x')`

// A release that has booted wrote its session secret, so file n+1 of its
// positional history ran there and must not run again, whether or not it
// leaves anything in the schema. A first boot of a current build that stopped
// after file n never got that far.
func TestRecordPositionalTail_EveryHistory(t *testing.T) {
	for _, n := range []int{16, 17, 19, 20, 21, 22, 23, 24, 27, 33, 34, 37, 38, 39} {
		recorded := make([]int, n)
		for i := range recorded {
			recorded[i] = i + 1
		}
		for _, positional := range []bool{true, false} {
			var database *sql.DB
			if positional {
				var skip []int
				if n == 16 {
					skip = []int{14}
				}
				last := n + 1
				if n == 17 {
					last = n // v0.15.x had these statements as file 10
				}
				database = memoryAt(t, last, skip...)
				execEach(t, database, sessionSecretRow)
			} else {
				database = memoryAt(t, n)
			}
			recordPositions(t, database, n)
			if err := recordPositionalTail(database, recorded); err != nil {
				t.Fatalf("n=%d positional=%v: %v", n, positional, err)
			}
			got, err := readRecordedVersions(database)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(got, n+1) != positional {
				t.Errorf("n=%d positional=%v: file %d recorded = %v", n, positional, n+1, !positional)
			}
		}
	}
}

// v1.9.0 had already run 038. An operator who chose "move" again afterwards
// must keep it.
func TestMigrateKeepsImportModeSetAfter038(t *testing.T) {
	database := memoryAt(t, 38)
	execEach(t, database, sessionSecretRow,
		`INSERT INTO settings (key, value) VALUES ('import.mode', 'move')`)
	recordPositions(t, database, 37)
	if err := migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if got := queryString(t, database, `SELECT COUNT(*) FROM settings WHERE key = 'import.mode' AND value = 'move'`); got != "1" {
		t.Error("import.mode = move was deleted")
	}
}

// A v0.9.x database upgraded straight to v0.16.0 or later never ran 012: the
// positional runner counted it as one of the eleven already recorded.
func TestMigrateRepairsSkippedDualFormat(t *testing.T) {
	for _, tc := range []struct {
		name string
		n    int
	}{
		{"then v0.16.0", 17},
		{"then v0.18.0", 19},
		{"then v0.19.0", 21},
		{"then v1.0.0", 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			database := memoryAt(t, tc.n+1, 12)
			recordPositions(t, database, tc.n)
			execEach(t, database, sessionSecretRow,
				`INSERT INTO users (username, password_hash) VALUES ('admin', 'x')`,
				`INSERT INTO authors (foreign_id, name, sort_name) VALUES ('OL1A', 'A', 'A')`,
				`INSERT INTO books (foreign_id, author_id, title, sort_title, file_path) VALUES ('OL1W', 1, 'B', 'B', '/b.epub')`)
			if err := migrate(database); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			if got := queryString(t, database, `SELECT ebook_file_path || '|' || audiobook_file_path FROM books`); got != "/b.epub|" {
				t.Errorf("per format paths = %q, want the ebook path from file_path", got)
			}
			if got := queryString(t, database, `SELECT path FROM book_files`); got != "/b.epub" {
				t.Errorf("book_files path = %q", got)
			}
			if err := migrate(database); err != nil {
				t.Fatalf("second migrate: %v", err)
			}
		})
	}
}

// Releases before v0.6.0 had no users table, so a library from one reaches 025
// with nobody to own it. The rows stay unowned, which means shared, and first
// run setup still works afterwards.
func TestMigrateLibraryWithoutUsers(t *testing.T) {
	database := memoryAt(t, 5)
	execEach(t, database,
		`INSERT INTO authors (foreign_id, name, sort_name) VALUES ('OL1A', 'A', 'A')`,
		`INSERT INTO books (foreign_id, author_id, title, sort_title) VALUES ('OL1W', 1, 'B', 'B')`,
		`INSERT INTO downloads (guid, book_id, title, nzb_url) VALUES ('g', 1, 't', 'u')`,
		`INSERT INTO root_folders (path) VALUES ('/books')`)
	if err := migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, table := range []string{"authors", "books", "downloads", "root_folders"} {
		if got := queryString(t, database, `SELECT COUNT(*) || ' rows, ' || COUNT(owner_user_id) || ' owned' FROM `+table); got != "1 rows, 0 owned" {
			t.Errorf("%s: %s, want 1 rows, 0 owned", table, got)
		}
	}
	admin, err := NewUserRepo(database).CreateFirstAdmin(context.Background(), "admin", "x")
	if err != nil {
		t.Fatalf("first run setup: %v", err)
	}
	if admin.Role != "admin" {
		t.Errorf("role = %q", admin.Role)
	}
}

// A positional release that refused a library with no users at 025 left it at
// 1..23, with file 024 applied. Trying that upgrade is the likely way to arrive.
func TestMigrateAfterOldPreFlightRefusal(t *testing.T) {
	database := memoryAt(t, 24)
	recordPositions(t, database, 23)
	execEach(t, database, sessionSecretRow,
		`INSERT INTO authors (foreign_id, name, sort_name) VALUES ('OL1A', 'A', 'A')`)
	if err := migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if got := queryString(t, database, `SELECT COUNT(*) FROM authors`); got != "1" {
		t.Errorf("authors = %s", got)
	}
}
