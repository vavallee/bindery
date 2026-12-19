package backup

import (
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
)

// hookOpen opens path with the pre migration backup wired in, as main does.
func hookOpen(t *testing.T, dbPath, dataDir string) (*sql.DB, error) {
	t.Helper()
	return db.Open(dbPath, db.WithPreMigrationBackup(PreMigrationHook(dbPath, dataDir)))
}

// rewind makes a fully migrated database look like one from before migration
// 147, which is idempotent once its two tables are dropped, so it and every
// later migration are pending again. It returns the schema version the database
// is left at.
func rewind(t *testing.T, dbPath string) int {
	t.Helper()
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{`DROP TABLE request_auto_approvals`, `DELETE FROM schema_migrations WHERE version >= 147`,
		`INSERT INTO settings (key, value) VALUES ('marker', 'kept') ON CONFLICT(key) DO UPDATE SET value = 'kept'`} {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return schemaVersion(t, d)
}

func schemaVersion(t *testing.T, d *sql.DB) int {
	t.Helper()
	var v int
	if err := d.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func preMigrationFiles(t *testing.T, dataDir string) []string {
	t.Helper()
	matches, _ := filepath.Glob(filepath.Join(dataDir, "backups", "*"+preMigrationMarker+"*.db"))
	return matches
}

func TestPreMigration_NewDatabaseTakesNoBackup(t *testing.T) {
	dir := t.TempDir()
	d, err := hookOpen(t, filepath.Join(dir, "b.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := os.Stat(filepath.Join(dir, "backups")); err == nil {
		t.Fatal("a new database created a backup directory")
	}
}

func TestPreMigration_NothingPendingTakesNoBackup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	for range 2 {
		d, err := hookOpen(t, p, dir)
		if err != nil {
			t.Fatal(err)
		}
		d.Close()
	}
	if got := preMigrationFiles(t, dir); len(got) != 0 {
		t.Fatalf("restart with nothing pending wrote %v", got)
	}
}

func TestPreMigration_PendingWritesRestorableBackupNamedWithVersion(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	from := rewind(t, p)

	d, err := hookOpen(t, p, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if schemaVersion(t, d) <= from {
		t.Fatal("migrations did not run")
	}
	files := preMigrationFiles(t, dir)
	if len(files) != 1 {
		t.Fatalf("want one pre migration backup, got %v", files)
	}
	name := filepath.Base(files[0])
	if !preMigrationNameRe.MatchString(name) || !strings.Contains(name, "from_"+strconv.Itoa(from)+"_to_") {
		t.Fatalf("name %q does not record from version %d", name, from)
	}
	if fi, _ := os.Stat(files[0]); fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %v, want 0600", fi.Mode().Perm())
	}

	// Restore it the way the Settings flow does: stage it, then Open applies it.
	d.Close()
	staged := db.PendingRestorePath(p)
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, data, 0o600); err != nil {
		t.Fatal(err)
	}
	restored, err := db.Open(p) // no hook: only the restore is under test
	if err != nil {
		t.Fatalf("open after restore: %v", err)
	}
	defer restored.Close()
	// The restored file was at `from`; Open then migrates it forward again.
	var v string
	if err := restored.QueryRow(`SELECT value FROM settings WHERE key = 'marker'`).Scan(&v); err != nil || v != "kept" {
		t.Fatalf("restored database lost its data: %q %v", v, err)
	}
}

func TestPreMigration_FailureLeavesVersionUnchanged(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	from := rewind(t, p)
	if err := os.WriteFile(filepath.Join(dir, "backups"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := hookOpen(t, p, dir)
	if err == nil {
		d.Close()
		t.Fatal("Open succeeded without a backup")
	}
	for _, want := range []string{"back up before migrating", "BINDERY_PRE_MIGRATION_BACKUP=off", "is not writable", "no migration was applied"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error lacks %q: %v", want, err)
		}
	}
	raw, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if got := schemaVersion(t, raw); got != from {
		t.Fatalf("schema version %d after failed backup, want %d", got, from)
	}
}

func TestPreMigration_OffRunsMigrationsWithoutBackup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	from := rewind(t, p)
	d, err := db.Open(p) // no hook is what BINDERY_PRE_MIGRATION_BACKUP=off gives
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if schemaVersion(t, d) <= from {
		t.Fatal("migrations did not run")
	}
	if got := preMigrationFiles(t, dir); len(got) != 0 {
		t.Fatalf("backup written while off: %v", got)
	}
}

func TestPreMigration_RetentionKeepsThreeAndTouchesOnlyItsOwn(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	d, err := db.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	bdir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		t.Fatal(err)
	}
	others := []string{
		"bindery_20200101_000000.db",
		"bindery_20200101_000000_mylabel.db",
		"bindery_20200101_000000__scheduled.db",
		"bindery_20200101_000000__scheduled.db.tmp",
	}
	old := []string{
		"bindery_20200101_000001__premigration_from_100_to_101.db",
		"bindery_20200102_000001__premigration_from_101_to_102.db",
		"bindery_20200103_000001__premigration_from_102_to_103.db",
		"bindery_20200104_000001__premigration_from_103_to_104.db",
	}
	for _, n := range others {
		if err := os.WriteFile(filepath.Join(bdir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range old {
		preFile(t, bdir, n)
	}
	snap, err := NewStore(d, p, dir).CreatePreMigration(t.Context(), 146, 147)
	if err != nil {
		t.Fatal(err)
	}
	left := preMigrationFiles(t, dir)
	if len(left) != PreMigrationKeep {
		t.Fatalf("kept %d, want %d: %v", len(left), PreMigrationKeep, left)
	}
	for _, gone := range old[:2] {
		if _, err := os.Stat(filepath.Join(bdir, gone)); err == nil {
			t.Errorf("%s should have been pruned", gone)
		}
	}
	if _, err := os.Stat(snap.Path); err != nil {
		t.Errorf("fresh backup pruned: %v", err)
	}
	for _, n := range others {
		if _, err := os.Stat(filepath.Join(bdir, n)); err != nil {
			t.Errorf("%s was touched by pre migration retention", n)
		}
	}
}

// The scheduled rotation must not count or delete pre migration backups, and a
// pre migration backup must not be taken for a scheduled one.
func TestPreMigration_ScheduledRetentionLeavesThemAlone(t *testing.T) {
	name := "bindery_20200101_000001__premigration_from_100_to_101.db"
	if scheduledNameRe.MatchString(name) {
		t.Fatal("a pre migration backup matches the scheduled pattern")
	}
	if !regexp.MustCompile(`^bindery_[A-Za-z0-9_-]+\.db$`).MatchString(name) {
		t.Fatal("name is outside the shape the backup list and restore accept")
	}
}

func preFile(t *testing.T, bdir, name string) {
	t.Helper()
	if err := os.MkdirAll(bdir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A real database holding schema_migrations, which is what a usable
	// rollback point has to be.
	d, err := sql.Open("sqlite", filepath.Join(bdir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, q := range []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at DATETIME)`,
		`INSERT INTO schema_migrations (version) VALUES (1)`,
		`CREATE TABLE padding (a BLOB)`,
		`INSERT INTO padding VALUES (randomblob(8000))`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func storeAt(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "b.db")
	d, err := db.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return NewStore(d, p, dir), filepath.Join(dir, "backups")
}

// D1: three files dated in the future (the clock was reset) must not evict the
// backup just written.
func TestPreMigration_PruneNeverRemovesTheFileJustWritten(t *testing.T) {
	st, bdir := storeAt(t)
	for _, n := range []string{
		"bindery_20990101_000000__premigration_from_300_to_301.db",
		"bindery_20990102_000000__premigration_from_301_to_302.db",
		"bindery_20990103_000000__premigration_from_302_to_303.db",
	} {
		preFile(t, bdir, n)
	}
	snap, err := st.CreatePreMigration(t.Context(), 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(snap.Path); err != nil {
		t.Fatalf("the backup just written was pruned: %v", err)
	}
	if got := len(st.listPreMigration()); got != PreMigrationKeep {
		t.Fatalf("%d kept, want %d", got, PreMigrationKeep)
	}
}

// D2: restarts that wrote nothing to the database (the first migration failed
// and rolled back) must not write more copies or push the original rollback
// point out. Restarts after writes are in premigration_integrity_test.go.
func TestPreMigration_RestartsAfterPartialApplyKeepTheFirstBackup(t *testing.T) {
	st, bdir := storeAt(t)
	preFile(t, bdir, "bindery_20261215_100000__premigration_from_146_to_149.db")
	for range 5 { // 147 and 148 applied, 149 fails, the pod restarts
		snap, err := st.CreatePreMigration(t.Context(), 148, 149)
		if err != nil || !snap.Skipped {
			t.Fatalf("snap=%+v err=%v, want skipped", snap, err)
		}
	}
	files := st.listPreMigration()
	if len(files) != 1 || files[0].from != 146 {
		t.Fatalf("files %+v, want only the from 146 backup", files)
	}
}

// A later release is a new run: an old file below it must not stop its backup.
func TestPreMigration_LaterUpgradeIsStillBackedUp(t *testing.T) {
	st, bdir := storeAt(t)
	preFile(t, bdir, "bindery_20261215_100000__premigration_from_146_to_149.db")
	snap, err := st.CreatePreMigration(t.Context(), 149, 150)
	if err != nil || snap.Skipped {
		t.Fatalf("snap=%+v err=%v, want a new backup", snap, err)
	}
	if len(st.listPreMigration()) != 2 {
		t.Fatalf("files %+v", st.listPreMigration())
	}
}

func TestPreMigration_RemovesOnlyItsOwnStaleTemp(t *testing.T) {
	st, bdir := storeAt(t)
	mine := "bindery_20200101_000000__premigration_from_1_to_2.db.tmp"
	other := "bindery_20200101_000000__scheduled.db.tmp"
	preFile(t, bdir, mine)
	preFile(t, bdir, other)
	if _, err := st.CreatePreMigration(t.Context(), 5, 6); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bdir, mine)); err == nil {
		t.Error("stale pre migration temp file left")
	}
	if _, err := os.Stat(filepath.Join(bdir, other)); err != nil {
		t.Error("another kind of temp file was removed")
	}
}

// D3: a directory that cannot be written is named as such, before SQLite's
// generic "unable to open database file".
func TestPreMigration_NamesTheUnwritableFolder(t *testing.T) {
	st, bdir := storeAt(t)
	preFile(t, bdir, "bindery_20200101_000000__premigration_from_1_to_2.db")
	if err := os.Chmod(bdir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bdir, 0o700) })
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	_, err := st.CreatePreMigration(t.Context(), 5, 6)
	if err == nil || !strings.Contains(err.Error(), "is not writable") || !strings.Contains(err.Error(), "BINDERY_PRE_MIGRATION_BACKUP=off") {
		t.Fatalf("error %v", err)
	}
}

func setAge(t *testing.T, bdir, name string, age time.Duration) {
	t.Helper()
	when := time.Now().Add(-age)
	if err := os.Chtimes(filepath.Join(bdir, name), when, when); err != nil {
		t.Fatal(err)
	}
}

// 1: only a file from the same attempt, written in the last day, covers.
func TestPreMigration_OnlyARecentFileCovers(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		skip bool
	}{{time.Hour, true}, {23 * time.Hour, true}, {25 * time.Hour, false}, {30 * 24 * time.Hour, false}} {
		st, bdir := storeAt(t)
		name := "bindery_20261215_100000__premigration_from_146_to_147.db"
		preFile(t, bdir, name)
		setAge(t, bdir, name, tc.age)
		// The live database was last written before the backup, whatever its age.
		old := time.Now().Add(-60 * 24 * time.Hour)
		for _, p := range []string{st.dbPath, st.dbPath + "-wal"} {
			if _, err := os.Stat(p); err == nil {
				if err := os.Chtimes(p, old, old); err != nil {
					t.Fatal(err)
				}
			}
		}
		snap, err := st.CreatePreMigration(t.Context(), 146, 147)
		if err != nil {
			t.Fatal(err)
		}
		if snap.Skipped != tc.skip {
			t.Errorf("file %v old: skipped=%v, want %v", tc.age, snap.Skipped, tc.skip)
		}
	}
}

// 2 and 3: a file that is not a database, or whose numbers are not versions,
// covers nothing, and is not counted among the backups kept.
func TestPreMigration_InvalidFilesDoNotCover(t *testing.T) {
	cases := map[string][]byte{
		"empty":      {},
		"truncated":  []byte("SQLite form"),
		"not sqlite": []byte("this is definitely not a database file"),
	}
	for label, content := range cases {
		st, bdir := storeAt(t)
		name := "bindery_20261215_100000__premigration_from_100_to_105.db"
		if err := os.MkdirAll(bdir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bdir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
		snap, err := st.CreatePreMigration(t.Context(), 104, 105)
		if err != nil || snap.Skipped {
			t.Fatalf("%s: snap=%+v err=%v, want a new backup", label, snap, err)
		}
		if _, err := os.Stat(filepath.Join(bdir, name)); err != nil {
			t.Errorf("%s: the invalid file was deleted", label)
		}
	}
}

func TestPreMigration_InvalidFilesAreNotCountedAsKept(t *testing.T) {
	st, bdir := storeAt(t)
	for i, n := range []string{
		"bindery_20200101_000001__premigration_from_100_to_101.db",
		"bindery_20200102_000001__premigration_from_101_to_102.db",
	} {
		preFile(t, bdir, n)
		_ = i
	}
	junk := "bindery_20200103_000001__premigration_from_102_to_103.db"
	if err := os.WriteFile(filepath.Join(bdir, junk), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreatePreMigration(t.Context(), 146, 147); err != nil {
		t.Fatal(err)
	}
	// Two valid old files and the new one are all three kept: the empty file
	// does not take a place.
	if _, err := os.Stat(filepath.Join(bdir, "bindery_20200101_000001__premigration_from_100_to_101.db")); err != nil {
		t.Error("an invalid file took a kept slot and evicted a real backup")
	}
}

func TestPreMigration_HugeVersionNumbersAreIgnored(t *testing.T) {
	st, bdir := storeAt(t)
	preFile(t, bdir, "bindery_20261215_100000__premigration_from_1_to_99999999999999999999999.db")
	if got := st.listPreMigration(); len(got) != 0 {
		t.Fatalf("listed %+v", got)
	}
	snap, err := st.CreatePreMigration(t.Context(), 146, 99999)
	if err != nil || snap.Skipped {
		t.Fatalf("snap=%+v err=%v", snap, err)
	}
}

// 5: the file kept is chosen by schema version, not by date. The newest dated
// file has the lowest version and goes; the oldest dated one has a higher
// version and stays.
func TestPreMigration_RankedBySchemaVersionNotDate(t *testing.T) {
	st, bdir := storeAt(t)
	lowButNewest := "bindery_20990101_000000__premigration_from_100_to_101.db"
	highButOldest := "bindery_20200101_000000__premigration_from_103_to_104.db"
	for _, n := range []string{
		lowButNewest,
		"bindery_20210101_000000__premigration_from_101_to_102.db",
		"bindery_20220101_000000__premigration_from_102_to_103.db",
		highButOldest,
	} {
		preFile(t, bdir, n)
	}
	if _, err := st.CreatePreMigration(t.Context(), 146, 147); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bdir, highButOldest)); err != nil {
		t.Error("the higher version file was removed because it is older")
	}
	if _, err := os.Stat(filepath.Join(bdir, lowButNewest)); err == nil {
		t.Error("the lowest version file survived because it is newer")
	}
}

// 6: a folder that cannot be written does not stop a start that needs no write.
func TestPreMigration_UnwritableFolderIsFineWhenCovered(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	st, bdir := storeAt(t)
	preFile(t, bdir, "bindery_20261215_100000__premigration_from_146_to_149.db")
	if err := os.Chmod(bdir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bdir, 0o700) })
	snap, err := st.CreatePreMigration(t.Context(), 148, 149)
	if err != nil || !snap.Skipped {
		t.Fatalf("snap=%+v err=%v, want skipped without error", snap, err)
	}
}

// 7: a probe file left by a crash is removed, and nothing else with a dot.
func TestPreMigration_RemovesStaleProbe(t *testing.T) {
	st, bdir := storeAt(t)
	probe := probePrefix + "12345"
	keep := ".some-other-dotfile"
	preFile(t, bdir, probe)
	preFile(t, bdir, keep)
	if _, err := st.CreatePreMigration(t.Context(), 5, 6); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(bdir, probe)); err == nil {
		t.Error("stale probe left")
	}
	if _, err := os.Stat(filepath.Join(bdir, keep)); err != nil {
		t.Error("an unrelated file was removed")
	}
}
