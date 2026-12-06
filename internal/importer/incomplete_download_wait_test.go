package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// withImportSettings gives the fixture's scanner its own settings store.
func withImportSettings(t *testing.T, f *readinessFixture, values map[string]string) {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	settings := db.NewSettingsRepo(database)
	for k, v := range values {
		if err := settings.Set(f.ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	f.scanner.WithSettings(settings)
}

// partAudiobook is a fixture already waiting on 2 of 3 tracks.
func partAudiobook(t *testing.T) (*readinessFixture, string, string) {
	t.Helper()
	saveRoot, audiobookDir := t.TempDir(), t.TempDir()
	f := newReadinessFixture(t, t.TempDir(), audiobookDir, models.MediaTypeAudiobook, incompleteHash)
	incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/01.mp3")
	if got := f.poll(t, 1); got.Status != models.StateImportFailed {
		t.Fatalf("status = %q, want importFailed", got.Status)
	}
	return f, saveRoot, audiobookDir
}

// An empty files answer while waiting must not send the importer walking the
// folder, which holds only part of the book. Retry import is no exception.
func TestCheckQbittorrentDownloads_EmptyFileListWhileIncomplete(t *testing.T) {
	for name, retry := range map[string]bool{"waiting": false, "after Retry import": true} {
		t.Run(name, func(t *testing.T) {
			f, saveRoot, audiobookDir := partAudiobook(t)
			if retry {
				if accepted, _, err := f.repo.ResetImportRetry(f.ctx, f.dl.ID); err != nil || !accepted {
					t.Fatalf("reset: accepted %v, err %v", accepted, err)
				}
			}
			incompleteTorrent(t, f, saveRoot, []map[string]any{})

			got := f.poll(t, 3)
			if got.Status != models.StateImportFailed || !strings.HasPrefix(got.ErrorMessage, "incomplete download: ") {
				t.Fatalf("status %q, error %q", got.Status, got.ErrorMessage)
			}
			if entries, _ := os.ReadDir(audiobookDir); len(entries) != 0 {
				t.Fatalf("a part audiobook was placed: %v", entries)
			}
		})
	}
}

// The existing audiobook exemption rests on the idempotency guard, which an
// external hand off never reaches.
func TestCheckQbittorrentDownloads_ExternalModeHoldsPartAudiobook(t *testing.T) {
	for name, drop := range map[string]bool{"in place": false, "drop folder": true} {
		t.Run(name, func(t *testing.T) {
			saveRoot, dropDir := t.TempDir(), t.TempDir()
			f := newReadinessFixture(t, t.TempDir(), t.TempDir(), models.MediaTypeAudiobook, incompleteHash)
			values := map[string]string{"import.mode": "external"}
			if drop {
				values["import.drop_folder"] = dropDir
			}
			withImportSettings(t, f, values)
			if err := f.scanner.books.AddBookFile(f.ctx, *f.dl.BookID, models.MediaTypeAudiobook, t.TempDir()); err != nil {
				t.Fatal(err)
			}
			incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/01.mp3")

			got := f.poll(t, 3)
			if got.Status != models.StateImportFailed {
				t.Fatalf("status %q, error %q", got.Status, got.ErrorMessage)
			}
			if entries, _ := os.ReadDir(dropDir); len(entries) != 0 {
				t.Fatalf("a part audiobook was dropped: %v", entries)
			}
		})
	}
}

// A track arriving rewrites the message and restarts the wait.
func TestCheckQbittorrentDownloads_ArrivingTrackRestartsTheWait(t *testing.T) {
	f, saveRoot, _ := partAudiobook(t)
	f.poll(t, importSkipLimit-1)
	incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/02.mp3")

	got := f.poll(t, 2)
	if got.Status != models.StateImportFailed {
		t.Fatalf("status = %q, want the wait to restart", got.Status)
	}
	if !strings.Contains(got.ErrorMessage, "1 of 3") || strings.Contains(got.ErrorMessage, "02.mp3") {
		t.Errorf("stale message: %q", got.ErrorMessage)
	}
}

func TestCheckQbittorrentDownloads_RetryLimitKeepsIncompleteMessage(t *testing.T) {
	f, _, _ := partAudiobook(t)
	for range importRetryLimit {
		if err := f.repo.IncrementImportRetryCount(f.ctx, f.dl.ID); err != nil {
			t.Fatal(err)
		}
	}
	got := f.poll(t, 1)
	if got.Status != models.StateImportBlocked || !strings.HasPrefix(got.ErrorMessage, "incomplete download: ") {
		t.Fatalf("status %q, error %q", got.Status, got.ErrorMessage)
	}
}

// A symlinked track is dropped by the importer, so it is not there.
func TestCheckQbittorrentDownloads_SymlinkedTrackIsNotPresent(t *testing.T) {
	saveRoot := t.TempDir()
	f := newReadinessFixture(t, t.TempDir(), t.TempDir(), models.MediaTypeAudiobook, incompleteHash)
	incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/01.mp3", "Book/02.mp3")
	if err := os.Symlink(filepath.Join(saveRoot, "Book", "01.mp3"), filepath.Join(saveRoot, "Book", "03.mp3")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if got := f.poll(t, 1); got.Status != models.StateImportFailed {
		t.Fatalf("status = %q (error %q), want importFailed", got.Status, got.ErrorMessage)
	}
}

// .aac is not a book file extension, but a missing .aac track is still a
// missing part of the book.
func TestCheckQbittorrentDownloads_MissingAACTrack(t *testing.T) {
	saveRoot := t.TempDir()
	f := newReadinessFixture(t, t.TempDir(), t.TempDir(), models.MediaTypeAudiobook, incompleteHash)
	files := []map[string]any{{"name": "Book/01.mp3", "size": 5}, {"name": "Book/02.aac", "size": 5}}
	incompleteTorrent(t, f, saveRoot, files, "Book/01.mp3")
	if got := f.poll(t, 1); got.Status != models.StateImportFailed || !strings.Contains(got.ErrorMessage, "02.aac") {
		t.Fatalf("status = %q (error %q), want importFailed naming the track", got.Status, got.ErrorMessage)
	}
}

// In move mode the missing tracks may be in the library already.
func TestCheckQbittorrentDownloads_MoveModeAdvice(t *testing.T) {
	saveRoot := t.TempDir()
	f := newReadinessFixture(t, t.TempDir(), t.TempDir(), models.MediaTypeAudiobook, incompleteHash)
	withImportSettings(t, f, map[string]string{"import.mode": "move"})
	incompleteTorrent(t, f, saveRoot, threeTracks(), "Book/01.mp3")

	got := f.poll(t, 1)
	if !strings.Contains(got.ErrorMessage, "stopped partway") || strings.Contains(got.ErrorMessage, "PathRemap") {
		t.Errorf("move mode message: %q", got.ErrorMessage)
	}
}
