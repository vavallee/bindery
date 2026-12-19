package backup

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/db"
)

// A damaged live database: no backup, no migration, no advice to switch the
// backup off.
func TestPreMigration_DamagedDatabaseIsNotToldToSkipTheBackup(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "b.db")
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	tx, _ := d.Begin()
	for i := 0; i < 30000; i++ {
		if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, "k."+strconv.Itoa(i), "value-value-value-"+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	d.Close()
	before := rewind(t, dbPath)
	damagePage(t, dbPath)

	_, err = hookOpen(t, dbPath, dir)
	if err == nil {
		t.Fatal("expected the start to refuse a damaged database")
	}
	msg := err.Error()
	if strings.Contains(msg, "BINDERY_PRE_MIGRATION_BACKUP") {
		t.Errorf("the error advises switching the backup off: %v", err)
	}
	for _, want := range []string{"damaged", "no migration was attempted"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
	if n := len(preMigrationFiles(t, dir)); n != 0 {
		t.Errorf("%d backups written of a damaged file", n)
	}
	// The migrations did not run: with the check off the version is still where it was.
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if got := schemaVersion(t, raw); got != before {
		t.Errorf("schema version %d after the refused start, want %d", got, before)
	}
}

// The check on the live database also covers a failure that only the backup
// notices: the explanation of a corrupt error never offers the off switch.
func TestPreMigration_CorruptionErrorsNeverOfferTheOffSwitch(t *testing.T) {
	st, _ := storeAt(t)
	for _, text := range []string{"database disk image is malformed (11)", "file is not a database (26)"} {
		err := st.explain(errString(text))
		if strings.Contains(err.Error(), "BINDERY_PRE_MIGRATION_BACKUP") {
			t.Errorf("%q: %v", text, err)
		}
		if !strings.Contains(err.Error(), "damaged") {
			t.Errorf("%q: %v does not say the database may be damaged", text, err)
		}
	}
	if err := st.explain(errString("no space left on device")); !strings.Contains(err.Error(), "BINDERY_PRE_MIGRATION_BACKUP=off") {
		t.Errorf("an ordinary failure keeps its hint: %v", err)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func damagePage(t *testing.T, dbPath string) {
	t.Helper()
	f, err := os.OpenFile(dbPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	junk := make([]byte, 4096)
	for i := range junk {
		junk[i] = byte(i*7 + 3)
	}
	if _, err := f.WriteAt(junk, (st.Size()/4096/2)*4096); err != nil {
		t.Fatal(err)
	}
}

// A covering backup would let the run skip writing a copy, and with it the only
// read of the whole file: the check on the live database has to refuse before
// that. Without checkLive a damaged file with a covering backup migrates.
func TestPreMigration_DamagedDatabaseIsRefusedEvenWhenABackupCovers(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "b.db")
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	tx, _ := d.Begin()
	for i := 0; i < 30000; i++ {
		if _, err := tx.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, "k."+strconv.Itoa(i), "value-value-value-"+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	d.Close()
	from, to := rewind(t, dbPath), 999
	d, err = db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	st := NewStore(d, dbPath, dir)
	if _, err := st.CreatePreMigration(t.Context(), from, to); err != nil {
		t.Fatal(err)
	}
	d.Close()
	damagePage(t, dbPath)
	// Age the damaged files so the backup still looks like the newer one.
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{dbPath, dbPath + "-wal"} {
		if _, err := os.Stat(p); err == nil {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	d2, err := sql.Open("sqlite", db.SQLiteFileURI(dbPath, "mode=ro"))
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	snap, err := NewStore(d2, dbPath, dir).CreatePreMigration(t.Context(), from, to)
	if err == nil {
		t.Fatalf("snap=%+v: a damaged database with a covering backup was let through", snap)
	}
	if !strings.Contains(err.Error(), "damaged") {
		t.Errorf("error %q does not say the database may be damaged", err)
	}
}

type codedErr struct{ code int }

func (e codedErr) Error() string { return "sqlite said no" }
func (e codedErr) Code() int     { return e.code }

func TestLooksDamaged(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{codedErr{11}, true},
		{codedErr{11 | 1<<8}, true}, // extended result code, primary 11
		{codedErr{26}, true},
		{codedErr{13}, false}, // SQLITE_FULL
		{errString("database or disk is full"), false},
		{ErrDamaged, true},
		{errString("SQLITE_CORRUPT: bad page"), true},
	} {
		if got := looksDamaged(tc.err); got != tc.want {
			t.Errorf("looksDamaged(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// On a stubbed macOS SMB volume a file in the backups folder is never opened:
// it does not count as a rollback point and nothing panics (#4515).
func TestPreMigration_UsableRefusesAFPLockFilesystem(t *testing.T) {
	st, bdir := storeAt(t)
	preFile(t, bdir, "bindery_20261215_100000__premigration_from_146_to_147.db")
	files := st.listPreMigration()
	if len(files) != 1 || !st.usable(files[0]) {
		t.Fatalf("setup: %+v", files)
	}
	t.Cleanup(db.StubFilesystemForTest("smbfs", false))
	if st.usable(files[0]) {
		t.Error("a backup on an smbfs volume was opened")
	}
}
