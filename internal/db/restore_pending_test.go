package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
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

// A note left by an earlier staging (the file was removed by hand, a crash came
// between the swap and the note's removal) must not expire a file the operator
// stages by hand afterwards.
func TestApplyPendingRestore_StaleNoteDoesNotExpireAHandStagedFile(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live")
	first := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, first, "api-staged")
	stageWithMeta(t, dbPath, first, time.Now().Add(-8*24*time.Hour))
	if err := os.Remove(PendingRestorePath(dbPath)); err != nil { // removed by hand
		t.Fatal(err)
	}
	second := filepath.Join(dir, "rollback.db")
	migratedDB(t, second, "hand-staged")
	stage(t, dbPath, second)

	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "hand-staged" {
		t.Errorf("live marker = %q, want hand-staged", got)
	}
	if _, err := os.Stat(pendingMetaPath(dbPath)); err == nil {
		t.Error("the stale note survived")
	}
}

func TestApplyPendingRestore_NoteWithoutAStagedFileIsRemoved(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	if err := WritePendingRestoreMeta(dbPath, "x.db", time.Now()); err == nil {
		t.Log("note written without a staged file")
	}
	if err := os.WriteFile(pendingMetaPath(dbPath), []byte(`{"source":"x.db","stagedAt":"2020-01-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pendingMetaPath(dbPath)); err == nil {
		t.Error("a note with no staged file outlived the start")
	}
}

// On a stubbed macOS SMB or AFP volume the helpers that open a backup file must
// refuse before SQLite is asked to lock it (#4515, #4521).
func TestBackupFileHelpers_RefuseAFPLockFilesystem(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "backup")
	t.Cleanup(StubFilesystemForTest("smbfs", false))

	if _, err := CheckBackupFile(context.Background(), good); err == nil || !strings.Contains(err.Error(), "smbfs") {
		t.Errorf("CheckBackupFile err = %v, want the smbfs refusal", err)
	}
	if _, err := SchemaVersionOf(context.Background(), good); err == nil || !strings.Contains(err.Error(), "smbfs") {
		t.Errorf("SchemaVersionOf err = %v, want the smbfs refusal", err)
	}
	if _, err := CheckRestorable(context.Background(), good); err == nil {
		t.Error("CheckRestorable accepted a file on an smbfs volume")
	}
	dbPath := filepath.Join(dir, "bindery.db")
	stage(t, dbPath, good)
	if st, err := StatPendingRestore(dbPath); err != nil || st == nil || st.Problem == "" {
		t.Errorf("StatPendingRestore = %+v, %v, want a pending restore with a problem", st, err)
	}
}

// A note dated in the future (clock skew) must not push the expiry out with
// it: StagedAt is clamped to now, so the restore still expires on schedule.
func TestStatPendingRestore_FutureStagedAtIsClamped(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "backup")
	before := time.Now()
	stageWithMeta(t, dbPath, good, before.Add(2*365*24*time.Hour))

	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil {
		t.Fatalf("StatPendingRestore = %+v, %v", st, err)
	}
	if st.StagedAt.After(time.Now()) {
		t.Errorf("StagedAt = %v, want clamped to now", st.StagedAt)
	}
	if want := before.Add(MaxPendingRestoreAge); st.ExpiresAt.After(want.Add(time.Minute)) {
		t.Errorf("ExpiresAt = %v, want about %v", st.ExpiresAt, want)
	}
	if st.Problem != "" {
		t.Errorf("Problem = %q, want empty for a fresh staging", st.Problem)
	}
}

// On NFS/SMB the staged file's modification time is rounded, so the note's
// exact binding misses. A size match with a near-equal modification time is
// the same file: the expiry falls back to the file's own modification time
// instead of the note being ignored (which meant no expiry at all).
func TestApplyPendingRestore_RoundedBindingFallsBackToFileModTime(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live")
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "old-backup")
	old := time.Now().Add(-MaxPendingRestoreAge - time.Hour)
	stage(t, dbPath, good)
	if err := os.Chtimes(PendingRestorePath(dbPath), old, old); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingRestoreMeta(dbPath, filepath.Base(good), old); err != nil {
		t.Fatal(err)
	}
	// Simulate rounding: same size, modification time off by a second.
	rounded := old.Add(time.Second)
	if err := os.Chtimes(PendingRestorePath(dbPath), rounded, rounded); err != nil {
		t.Fatal(err)
	}

	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil {
		t.Fatalf("StatPendingRestore = %+v, %v", st, err)
	}
	if st.ExpiresAt.IsZero() || st.Problem == "" {
		t.Errorf("status = %+v, want an expiry in the past with a problem", st)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "live" {
		t.Errorf("live marker = %q, want live (expired staging refused)", got)
	}
}

// Rounding can move the modification time either way: a file whose timestamp
// landed a second before the note's binding is still the same file, and the
// expiry falls back to that earlier modification time.
func TestStatPendingRestore_RoundedDownBindingStillBinds(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "backup")
	old := time.Now().Add(-MaxPendingRestoreAge - time.Hour)
	stage(t, dbPath, good)
	if err := os.Chtimes(PendingRestorePath(dbPath), old, old); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingRestoreMeta(dbPath, filepath.Base(good), old); err != nil {
		t.Fatal(err)
	}
	rounded := old.Add(-time.Second)
	if err := os.Chtimes(PendingRestorePath(dbPath), rounded, rounded); err != nil {
		t.Fatal(err)
	}

	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil {
		t.Fatalf("StatPendingRestore = %+v, %v", st, err)
	}
	if st.Source != filepath.Base(good) {
		t.Errorf("Source = %q, want the note to still bind", st.Source)
	}
	if want := rounded.Add(MaxPendingRestoreAge); !st.ExpiresAt.Equal(want) {
		t.Errorf("ExpiresAt = %v, want %v (file modification time + max age)", st.ExpiresAt, want)
	}
	if st.Problem == "" {
		t.Errorf("status = %+v, want a problem for the expired staging", st)
	}
}

// A note whose binding is off by more than the rounding tolerance describes a
// different file (a stale note left behind by an earlier staging), so it is
// ignored and the staged file is treated as hand-staged: no expiry.
func TestStatPendingRestore_StaleNoteBeyondToleranceIsIgnored(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "backup")
	old := time.Now().Add(-MaxPendingRestoreAge - time.Hour)
	stage(t, dbPath, good)
	if err := os.Chtimes(PendingRestorePath(dbPath), old, old); err != nil {
		t.Fatal(err)
	}
	if err := WritePendingRestoreMeta(dbPath, filepath.Base(good), old); err != nil {
		t.Fatal(err)
	}
	// Same size, but staged well after the note was written.
	later := old.Add(time.Hour)
	if err := os.Chtimes(PendingRestorePath(dbPath), later, later); err != nil {
		t.Fatal(err)
	}

	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil {
		t.Fatalf("StatPendingRestore = %+v, %v", st, err)
	}
	if st.Source != "" || !st.ExpiresAt.IsZero() {
		t.Errorf("status = %+v, want the stale note ignored (hand-staged, no expiry)", st)
	}
}
