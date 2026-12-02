package scheduler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

// Start registers the daily job and runs one pass at startup; Stop waits for
// that pass, so the row is measured by the time it returns.
func TestStart_BookFileSizesJobAndStartupRun(t *testing.T) {
	f := newStartFixture(t)
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if _, err := database.Exec(`INSERT INTO authors (foreign_id, name, sort_name) VALUES ('A1', 'A', 'A')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO books (foreign_id, author_id, title, sort_title) VALUES ('B1', 1, 'B', 'B')`); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "a.epub")
	if err := os.WriteFile(p, make([]byte, 33), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO book_files (book_id, format, path, size_bytes, created_at) VALUES (1, 'ebook', ?, 0, datetime('now'))`, p); err != nil {
		t.Fatal(err)
	}
	f.s.WithBookFileSizes(db.NewBookFileRepo(database))
	f.s.Start()
	f.s.Stop()

	var size int64
	var known int
	if err := database.QueryRow(`SELECT size_bytes, size_known FROM book_files`).Scan(&size, &known); err != nil {
		t.Fatal(err)
	}
	if size != 33 || known != 1 {
		t.Fatalf("startup pass did not run: size=%d known=%d", size, known)
	}
	// The 11 jobs of the full fixture plus book-file-sizes.
	if n := runAllJobs(t, f.s.cron); n != 12 {
		t.Fatalf("expected 12 registered jobs, got %d", n)
	}
}
