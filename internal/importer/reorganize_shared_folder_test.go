package importer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// A dual format book whose ebook sits inside its own
// audiobook folder (the shared-folder layout, #1959). Rename files moves the
// audiobook folder whole, the ebook rides along, and the ebook's book_files row
// keeps the old path.
func TestReorganize_FolderMoveKeepsOwnEbookRowInsideIt(t *testing.T) {
	t.Run("audiobook row first", func(t *testing.T) { reorganizeSharedFolder(t, false) })
	t.Run("ebook row first", func(t *testing.T) { reorganizeSharedFolder(t, true) })
}

func reorganizeSharedFolder(t *testing.T, ebookFirst bool) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	ctx := context.Background()
	root := t.TempDir()
	books := db.NewBookRepo(database)
	authors := db.NewAuthorRepo(database)
	s := NewScanner(db.NewDownloadRepo(database), db.NewDownloadClientRepo(database),
		books, authors, db.NewHistoryRepo(database), root, root, "", "", "")
	s.WithSettings(db.NewSettingsRepo(database))
	s.WithRootFolders(db.NewRootFolderRepo(database))
	s.WithSeriesRepo(db.NewSeriesRepo(database))
	env := reorgEnv{s: s, books: books, authors: authors}

	book := env.seed(t, ctx, "Jane Doe", "My Book")

	// Both formats were imported while the book was titled "Old Name": the
	// audiobook as its folder, the ebook inside that same folder.
	oldDir := filepath.Join(root, "Jane Doe", "Old Name (2020)")
	writeFileAt(t, filepath.Join(oldDir, "part1.mp3"))
	oldEbook := filepath.Join(oldDir, "Old Name - Jane Doe.epub")
	writeFileAt(t, oldEbook)
	addAudio := func() {
		if err := books.AddBookFile(ctx, book.ID, models.MediaTypeAudiobook, oldDir); err != nil {
			t.Fatal(err)
		}
	}
	addEbook := func() {
		if err := books.AddBookFile(ctx, book.ID, models.MediaTypeEbook, oldEbook); err != nil {
			t.Fatal(err)
		}
	}
	if ebookFirst {
		addEbook()
		addAudio()
	} else {
		addAudio()
		addEbook()
	}

	moves, err := s.PreviewReorganizeBook(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, m := range moves {
		t.Logf("preview: %s %s -> %s [%s] %s", m.Format, m.Current, m.Proposed, m.Status, m.Message)
		ids = append(ids, m.FileID)
	}
	for _, m := range s.ApplyReorganize(ctx, ids) {
		t.Logf("apply:   %s %s -> %s [%s] %s", m.Format, m.Current, m.Proposed, m.Status, m.Message)
	}

	files, err := books.ListFiles(ctx, book.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		_, statErr := os.Stat(f.Path)
		t.Logf("row: %s %s exists=%v", f.Format, f.Path, statErr == nil)
		if statErr != nil {
			t.Errorf("%s row points at %s, which is not on disk after Rename files", f.Format, f.Path)
		}
	}
	newDir := filepath.Join(root, "Jane Doe", "My Book (2020)")
	if _, err := os.Stat(filepath.Join(newDir, "part1.mp3")); err != nil {
		t.Errorf("the audiobook folder did not end up at %s: %v", newDir, err)
	}
	if _, err := os.Stat(filepath.Join(root, "Jane Doe", "My Book (2020) (2)")); err == nil {
		t.Errorf("the book was split into two folders, My Book (2020) and My Book (2020) (2)")
	}
	// A library scan does not repair it: the moved ebook is reported unmatched.
	s.ScanLibrary(ctx)
	after, _ := books.ListFiles(ctx, book.ID)
	for _, f := range after {
		_, statErr := os.Stat(f.Path)
		t.Logf("after scan row: %s %s exists=%v", f.Format, f.Path, statErr == nil)
	}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			t.Logf("disk: %s", p)
		}
		return nil
	})
}
