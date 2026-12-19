package importer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// A Fix match must keep its requested destination only when that path is free
// or is the file being relocated. A different untracked file already there
// (left unmatched by a scan, or placed by the user) must survive, in every
// import mode, and the relocated file must still arrive under a free name.
func TestFixMatchNeverReplacesAnUntrackedFileAtTheDestination(t *testing.T) {
	for _, mode := range []string{"move", "hardlink", "copy"} {
		t.Run(mode, func(t *testing.T) {
			f := newPathOwnedFixture(t, models.MediaTypeEbook)
			ctx := context.Background()
			if err := f.settings.Set(ctx, "import.mode", mode); err != nil {
				t.Fatal(err)
			}
			dest := f.ebookDest(t) // also writes the source file into f.dir
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				t.Fatal(err)
			}
			userFile := bookSized("a different file the user put here, not tracked by any book")
			if err := os.WriteFile(dest, userFile, 0o600); err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(f.dir, "Defiance of the Fall 3.epub")
			srcBytes, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}

			fixCtx := WithFixMatch(ctx, FixMatch{FromBookID: f.wrong.ID, FromTitle: f.wrong.Title, SourcePaths: []string{src}})
			f.scanner.ImportFromPath(fixCtx, f.dl, src, "")

			got, err := os.ReadFile(dest)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, userFile) {
				t.Fatalf("the untracked file at %s was replaced", dest)
			}
			files := f.files(t, f.right.ID)
			if len(files) != 1 {
				t.Fatalf("target book files = %+v, want exactly one row", files)
			}
			if files[0].Path == dest {
				t.Fatalf("the row points at the untracked file's path %s", dest)
			}
			placed, err := os.ReadFile(files[0].Path)
			if err != nil {
				t.Fatalf("the relocated file is not at its recorded path: %v", err)
			}
			if !bytes.Equal(placed, srcBytes) {
				t.Fatalf("the recorded file does not hold the relocated content")
			}
		})
	}
}
