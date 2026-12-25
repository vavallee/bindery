package api

import (
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// Interactive search does not read the wanted book's own title as another
// language (#4273): an English book titled with a lower case Spanish article
// keeps its release in the main list under an English profile, and a German
// release of another book is still filtered.
func TestSearchBook_OwnTitleWordsAreNotForeignEvidence(t *testing.T) {
	f := newGrabSecFixture(t)
	profiles := db.NewMetadataProfileRepo(f.database)
	profile, err := profiles.GetByID(f.ctx, models.DefaultMetadataProfileID)
	if err != nil || profile == nil {
		t.Fatalf("default profile: %v", err)
	}
	profile.AllowedLanguages = "eng"
	if err := profiles.Update(f.ctx, profile); err != nil {
		t.Fatal(err)
	}
	book := regrabOwnedBook(t, f.database, f.books, "owntitle", f.bob)
	book.Title = "Los Alamos: las Cruces"
	if err := f.books.Update(f.ctx, book); err != nil {
		t.Fatal(err)
	}
	s := droppedSearcher{results: map[string][]newznab.SearchResult{models.MediaTypeEbook: {
		{GUID: "own", Title: "Writer - Los Alamos - las Cruces epub", NZBURL: "https://x/own"},
		{GUID: "ger", Title: "Writer - Kinder des Nebels epub", NZBURL: "https://x/ger"},
	}}}
	settings := db.NewSettingsRepo(f.database)
	h := NewIndexerHandler(db.NewIndexerRepo(f.database), f.books, db.NewAuthorRepo(f.database),
		profiles, s, settings, db.NewBlocklistRepo(f.database))
	resp := searchBookWith(t, h, book, f.bob, auth.RoleUser)

	if len(resp.Results) != 1 || resp.Results[0].GUID != "own" {
		t.Fatalf("results = %+v, want only the book's own release", resp.Results)
	}
	if len(resp.Filtered) != 1 {
		t.Fatalf("filtered = %+v, want the German release", resp.Filtered)
	}
}
