package db

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

func TestDiskSizeSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(target, 0o750); err != nil {
		t.Fatal(err)
	}
	writeSized(t, target, "a.mp3", 1000)
	file := writeSized(t, dir, "f.epub", 70)
	link := func(to, name string) string {
		t.Helper()
		l := filepath.Join(dir, name)
		if err := os.Symlink(to, l); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		return l
	}

	if s, ok := DiskSize(link(target, "dirlink")); !ok || s != 1000 {
		t.Fatalf("symlink to folder: size=%d ok=%v, want 1000", s, ok)
	}
	if s, ok := DiskSize(link(file, "filelink")); !ok || s != 70 {
		t.Fatalf("symlink to file: size=%d ok=%v, want 70", s, ok)
	}
	if _, ok := DiskSize(link(filepath.Join(dir, "nowhere"), "dangling")); ok {
		t.Fatal("dangling symlink must be unknown, not a known size")
	}
	a, b := filepath.Join(dir, "loopa"), filepath.Join(dir, "loopb")
	if err := os.Symlink(b, a); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	if _, ok := DiskSize(a); ok {
		t.Fatal("symlink loop must be unknown")
	}

	// A symlink inside the tree is not followed and adds nothing.
	tree := filepath.Join(dir, "tree")
	if err := os.MkdirAll(tree, 0o750); err != nil {
		t.Fatal(err)
	}
	writeSized(t, tree, "x.mp3", 10)
	if err := os.Symlink(target, filepath.Join(tree, "inner")); err != nil {
		t.Fatal(err)
	}
	if s, ok := DiskSize(tree); !ok || s != 10 {
		t.Fatalf("symlink inside tree: size=%d ok=%v, want 10", s, ok)
	}
}

// A file that stops being readable clears a stale known size on every writer.
func TestUnreadableFileClearsStaleSize(t *testing.T) {
	d, author, book := openTestDB(t)
	ctx := context.Background()
	r := NewBookFileRepo(d)
	dir := t.TempDir()

	// Track again after the file vanished.
	p := writeSized(t, dir, "a.epub", 10)
	if err := r.Add(ctx, book.ID, models.MediaTypeEbook, p); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Track(ctx, book.ID, models.MediaTypeEbook, p); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, p); s != 0 || k != 0 {
		t.Fatalf("track: size=%d known=%d, want 0/0", s, k)
	}

	// UpdatePath onto a path that cannot be read.
	q := writeSized(t, dir, "b.epub", 20)
	if err := r.Add(ctx, book.ID, models.MediaTypeEbook, q); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := d.QueryRow(`SELECT id FROM book_files WHERE path = ?`, q).Scan(&id); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone.epub")
	if err := r.UpdatePath(ctx, id, gone); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, gone); s != 0 || k != 0 {
		t.Fatalf("updatepath: size=%d known=%d, want 0/0", s, k)
	}

	// MoveToBook re-point onto an unreadable file.
	other := &models.Book{ForeignID: "OL3W", AuthorID: author.ID, Title: "O", SortTitle: "O", Monitored: true}
	if err := NewBookRepo(d).Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE book_files SET size_bytes = 5, size_known = 1 WHERE path = ?`, gone); err != nil {
		t.Fatal(err)
	}
	if _, err := r.MoveToBook(ctx, other.ID, models.MediaTypeEbook, gone); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, gone); s != 0 || k != 0 {
		t.Fatalf("movetobook: size=%d known=%d, want 0/0", s, k)
	}
}

// A hung measurement does not block Track; the row is left unknown for the
// backfill. A re-track of a known folder row skips the walk and keeps its size.
func TestTrackDeadlineAndFolderRefresh(t *testing.T) {
	d, _, book := openTestDB(t)
	ctx := context.Background()
	r := NewBookFileRepo(d)

	oldTimeout, oldFn := trackStatTimeout, measureFn
	t.Cleanup(func() { trackStatTimeout, measureFn = oldTimeout, oldFn })
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	trackStatTimeout = 50 * time.Millisecond
	measureFn = func(string) (int64, bool) { <-release; return 1, true }
	start := time.Now()
	if err := r.Add(ctx, book.ID, models.MediaTypeEbook, "/hung/a.epub"); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("Track blocked on a hung measurement")
	}
	if s, k := sizeRow(t, d, "/hung/a.epub"); s != 0 || k != 0 {
		t.Fatalf("size=%d known=%d, want 0/0", s, k)
	}
	measureFn = oldFn

	folder := t.TempDir()
	writeSized(t, folder, "1.mp3", 100)
	if err := r.Add(ctx, book.ID, models.MediaTypeAudiobook, folder); err != nil {
		t.Fatal(err)
	}
	writeSized(t, folder, "2.mp3", 100)
	if _, err := r.Track(ctx, book.ID, models.MediaTypeAudiobook, folder); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, folder); s != 100 || k != 1 {
		t.Fatalf("known folder row must keep its size: %d/%d", s, k)
	}
}

// A result measured for a row's old path must not land on its new path.
func TestBackfillSkipsRowMovedMidPass(t *testing.T) {
	d, _, book := openTestDB(t)
	insertUnknown(t, d, book.ID, "/old/a.epub")
	r := NewBookFileRepo(d)
	measure := func(string) (int64, bool) {
		if _, err := d.Exec(`UPDATE book_files SET path = '/new/a.epub' WHERE path = '/old/a.epub'`); err != nil {
			t.Error(err)
		}
		return 99, true
	}
	if _, err := r.backfillSizes(context.Background(), 10, time.Second, time.Millisecond, measure); err != nil {
		t.Fatal(err)
	}
	if s, k := sizeRow(t, d, "/new/a.epub"); s != 0 || k != 0 {
		t.Fatalf("size=%d known=%d, want untouched 0/0", s, k)
	}
}
