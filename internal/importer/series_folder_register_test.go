package importer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// Single-file audiobooks kept together in a series (or any
// shared) folder below the author folder. bookFolderFromLayout treats the
// file's parent as "the book folder" for any depth >= 3, so the first book that
// reconciles is recorded as the whole shared folder and every other book in
// that folder is counted "already tracked" and never reconciles.
func TestScanLibrary_SeriesFolderOfSingleFileAudiobooksKeepsEachFile(t *testing.T) {
	libDir := t.TempDir()
	seriesDir := filepath.Join(libDir, "Brandon Sanderson", "Mistborn")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	firstFile := filepath.Join(seriesDir, "The Final Empire.mp3")
	secondFile := filepath.Join(seriesDir, "The Well of Ascension.mp3")
	// Tagged the way a real m4b/mp3 rip is: the title tag names the book.
	if err := os.WriteFile(firstFile, buildID3v23("The Final Empire", "Brandon Sanderson", ""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondFile, buildID3v23("The Well of Ascension", "Brandon Sanderson", ""), 0o644); err != nil {
		t.Fatal(err)
	}

	s, books, authors, ctx := scannerFixture(t, libDir)
	author := &models.Author{ForeignID: "OL-bs-a", Name: "Brandon Sanderson", SortName: "Sanderson, Brandon"}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	first := &models.Book{ForeignID: "OL-fe", AuthorID: author.ID, Title: "The Final Empire", Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, Monitored: true}
	second := &models.Book{ForeignID: "OL-woa", AuthorID: author.ID, Title: "The Well of Ascension", Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, Monitored: true}
	for _, b := range []*models.Book{first, second} {
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
	}

	s.ScanLibrary(ctx)

	for _, b := range []*models.Book{first, second} {
		files, err := books.ListFiles(ctx, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := books.GetByID(ctx, b.ID)
		for _, f := range files {
			t.Logf("%q: row %s (%s)", b.Title, f.Path, f.Format)
		}
		t.Logf("%q: status=%s rows=%d", b.Title, got.Status, len(files))
		for _, f := range files {
			if f.Path == seriesDir {
				t.Errorf("%q is recorded as the shared series folder %s, which also holds the other book's file", b.Title, seriesDir)
			}
		}
		if got.Status != models.BookStatusImported {
			t.Errorf("%q: status = %s, want imported (its file is on disk)", b.Title, got.Status)
		}
	}
}
