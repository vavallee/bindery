package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// #4657: Add Author ranks by how well the name matches the query, so an author
// the user already has, stored under a name in another script, scored zero
// against a Latin query and came last, below small Latin duplicates. The rows
// already in the caller's library now come first, in the order the ranking gave
// them, and the rest keep their order. Another account sees the provider's
// ranking unchanged, because nothing is stamped for them.
func TestSearchAuthors_LibraryAuthorsComeFirst(t *testing.T) {
	database, aliceID, bobID, author, _ := seedLibraryStampFixture(t)
	works := func(n int) *models.AuthorStats { return &models.AuthorStats{BookCount: n} }
	p := &stubProvider{authors: []models.Author{
		{ForeignID: "OL-DUP", Name: "Haruki Murakami", Statistics: works(7)},
		{ForeignID: "OL-ALICE", Name: "村上春樹", Statistics: works(534)},
		{ForeignID: "OL-STRANGER", Name: "Murakami Haruki", Statistics: works(2)},
		{ForeignID: "hc:alice-author", Name: "むらかみ", Statistics: works(40)},
		{ForeignID: "OL-OTHER", Name: "Ryu Murakami", Statistics: works(90)},
	}}
	h := NewSearchHandler(metadata.NewAggregator(p), db.NewBookRepo(database), db.NewAuthorRepo(database))

	order := func(userID int64) []string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/search/author?term=Haruki+Murakami", nil).
			WithContext(auth.WithUserID(context.Background(), userID))
		h.SearchAuthors(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var got []map[string]any
		if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(got))
		for _, row := range got {
			id, _ := row["foreignAuthorId"].(string)
			if lib, ok := row["libraryAuthorId"].(float64); ok && int64(lib) != author.ID {
				t.Errorf("%s stamped with library id %v, want %d", id, lib, author.ID)
			}
			ids = append(ids, id)
		}
		return ids
	}

	bob := order(bobID)
	// The provider ranking as bob sees it: the two non Latin names score zero
	// and sink, larger catalogue first.
	wantBob := []string{"OL-DUP", "OL-STRANGER", "OL-OTHER", "OL-ALICE", "hc:alice-author"}
	if !slices.Equal(bob, wantBob) {
		t.Fatalf("bob's order = %v, want the unchanged ranking %v", bob, wantBob)
	}

	alice := order(aliceID)
	want := []string{"OL-ALICE", "hc:alice-author", "OL-DUP", "OL-STRANGER", "OL-OTHER"}
	if !slices.Equal(alice, want) {
		t.Fatalf("alice's order = %v, want her library rows first %v", alice, want)
	}
}

// The move must keep the ranking's order on every other row however long the
// list is: an unstable sort shuffles equal rows once there are more than a
// handful, and Add Author merges up to 20 OpenLibrary hits with the enrichers'.
// alice's list must be bob's list with her two library rows lifted out, in
// bob's order, and placed first.
func TestSearchAuthors_LibraryFirstKeepsTheRankingOrder(t *testing.T) {
	database, aliceID, bobID, _, _ := seedLibraryStampFixture(t)
	var authors []models.Author
	for i := 0; i < 40; i++ {
		authors = append(authors, models.Author{
			ForeignID:  "OL-" + strconv.Itoa(i),
			Name:       "Murakami " + strconv.Itoa(i),
			Statistics: &models.AuthorStats{BookCount: 100 - i},
		})
		switch i {
		case 17:
			authors = append(authors, models.Author{ForeignID: "OL-ALICE", Name: "村上春樹"})
		case 33:
			authors = append(authors, models.Author{ForeignID: "hc:alice-author", Name: "Murakami"})
		}
	}
	h := NewSearchHandler(metadata.NewAggregator(&stubProvider{authors: authors}), db.NewBookRepo(database), db.NewAuthorRepo(database))

	order := func(userID int64) []string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/search/author?term=Murakami", nil).
			WithContext(auth.WithUserID(context.Background(), userID))
		h.SearchAuthors(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var got []struct {
			ForeignID string `json:"foreignAuthorId"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		ids := make([]string, 0, len(got))
		for _, row := range got {
			ids = append(ids, row.ForeignID)
		}
		return ids
	}

	bob := order(bobID)
	var lib, rest []string
	for _, id := range bob {
		if id == "OL-ALICE" || id == "hc:alice-author" {
			lib = append(lib, id)
		} else {
			rest = append(rest, id)
		}
	}
	if len(lib) != 2 || len(bob) != 42 {
		t.Fatalf("precondition: bob's list has %d rows and library rows %v", len(bob), lib)
	}
	want := append(lib, rest...)
	if got := order(aliceID); !slices.Equal(got, want) {
		t.Fatalf("alice's order = %v\nwant %v", got, want)
	}
}
