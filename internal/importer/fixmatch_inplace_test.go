package importer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// A Fix match (relocate) of an ebook that already sits at the exact path the
// target book renders to must leave the file alone in every import mode. Two
// book rows can legitimately render to one path (provider duplicates), so the
// file is already at its destination when the user runs Fix match.
func TestFixMatchInPlaceKeepsTheFileInEveryMode(t *testing.T) {
	for _, mode := range []string{"move", "hardlink", "copy"} {
		t.Run(mode, func(t *testing.T) {
			f := newPathOwnedFixture(t, models.MediaTypeEbook)
			ctx := context.Background()
			if err := f.settings.Set(ctx, "import.mode", mode); err != nil {
				t.Fatal(err)
			}
			dest := f.ebookDest(t)
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				t.Fatal(err)
			}
			want := bookSized("the only copy")
			if err := os.WriteFile(dest, want, 0o600); err != nil {
				t.Fatal(err)
			}

			fixCtx := WithFixMatch(ctx, FixMatch{FromBookID: f.wrong.ID, FromTitle: f.wrong.Title, SourcePaths: []string{dest}})
			f.scanner.ImportFromPath(fixCtx, f.dl, dest, "")

			dl, _ := f.reload(t)
			got, err := os.ReadFile(dest)
			if err != nil {
				t.Fatalf("the file was lost by its own import (download status %q): %v", dl.Status, err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("file content changed")
			}
			if dl.Status != models.StateImported {
				t.Fatalf("download status = %q (%s), want imported", dl.Status, dl.ErrorMessage)
			}
			if files := f.files(t, f.right.ID); len(files) != 1 || files[0].Path != dest {
				t.Fatalf("target book files = %+v, want one row at %s", files, dest)
			}
			entries, _ := os.ReadDir(filepath.Dir(dest))
			if len(entries) != 1 {
				var names []string
				for _, e := range entries {
					names = append(names, e.Name())
				}
				t.Fatalf("folder holds %v, want only the book (no stage file)", names)
			}
		})
	}
}

// cleanupMovedSources must never remove a path that is also an imported
// destination, whatever reached it.
func TestCleanupMovedSourcesSparesImportedDestinations(t *testing.T) {
	f := newPathOwnedFixture(t, models.MediaTypeEbook)
	root := t.TempDir()
	dl := filepath.Join(root, "dl")
	if err := os.MkdirAll(dl, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(dl, "book.epub")
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.scanner.cleanupMovedSourcesSparing(dl, []string{keep}, []string{keep})
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("a file that is also an imported destination was removed: %v", err)
	}
}
