package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/searchruns"
)

type nopBookSearcher struct{}

func (nopBookSearcher) SearchAndGrabBook(context.Context, models.Book) {}

// The bulk handler main builds must carry the repositories its search gate
// reads. Both checks fail open when their repository is missing, so dropping
// one from the constructor would quietly bring back "search started" with no
// download client (#4656) or with auto grab off (#2669). This posts a Wanted
// search through the same constructor main uses.
func TestNewBulkHandler_WiresTheSearchGate(t *testing.T) {
	cases := []struct {
		name     string
		autoGrab string
		client   bool
		wantCode string
	}{
		{"no enabled download client", "true", false, "no_download_client"},
		{"auto grab off", "false", true, "auto_grab_disabled"},
		{"client enabled, auto grab on", "true", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database, err := db.OpenMemory()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = database.Close() })
			ctx := context.Background()
			authors := db.NewAuthorRepo(database)
			books := db.NewBookRepo(database)
			settings := db.NewSettingsRepo(database)
			clients := db.NewDownloadClientRepo(database)
			if err := settings.Set(ctx, "autoGrab.enabled", tc.autoGrab); err != nil {
				t.Fatal(err)
			}
			if tc.client {
				if err := clients.Create(ctx, &models.DownloadClient{
					Name: "sab", Type: "sabnzbd", Host: "127.0.0.1", Port: 1, Enabled: true,
					EnabledForBooks: true, EnabledForAudiobooks: true,
				}); err != nil {
					t.Fatal(err)
				}
			}
			a := &models.Author{ForeignID: "OL-W-A", Name: "Frank Herbert", SortName: "Herbert, Frank", MetadataProvider: "openlibrary", Monitored: true}
			if err := authors.Create(ctx, a); err != nil {
				t.Fatal(err)
			}
			b := &models.Book{
				ForeignID: "OL-W-B", AuthorID: a.ID, Title: "Dune", SortTitle: "dune",
				Status: models.BookStatusWanted, Monitored: true, MetadataProvider: "openlibrary", Genres: []string{},
			}
			if err := books.Create(ctx, b); err != nil {
				t.Fatal(err)
			}

			h := newBulkHandler(ctx, bulkHandlerDeps{
				authors: authors, books: books, blocklist: db.NewBlocklistRepo(database),
				series: db.NewSeriesRepo(database), settings: settings, clients: clients,
				searcher: nopBookSearcher{}, runs: searchruns.NewStore(10, searchruns.DefaultTTL),
			})
			rec := httptest.NewRecorder()
			h.WantedBulk(rec, httptest.NewRequest(http.MethodPost, "/wanted/bulk",
				strings.NewReader(fmt.Sprintf(`{"ids":[%d],"action":"search"}`, b.ID))))
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var resp struct {
				Results map[string]struct {
					OK   bool   `json:"ok"`
					Code string `json:"code"`
				} `json:"results"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			got := resp.Results[fmt.Sprint(b.ID)]
			if got.Code != tc.wantCode || got.OK != (tc.wantCode == "") {
				t.Fatalf("result = %+v, want code %q", got, tc.wantCode)
			}
		})
	}
}
