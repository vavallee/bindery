package importer

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

type fakeMediaRefresher struct{ n atomic.Int32 }

func (f *fakeMediaRefresher) Notify(context.Context) { f.n.Add(1) }

// An audiobook import must tell the media servers (#4475).
func TestTryImportInternal_NotifiesMediaServersAfterAudiobookImport(t *testing.T) {
	t.Parallel()
	downloadPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(downloadPath, "book.m4b"), []byte("audio-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, dl, _, ctx := absAudiobookFixture(t, t.TempDir())
	f := &fakeMediaRefresher{}
	s.WithMediaServers(f)

	s.tryImportInternal(ctx, dl, downloadPath, "qbittorrent", "abc123", "", nil, nil)

	if got := f.n.Load(); got != 1 {
		t.Fatalf("Notify calls = %d, want 1", got)
	}
}

// With nothing attached the import path must not panic.
func TestRefreshMediaServers_NilSafe(t *testing.T) {
	s := NewScanner(nil, nil, nil, nil, nil, t.TempDir(), "", "", "", "")
	s.refreshMediaServers(context.Background())
}

// An ebook import must tell the media servers too (#4475).
func TestImport_EbookNotifiesMediaServers(t *testing.T) {
	f := newPathOwnedFixture(t, models.MediaTypeEbook)
	r := &fakeMediaRefresher{}
	f.scanner.WithMediaServers(r)

	_ = f.ebookDest(t) // writes the downloaded epub
	f.importDownload(t)

	dl, _ := f.reload(t)
	if dl.Status != models.StateImported {
		t.Fatalf("download status = %q, want imported", dl.Status)
	}
	if got := r.n.Load(); got < 1 {
		t.Fatalf("Notify calls = %d, want at least 1", got)
	}
}
