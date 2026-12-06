package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

const incompleteHash = "4361aa11bb22cc33dd44ee55ff66778899001122"

// incompleteTorrent is a finished looking torrent with the given files list, of
// which only those in onDisk exist.
func incompleteTorrent(t *testing.T, f *readinessFixture, saveRoot string, files []map[string]any, onDisk ...string) {
	t.Helper()
	release := filepath.Join(saveRoot, "Book")
	if err := os.MkdirAll(release, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range onDisk {
		if err := os.WriteFile(filepath.Join(saveRoot, name), []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.qbit.set(map[string]any{
		"hash": incompleteHash, "name": "Book", "state": "pausedUP",
		"progress": 1.0, "size": 15, "amount_left": 0,
		"save_path": saveRoot, "content_path": release,
	}, files)
}

// threeTracks is a three track files list. priorities, when given, are the
// qBittorrent per file priorities, 0 meaning not downloaded on purpose.
func threeTracks(priorities ...int) []map[string]any {
	files := []map[string]any{
		{"name": "Book/01.mp3", "size": 5},
		{"name": "Book/02.mp3", "size": 5},
		{"name": "Book/03.mp3", "size": 5},
	}
	for i, p := range priorities {
		files[i]["priority"] = p
	}
	return files
}

// TestCheckQbittorrentDownloads_PartAudiobookIsNotImported replays #4361: the
// client calls the torrent complete while some of its tracks are not on disk.
// Nothing may be imported, no retry is spent waiting, and the whole book is
// imported once the rest arrives.
func TestCheckQbittorrentDownloads_PartAudiobookIsNotImported(t *testing.T) {
	saveRoot, audiobookDir := t.TempDir(), t.TempDir()
	f := newReadinessFixture(t, t.TempDir(), audiobookDir, models.MediaTypeAudiobook, incompleteHash)
	incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/01.mp3")

	got := f.poll(t, 1)
	if got.Status != models.StateImportFailed {
		t.Fatalf("status = %q (error %q), want importFailed", got.Status, got.ErrorMessage)
	}
	for _, want := range []string{"incomplete download", "2 of 3", "02.mp3"} {
		if !strings.Contains(got.ErrorMessage, want) {
			t.Errorf("message %q does not mention %q", got.ErrorMessage, want)
		}
	}
	if entries, _ := os.ReadDir(audiobookDir); len(entries) != 0 {
		t.Errorf("a part audiobook was placed in the library: %v", entries)
	}

	got = f.poll(t, importRetryLimit+3)
	if got.Status != models.StateImportFailed || got.ImportRetryCount != 0 {
		t.Fatalf("waiting spent the retry budget: status %q, %d attempts", got.Status, got.ImportRetryCount)
	}

	incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/02.mp3", "Book/03.mp3")
	got = f.poll(t, 1)
	if got.Status != models.StateImported {
		t.Fatalf("status = %q (error %q), want imported once every track is there", got.Status, got.ErrorMessage)
	}
}

// TestCheckQbittorrentDownloads_IncompleteFileLists covers which absent files
// hold an import and which are absent on purpose.
func TestCheckQbittorrentDownloads_IncompleteFileLists(t *testing.T) {
	withPDF := append(threeTracks(), map[string]any{"name": "Book/booklet.pdf", "size": 5})
	for _, tc := range []struct {
		name   string
		files  []map[string]any
		onDisk []string
		want   models.DownloadState
	}{
		{
			name: "deselected tracks are not waited for", files: threeTracks(1, 0, 0),
			onDisk: []string{"Book/01.mp3"}, want: models.StateImported,
		},
		{
			name: "a wanted track is waited for beside a deselected one", files: threeTracks(1, 1, 0),
			onDisk: []string{"Book/01.mp3"}, want: models.StateImportFailed,
		},
		{
			// rdt-client with AllDebrid reports priority 0 for every file.
			name: "priority 0 on every file says nothing", files: threeTracks(0, 0, 0),
			onDisk: []string{"Book/01.mp3"}, want: models.StateImportFailed,
		},
		{
			name: "a missing companion does not hold an audiobook", files: withPDF,
			onDisk: []string{"Book/01.mp3", "Book/02.mp3", "Book/03.mp3"}, want: models.StateImported,
		},
		{
			name: "only a companion arrived", files: withPDF,
			onDisk: []string{"Book/booklet.pdf"}, want: models.StateImportFailed,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveRoot := t.TempDir()
			f := newReadinessFixture(t, t.TempDir(), t.TempDir(), models.MediaTypeAudiobook, incompleteHash)
			incompleteTorrent(t, f, saveRoot, tc.files, tc.onDisk...)

			got := f.poll(t, 1)
			if got.Status != tc.want {
				t.Fatalf("status = %q (error %q), want %q", got.Status, got.ErrorMessage, tc.want)
			}
		})
	}
}

// TestCheckQbittorrentDownloads_PartAudiobookIsEventuallyBlocked follows the
// wait to its end: the row is blocked with a message that says part of the
// download is missing, and Retry import records the reason again.
func TestCheckQbittorrentDownloads_PartAudiobookIsEventuallyBlocked(t *testing.T) {
	saveRoot := t.TempDir()
	f := newReadinessFixture(t, t.TempDir(), t.TempDir(), models.MediaTypeAudiobook, incompleteHash)
	incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/01.mp3")

	got := f.poll(t, importSkipLimit+1)
	if got.Status != models.StateImportBlocked {
		t.Fatalf("status = %q (error %q), want importBlocked", got.Status, got.ErrorMessage)
	}
	for _, want := range []string{"incomplete download", "2 of 3", "stopped waiting"} {
		if !strings.Contains(got.ErrorMessage, want) {
			t.Errorf("message %q does not mention %q", got.ErrorMessage, want)
		}
	}

	if accepted, _, err := f.repo.ResetImportRetry(f.ctx, got.ID); err != nil || !accepted {
		t.Fatalf("reset: accepted %v, err %v", accepted, err)
	}
	got = f.poll(t, 3)
	if got.Status != models.StateImportFailed || !strings.HasPrefix(got.ErrorMessage, models.IncompleteDownloadPrefix) {
		t.Fatalf("after Retry import: status %q, error %q", got.Status, got.ErrorMessage)
	}
	got = f.poll(t, importSkipLimit+1)
	if got.Status != models.StateImportBlocked || strings.Count(got.ErrorMessage, "stopped waiting") != 1 {
		t.Fatalf("second block: status %q, error %q", got.Status, got.ErrorMessage)
	}
}

// TestIncompleteDownloadReason_NothingOnDiskAndExistingAudiobook: with nothing
// on disk the missing path handling applies, and a book that already has an
// audiobook is left to the idempotency guard.
func TestIncompleteDownloadReason_NothingOnDiskAndExistingAudiobook(t *testing.T) {
	root := t.TempDir()
	have := filepath.Join(root, "01.mp3")
	if err := os.WriteFile(have, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	files := []string{have, filepath.Join(root, "02.mp3")}
	f := newReadinessFixture(t, t.TempDir(), t.TempDir(), models.MediaTypeAudiobook, incompleteHash)

	if f.scanner.incompleteDownloadReason(f.ctx, f.dl, root, "", files) == "" {
		t.Fatal("expected the part download to be held")
	}
	if got := f.scanner.incompleteDownloadReason(f.ctx, f.dl, root, "", files[1:]); got != "" {
		t.Errorf("nothing on disk is the missing path case, got %q", got)
	}
	if err := f.scanner.books.AddBookFile(f.ctx, *f.dl.BookID, models.MediaTypeAudiobook, root); err != nil {
		t.Fatal(err)
	}
	if got := f.scanner.incompleteDownloadReason(f.ctx, f.dl, root, "", files); got != "" {
		t.Errorf("book already has an audiobook, got %q", got)
	}
}

// TestDropDeselected_NeverEmptiesTheList: an empty list would make the importer
// walk the download folder, which can be the client's shared one (#903).
func TestDropDeselected_NeverEmptiesTheList(t *testing.T) {
	paths := []string{filepath.Join(t.TempDir(), "01.mp3")}
	files := []torrentFile{{Name: "01.mp3", Skipped: true}, {Name: "cover.jpg"}}
	if got := dropDeselected(paths, paths, files); len(got) != 1 {
		t.Fatalf("got %v, want the list unchanged", got)
	}
}
