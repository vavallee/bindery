package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// The hook sees a database with several migrations pending, still at its old
// version, and is asked once.
func TestPreMigrationHook_SeesSeveralPendingBeforeTheFirst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindery.db")
	buildSchemaAt(t, path, 142)
	calls, versionAtCall := 0, 0
	var gotFrom, gotTo, gotPending int
	database, err := Open(path, WithPreMigrationBackup(func(_ context.Context, d *sql.DB, from, to, pending int) error {
		calls++
		gotFrom, gotTo, gotPending = from, to, pending
		return d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&versionAtCall)
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	// gotTo is at least from+pending rather than exactly it: a version number
	// claimed by an open pull request can leave a gap below the newest one.
	if calls != 1 || gotFrom != 142 || versionAtCall != 142 || gotPending < 2 || gotTo < 142+gotPending {
		t.Fatalf("calls=%d from=%d to=%d pending=%d versionAtCall=%d", calls, gotFrom, gotTo, gotPending, versionAtCall)
	}
}

func TestPreMigrationHook_ErrorStopsBeforeAnyMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bindery.db")
	buildSchemaAt(t, path, 142)
	_, err := Open(path, WithPreMigrationBackup(func(context.Context, *sql.DB, int, int, int) error {
		return errors.New("disk full")
	}))
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	var v int
	raw, _ := sql.Open("sqlite", path)
	defer raw.Close()
	if err := raw.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil || v != 142 {
		t.Fatalf("version %d err %v, want 142", v, err)
	}
}

func TestOpenLog_WarningSaysOffOnlyWhenSwitchedOff(t *testing.T) {
	for _, off := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "bindery.db")
		buildSchemaAt(t, path, 142)
		opts := []Option{}
		if off {
			opts = append(opts, WithoutPreMigrationBackup())
		}
		buf := captureLog(t)
		database, err := Open(path, opts...)
		if err != nil {
			t.Fatal(err)
		}
		database.Close()
		got := strings.Contains(buf.String(), "BINDERY_PRE_MIGRATION_BACKUP=off")
		if got != off {
			t.Errorf("off=%v: warning names the switch = %v:\n%s", off, got, buf.String())
		}
	}
}
