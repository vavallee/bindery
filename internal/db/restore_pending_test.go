package db

import (
	"bytes"
	"context"
	"log/slog"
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

// setPendingClock makes the pending restore rules read a controllable clock.
func setPendingClock(t *testing.T, now time.Time) *time.Time {
	t.Helper()
	cur := now
	prev := pendingNow
	pendingNow = func() time.Time { return cur }
	t.Cleanup(func() { pendingNow = prev })
	return &cur
}

// A note dated far ahead of the clock cannot have its seven days counted, and
// counting them from "now" on every read never reaches seven days. It is
// refused: the live database stays, the staged file is parked, and the status
// reports why before the restart.
func TestPendingRestore_NoteDatedInTheFutureIsRefused(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "bindery.db")
	migratedDB(t, dbPath, "live")
	good := filepath.Join(dir, "bindery_20261201_000000.db")
	migratedDB(t, good, "old-backup")
	stageWithMeta(t, dbPath, good, time.Now().Add(2*365*24*time.Hour))

	st, err := StatPendingRestore(dbPath)
	if err != nil || st == nil {
		t.Fatalf("StatPendingRestore = %+v, %v", st, err)
	}
	if st.Problem != futureNoteProblem || !st.ExpiresAt.IsZero() {
		t.Errorf("status = %+v, want the future note problem and no expiry", st)
	}
	if err := ApplyPendingRestore(dbPath); err != nil {
		t.Fatal(err)
	}
	if got := markerOf(t, dbPath); got != "live" {
		t.Errorf("live marker = %q, want live (future dated note refused)", got)
	}
	if _, err := os.Stat(dbPath + RestoreFailedSuffix); err != nil {
		t.Errorf("staged file was not kept as %s: %v", RestoreFailedSuffix, err)
	}
}

// The skew limit: a lead of a few minutes is clock noise and is kept as
// written, one past the limit is refused.
func TestPendingRestore_FutureSkewLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ahead   time.Duration
		problem bool
	}{
		{"inside the limit", futureStagedSkew - time.Second, false},
		{"exactly at the limit", futureStagedSkew, false},
		{"past the limit", futureStagedSkew + time.Second, true},
		{"four minutes, literal", 4 * time.Minute, false},
		{"six minutes, literal", 6 * time.Minute, true},
		{"one hour, literal", time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "bindery.db")
			good := filepath.Join(dir, "bindery_20261201_000000.db")
			migratedDB(t, good, "backup")
			now := time.Now()
			setPendingClock(t, now)
			stageWithMeta(t, dbPath, good, now.Add(tc.ahead))
			st, err := StatPendingRestore(dbPath)
			if err != nil || st == nil {
				t.Fatalf("StatPendingRestore = %+v, %v", st, err)
			}
			if (st.Problem != "") != tc.problem {
				t.Errorf("Problem = %q, want a problem: %v", st.Problem, tc.problem)
			}
		})
	}
}

// The seven days are counted from one fixed instant. Crossing the boundary
// with a clock: ExpiresAt does not move between reads, a note inside the
// window applies, and one past it is refused. A note slightly ahead of the
// clock (inside the skew limit) counts from its own time, not from "now".
func TestPendingRestore_ExpiryIsFixedAndCrossesTheBoundary(t *testing.T) {
	t0 := time.Now().Add(time.Minute) // inside the skew limit
	stagedAt := t0

	t.Run("fresh note applies and expired note does not", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "bindery.db")
		migratedDB(t, dbPath, "live")
		good := filepath.Join(dir, "bindery_20261201_000000.db")
		migratedDB(t, good, "old-backup")
		clock := setPendingClock(t, time.Now())
		stageWithMeta(t, dbPath, good, stagedAt)

		first, err := StatPendingRestore(dbPath)
		if err != nil || first == nil || first.Problem != "" {
			t.Fatalf("first status = %+v, %v", first, err)
		}
		if want := stagedAt.UTC().Add(MaxPendingRestoreAge); !first.ExpiresAt.Equal(want) {
			t.Fatalf("ExpiresAt = %v, want %v", first.ExpiresAt, want)
		}

		*clock = stagedAt.Add(MaxPendingRestoreAge - time.Hour)
		inside, _ := StatPendingRestore(dbPath)
		if inside == nil || inside.Problem != "" || !inside.ExpiresAt.Equal(first.ExpiresAt) {
			t.Fatalf("status one hour before expiry = %+v, want no problem and the same ExpiresAt", inside)
		}

		*clock = stagedAt.Add(MaxPendingRestoreAge + time.Hour)
		past, _ := StatPendingRestore(dbPath)
		if past == nil || past.Problem == "" || !past.ExpiresAt.Equal(first.ExpiresAt) {
			t.Fatalf("status one hour after expiry = %+v, want a problem and the same ExpiresAt", past)
		}
		if err := ApplyPendingRestore(dbPath); err != nil {
			t.Fatal(err)
		}
		if got := markerOf(t, dbPath); got != "live" {
			t.Errorf("live marker = %q, want live (expired note refused)", got)
		}
	})

	t.Run("note inside the window applies", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "bindery.db")
		migratedDB(t, dbPath, "live")
		good := filepath.Join(dir, "bindery_20261201_000000.db")
		migratedDB(t, good, "old-backup")
		setPendingClock(t, stagedAt.Add(MaxPendingRestoreAge-time.Hour))
		stageWithMeta(t, dbPath, good, stagedAt)
		if err := ApplyPendingRestore(dbPath); err != nil {
			t.Fatal(err)
		}
		if got := markerOf(t, dbPath); got != "old-backup" {
			t.Errorf("live marker = %q, want old-backup (fresh note applied)", got)
		}
	})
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

// Each way a note is skipped says why in the log, so an operator who finds the
// restore did not behave as expected can tell the size mismatch, the drifted
// time and the future date apart. A status read stays silent.
func TestApplyPendingRestore_SkippedNoteIsLogged(t *testing.T) {
	cases := []struct {
		name  string
		tweak func(t *testing.T, dbPath, good string)
		want  string
	}{
		{"size mismatch", func(t *testing.T, dbPath, good string) {
			stageWithMeta(t, dbPath, good, time.Now())
			f, err := os.OpenFile(PendingRestorePath(dbPath), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.Write([]byte("x"))
			_ = f.Close()
		}, "different size"},
		{"time drift", func(t *testing.T, dbPath, good string) {
			stageWithMeta(t, dbPath, good, time.Now())
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(PendingRestorePath(dbPath), later, later); err != nil {
				t.Fatal(err)
			}
		}, "rounding tolerance"},
		{"future note", func(t *testing.T, dbPath, good string) {
			stageWithMeta(t, dbPath, good, time.Now().Add(24*time.Hour))
		}, "dated in the future"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "bindery.db")
			migratedDB(t, dbPath, "live")
			good := filepath.Join(dir, "bindery_20261201_000000.db")
			migratedDB(t, good, "backup")
			tc.tweak(t, dbPath, good)

			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			if _, err := StatPendingRestore(dbPath); err != nil {
				t.Fatal(err)
			}
			if buf.Len() != 0 {
				t.Errorf("status read logged %q, want silence", buf.String())
			}
			if err := ApplyPendingRestore(dbPath); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(buf.String(), tc.want) {
				t.Errorf("log = %q, want it to contain %q", buf.String(), tc.want)
			}
		})
	}
}

// The rounding tolerance is 2 seconds, inclusive: 2s binds, a nanosecond more
// does not (the note is then treated as describing another file).
func TestPendingRestore_BindingToleranceBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		drift time.Duration
		binds bool
	}{
		{"1.5s", 1500 * time.Millisecond, true},
		{"exactly 2s", 2 * time.Second, true},
		{"2s and 1ns", 2*time.Second + 1, false},
		{"1 minute", time.Minute, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "bindery.db")
			good := filepath.Join(dir, "bindery_20261201_000000.db")
			migratedDB(t, good, "backup")
			base := time.Now().Add(-time.Hour)
			stage(t, dbPath, good)
			if err := os.Chtimes(PendingRestorePath(dbPath), base, base); err != nil {
				t.Fatal(err)
			}
			if err := WritePendingRestoreMeta(dbPath, filepath.Base(good), base); err != nil {
				t.Fatal(err)
			}
			moved := base.Add(tc.drift)
			if err := os.Chtimes(PendingRestorePath(dbPath), moved, moved); err != nil {
				t.Fatal(err)
			}
			st, err := StatPendingRestore(dbPath)
			if err != nil || st == nil {
				t.Fatalf("StatPendingRestore = %+v, %v", st, err)
			}
			if bound := st.Source != ""; bound != tc.binds {
				t.Errorf("bound = %v, want %v", bound, tc.binds)
			}
		})
	}
}

// Exactly seven days old is still inside the window, in the status read and at
// the start; a nanosecond later it is not.
func TestPendingRestore_ExpiryBoundaryIsExclusive(t *testing.T) {
	for _, tc := range []struct {
		name    string
		age     time.Duration
		expired bool
	}{
		{"exactly seven days", MaxPendingRestoreAge, false},
		{"seven days and 1ns", MaxPendingRestoreAge + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			dbPath := filepath.Join(dir, "bindery.db")
			migratedDB(t, dbPath, "live")
			good := filepath.Join(dir, "bindery_20261201_000000.db")
			migratedDB(t, good, "old-backup")
			stagedAt := time.Now()
			setPendingClock(t, stagedAt.Add(tc.age))
			stageWithMeta(t, dbPath, good, stagedAt)
			st, err := StatPendingRestore(dbPath)
			if err != nil || st == nil {
				t.Fatalf("StatPendingRestore = %+v, %v", st, err)
			}
			if (st.Problem != "") != tc.expired {
				t.Errorf("status problem = %q, want expired: %v", st.Problem, tc.expired)
			}
			if err := ApplyPendingRestore(dbPath); err != nil {
				t.Fatal(err)
			}
			want := "old-backup"
			if tc.expired {
				want = "live"
			}
			if got := markerOf(t, dbPath); got != want {
				t.Errorf("live marker = %q, want %q", got, want)
			}
		})
	}
}
