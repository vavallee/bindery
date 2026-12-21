package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

type forgetFixture struct {
	t       *testing.T
	h       *ForgetMissingHandler
	books   *db.BookRepo
	history *db.HistoryRepo
	author  *models.Author
	root    string
	dbh     *sql.DB
	ctxUser int64
	role    string
}

func newForgetFixture(t *testing.T) *forgetFixture {
	t.Helper()
	database, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	root := t.TempDir()
	// A file that stays, so the root reads as mounted.
	if err := os.WriteFile(filepath.Join(root, "keep.epub"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &forgetFixture{
		t: t, root: root, dbh: database, role: auth.RoleAdmin,
		books:   db.NewBookRepo(database),
		history: db.NewHistoryRepo(database),
	}
	f.h = NewForgetMissingHandler(f.books, f.history, NewLibraryRoots(nil, root))
	f.author = &models.Author{ForeignID: "OL-FM-A", Name: "Forget Author", SortName: "Author, Forget", MetadataProvider: "openlibrary", Monitored: true}
	if err := db.NewAuthorRepo(database).Create(t.Context(), f.author); err != nil {
		t.Fatal(err)
	}
	return f
}

// book creates an imported book. files maps format to the path to track; a
// path that is also written to disk exists, any other is a dead row.
func (f *forgetFixture) book(foreignID, mediaType string, owner int64, files map[string]string, onDisk ...string) *models.Book {
	f.t.Helper()
	b := &models.Book{ForeignID: foreignID, AuthorID: f.author.ID, Title: foreignID, SortTitle: foreignID,
		Status: models.BookStatusWanted, Monitored: true, MediaType: mediaType, OwnerUserID: owner}
	if err := f.books.Create(f.t.Context(), b); err != nil {
		f.t.Fatal(err)
	}
	for _, p := range onDisk {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			f.t.Fatal(err)
		}
	}
	for format, p := range files {
		if err := f.books.AddBookFile(f.t.Context(), b.ID, format, p); err != nil {
			f.t.Fatal(err)
		}
	}
	got, err := f.books.GetByID(f.t.Context(), b.ID)
	if err != nil || got == nil {
		f.t.Fatal(err)
	}
	return got
}

func (f *forgetFixture) call(body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/library/forget-missing", bytes.NewBufferString(body))
	req = req.WithContext(auth.WithUserRole(auth.WithUserID(req.Context(), f.ctxUser), f.role))
	rec := httptest.NewRecorder()
	f.h.Run(rec, req)
	return rec
}

// apply runs the dry run, then the apply with everything the dry run asked to
// have echoed back, as the UI does.
func (f *forgetFixture) apply(format string, authorID int64) *httptest.ResponseRecorder {
	f.t.Helper()
	dry := decodeForget(f.t, f.call(`{"format":"`+format+`","authorId":`+itoa(int(authorID))+`}`))
	body, err := json.Marshal(map[string]any{
		"format": format, "authorId": authorID, "dryRun": false,
		"expectedFiles": dry.Files, "expectedHash": dry.SetHash,
		"confirmToken": dry.PendingToken, "confirmCount": dry.PendingCount,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return f.call(string(body))
}

func decodeForget(t *testing.T, rec *httptest.ResponseRecorder) forgetMissingResponse {
	t.Helper()
	var r forgetMissingResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return r
}

func (f *forgetFixture) status(id int64) string {
	b, err := f.books.GetByID(f.t.Context(), id)
	if err != nil || b == nil {
		f.t.Fatal(err)
	}
	return b.Status
}

func (f *forgetFixture) fileCount(id int64) int {
	files, err := f.books.ListFiles(f.t.Context(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return len(files)
}

func TestForgetMissingDryRunChangesNothing(t *testing.T) {
	f := newForgetFixture(t)
	dead := filepath.Join(f.root, "gone.epub")
	b := f.book("fm-dry", models.MediaTypeEbook, 0, map[string]string{"ebook": dead})

	rec := f.call(`{"format":"ebook"}`) // dryRun omitted means dry run
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeForget(t, rec)
	if !got.DryRun || got.Files != 1 || got.Books != 1 || got.BooksToWanted != 1 || got.BooksToSearch != 1 || len(got.Sample) != 1 {
		t.Fatalf("dry run = %+v", got)
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatal("a dry run removed a row")
	}
}

func TestForgetMissingForgetsOnlyMissingRowsAndReturnsBookToWanted(t *testing.T) {
	f := newForgetFixture(t)
	live := filepath.Join(f.root, "live.epub")
	dead := filepath.Join(f.root, "dead.epub")
	gone := f.book("fm-gone", models.MediaTypeEbook, 0, map[string]string{"ebook": dead})
	kept := f.book("fm-kept", models.MediaTypeEbook, 0, map[string]string{"ebook": live}, live)
	if gone.Status != models.BookStatusImported || kept.Status != models.BookStatusImported {
		t.Fatalf("fixture books must start imported: %s %s", gone.Status, kept.Status)
	}

	rec := f.apply("ebook", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	got := decodeForget(t, rec)
	if got.Files != 1 || got.Books != 1 || got.ReturnedToWanted != 1 {
		t.Fatalf("apply = %+v", got)
	}
	if f.fileCount(gone.ID) != 0 || f.status(gone.ID) != models.BookStatusWanted {
		t.Fatalf("missing book: files=%d status=%s, want 0 and wanted", f.fileCount(gone.ID), f.status(gone.ID))
	}
	if f.fileCount(kept.ID) != 1 || f.status(kept.ID) != models.BookStatusImported {
		t.Fatalf("a row whose file exists was touched: files=%d status=%s", f.fileCount(kept.ID), f.status(kept.ID))
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("a file on disk was removed: %v", err)
	}
	events, err := f.history.ListByBook(t.Context(), gone.ID)
	if err != nil || len(events) != 1 || events[0].EventType != models.HistoryEventBookFileDeleted {
		t.Fatalf("history for the book: %v %v", events, err)
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(events[0].Data), &data); err != nil || data["deregistered"] != true {
		t.Fatalf("history data %q must flag deregistered", events[0].Data)
	}
}

func TestForgetMissingFormatChoiceLeavesTheOtherFormat(t *testing.T) {
	f := newForgetFixture(t)
	deadEbook := filepath.Join(f.root, "dead.epub")
	deadAudio := filepath.Join(f.root, "dead-audio")
	b := f.book("fm-both", models.MediaTypeBoth, 0, map[string]string{"ebook": deadEbook, "audiobook": deadAudio})

	rec := f.apply("ebook", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	files, _ := f.books.ListFiles(t.Context(), b.ID)
	if len(files) != 1 || files[0].Format != "audiobook" {
		t.Fatalf("remaining files = %+v, want only the audiobook row", files)
	}
}

func TestForgetMissingBookWithOtherFormatOnDiskKeepsIt(t *testing.T) {
	f := newForgetFixture(t)
	deadEbook := filepath.Join(f.root, "dead.epub")
	liveAudio := filepath.Join(f.root, "live.m4b")
	b := f.book("fm-mixed", models.MediaTypeBoth, 0, map[string]string{"ebook": deadEbook, "audiobook": liveAudio}, liveAudio)

	rec := f.apply("both", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatalf("files = %d, want the audiobook row kept", f.fileCount(b.ID))
	}
	// A dual format book that loses its ebook still needs it, so it flips to
	// Wanted even though the audiobook row stays.
	if got := decodeForget(t, rec); got.ReturnedToWanted != 1 || f.status(b.ID) != models.BookStatusWanted {
		t.Fatalf("returnedToWanted = %d status %s, want 1 and wanted", got.ReturnedToWanted, f.status(b.ID))
	}
}

// An unmounted share is an empty mount point or a missing directory. Every
// file under it looks gone, and none may be forgotten.
func TestForgetMissingRefusesWhenRootIsEmptyOrAbsent(t *testing.T) {
	for _, name := range []string{"empty", "absent"} {
		t.Run(name, func(t *testing.T) {
			f := newForgetFixture(t)
			dead := filepath.Join(f.root, "gone.epub")
			b := f.book("fm-root-"+name, models.MediaTypeEbook, 0, map[string]string{"ebook": dead})
			if err := os.Remove(filepath.Join(f.root, "keep.epub")); err != nil {
				t.Fatal(err)
			}
			if name == "absent" {
				if err := os.Remove(f.root); err != nil {
					t.Fatal(err)
				}
			}

			dry := decodeForget(t, f.call(`{"format":"ebook"}`))
			if dry.Files != 0 || len(dry.BlockedRoots) != 1 {
				t.Fatalf("dry run = %+v, want 0 files and the root blocked", dry)
			}
			rec := f.apply("ebook", 0)
			if rec.Code != http.StatusConflict {
				t.Fatalf("apply status %d, want 409: %s", rec.Code, rec.Body.String())
			}
			if f.fileCount(b.ID) != 1 || f.status(b.ID) != models.BookStatusImported {
				t.Fatalf("the book changed under an unreachable root: files=%d status=%s", f.fileCount(b.ID), f.status(b.ID))
			}
		})
	}
}

func TestForgetMissingSkipsPathsOutsideEveryRoot(t *testing.T) {
	f := newForgetFixture(t)
	elsewhere := filepath.Join(t.TempDir(), "gone.epub")
	b := f.book("fm-outside", models.MediaTypeEbook, 0, map[string]string{"ebook": elsewhere})

	dry := decodeForget(t, f.call(`{"format":"ebook"}`))
	if dry.Files != 0 || dry.OutsideRoots != 1 {
		t.Fatalf("dry run = %+v, want the file counted as outside the roots", dry)
	}
	if rec := f.apply("ebook", 0); rec.Code != http.StatusOK {
		t.Fatalf("apply status %d: %s", rec.Code, rec.Body.String())
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatal("a row outside every library root was forgotten")
	}
}

func TestForgetMissingApplyNeedsTheConfirmedCount(t *testing.T) {
	f := newForgetFixture(t)
	b := f.book("fm-count", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "gone.epub")})

	for _, body := range []string{
		`{"format":"ebook","dryRun":false}`,
		`{"format":"ebook","dryRun":false,"expectedFiles":2}`,
	} {
		if rec := f.call(body); rec.Code != http.StatusConflict {
			t.Fatalf("%s: status %d, want 409", body, rec.Code)
		}
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatal("an unconfirmed apply removed a row")
	}
}

func TestForgetMissingCapBoundary(t *testing.T) {
	old := forgetMissingMax
	forgetMissingMax = 3
	t.Cleanup(func() { forgetMissingMax = old })
	f := newForgetFixture(t)
	for i := range 4 {
		f.book("fm-cap-"+itoa(i), models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "gone-"+itoa(i)+".epub")})
		if i == 2 { // exactly the cap is allowed
			if rec := f.apply("ebook", 0); rec.Code != http.StatusOK {
				t.Fatalf("exactly %d files: status %d: %s", forgetMissingMax, rec.Code, rec.Body.String())
			}
			f.book("fm-cap-more-"+itoa(i), models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "more-0.epub")})
			f.book("fm-cap-more2-"+itoa(i), models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "more-1.epub")})
			f.book("fm-cap-more3-"+itoa(i), models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "more-2.epub")})
			f.book("fm-cap-more4-"+itoa(i), models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "more-3.epub")})
			break
		}
	}
	// 4 rows now (the first batch was forgotten, so 4 new ones): one over the cap.
	rec := f.apply("ebook", 0)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("one over the cap: status %d, want 413: %s", rec.Code, rec.Body.String())
	}
	if got := decodeForget(t, f.call(`{"format":"ebook"}`)); got.Files != 4 {
		t.Fatalf("a refused batch removed rows: %d left, want 4", got.Files)
	}
}

func TestForgetMissingNarrowsByAuthor(t *testing.T) {
	f := newForgetFixture(t)
	mine := f.book("fm-author-a", models.MediaTypeEbook, 0, map[string]string{"ebook": filepath.Join(f.root, "a.epub")})
	other := &models.Author{ForeignID: "OL-FM-B", Name: "Other", SortName: "Other", MetadataProvider: "openlibrary", Monitored: true}
	if err := db.NewAuthorRepo(f.dbh).Create(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	theirs := &models.Book{ForeignID: "fm-author-b", AuthorID: other.ID, Title: "b", SortTitle: "b", Status: models.BookStatusWanted, Monitored: true, MediaType: models.MediaTypeEbook}
	if err := f.books.Create(t.Context(), theirs); err != nil {
		t.Fatal(err)
	}
	if err := f.books.AddBookFile(t.Context(), theirs.ID, "ebook", filepath.Join(f.root, "b.epub")); err != nil {
		t.Fatal(err)
	}
	rec := f.apply("ebook", f.author.ID)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if f.fileCount(mine.ID) != 0 || f.fileCount(theirs.ID) != 1 {
		t.Fatalf("author filter: mine=%d theirs=%d", f.fileCount(mine.ID), f.fileCount(theirs.ID))
	}
}

// Under tenancy a non admin caller reaching the handler directly still only
// sees their own books. The route is admin only; this pins the scope helper.
func TestForgetMissingIsScopedToTheCallersBooks(t *testing.T) {
	auth.SetEnforceTenancyForTests(t, true)
	f := newForgetFixture(t)
	users := db.NewUserRepo(f.dbh)
	u7, err := users.Create(t.Context(), "u7", "x")
	if err != nil {
		t.Fatal(err)
	}
	u8, err := users.Create(t.Context(), "u8", "x")
	if err != nil {
		t.Fatal(err)
	}
	f.role, f.ctxUser = auth.RoleUser, u7.ID
	own := f.book("fm-own", models.MediaTypeEbook, u7.ID, map[string]string{"ebook": filepath.Join(f.root, "own.epub")})
	foreign := f.book("fm-foreign", models.MediaTypeEbook, u8.ID, map[string]string{"ebook": filepath.Join(f.root, "foreign.epub")})

	rec := f.apply("ebook", 0)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if f.fileCount(own.ID) != 0 || f.fileCount(foreign.ID) != 1 {
		t.Fatalf("scope: own=%d foreign=%d, want 0 and 1", f.fileCount(own.ID), f.fileCount(foreign.ID))
	}
}

func TestForgetMissingRejectsABadFormat(t *testing.T) {
	f := newForgetFixture(t)
	for _, body := range []string{`{}`, `{"format":"pdf"}`, `not json`} {
		if rec := f.call(body); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status %d, want 400", body, rec.Code)
		}
	}
}

// A file that reappears between the dry run's count and the removal keeps its row.
func TestForgetMissingRechecksTheFileBeforeDroppingTheRow(t *testing.T) {
	f := newForgetFixture(t)
	back := filepath.Join(f.root, "back.epub")
	b := f.book("fm-back", models.MediaTypeEbook, 0, map[string]string{"ebook": back})
	forgetMissingClassified = func() {
		if err := os.WriteFile(back, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { forgetMissingClassified = nil })

	if rec := f.apply("ebook", 0); rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if f.fileCount(b.ID) != 1 {
		t.Fatal("a file that came back lost its row")
	}
}
