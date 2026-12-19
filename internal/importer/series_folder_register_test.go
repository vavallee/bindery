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

// A row an older version wrote names the series folder. The scan must keep
// counting the audio in that folder as tracked, as it always did, instead of
// listing the first book's own file as unmatched.
func TestScanLibrary_OldSeriesFolderRowStillCountsItsAudioAsTracked(t *testing.T) {
	libDir := t.TempDir()
	seriesDir := filepath.Join(libDir, "Brandon Sanderson", "Mistborn")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"The Final Empire", "The Well of Ascension"} {
		if err := os.WriteFile(filepath.Join(seriesDir, n+".mp3"), buildID3v23(n, "Brandon Sanderson", ""), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, books, authors, ctx := scannerFixture(t, libDir)
	author := &models.Author{ForeignID: "OL-bs-b", Name: "Brandon Sanderson", SortName: "Sanderson, Brandon"}
	if err := authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	first := &models.Book{ForeignID: "OL-fe2", AuthorID: author.ID, Title: "The Final Empire", Status: models.BookStatusImported, MediaType: models.MediaTypeAudiobook, Monitored: true}
	if err := books.Create(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, first.ID, models.MediaTypeAudiobook, seriesDir); err != nil {
		t.Fatal(err)
	}
	second := &models.Book{ForeignID: "OL-woa2", AuthorID: author.ID, Title: "The Well of Ascension", Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, Monitored: true}
	if err := books.Create(ctx, second); err != nil {
		t.Fatal(err)
	}

	s.ScanLibrary(ctx)

	files, err := books.ListFiles(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Path != seriesDir {
		t.Errorf("the old folder row was changed: %v", files)
	}
	// The folder row still stands for the audio in it, as before: the other
	// book is not handed a file by a scan, and nothing is listed as unmatched.
	if sf, _ := books.ListFiles(ctx, second.ID); len(sf) != 0 {
		t.Errorf("the second book got rows %v from an old folder registration", sf)
	}
}
