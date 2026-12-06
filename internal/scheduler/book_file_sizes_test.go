package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/db"
)

func TestBackfillFileSizes(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	if _, err := database.Exec(`INSERT INTO authors (foreign_id, name, sort_name) VALUES ('A1', 'A', 'A')`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO books (foreign_id, author_id, title, sort_title) VALUES ('B1', 1, 'B', 'B')`); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "a.epub")
	if err := os.WriteFile(p, make([]byte, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`INSERT INTO book_files (book_id, format, path, size_bytes, created_at) VALUES (1, 'ebook', ?, 0, datetime('now'))`, p); err != nil {
		t.Fatal(err)
	}

	s := &Scheduler{}
	s.backfillFileSizes(ctx) // no repo wired: a no-op, not a panic
	s.WithBookFileSizes(db.NewBookFileRepo(database))
	s.backfillFileSizes(ctx)

	var size int64
	var known int
	if err := database.QueryRow(`SELECT size_bytes, size_known FROM book_files`).Scan(&size, &known); err != nil {
		t.Fatal(err)
	}
	if size != 64 || known != 1 {
		t.Fatalf("size=%d known=%d", size, known)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	s.backfillFileSizes(cancelled) // logs and returns
}
