package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// TestDeleteAuthor_WithDeleteFiles verifies the ?deleteFiles=true branch
// sweeps every book's on-disk path. The invariant under test is ordering:
// paths must be collected from `books ListByAuthor` *before* the cascade
// wipes the book rows, otherwise we'd have nothing to sweep. A regression
// here re-orphans files (issue #15).
func TestDeleteAuthor_WithDeleteFiles(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL900A", Name: "Jared Diamond", SortName: "Diamond, Jared",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// Two audiobook folders + one ebook file, all populated.
	root := t.TempDir()
	mkFolder := func(name string) string {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "part1.m4b"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	path1 := mkFolder("Guns Germs and Steel (1997)")
	path2 := mkFolder("Collapse (2005)")
	path3 := filepath.Join(root, "The World Until Yesterday.epub")
	if err := os.WriteFile(path3, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Plus a file-less wanted book — must not trip anything even though
	// FilePath is empty. Note: BookRepo.Create ignores FilePath, so we
	// back-fill via SetFilePath (same path the real importer takes).
	for _, b := range []*models.Book{
		{ForeignID: "OL901W", AuthorID: author.ID, Title: "Guns Germs", SortTitle: "Guns", FilePath: path1, Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "OL902W", AuthorID: author.ID, Title: "Collapse", SortTitle: "Collapse", FilePath: path2, Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "OL903W", AuthorID: author.ID, Title: "World", SortTitle: "World", FilePath: path3, Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "OL904W", AuthorID: author.ID, Title: "Wanted No File", SortTitle: "Wanted", Status: "wanted", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
	} {
		if err := bookRepo.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		if b.FilePath != "" {
			if err := bookRepo.SetFilePath(ctx, b.ID, b.FilePath); err != nil {
				t.Fatal(err)
			}
		}
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/author/"+strconv.FormatInt(author.ID, 10)+"?deleteFiles=true", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(author.ID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	h.Delete(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}
	for _, p := range []string{path1, path2, path3} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expected %s removed, stat err=%v", p, err)
		}
	}
	// And the author row is gone.
	got, _ := authorRepo.GetByID(ctx, author.ID)
	if got != nil {
		t.Error("expected author deleted")
	}
}

// TestDeleteAuthor_SkipsFileOwnedByAnotherBook covers the #1368 ownership guard
// on the author-delete sweep: a book under the deleted author whose STALE legacy
// file_path points at a file another (surviving) book still tracks in book_files
// must not be removed from disk.
func TestDeleteAuthor_SkipsFileOwnedByAnotherBook(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	shared := filepath.Join(t.TempDir(), "shared.m4b")
	if err := os.WriteFile(shared, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Surviving owner under a different author, tracking the file in book_files.
	keepAuthor := &models.Author{ForeignID: "OLKEEP", Name: "Keep", SortName: "Keep", MetadataProvider: "openlibrary", Monitored: true}
	if err := authorRepo.Create(ctx, keepAuthor); err != nil {
		t.Fatal(err)
	}
	owner := &models.Book{ForeignID: "OLOWNER", AuthorID: keepAuthor.ID, Title: "Owner", SortTitle: "owner", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := bookRepo.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.AddBookFile(ctx, owner.ID, models.MediaTypeAudiobook, shared); err != nil {
		t.Fatal(err)
	}

	// Doomed author with a book whose legacy file_path aliases the same file but
	// has no book_files row of its own.
	author := &models.Author{ForeignID: "OLDOOM", Name: "Doom", SortName: "Doom", MetadataProvider: "openlibrary", Monitored: true}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	ghost := &models.Book{ForeignID: "OLGHOST", AuthorID: author.ID, Title: "Ghost", SortTitle: "ghost", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := bookRepo.Create(ctx, ghost); err != nil {
		t.Fatal(err)
	}
	ghost.FilePath = shared
	if err := bookRepo.Update(ctx, ghost); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/author/"+strconv.FormatInt(author.ID, 10)+"?deleteFiles=true", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(author.ID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}

	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("shared file deleted by author delete despite another book owning it (#1368): %v", err)
	}
	if of, err := bookRepo.ListFiles(ctx, owner.ID); err != nil || len(of) != 1 {
		t.Errorf("owner should still track the file, got %d rows (err=%v)", len(of), err)
	}
}

// TestDeleteAuthor_SweepsBookFilesAndPerFormatPaths guards the multi-format
// sweep: deleting an author with ?deleteFiles=true must remove every file a
// book tracks in book_files (ebook + audiobook), not just the legacy
// file_path column. It also covers excluded books, which the FK cascade
// deletes along with the author and whose files would otherwise be orphaned.
// Before the fix the handler collected b.FilePath alone via ListByAuthor
// (excluded=0), so all three files below survived on disk.
func TestDeleteAuthor_SweepsBookFilesAndPerFormatPaths(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)
	ctx := context.Background()

	// Distinct basenames on purpose: safeRemoveBookPath also removes same-stem
	// siblings, so a shared stem would let the old (file_path-only) sweep take
	// the audiobook out as a side effect and hide the real gap. Different stems
	// force the sweep to actually enumerate book_files.
	dir := t.TempDir()
	epub := filepath.Join(dir, "novel.epub")
	m4b := filepath.Join(dir, "recording.m4b")
	excludedFile := filepath.Join(dir, "hidden.epub")
	for _, p := range []string{epub, m4b, excludedFile} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	author := &models.Author{ForeignID: "OLSWEEP", Name: "Sweep", SortName: "Sweep", MetadataProvider: "openlibrary", Monitored: true}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	// Dual-format book: both files tracked in book_files, no legacy file_path.
	dual := &models.Book{ForeignID: "OLDUAL", AuthorID: author.ID, Title: "Dual", SortTitle: "dual", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := bookRepo.Create(ctx, dual); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.AddBookFile(ctx, dual.ID, models.MediaTypeEbook, epub); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.AddBookFile(ctx, dual.ID, models.MediaTypeAudiobook, m4b); err != nil {
		t.Fatal(err)
	}

	// Excluded book with a file. The cascade deletes it with the author, so its
	// file must be swept too — which needs the include-excluded lister.
	excluded := &models.Book{ForeignID: "OLEXCL", AuthorID: author.ID, Title: "Excl", SortTitle: "excl", Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
	if err := bookRepo.Create(ctx, excluded); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.AddBookFile(ctx, excluded.ID, models.MediaTypeEbook, excludedFile); err != nil {
		t.Fatal(err)
	}
	excluded.Excluded = true
	if err := bookRepo.Update(ctx, excluded); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/author/"+strconv.FormatInt(author.ID, 10)+"?deleteFiles=true", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(author.ID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}

	for _, p := range []string{epub, m4b, excludedFile} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("file %s should have been swept on author delete, stat err=%v", p, err)
		}
	}
}

// TestDeleteAuthor_WithoutDeleteFiles confirms the default path leaves
// files on disk. Preserves the pre-#15 behaviour for anyone who hits the
// delete button reflexively without opting into a disk sweep.
func TestDeleteAuthor_WithoutDeleteFiles(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL910A", Name: "Keep Files", SortName: "Files, Keep",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "book.epub")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	book := &models.Book{
		ForeignID: "OL911W", AuthorID: author.ID, Title: "Book", SortTitle: "Book",
		FilePath: path, Status: "imported", Genres: []string{},
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := bookRepo.Create(ctx, book); err != nil {
		t.Fatal(err)
	}
	if err := bookRepo.SetFilePath(ctx, book.ID, path); err != nil {
		t.Fatal(err)
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil)

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/author/"+strconv.FormatInt(author.ID, 10), nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(author.ID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()

	h.Delete(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("file should survive default delete, stat err=%v", err)
	}
}

// TestDeleteAuthor_PathContainment_RejectsOutsideRoots is the author-side
// Wave 1 / Bundle B guard. When the delete-files sweep walks a book whose
// file_path is outside every configured root, the on-disk file is left
// alone but the author + book rows are still removed via the FK cascade.
func TestDeleteAuthor_PathContainment_RejectsOutsideRoots(t *testing.T) {
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	database.SetMaxOpenConns(1)

	authorRepo := db.NewAuthorRepo(database)
	bookRepo := db.NewBookRepo(database)
	profileRepo := db.NewMetadataProfileRepo(database)

	ctx := context.Background()
	author := &models.Author{
		ForeignID: "OL920A", Name: "Outside Author", SortName: "Author, Outside",
		MetadataProvider: "openlibrary", Monitored: true,
	}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}

	libA := t.TempDir()
	// Outside-roots file: this must survive the delete.
	outsideDir := t.TempDir()
	outsidePath := filepath.Join(outsideDir, "outside.epub")
	if err := os.WriteFile(outsidePath, []byte("untouchable"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Inside-roots file: this should still be deleted.
	insidePath := filepath.Join(libA, "inside.epub")
	if err := os.WriteFile(insidePath, []byte("legit"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, b := range []*models.Book{
		{ForeignID: "OL920W1", AuthorID: author.ID, Title: "Outside", SortTitle: "outside", FilePath: outsidePath, Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
		{ForeignID: "OL920W2", AuthorID: author.ID, Title: "Inside", SortTitle: "inside", FilePath: insidePath, Status: "imported", Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true},
	} {
		if err := bookRepo.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		if err := bookRepo.SetFilePath(ctx, b.ID, b.FilePath); err != nil {
			t.Fatal(err)
		}
	}

	h := NewAuthorHandler(authorRepo, nil, bookRepo, nil, nil, nil, profileRepo, nil).
		WithRoots(NewLibraryRoots(staticRootLister{paths: []string{libA}}))

	req := httptest.NewRequest(http.MethodDelete, "/api/v1/author/"+strconv.FormatInt(author.ID, 10)+"?deleteFiles=true", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", strconv.FormatInt(author.ID, 10))
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	rec := httptest.NewRecorder()
	h.Delete(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
	}
	// Outside-roots file: must survive.
	if _, err := os.Stat(outsidePath); err != nil {
		t.Errorf("file outside library roots must NOT be deleted: stat err=%v", err)
	}
	// Inside-roots file: removed normally.
	if _, err := os.Stat(insidePath); !os.IsNotExist(err) {
		t.Errorf("file inside library root SHOULD be deleted, stat err=%v", err)
	}
	// Author row gone.
	if got, _ := authorRepo.GetByID(ctx, author.ID); got != nil {
		t.Errorf("author row should be deleted, got id=%d", got.ID)
	}
}
