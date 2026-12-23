package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The read pool needs a real file, so these tests open one with Open rather
// than OpenMemory. They share a single migrated database because Open on a
// file runs every migration, which is slow under -race.
func TestReadPool(t *testing.T) {
	path := filepath.Join(t.TempDir(), "pool.db")
	writer, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	pool, err := OpenReadPool(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	ctx := context.Background()

	t.Run("writer stays one connection", func(t *testing.T) {
		if got := writer.Stats().MaxOpenConnections; got != 1 {
			t.Fatalf("writer MaxOpenConnections = %d, want 1: writes must stay serialised", got)
		}
		if got := pool.Stats().MaxOpenConnections; got != ReadPoolSize {
			t.Fatalf("read pool MaxOpenConnections = %d, want %d", got, ReadPoolSize)
		}
	})

	// The property most likely to regress silently: a connection the pool
	// opens second or fourth comes up without the DSN pragmas. Holding every
	// connection at once forces the pool to open ReadPoolSize distinct ones.
	t.Run("every connection enforces foreign keys", func(t *testing.T) {
		conns := make([]*sql.Conn, 0, ReadPoolSize)
		defer func() {
			for _, c := range conns {
				_ = c.Close()
			}
		}()
		for i := 0; i < ReadPoolSize; i++ {
			c, err := pool.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			conns = append(conns, c)
		}
		if got := pool.Stats().OpenConnections; got != ReadPoolSize {
			t.Fatalf("pool has %d open connections, want %d distinct ones", got, ReadPoolSize)
		}
		for i, c := range conns {
			for pragma, want := range map[string]int{"foreign_keys": 1, "query_only": 1} {
				var got int
				if err := c.QueryRowContext(ctx, "PRAGMA "+pragma).Scan(&got); err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Errorf("read pool connection %d: PRAGMA %s = %d, want %d", i, pragma, got, want)
				}
			}
		}

		var fk int
		if err := writer.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
			t.Fatal(err)
		}
		if fk != 1 {
			t.Fatalf("writer PRAGMA foreign_keys = %d, want 1", fk)
		}
		if _, err := writer.ExecContext(ctx,
			"INSERT INTO books (foreign_id, author_id, title, sort_title) VALUES ('orphan', 999999, 't', 't')"); err == nil {
			t.Fatal("writer inserted a book whose author does not exist: foreign keys are not enforced")
		}
	})

	t.Run("pool cannot write", func(t *testing.T) {
		_, err := pool.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES ('read_pool_write', 'x')")
		if err == nil {
			t.Fatal("a write through the read pool succeeded")
		}
		var n int
		if err := writer.QueryRowContext(ctx, "SELECT COUNT(*) FROM settings WHERE key = 'read_pool_write'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatal("the read pool's write reached the database")
		}
	})

	t.Run("reads do not wait for an open write transaction", func(t *testing.T) {
		if _, err := writer.ExecContext(ctx, "INSERT INTO settings (key, value) VALUES ('read_pool_probe', 'before')"); err != nil {
			t.Fatal(err)
		}
		tx, err := writer.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(ctx, "UPDATE settings SET value = 'during' WHERE key = 'read_pool_probe'"); err != nil {
			t.Fatal(err)
		}

		// The transaction holds the writer's only connection, so a read on the
		// writer waits for it. That is the behaviour the pool exists to avoid.
		short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		var v string
		err = writer.QueryRowContext(short, "SELECT value FROM settings WHERE key = 'read_pool_probe'").Scan(&v)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("read on the writer during its transaction: err = %v, want a deadline (the writer has one connection)", err)
		}

		bounded, cancel2 := context.WithTimeout(ctx, 2*time.Second)
		defer cancel2()
		if err := pool.QueryRowContext(bounded, "SELECT value FROM settings WHERE key = 'read_pool_probe'").Scan(&v); err != nil {
			t.Fatalf("read pool blocked behind the write transaction: %v", err)
		}
		if v != "before" {
			t.Fatalf("read pool saw %q during the transaction, want the committed %q", v, "before")
		}

		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'read_pool_probe'").Scan(&v); err != nil {
			t.Fatal(err)
		}
		if v != "during" {
			t.Fatalf("read pool saw %q after the commit, want %q", v, "during")
		}
	})
}

func TestOpenReadPool_RefusesWhatItCannotServe(t *testing.T) {
	for _, p := range []string{"", ":memory:", "file:x?mode=memory&cache=shared"} {
		if pool, err := OpenReadPool(p); err == nil {
			_ = pool.Close()
			t.Errorf("OpenReadPool(%q) succeeded; an in-memory database cannot be reopened as the same database", p)
		}
	}

	// A file Open has not migrated, which is what a pool opened ahead of Open
	// would see.
	path := filepath.Join(t.TempDir(), "unmigrated.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY); INSERT INTO schema_migrations (version) VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	pool, err := OpenReadPool(path)
	if err == nil {
		_ = pool.Close()
		t.Fatal("OpenReadPool opened a database at migration 1")
	}
	if !strings.Contains(err.Error(), "at migration 1 of") {
		t.Fatalf("error = %v, want it to name the migration gap", err)
	}
}

// In-memory databases are per connection, so OpenMemory must keep exactly one
// whatever the file backed writer does.
func TestOpenMemory_StaysOneConnection(t *testing.T) {
	d, err := OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := d.Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("OpenMemory MaxOpenConnections = %d, want 1", got)
	}
}
