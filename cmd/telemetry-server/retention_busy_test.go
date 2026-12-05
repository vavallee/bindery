package main

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

// A sweep that finds the write lock held past busy_timeout must retry rather
// than wait a day for the next tick.
func TestSweepOnceRetriesWhenTheDatabaseIsBusy(t *testing.T) {
	old := snapshotRetryBackoff
	snapshotRetryBackoff = 200 * time.Millisecond
	t.Cleanup(func() { snapshotRetryBackoff = old })

	ctx := context.Background()
	path := t.TempDir() + "/telemetry.db"
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(20)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE installs (install_id TEXT PRIMARY KEY, version TEXT NOT NULL, last_seen DATETIME NOT NULL)`,
		`INSERT INTO installs VALUES ('not-a-uuid', 'dev', CURRENT_TIMESTAMP)`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := createAggregateTables(ctx, db); err != nil {
		t.Fatal(err)
	}

	holder, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if _, err := holder.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() {
		time.Sleep(100 * time.Millisecond)
		_, err := holder.ExecContext(ctx, `ROLLBACK`)
		released <- err
	}()

	s := &server{db: db}
	n, err := s.sweepOnce(ctx)
	if relErr := <-released; relErr != nil {
		t.Fatal(relErr)
	}
	if err != nil {
		t.Fatalf("sweepOnce: %v", err)
	}
	if n != 1 {
		t.Fatalf("rows deleted = %d, want 1", n)
	}
}
