package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// Adopting a single file audiobook that sits loose in an author folder, from a
// unit row an older scan stored as a folder unit on the author folder, must
// register the file and not the author folder, and deleting the book with its
// files must leave the author's other files alone.
func TestDeleteBook_AdoptedFlatAudiobookKeepsAuthorFolderSiblings(t *testing.T) {
	f := newAdoptionFixture(t, &stubMetaProvider{name: "openlibrary"})
	ctx := context.Background()

	loose := f.write(t, "Ann Leckie/Ancillary Justice.m4b")
	// Not tracked by any book: another audiobook and an ebook by the author,
	// the kind of thing still waiting in the Unmatched list.
	other1 := f.write(t, "Ann Leckie/Provenance/01.mp3")
	other2 := f.write(t, "Ann Leckie/Provenance/02.mp3")
	otherEbook := f.write(t, "Ann Leckie/Translation State/Translation State.epub")
	cover := f.write(t, "Ann Leckie/Provenance/cover.jpg")
	authorDir := filepath.Dir(loose)

	// The unit as groupUnmatched builds it (see the importer audit test).
	id := f.seedUnit(t, db.UnmatchedUnitScan{
		UnitPath: authorDir, UnitKind: db.UnmatchedKindFolder, Format: models.MediaTypeAudiobook,
		MemberPaths: []string{loose}, RootPath: f.lib, AuthorFolder: "Ann Leckie", ParsedTitle: "Ancillary Justice",
	})
	book := f.seedBook(t, "Ancillary Justice")

	rec := f.post(t, "/library/unmatched/"+strconv.FormatInt(id, 10)+"/adopt", map[string]any{"bookId": book.ID})
	if rec.Code != http.StatusOK {
		t.Fatalf("adopt = %d %s", rec.Code, rec.Body.String())
	}
	paths := filePaths(t, f.books, book.ID)
	t.Logf("book_files after adopt: %v", paths)
	if len(paths) != 1 || paths[0] != loose {
		t.Fatalf("expected the loose file to be registered, not the author folder, got %v", paths)
	}

	bh := NewBookHandler(f.books, nil, nil, nil).WithRoots(NewLibraryRoots(nil, f.lib))
	res, err := bh.deleteBookCore(ctx, book.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("delete result: %+v", res)

	var lost []string
	for _, p := range []string{other1, other2, otherEbook, cover} {
		if _, err := os.Stat(p); os.IsNotExist(err) {
			lost = append(lost, p)
		}
	}
	if len(lost) > 0 {
		t.Fatalf("deleting the adopted book destroyed %d files of other, untracked books: %v", len(lost), lost)
	}
}
