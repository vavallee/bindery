package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/models"
)

// the library scan records the first
// single-file audiobook of a shared series folder as the whole folder (see
// TestScanLibrary_SeriesFolderOfSingleFileAudiobooksKeepsEachFile).
// Deleting that book with its files then removes the other books' files in the
// folder, which no row tracks and so no ownership guard protects.
func TestDeleteBook_SharedSeriesFolderKeepsUntrackedSiblings(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	seriesDir := filepath.Join(root, "Brandon Sanderson", "Mistborn")
	first := mustWrite(t, filepath.Join(seriesDir, "The Final Empire.mp3"))
	second := mustWrite(t, filepath.Join(seriesDir, "The Well of Ascension.mp3"))

	b1 := &models.Book{ForeignID: "B-FE", AuthorID: author.ID, Title: "The Final Empire", SortTitle: "final empire", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	b2 := &models.Book{ForeignID: "B-WOA", AuthorID: author.ID, Title: "The Well of Ascension", SortTitle: "well of ascension", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	for _, b := range []*models.Book{b1, b2} {
		if err := books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	// What the scan wrote for book 1: the series folder.
	if err := books.AddBookFile(ctx, b1.ID, models.MediaTypeAudiobook, seriesDir); err != nil {
		t.Fatal(err)
	}

	deleteBookWithFiles(t, h, b1.ID)

	if exists(first) {
		t.Logf("book 1's own file survived (unexpected): %s", first)
	}
	if !exists(second) {
		t.Errorf("deleting %q removed %s, the file of a different book", b1.Title, second)
	}
}

// A row an older version registered as the author folder (a lone file adopted
// from Author/Title.m4b) must not take the author's other books with it, in
// any layout below the folder.
func TestDeleteBook_AuthorFolderRowKeepsOtherBooks(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h = h.WithRoots(NewLibraryRoots(nil, root))
	authorDir := filepath.Join(root, "Ann Leckie")
	own := mustWrite(t, filepath.Join(authorDir, "Ancillary Justice.m4b"))
	other := mustWrite(t, filepath.Join(authorDir, "Provenance", "01.mp3"))
	otherEbook := mustWrite(t, filepath.Join(authorDir, "Translation State", "Translation State.epub"))

	b := &models.Book{ForeignID: "B-AJ", AuthorID: author.ID, Title: "Ancillary Justice", SortTitle: "ancillary justice", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, authorDir); err != nil {
		t.Fatal(err)
	}

	deleteBookWithFiles(t, h, b.ID)

	for _, p := range []string{other, otherEbook, own} {
		if !exists(p) {
			t.Errorf("deleting a book registered to the author folder removed %s", p)
		}
	}
}

// A folder that holds several single file audiobooks is shared however deep it
// is, so deleting the book registered to it removes none of them.
func TestDeleteBook_SeriesFolderRowOfSeveralBooksRemovesNone(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h = h.WithRoots(NewLibraryRoots(nil, root))
	seriesDir := filepath.Join(root, "Brandon Sanderson", "Mistborn")
	first := mustWrite(t, filepath.Join(seriesDir, "The Final Empire.m4b"))
	second := mustWrite(t, filepath.Join(seriesDir, "The Well of Ascension.m4b"))
	b := &models.Book{ForeignID: "B-FE2", AuthorID: author.ID, Title: "The Final Empire", SortTitle: "final empire", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, seriesDir); err != nil {
		t.Fatal(err)
	}
	deleteBookWithFiles(t, h, b.ID)
	if !exists(first) || !exists(second) {
		t.Errorf("a shared series folder lost files: first exists=%v second exists=%v", exists(first), exists(second))
	}
}

// An ordinary multi track book folder, with its sidecars and disc folders, is
// still removed whole, and so is the folder.
func TestDeleteBook_OrdinaryBookFolderIsRemovedWhole(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	h = h.WithRoots(NewLibraryRoots(nil, root))
	bookDir := filepath.Join(root, "Frank Herbert", "Dune")
	mustWrite(t, filepath.Join(bookDir, "CD1", "01.mp3"))
	mustWrite(t, filepath.Join(bookDir, "CD2", "01.mp3"))
	mustWrite(t, filepath.Join(bookDir, "Part 003.mp3"))
	mustWrite(t, filepath.Join(bookDir, "cover.jpg"))
	b := &models.Book{ForeignID: "B-DUNE", AuthorID: author.ID, Title: "Dune", SortTitle: "dune", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, bookDir); err != nil {
		t.Fatal(err)
	}
	deleteBookWithFiles(t, h, b.ID)
	if _, err := os.Stat(bookDir); !os.IsNotExist(err) {
		t.Errorf("the book folder should be gone, stat err = %v", err)
	}
}

// A registered folder that contains a library root is never removed.
func TestDeleteBook_FolderContainingALibraryRootIsNeverRemoved(t *testing.T) {
	h, books, _, author, ctx := bookFixture(t)
	root := t.TempDir()
	nested := filepath.Join(root, "Shelf", "audio")
	keep := mustWrite(t, filepath.Join(nested, "Someone", "Book", "01.mp3"))
	h = h.WithRoots(NewLibraryRoots(nil, root, nested))
	b := &models.Book{ForeignID: "B-ROOT", AuthorID: author.ID, Title: "Book", SortTitle: "book", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := books.Create(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := books.AddBookFile(ctx, b.ID, models.MediaTypeAudiobook, filepath.Join(root, "Shelf")); err != nil {
		t.Fatal(err)
	}
	deleteBookWithFiles(t, h, b.ID)
	if !exists(keep) {
		t.Errorf("a folder that contains the audiobook library root was removed")
	}
}
