package api

import (
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics/metricstest"
	"github.com/vavallee/bindery/internal/models"
)

func fromFilteredCount(t *testing.T, stage string) float64 {
	return metricstest.Value(t, "bindery_grabs_from_filtered_total", map[string]string{"stage": stage})
}

// TestSearchBook_CountsLanguageDrops: the interactive search counts the
// releases the language filter removes, by name tag.
func TestSearchBook_CountsLanguageDrops(t *testing.T) {
	f := newGrabSecFixture(t)
	if err := db.NewSettingsRepo(f.database).Set(f.ctx, "search.preferredLanguage", "en"); err != nil {
		t.Fatal(err)
	}
	book := regrabOwnedBook(t, f.database, f.books, "lang-metric", f.bob)
	s := droppedSearcher{results: map[string][]newznab.SearchResult{models.MediaTypeEbook: {
		{GUID: "m-en", Title: "Some Book ENGLISH epub", NZBURL: "https://x/en"},
		{GUID: "m-de", Title: "Some Book GERMAN epub", NZBURL: "https://x/de"},
	}}}
	before := metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": "language", "reason": "language_tag"})

	f.searchBookFiltered(t, s, book, f.bob, auth.RoleUser)

	if got := metricstest.Value(t, "bindery_search_releases_dropped_total", map[string]string{"stage": "language", "reason": "language_tag"}) - before; got != 1 {
		t.Errorf("language_tag drops moved by %v, want 1", got)
	}
}

// TestFilteredStage_IsPerOwner: the stage a grab sees is the grabbing user's
// own latest search, so a search by another user, interleaved in either order,
// can neither add nor remove a from Filtered count.
func TestFilteredStage_IsPerOwner(t *testing.T) {
	r := NewSearchResultRegistry()
	res := func(guid string) []newznab.SearchResult {
		return []newznab.SearchResult{{GUID: guid, NZBURL: "https://x/" + guid}}
	}
	drop := func(guid, stage string) []indexer.DroppedRelease {
		return []indexer.DroppedRelease{{Result: res(guid)[0], Stage: stage}}
	}

	r.remember(1, res("x"))
	r.rememberFiltered(2, drop("x", indexer.StageRelevance))
	if got := r.filteredStage(1, "x"); got != "" {
		t.Errorf("owner 1 kept x, but another owner's drop gave it stage %q", got)
	}
	if got := r.filteredStage(2, "x"); got != indexer.StageRelevance {
		t.Errorf("owner 2 dropped x, stage = %q", got)
	}

	r.rememberFiltered(1, drop("x", indexer.StageLanguage))
	r.remember(2, res("x"))
	if got := r.filteredStage(1, "x"); got != indexer.StageLanguage {
		t.Errorf("another owner keeping x erased owner 1's stage: %q", got)
	}
	if got := r.filteredStage(2, "x"); got != "" {
		t.Errorf("owner 2 kept x again, stage = %q", got)
	}
	// The release itself is still one entry any search can have refreshed.
	if _, ok := r.lookup("x"); !ok {
		t.Error("the release data must stay grabbable")
	}
	if got := r.filteredStage(3, "x"); got != "" {
		t.Errorf("an owner who never searched x has stage %q", got)
	}
}

// TestFilteredMarks_StayBounded: marks are capped like the entries.
func TestFilteredMarks_StayBounded(t *testing.T) {
	r := NewSearchResultRegistry()
	r.max = 100
	for i := 0; i < 1000; i++ {
		g := "g" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26))
		r.rememberFiltered(int64(i%7), []indexer.DroppedRelease{{Result: newznab.SearchResult{GUID: g}, Stage: indexer.StageRelevance}})
	}
	if len(r.marks) > r.max {
		t.Errorf("marks = %d, want at most %d", len(r.marks), r.max)
	}
}

// TestQueueGrab_FromFilteredIgnoresOtherUsersSearches drives the handler: bob's
// search kept a release, alice's later search dropped it, and bob's grab of it
// is an ordinary grab. The mirror case: alice's drop stands after bob's later
// search keeps the release, and her grab counts under the stage that dropped
// it for her.
func TestQueueGrab_FromFilteredIgnoresOtherUsersSearches(t *testing.T) {
	f := newGrabSecFixture(t)
	bobBook := regrabOwnedBook(t, f.database, f.books, "ff-bob", f.bob)
	aliceBook := regrabOwnedBook(t, f.database, f.books, "ff-alice", f.alice)
	keep := func(guid string) droppedSearcher {
		return droppedSearcher{results: map[string][]newznab.SearchResult{models.MediaTypeEbook: {f.droppedRelease(guid, "Lee Child - One Shot (epub)", "", "").Result}}}
	}
	drop := func(guid string) droppedSearcher {
		return droppedSearcher{dropped: map[string][]indexer.DroppedRelease{models.MediaTypeEbook: {f.droppedRelease(guid, "Lee Child - One Shot (epub)", indexer.StageRelevance, "r")}}}
	}
	grab := func(uid int64, book *models.Book, guid string) {
		t.Helper()
		rec := f.grabAs(uid, auth.RoleUser, map[string]any{"guid": guid, "title": "t", "nzbUrl": "x", "indexerId": f.indexerID, "bookId": book.ID})
		if rec.Code != 202 {
			t.Fatalf("grab %s as %d: %d %s", guid, uid, rec.Code, rec.Body.String())
		}
	}

	// Case 1: bob keeps X1, alice drops X1, bob grabs it.
	f.searchBookFiltered(t, keep("x1"), bobBook, f.bob, auth.RoleUser)
	f.searchBookFiltered(t, drop("x1"), aliceBook, f.alice, auth.RoleUser)
	before := fromFilteredCount(t, "relevance")
	grab(f.bob, bobBook, "x1")
	if got := fromFilteredCount(t, "relevance") - before; got != 0 {
		t.Errorf("bob's grab of a release his search kept counted %v from Filtered because alice's search dropped it", got)
	}

	// Case 2: alice drops X2, bob keeps X2 afterwards, alice grabs it.
	f.searchBookFiltered(t, drop("x2"), aliceBook, f.alice, auth.RoleUser)
	f.searchBookFiltered(t, keep("x2"), bobBook, f.bob, auth.RoleUser)
	before = fromFilteredCount(t, "relevance")
	grab(f.alice, aliceBook, "x2")
	if got := fromFilteredCount(t, "relevance") - before; got != 1 {
		t.Errorf("alice's grab out of her own Filtered list counted %v, want 1, after bob's search kept the release", got)
	}
}
