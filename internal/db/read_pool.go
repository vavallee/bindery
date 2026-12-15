package db

import (
	"context"
	"database/sql"
	"fmt"
)

// ReadPoolSize is how many connections OpenReadPool keeps. Each one carries
// its own page cache (readPoolDSN), so this times the cache size is what the
// pool can hold on top of the writer's cache.
const ReadPoolSize = 4

// readPoolDSN is the query string for a read pool connection.
//
//   - mode=ro opens the file read only. A statement that tries to write fails
//     with SQLITE_READONLY instead of taking the write lock, so a write routed
//     here by mistake breaks loudly rather than racing the writer.
//   - query_only(1) says the same at the pragma level, as a second guard.
//   - foreign_keys(1) cannot matter on a connection that never writes. It is
//     set anyway so that every connection Bindery opens on the live database
//     enforces foreign keys, which a test can then assert over the whole pool
//     without reasoning about which connection does what (#2147).
//   - busy_timeout(5000) matches the writer. A WAL reader only waits on a lock
//     during recovery or while a checkpoint resets the log.
//   - cache_size(-4000) is 4 MB per connection, 16 MB for the pool: the read
//     pool costs what the writer's single cache does (connectionPragmaDSN).
//   - temp_store(2) keeps ORDER BY and GROUP BY spills in memory, as on the
//     writer.
const readPoolDSN = "mode=ro" +
	"&_pragma=query_only(1)" +
	"&_pragma=foreign_keys(1)" +
	"&_pragma=busy_timeout(5000)" +
	"&_pragma=temp_store(2)" +
	"&_pragma=cache_size(-4000)"

// OpenReadPool opens a pool of read only connections on a database that Open
// has already opened and migrated (#2147).
//
// The writer Open returns stays pinned to one connection, and every write
// still goes through it, so writes are serialised exactly as they always were.
// That is deliberate. With writers pooled, a deferred transaction that reads
// and then writes could lose the race to another writer and fail with
// SQLITE_BUSY_SNAPSHOT, which busy_timeout does not retry; read-then-write
// sequences outside a transaction could interleave with other writers; and
// the PRAGMA foreign_keys toggles in applyMigration could land on a different
// connection from the migration body. None of that changes here.
//
// What the pool is for: a read that a caller explicitly builds on it (a
// repository constructed with the pool, see api.QueueHandler.WithReadPool)
// does not queue behind a write transaction or a slow list query on the
// writer's one connection. In WAL mode a reader sees the last committed state,
// never blocks the writer, and is never blocked by it.
//
// It refuses a database whose migrations have not all been applied, so it
// cannot be opened ahead of Open and see a half migrated schema, and it
// refuses in-memory and file: URI paths, which cannot be reopened as the same
// database. Tests on OpenMemory simply attach no read pool, and callers fall
// back to the writer.
func OpenReadPool(dbPath string) (*sql.DB, error) {
	if !IsReopenablePath(dbPath) {
		return nil, fmt.Errorf("read pool needs a database file path, got %q", dbPath)
	}
	pool, err := sql.Open("sqlite", SQLiteFileURI(dbPath, readPoolDSN))
	if err != nil {
		return nil, fmt.Errorf("open read pool %q: %w", dbPath, err)
	}
	pool.SetMaxOpenConns(ReadPoolSize)
	pool.SetMaxIdleConns(ReadPoolSize)
	if err := checkFullyMigrated(pool); err != nil {
		_ = pool.Close()
		return nil, annotateCantOpen(dbPath, err)
	}
	return pool, nil
}

// checkFullyMigrated reports an error unless the newest embedded migration is
// recorded in schema_migrations.
func checkFullyMigrated(d *sql.DB) error {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	want := 0
	for _, e := range entries {
		v, err := migrationVersion(e.Name())
		if err != nil {
			return err
		}
		want = max(want, v)
	}
	var got sql.NullInt64
	if err := d.QueryRowContext(context.Background(), "SELECT MAX(version) FROM schema_migrations").Scan(&got); err != nil {
		return fmt.Errorf("read pool: check migrations: %w", err)
	}
	if !got.Valid || got.Int64 < int64(want) {
		return fmt.Errorf("read pool: database is at migration %d of %d; open it with Open first", got.Int64, want)
	}
	return nil
}
