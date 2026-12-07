package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// Interactive search keeps releases in a book's locked language in the main
// list, as import accepts the file (#4383). Every other language is filtered as
// before, and a profile that allows any language is not narrowed by the lock.
func TestSearchBook_LockedBookLanguage(t *testing.T) {
	cases := []struct {
		name      string
		profile   string
		preferred string
		locked    bool
		want      []string
	}{
		{"locked adds to the profile", "eng", "", true, []string{"en", "es"}},
		{"unlocked adds nothing", "eng", "", false, []string{"en"}},
		{"any language profile stays open", "any", "", true, []string{"de", "en", "es"}},
		{"preferred English plus lock", "any", "en", true, []string{"en", "es"}},
		{"preferred English without a lock", "any", "en", false, []string{"en"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newGrabSecFixture(t)
			profiles := db.NewMetadataProfileRepo(f.database)
			profile, err := profiles.GetByID(f.ctx, models.DefaultMetadataProfileID)
			if err != nil || profile == nil {
				t.Fatalf("default profile: %v", err)
			}
			profile.AllowedLanguages = tc.profile
			if err := profiles.Update(f.ctx, profile); err != nil {
				t.Fatal(err)
			}
			settings := db.NewSettingsRepo(f.database)
			if tc.preferred != "" {
				if err := settings.Set(f.ctx, "search.preferredLanguage", tc.preferred); err != nil {
					t.Fatal(err)
				}
			}
			book := regrabOwnedBook(t, f.database, f.books, "locklang", f.bob)
			book.Language = "spa"
			if tc.locked {
				book.LockField(models.BookFieldLanguage)
			}
			if err := f.books.Update(f.ctx, book); err != nil {
				t.Fatal(err)
			}
			s := droppedSearcher{results: map[string][]newznab.SearchResult{models.MediaTypeEbook: {
				{GUID: "en", Title: "Some Book ENGLISH epub", NZBURL: "https://x/en"},
				{GUID: "es", Title: "Some Book SPANISH epub", NZBURL: "https://x/es"},
				{GUID: "de", Title: "Some Book GERMAN epub", NZBURL: "https://x/de"},
			}}}

			h := NewIndexerHandler(db.NewIndexerRepo(f.database), f.books, db.NewAuthorRepo(f.database),
				profiles, s, settings, db.NewBlocklistRepo(f.database))
			resp := searchBookWith(t, h, book, f.bob, auth.RoleUser)

			var got []string
			for _, r := range resp.Results {
				got = append(got, r.GUID)
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("results = %v, want %v", got, tc.want)
			}
			if len(resp.Filtered) != 3-len(tc.want) {
				t.Errorf("filtered = %+v, want %d", resp.Filtered, 3-len(tc.want))
			}
		})
	}
}

func searchBookWith(t *testing.T, h *IndexerHandler, book *models.Book, uid int64, role string) filteredResp {
	t.Helper()
	id := strconv.FormatInt(book.ID, 10)
	rec := httptest.NewRecorder()
	req := withURLParam(httptest.NewRequest(http.MethodGet, "/indexer/book/"+id+"/search", nil), "id", id)
	h.SearchBook(rec, asRole(req, uid, role))
	if rec.Code != http.StatusOK {
		t.Fatalf("search: got %d: %s", rec.Code, rec.Body.String())
	}
	var out filteredResp
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}
