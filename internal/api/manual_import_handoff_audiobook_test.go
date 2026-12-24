package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavallee/bindery/internal/models"
)

// An audiobook folder handed off through Manual Import is stamped audiobook,
// whether the request names the format or it is detected from the files, and
// the library scan retires the row once the external tool delivers the
// audiobook (#4649).
func TestManualImport_AudiobookHandOffIsStampedAndRetired(t *testing.T) {
	for name, format := range map[string]string{"format given": models.MediaTypeAudiobook, "format detected": ""} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newHandoffFixture(t, "external")
			f.book.MediaType = models.MediaTypeAudiobook
			if err := f.books.Update(ctx, f.book); err != nil {
				t.Fatal(err)
			}
			f.write(t, "Moby Dick Audio/01.mp3", "track one")
			f.write(t, "Moby Dick Audio/02.mp3", "track two")
			folder := filepath.Join(f.intake, "Moby Dick Audio")

			dl := f.importAndWait(t, folder, format, models.StateImportExternal)
			if dl.MediaType != models.MediaTypeAudiobook {
				t.Fatalf("media type after hand off = %q, want audiobook", dl.MediaType)
			}

			// File timestamps come from a coarser clock than time.Now.
			time.Sleep(30 * time.Millisecond)
			arrived := filepath.Join(filepath.Dir(f.intake), "library", "Herman Melville", "Moby Dick", "01 - Moby Dick.mp3")
			if err := os.MkdirAll(filepath.Dir(arrived), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(arrived, make([]byte, 64*1024), 0o600); err != nil {
				t.Fatal(err)
			}
			f.scanner.ScanLibrary(ctx)

			got, err := f.downloads.GetByID(ctx, dl.ID)
			if err != nil || got == nil {
				t.Fatalf("get download: %v", err)
			}
			if got.Status != models.StateImported {
				t.Errorf("status after the library scan = %q, want imported", got.Status)
			}
		})
	}
}
