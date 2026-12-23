package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
)

// #4440: an author created because a book was added is unmonitored unless
// author.monitor_on_book_add is on, and turning it on must not let a later
// refresh take in the rest of the bibliography.
func TestAddBookCore_MonitorOnBookAddSetting(t *testing.T) {
	no := false
	cases := []struct {
		name          string
		setting       string // "" leaves it unset
		bookMonitored *bool
		wantMonitored bool
		wantNewItems  string
	}{
		{"unset stays off", "", nil, false, models.AuthorMonitorNewItemsAll},
		{"false stays off", "false", nil, false, models.AuthorMonitorNewItemsAll},
		{"on monitors the author", "true", nil, true, models.AuthorMonitorNewItemsNone},
		// Library adoption and Match all ask for an unmonitored book.
		{"on leaves an import alone", "true", &no, false, models.AuthorMonitorNewItemsAll},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &worksCountingProvider{stubMetaProvider: &stubMetaProvider{
				author:      &models.Author{ForeignID: "OL4440A", Name: "Octavia Butler", Monitored: true, MetadataProvider: "openlibrary"},
				getBookByID: map[string]*models.Book{"OL4440W": {ForeignID: "OL4440W", Title: "Kindred", MetadataProvider: "openlibrary"}},
				works: []models.Book{
					{ForeignID: "OL4440W", Title: "Kindred", MetadataProvider: "openlibrary"},
					{ForeignID: "OL4441W", Title: "Wild Seed", MetadataProvider: "openlibrary"},
				},
			}}
			f := newCoreFixture(t, provider)
			settings := db.NewSettingsRepo(f.database)
			f.h.settings = settings
			ctx := context.Background()
			if tc.setting != "" {
				if err := settings.Set(ctx, SettingAuthorMonitorOnBookAdd, tc.setting); err != nil {
					t.Fatal(err)
				}
			}

			res, err := f.h.addBookCore(ctx, addBookParams{
				ForeignBookID: "OL4440W", ForeignAuthorID: "OL4440A", AuthorName: "Octavia Butler",
				Monitored: tc.bookMonitored,
			})
			if err != nil {
				t.Fatal(err)
			}
			author, err := f.authors.GetByID(ctx, res.Author.ID)
			if err != nil || author == nil {
				t.Fatalf("load author: %v", err)
			}
			if author.Monitored != tc.wantMonitored || author.MonitorNewItems != tc.wantNewItems {
				t.Fatalf("author monitored=%v newItems=%q, want %v %q", author.Monitored, author.MonitorNewItems, tc.wantMonitored, tc.wantNewItems)
			}

			// A refresh with the default monitor mode "all".
			f.h.RefreshAuthorBooks(author, false, "")
			books, err := f.books.ListByAuthorIncludingExcluded(ctx, author.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(books) != 1 {
				t.Fatalf("refresh left %d books, want only the added one: %+v", len(books), books)
			}
		})
	}
}

func TestAddManualBook_MonitorOnBookAddSetting(t *testing.T) {
	for _, setting := range []string{"false", "true"} {
		f := newManualBookFixture(t)
		ctx := context.Background()
		if err := f.h.settings.Set(ctx, SettingAuthorMonitorOnBookAdd, setting); err != nil {
			t.Fatal(err)
		}
		rec := f.post(t, ctx, map[string]any{"title": "The Last Church", "authorName": "Graham McNeill"})
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s: status %d: %s", setting, rec.Code, rec.Body.String())
		}
		authors, err := f.authors.List(ctx)
		if err != nil || len(authors) != 1 {
			t.Fatalf("%s: authors %v, %v", setting, authors, err)
		}
		if want := setting == "true"; authors[0].Monitored != want {
			t.Errorf("%s: author monitored=%v, want %v", setting, authors[0].Monitored, want)
		}
	}
}

func TestValidateSettingValue_MonitorOnBookAdd(t *testing.T) {
	for _, ok := range []string{"", "true", "false"} {
		if err := validateSettingValue(SettingAuthorMonitorOnBookAdd, ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	if err := validateSettingValue(SettingAuthorMonitorOnBookAdd, "yes"); err == nil {
		t.Error(`"yes" accepted`)
	}
}
