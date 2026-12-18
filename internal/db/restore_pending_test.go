package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func stageWithMeta(t *testing.T, dbPath, backupFile string, stagedAt time.Time) {
	t.Helper()
	stage(t, dbPath, backupFile)
	if err := WritePendingRestoreMeta(dbPath, filepath.Base(backupFile), stagedAt); err != nil {
		t.Fatal(err)
	}
}

// A restore the API staged more than MaxPendingRestoreAge ago is not applied by
// an unrelated restart: the live database stays and the file is parked.
func TestApplyPendingRestore_ExpiredStagingIsRefused(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "weeks-of-work")
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "old-backup")
	stageWithMeta(t, dbPath, good, time.Now().Add(-MaxPendingRestoreAge-time.Hour))

	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "weeks-of-work" {
		t.Errorf("live marker = %q, want weeks-of-work", got)
	}
	if _, err := os.Stat(dbPath + RestoreFailedSuffix); err != nil {
		t.Errorf("the expired file was not moved aside: %v", err)
	}
	if st, _ := StatPendingRestore(dbPath); st != nil {
		t.Errorf("a refused restore is still reported pending: %+v", st)
	}
}

func TestApplyPendingRestore_FreshStagingIsApplied(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live")
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "backup")
	stageWithMeta(t, dbPath, good, time.Now().Add(-MaxPendingRestoreAge+time.Hour))
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "backup" {
		t.Errorf("live marker = %q, want backup", got)
	}
	if _, err := os.Stat(pendingMetaPath(dbPath)); err == nil {
		t.Error("the staging note outlived the restore")
	}
}

// A file an operator staged by hand (the documented rollback) has no note and
// no age limit, whatever its modification time says.
func TestApplyPendingRestore_HandStagedFileDoesNotExpire(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live")
	good := filepath.Join(dir, "bindery_20260101_000000.db")
	migratedDB(t, good, "backup")
	stage(t, dbPath, good)
	old := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(PendingRestorePath(dbPath), old, old); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "backup" {
		t.Errorf("live marker = %q, want backup", got)
	}
}

func TestStatPendingRestore(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	if st, err := StatPendingRestore(dbPath); st != nil || err != nil {
		t.Fatalf("nothing staged: %+v %v", st, err)
	}
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "backup")
	when := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	stageWithMeta(t, dbPath, good, when)

	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil {
		t.Fatalf("StatPendingRestore = %+v, %v", st, err)
	}
	known, _ := KnownSchemaVersion()
	if st.Source != "bindery_20261201_000000.db" || !st.StagedAt.Equal(when) ||
		!st.ExpiresAt.Equal(when.Add(MaxPendingRestoreAge)) || st.SchemaVersion != known || st.Problem != "" {
		t.Errorf("status = %+v", st)
	}

	ok, err := CancelPendingRestore(dbPath)
	if err != nil || !ok {
		t.Fatalf("CancelPendingRestore = %v, %v", ok, err)
	}
	if st, _ := StatPendingRestore(dbPath); st != nil {
		t.Errorf("still pending after cancel: %+v", st)
	}
	if _, err := os.Stat(pendingMetaPath(dbPath)); err == nil {
		t.Error("the note outlived the cancel")
	}
	if ok, err := CancelPendingRestore(dbPath); ok || err != nil {
		t.Errorf("second cancel = %v, %v, want false, nil", ok, err)
	}
}

func TestStatPendingRestore_SaysWhyTheNextStartWillRefuse(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	donor := filepath.Join(dir, "donor.db")
	newerBackup(t, donor)
	stage(t, dbPath, donor)
	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil || st.Problem == "" || st.SchemaVersion != 9999 {
		t.Errorf("status = %+v, %v, want a problem naming schema 9999", st, err)
	}
}
