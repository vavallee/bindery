package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

func writeSized(t *testing.T, dir, name string, n int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, make([]byte, n), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func sizeRow(t *testing.T, d *sql.DB, path string) (size int64, known int) {
	t.Helper()
	if err := d.QueryRow(`SELECT size_bytes, size_known FROM book_files WHERE path = ?`, path).Scan(&size, &known); err != nil {
		t.Fatalf("row %s: %v", path, err)
	}
	return
}

func insertUnknown(t *testing.T, d *sql.DB, bookID int64, path string) {
	t.Helper()
	if _, err := d.Exec(`INSERT INTO book_files (book_id, format, path, size_bytes, created_at) VALUES (?, 'ebook', ?, 0, datetime('now'))`, bookID, path); err != nil {
		t.Fatal(err)
	}
}

// Writer: BookFileRepo.Track (reached by AddBookFile, importer, scan, ABS,
// Calibre, folder import, upgrade) records the real size at insert.
func TestTrackRecordsSize(t *testing.T) {
	d, _, book := openTestDB(t)
	p := writeSized(t, t.TempDir(), "a.epub", 1234)
	if _, err := NewBookFileRepo(d).Track(context.Background(), book.ID, models.MediaTypeEbook, p); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, p); s != 1234 || k != 1 {
		t.Fatalf("size=%d known=%d, want 1234/1", s, k)
	}
}

// A file that cannot be read yet is tracked as unknown, not as a known 0.
func TestTrackMissingFileIsUnknown(t *testing.T) {
	d, _, book := openTestDB(t)
	p := filepath.Join(t.TempDir(), "gone.epub")
	if err := NewBookFileRepo(d).Add(context.Background(), book.ID, models.MediaTypeEbook, p); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, p); s != 0 || k != 0 {
		t.Fatalf("size=%d known=%d, want 0/0", s, k)
	}
}

// Track again after the file changed in place (upgrade overwrite, rescan)
// refreshes the stored size.
func TestTrackAlreadyTrackedRefreshesSize(t *testing.T) {
	d, _, book := openTestDB(t)
	ctx := context.Background()
	p := writeSized(t, t.TempDir(), "a.epub", 10)
	r := NewBookFileRepo(d)
	if err := r.Add(ctx, book.ID, models.MediaTypeEbook, p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, 99), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := r.Track(ctx, book.ID, models.MediaTypeEbook, p)
	if err != nil || res.Outcome != TrackAlreadyTracked {
		t.Fatalf("res=%v err=%v", res, err)
	}
	if s, k := sizeRow(t, d, p); s != 99 || k != 1 {
		t.Fatalf("size=%d known=%d, want 99/1", s, k)
	}
}

// Writer: MoveToBook (Fix match) insert branch and re-point branch.
func TestMoveToBookRecordsSize(t *testing.T) {
	d, author, book := openTestDB(t)
	ctx := context.Background()
	other := &models.Book{ForeignID: "OL2W", AuthorID: author.ID, Title: "Other", SortTitle: "Other", Monitored: true}
	if err := NewBookRepo(d).Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	r := NewBookFileRepo(d)
	dir := t.TempDir()
	fresh := writeSized(t, dir, "new.epub", 77)
	if _, err := r.MoveToBook(ctx, book.ID, models.MediaTypeEbook, fresh); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, fresh); s != 77 || k != 1 {
		t.Fatalf("insert branch size=%d known=%d", s, k)
	}
	held := writeSized(t, dir, "held.epub", 55)
	insertUnknown(t, d, book.ID, held)
	if _, err := r.MoveToBook(ctx, other.ID, models.MediaTypeEbook, held); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, held); s != 55 || k != 1 {
		t.Fatalf("update branch size=%d known=%d", s, k)
	}
}

// Writer: UpdatePath (reorganize rename/move).
func TestUpdatePathRecordsSize(t *testing.T) {
	d, _, book := openTestDB(t)
	ctx := context.Background()
	dir := t.TempDir()
	old := filepath.Join(dir, "old.epub")
	r := NewBookFileRepo(d)
	if err := r.Add(ctx, book.ID, models.MediaTypeEbook, old); err != nil { // missing: unknown
		t.Fatal(err)
	}
	moved := writeSized(t, dir, "moved.epub", 321)
	var id int64
	if err := d.QueryRow(`SELECT id FROM book_files WHERE path = ?`, old).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := r.UpdatePath(ctx, id, moved); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, moved); s != 321 || k != 1 {
		t.Fatalf("size=%d known=%d", s, k)
	}
}

// Writer: orphan reclaim inside Track.
func TestTrackReclaimedOrphanRecordsSize(t *testing.T) {
	d, _, book := openTestDB(t)
	p := writeSized(t, t.TempDir(), "o.epub", 42)
	if _, err := d.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		t.Fatal(err)
	}
	insertUnknown(t, d, 999999, p)
	_, _ = d.Exec(`PRAGMA foreign_keys=ON`)
	res, err := NewBookFileRepo(d).Track(context.Background(), book.ID, models.MediaTypeEbook, p)
	if err != nil || res.Outcome != TrackReclaimedOrphan {
		t.Fatalf("res=%v err=%v", res, err)
	}
	if s, k := sizeRow(t, d, p); s != 42 || k != 1 {
		t.Fatalf("size=%d known=%d", s, k)
	}
}

func TestDiskSizeFolderSumsFiles(t *testing.T) {
	dir := t.TempDir()
	writeSized(t, dir, "01.mp3", 100)
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o750); err != nil {
		t.Fatal(err)
	}
	writeSized(t, filepath.Join(dir, "sub"), "02.mp3", 50)
	if s, ok := DiskSize(dir); !ok || s != 150 {
		t.Fatalf("size=%d ok=%v", s, ok)
	}
	if _, ok := DiskSize(filepath.Join(dir, "nope")); ok {
		t.Fatal("missing path must be unknown")
	}
}

func TestBackfillSizes(t *testing.T) {
	d, _, book := openTestDB(t)
	ctx := context.Background()
	dir := t.TempDir()
	good := writeSized(t, dir, "good.epub", 500)
	empty := writeSized(t, dir, "empty.epub", 0)
	missing := filepath.Join(dir, "missing.epub")
	for _, p := range []string{good, empty, missing} {
		insertUnknown(t, d, book.ID, p)
	}
	r := NewBookFileRepo(d)
	res, err := r.BackfillSizes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Examined != 3 || res.Updated != 2 || res.Skipped != 1 {
		t.Fatalf("res=%+v", res)
	}
	if s, k := sizeRow(t, d, good); s != 500 || k != 1 {
		t.Fatalf("good %d/%d", s, k)
	}
	if s, k := sizeRow(t, d, empty); s != 0 || k != 1 {
		t.Fatalf("empty file must be a known 0: %d/%d", s, k)
	}
	if s, k := sizeRow(t, d, missing); s != 0 || k != 0 {
		t.Fatalf("missing file must stay unknown: %d/%d", s, k)
	}

	// Second pass only revisits the missing file: the empty one is done.
	res, err = r.BackfillSizes(ctx)
	if err != nil || res.Examined != 1 || res.Updated != 0 {
		t.Fatalf("second pass res=%+v err=%v", res, err)
	}
	// Once the file appears, the next pass picks it up.
	if err := os.WriteFile(missing, make([]byte, 8), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.BackfillSizes(ctx); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, missing); s != 8 || k != 1 {
		t.Fatalf("late file %d/%d", s, k)
	}
	tot, err := r.TotalSizes(ctx)
	if err != nil || tot.TotalBytes != 508 || tot.KnownFiles != 3 || tot.UnknownFiles != 0 {
		t.Fatalf("totals=%+v err=%v", tot, err)
	}
}

func TestBackfillSizesCancelled(t *testing.T) {
	d, _, book := openTestDB(t)
	insertUnknown(t, d, book.ID, writeSized(t, t.TempDir(), "a.epub", 5))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewBookFileRepo(d).BackfillSizes(ctx); err == nil {
		t.Fatal("want context error")
	}
}

// A stat that hangs must not stall the pass or block the rest of the batch.
func TestBackfillSizesSlowFileIsSkipped(t *testing.T) {
	d, _, book := openTestDB(t)
	for i := 0; i < 3; i++ {
		insertUnknown(t, d, book.ID, fmt.Sprintf("/slow/%d", i))
	}
	release := make(chan struct{})
	defer close(release)
	measure := func(p string) (int64, bool) {
		if p == "/slow/1" {
			<-release
		}
		return 9, true
	}
	start := time.Now()
	res, err := NewBookFileRepo(d).backfillSizes(context.Background(), 10, 200*time.Millisecond, time.Millisecond, measure)
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("pass stalled on the slow file")
	}
	if res.Updated != 2 || res.Skipped != 1 {
		t.Fatalf("res=%+v", res)
	}
}

// 20,000 rows: a competing write must never wait long behind the backfill,
// because each batch is its own short transaction.
func TestBackfillSizesDoesNotHoldWriteLock(t *testing.T) {
	if testing.Short() {
		t.Skip("large fixture")
	}
	d, _, book := openTestDB(t)
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20000; i++ {
		if _, err := tx.Exec(`INSERT INTO book_files (book_id, format, path, size_bytes, created_at) VALUES (?, 'ebook', ?, 0, datetime('now'))`, book.ID, fmt.Sprintf("/lib/%d.epub", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var maxProbe atomic.Int64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			s := time.Now()
			if _, err := d.Exec(`UPDATE book_files SET created_at = created_at WHERE id = 1`); err != nil {
				return
			}
			if el := int64(time.Since(s)); el > maxProbe.Load() {
				maxProbe.Store(el)
			}
			time.Sleep(time.Millisecond)
		}
	}()
	start := time.Now()
	res, err := NewBookFileRepo(d).backfillSizes(context.Background(), sizeBackfillBatch, time.Second, 0,
		func(string) (int64, bool) { return 1, true })
	close(stop)
	<-done
	if err != nil || res.Updated != 20000 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	probe := time.Duration(maxProbe.Load())
	t.Logf("20000 rows in %s, longest competing write waited %s", time.Since(start), probe)
	if probe > 2*time.Second {
		t.Fatalf("competing write waited %s", probe)
	}
}
