package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

type mergeFixture struct {
	t       *testing.T
	conn    *sql.DB
	books   *db.BookRepo
	authors *db.AuthorRepo
	h       *BookHandler
	author  *models.Author
	alice   *db.User
	bob     *db.User
}

func newMergeFixture(t *testing.T) *mergeFixture {
	t.Helper()
	conn, err := db.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	ctx := context.Background()
	f := &mergeFixture{t: t, conn: conn, books: db.NewBookRepo(conn), authors: db.NewAuthorRepo(conn)}
	f.h = NewBookHandler(f.books, nil, db.NewHistoryRepo(conn), nil)
	users := db.NewUserRepo(conn)
	if f.alice, err = users.Create(ctx, "alice", "x"); err != nil {
		t.Fatal(err)
	}
	if f.bob, err = users.Create(ctx, "bob", "x"); err != nil {
		t.Fatal(err)
	}
	f.author = &models.Author{ForeignID: "OL-ME-A", Name: "Philip Reeve", SortName: "Reeve, Philip", MetadataProvider: "openlibrary", Monitored: true}
	if err := f.authors.Create(ctx, f.author); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *mergeFixture) book(foreignID, title string, owner int64) *models.Book {
	f.t.Helper()
	b := &models.Book{ForeignID: foreignID, AuthorID: f.author.ID, Title: title, SortTitle: title,
		Status: models.BookStatusWanted, Monitored: true, OwnerUserID: owner, MediaType: models.MediaTypeEbook}
	if err := f.books.Create(context.Background(), b); err != nil {
		f.t.Fatal(err)
	}
	return b
}

func (f *mergeFixture) merge(uid int64, role string, loserID, winnerID int64, extra string) *httptest.ResponseRecorder {
	f.t.Helper()
	body := fmt.Sprintf(`{"winnerId":%d%s}`, winnerID, extra)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/book/"+strconv.FormatInt(loserID, 10)+"/merge", strings.NewReader(body))
	req = req.WithContext(auth.WithUserRole(auth.WithUserID(req.Context(), uid), role))
	rec := httptest.NewRecorder()
	f.h.Merge(rec, withURLParam(req, "id", strconv.FormatInt(loserID, 10)))
	return rec
}

func (f *mergeFixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.conn.QueryRow(q, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func decodeMerge(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestBookMerge_MergesAndSaysItCannotBeUndone(t *testing.T) {
	f := newMergeFixture(t)
	winner := f.book("OL5826863W", "Mortal Engines", 0)
	loser := f.book("OL20100217W", "Macchine mortali", 0)
	if _, err := f.conn.Exec(`INSERT INTO editions (foreign_id, book_id, title) VALUES ('OL27280253M', ?, 'Macchine mortali')`, loser.ID); err != nil {
		t.Fatal(err)
	}

	rec := f.merge(1, auth.RoleAdmin, loser.ID, winner.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	out := decodeMerge(t, rec)
	if out["merged"] != true || out["undoable"] != false || !strings.Contains(out["note"].(string), "cannot be undone") {
		t.Errorf("response = %v, want merged, not undoable, with the note", out)
	}
	book := out["book"].(map[string]any)
	if int64(book["id"].(float64)) != winner.ID || book["title"] != "Mortal Engines" {
		t.Errorf("book = %v, want the winner with its own title", book)
	}
	if f.count(`SELECT COUNT(*) FROM books WHERE id = ?`, loser.ID) != 0 {
		t.Error("loser still exists")
	}
	if f.count(`SELECT COUNT(*) FROM editions WHERE book_id = ?`, winner.ID) != 1 {
		t.Error("loser's edition did not move")
	}
	if f.count(`SELECT COUNT(*) FROM history WHERE book_id = ? AND event_type = 'bookMerged'`, winner.ID) != 1 {
		t.Error("no history event on the winner")
	}
	plan := out["plan"].(map[string]any)
	if plan["loserTitle"] != "Macchine mortali" {
		t.Errorf("plan = %v, want the loser's title recorded", plan)
	}
}

func TestBookMerge_DryRunReportsAndChangesNothing(t *testing.T) {
	f := newMergeFixture(t)
	winner := f.book("OL-W", "Mortal Engines", 0)
	loser := f.book("OL-L", "Macchine mortali", 0)
	if _, err := f.conn.Exec(`INSERT INTO editions (foreign_id, book_id, title) VALUES ('ed1', ?, 'x')`, loser.ID); err != nil {
		t.Fatal(err)
	}

	rec := f.merge(1, auth.RoleAdmin, loser.ID, winner.ID, `,"dryRun":true`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	out := decodeMerge(t, rec)
	plan := out["plan"].(map[string]any)
	if out["dryRun"] != true || out["merged"] != false || len(plan["moved"].([]any)) == 0 {
		t.Errorf("dry run = %v, want what would move", out)
	}
	if f.count(`SELECT COUNT(*) FROM books WHERE id = ?`, loser.ID) != 1 || f.count(`SELECT COUNT(*) FROM merged_books`) != 0 {
		t.Error("dry run changed data")
	}

	// A dry run of a merge that would be refused lists the refusals, 200.
	if _, err := f.conn.Exec(`UPDATE books SET excluded = 1 WHERE id = ?`, loser.ID); err != nil {
		t.Fatal(err)
	}
	rec = f.merge(1, auth.RoleAdmin, loser.ID, winner.ID, `,"dryRun":true`)
	out = decodeMerge(t, rec)
	refusals, _ := out["plan"].(map[string]any)["refusals"].([]any)
	if rec.Code != http.StatusOK || len(refusals) != 1 || refusals[0].(map[string]any)["code"] != db.MergeRefusalExcluded {
		t.Errorf("dry run of a refused merge = %d %v", rec.Code, out)
	}
}

func TestBookMerge_Refusals(t *testing.T) {
	f := newMergeFixture(t)
	a := f.book("OL-A", "A", 0)
	b := f.book("OL-B", "B", 0)

	cases := []struct {
		name string
		prep func()
		code string
	}{
		{"itself", func() {}, db.MergeRefusalSameBook},
		{"different author", func() {
			au := &models.Author{ForeignID: "OL-OTHER-A", Name: "Other", SortName: "Other", MetadataProvider: "openlibrary", Monitored: true}
			if err := f.authors.Create(context.Background(), au); err != nil {
				t.Fatal(err)
			}
			f.conn.Exec(`UPDATE books SET author_id = ? WHERE id = ?`, au.ID, b.ID)
		}, db.MergeRefusalAuthor},
		{"both have files", func() {
			f.conn.Exec(`UPDATE books SET author_id = ? WHERE id = ?`, f.author.ID, b.ID)
			f.conn.Exec(`INSERT INTO book_files (book_id, format, path) VALUES (?, 'ebook', '/a.epub'), (?, 'ebook', '/b.epub')`, a.ID, b.ID)
		}, db.MergeRefusalBothHaveFiles},
		{"different language", func() {
			f.conn.Exec(`DELETE FROM book_files`)
			f.conn.Exec(`UPDATE books SET language = 'eng' WHERE id = ?`, a.ID)
			f.conn.Exec(`UPDATE books SET language = 'ita' WHERE id = ?`, b.ID)
		}, db.MergeRefusalLanguage},
	}
	for _, tc := range cases {
		tc.prep()
		loser, winner := b.ID, a.ID
		if tc.name == "itself" {
			loser = a.ID
		}
		rec := f.merge(1, auth.RoleAdmin, loser, winner, "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s: status %d, want 409: %s", tc.name, rec.Code, rec.Body.String())
		}
		out := decodeMerge(t, rec)
		refusals := out["plan"].(map[string]any)["refusals"].([]any)
		found := false
		for _, r := range refusals {
			found = found || r.(map[string]any)["code"] == tc.code
		}
		if !found || out["error"] == "" || out["merged"] != false {
			t.Errorf("%s: response %v lacks the %s refusal", tc.name, out, tc.code)
		}
		if f.count(`SELECT COUNT(*) FROM books`) != 2 {
			t.Fatalf("%s: a refused merge deleted a book", tc.name)
		}
	}

	// The language refusal is lifted by the confirm flag, and only it.
	rec := f.merge(1, auth.RoleAdmin, b.ID, a.ID, `,"confirmLanguage":true`)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirmed language merge: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBookMerge_BadRequests(t *testing.T) {
	f := newMergeFixture(t)
	a := f.book("OL-A", "A", 0)

	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
	req = req.WithContext(auth.WithUserRole(req.Context(), auth.RoleAdmin))
	rec := httptest.NewRecorder()
	f.h.Merge(rec, withURLParam(req, "id", strconv.FormatInt(a.ID, 10)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("no winnerId: %d, want 400", rec.Code)
	}
	if rec := f.merge(1, auth.RoleAdmin, a.ID, 99999, ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing winner: %d, want 404", rec.Code)
	}
	if rec := f.merge(1, auth.RoleAdmin, 99999, a.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("missing loser: %d, want 404", rec.Code)
	}
}

// Two users: books of different owners are never merged, and a user cannot
// reach another user's book through either id.
func TestBookMerge_TenancyAcrossTwoUsers(t *testing.T) {
	f := newMergeFixture(t)
	auth.SetEnforceTenancyForTests(t, true)
	a1 := f.book("OL-A1", "Alice one", f.alice.ID)
	a2 := f.book("OL-A2", "Alice two", f.alice.ID)
	b1 := f.book("OL-B1", "Bob one", f.bob.ID)

	if rec := f.merge(1, auth.RoleAdmin, b1.ID, a1.ID, ""); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), db.MergeRefusalOwner) {
		t.Errorf("admin merging bob's book into alice's: %d %s, want 409 different_owner", rec.Code, rec.Body.String())
	}
	if rec := f.merge(f.bob.ID, auth.RoleUser, a2.ID, b1.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("bob merging alice's book: %d, want 404", rec.Code)
	}
	if rec := f.merge(f.bob.ID, auth.RoleUser, b1.ID, a1.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("bob naming alice's book as the winner: %d, want 404", rec.Code)
	}
	if f.count(`SELECT COUNT(*) FROM books`) != 3 {
		t.Fatal("a refused merge changed the library")
	}
	// Within one owner it goes through, and the tombstone is alice's only.
	if rec := f.merge(1, auth.RoleAdmin, a2.ID, a1.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("admin merging two of alice's books: %d %s", rec.Code, rec.Body.String())
	}
	ctx := context.Background()
	if m, _ := f.books.IsMergedAway(ctx, f.alice.ID, "OL-A2"); !m {
		t.Error("alice's tombstone missing")
	}
	if m, _ := f.books.IsMergedAway(ctx, f.bob.ID, "OL-A2"); m {
		t.Error("alice's tombstone blocks bob")
	}
}

// A refresh after a merge must not create the loser again (#1358).
func TestBookMerge_AuthorRefreshDoesNotRecreateTheLoser(t *testing.T) {
	f := newMergeFixture(t)
	winner := f.book("OL5826863W", "Mortal Engines", 0)
	loser := f.book("OL20100217W", "Macchine mortali", 0)
	if rec := f.merge(1, auth.RoleAdmin, loser.ID, winner.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("merge: %d %s", rec.Code, rec.Body.String())
	}

	provider := &stubMetaProvider{works: []models.Book{
		{ForeignID: "OL5826863W", Title: "Mortal Engines", SortTitle: "Mortal Engines", Language: "eng", Status: models.BookStatusWanted, MetadataProvider: "openlibrary", Genres: []string{}},
		{ForeignID: "OL20100217W", Title: "Macchine mortali", SortTitle: "Macchine mortali", Language: "eng", Status: models.BookStatusWanted, MetadataProvider: "openlibrary", Genres: []string{}},
	}}
	ah := NewAuthorHandler(f.authors, nil, f.books, nil, metadata.NewAggregator(provider), nil, db.NewMetadataProfileRepo(f.conn), nil)
	ah.FetchAuthorBooks(f.author, false, "")

	if n := f.count(`SELECT COUNT(*) FROM books WHERE foreign_id = 'OL20100217W'`); n != 0 {
		t.Fatalf("the refresh created the merged book again (%d rows)", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM books WHERE author_id = ?`, f.author.ID); n != 1 {
		t.Errorf("author has %d books, want only the winner", n)
	}
	if sum := ah.syncSummaries.get(f.author.ID); sum == nil || sum.Failed != 0 {
		t.Errorf("sync summary = %+v, want the merged work not counted as a failure", sum)
	}
}

// Recommendation add for an id the user merged away answers 409, not a 500.
func TestBookMerge_RecommendationAddAnswersConflict(t *testing.T) {
	f := covSrNewRecFixture(t)
	ctx := context.Background()
	author := &models.Author{ForeignID: "OL-RM-A", Name: "Named Author", SortName: "Author, Named", MetadataProvider: "openlibrary", Monitored: true}
	if err := f.authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	mk := func(fid, title string) *models.Book {
		b := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: title, SortTitle: title, Status: models.BookStatusWanted,
			Monitored: true, MediaType: models.MediaTypeEbook, Genres: []string{}}
		if err := f.books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	winner, loser := mk("OL-RM-W", "Winner"), mk("OL-RM-L", "Loser")
	if _, err := f.books.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}
	rows := f.seed(t, 1, models.RecommendationCandidate{ForeignID: "OL-RM-L", RecType: models.RecTypeAuthorNew, Title: "Loser",
		AuthorName: "Named Author", MediaType: models.MediaTypeEbook, Score: 1})

	rec := httptest.NewRecorder()
	f.h.Add(rec, covSrRecRequest(http.MethodPost, "/", "", 1, "", map[string]string{"id": strconv.FormatInt(rows[0].ID, 10)}))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "merged") {
		t.Errorf("status %d body %s, want 409 saying the book was merged", rec.Code, rec.Body.String())
	}
	if got, _ := f.books.GetByForeignID(ctx, "OL-RM-L"); got != nil {
		t.Errorf("the add created the merged book again: %+v", got)
	}
}

// The user who merges is recorded on the tombstones and in the history event.
func TestBookMerge_RecordsTheActor(t *testing.T) {
	f := newMergeFixture(t)
	winner := f.book("OL-AC-W", "Winner", 0)
	loser := f.book("OL-AC-L", "Loser", 0)
	if rec := f.merge(f.alice.ID, auth.RoleAdmin, loser.ID, winner.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("merge: %d %s", rec.Code, rec.Body.String())
	}
	if n := f.count(`SELECT COUNT(*) FROM merged_books WHERE merged_by_user_id = ?`, f.alice.ID); n == 0 {
		t.Error("the tombstone does not name the user who merged")
	}
	var data string
	if err := f.conn.QueryRow(`SELECT data FROM history WHERE book_id = ? AND event_type = 'bookMerged'`, winner.ID).Scan(&data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(data, `"mergedByName":"alice"`) {
		t.Errorf("history data %s does not name the user who merged", data)
	}
}

// With two users, a merge in the shared scope answers Add Book for both of
// them with the winner, and Create refuses the id for both (the same rule).
func TestBookMerge_SharedTombstoneCoversBothUsers(t *testing.T) {
	f := newMergeFixture(t)
	auth.SetEnforceTenancyForTests(t, true)
	winner := f.book("OL-SS-W", "Winner", 0)
	loser := f.book("OL-SS-L", "Loser", 0)
	if rec := f.merge(1, auth.RoleAdmin, loser.ID, winner.ID, ""); rec.Code != http.StatusOK {
		t.Fatalf("merge: %d %s", rec.Code, rec.Body.String())
	}
	ctx := context.Background()
	for _, uid := range []int64{f.alice.ID, f.bob.ID} {
		if w, err := f.books.MergedWinnerVisibleTo(ctx, "OL-SS-L", uid); err != nil || w == nil || w.ID != winner.ID {
			t.Errorf("user %d: MergedWinnerVisibleTo = %+v, %v", uid, w, err)
		}
		again := &models.Book{ForeignID: "OL-SS-L", AuthorID: f.author.ID, Title: "x", Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, OwnerUserID: uid}
		if err := f.books.Create(ctx, again); !errors.Is(err, db.ErrBookMergedAway) {
			t.Errorf("user %d: Create = %v, want ErrBookMergedAway", uid, err)
		}
	}
}

// Add Book for an id the user merged away answers with the surviving book
// instead of creating the merged one again (#1358).
func TestBookMerge_AddBookAnswersWithTheWinner(t *testing.T) {
	f := newTenancyFixture(t, false, duneAudiobookProvider())
	ctx := context.Background()
	author := &models.Author{ForeignID: "OL-SHARED-A", Name: "Frank Herbert", SortName: "Herbert, Frank", MetadataProvider: "openlibrary"}
	if err := f.authors.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	mk := func(fid, title string) *models.Book {
		b := &models.Book{ForeignID: fid, Title: title, SortTitle: title, AuthorID: author.ID, Status: models.BookStatusWanted,
			Monitored: true, Genres: []string{}, MediaType: models.MediaTypeEbook}
		if err := f.books.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	winner := mk("OL-DUNE-OTHER-W", "Dune Messiah Omnibus")
	loser := mk("OL-DUNE-W", "Dune")
	if _, err := f.books.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}

	_, err := f.h.addBookCore(f.adminCtx(), duneAddParams)
	var inLibrary *bookInLibraryError
	if !errors.As(err, &inLibrary) || inLibrary.Book == nil || inLibrary.Book.ID != winner.ID {
		t.Fatalf("addBookCore err = %v, want already in library naming the winner %d", err, winner.ID)
	}
	if got, _ := f.books.GetByForeignID(ctx, "OL-DUNE-W"); got != nil {
		t.Errorf("Add Book created the merged book again: %+v", got)
	}
}

// A series fill must not create an entry the user merged into another book. It
// links the book it was merged into to the slot instead (#1358).
func TestBookMerge_SeriesFillLinksTheWinnerInsteadOfRecreatingTheLoser(t *testing.T) {
	catalog := expanseCatalog()
	h, seriesRepo, authorRepo, bookRepo := profileSeriesFixture(t, catalog, newMockBookSearcher())
	ctx := context.Background()
	series := linkedSeries(t, seriesRepo, catalog)
	author := &models.Author{ForeignID: "hc:james-s-a-corey", Name: "James S. A. Corey", SortName: "Corey, James S. A.", MetadataProvider: "hardcover"}
	if err := authorRepo.Create(ctx, author); err != nil {
		t.Fatal(err)
	}
	mk := func(fid, title string) *models.Book {
		b := &models.Book{ForeignID: fid, AuthorID: author.ID, Title: title, SortTitle: title, Status: models.BookStatusWanted,
			Monitored: true, MediaType: models.MediaTypeEbook, Genres: []string{}, MetadataProvider: "hardcover"}
		if err := bookRepo.Create(ctx, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	winner := mk("hc:origin-volume", "Origin Volume")
	loser := mk("hc:leviathan-wakes", "Il risveglio del Leviatano")
	if _, err := bookRepo.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.Fill(rec, withURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/series/1/fill", nil), "id", strconv.FormatInt(series.ID, 10)))
	if rec.Code != http.StatusOK {
		t.Fatalf("fill: %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := bookRepo.GetByForeignID(ctx, "hc:leviathan-wakes"); got != nil {
		t.Fatalf("the fill created the merged book again: %+v", got)
	}
	linked, err := seriesRepo.GetSeriesIDsForBook(ctx, winner.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, id := range linked {
		found = found || id == series.ID
	}
	if !found {
		t.Errorf("the winner is not linked into the series the merged entry belonged to: %+v", linked)
	}
}
