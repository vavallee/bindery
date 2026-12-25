package scheduler

import (
	"context"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/searchruns"
)

// #4656. A search that reaches the indexers but finds only releases no enabled
// download client can take finishes its run with an outcome the book page
// reads back to say why nothing was grabbed. The web UI matches these strings,
// so they are pinned here.
func TestSearchAndGrabBook_RunOutcomeWhenNoClientTakesTheRelease(t *testing.T) {
	cases := []struct {
		name   string
		client models.DownloadClient
		want   string
	}{
		{
			// The issue's protocol case: a client exists, but only for torrents,
			// and the indexer returned usenet releases.
			name: "torrent client, usenet releases",
			client: models.DownloadClient{
				Name: "qbit", Type: "qbittorrent", Host: "127.0.0.1", Port: 1, Enabled: true,
				EnabledForBooks: true, EnabledForAudiobooks: true,
			},
			want: OutcomeNoClientForProtocol,
		},
		{
			name: "usenet client not enabled for books",
			client: models.DownloadClient{
				Name: "sab", Type: "sabnzbd", Host: "127.0.0.1", Port: 1, Enabled: true,
				EnabledForBooks: false, EnabledForAudiobooks: true,
			},
			want: OutcomeNoClientForMediaType,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database, err := db.OpenMemory()
			if err != nil {
				t.Fatalf("OpenMemory: %v", err)
			}
			t.Cleanup(func() { database.Close() })
			ctx := context.Background()
			authors := db.NewAuthorRepo(database)
			books := db.NewBookRepo(database)
			clients := db.NewDownloadClientRepo(database)
			indexers := db.NewIndexerRepo(database)

			a := &models.Author{ForeignID: "OL-NC-A", Name: "Frank Herbert", SortName: "Herbert, Frank", MetadataProvider: "ol", Monitored: true}
			if err := authors.Create(ctx, a); err != nil {
				t.Fatal(err)
			}
			book := models.Book{
				ForeignID: "OL-NC-B", AuthorID: a.ID, Title: "Dune", SortTitle: "Dune",
				Status: models.BookStatusWanted, Genres: []string{}, MetadataProvider: "ol", Monitored: true,
				MediaType: models.MediaTypeEbook,
			}
			if err := books.Create(ctx, &book); err != nil {
				t.Fatal(err)
			}
			c := tc.client
			if err := clients.Create(ctx, &c); err != nil {
				t.Fatal(err)
			}
			idx := &models.Indexer{Name: "stub", Type: "newznab", URL: "http://127.0.0.1:1", Enabled: true}
			if err := indexers.Create(ctx, idx); err != nil {
				t.Fatal(err)
			}
			s := &Scheduler{
				searcher: &perFormatSearcher{byFormat: map[string][]newznab.SearchResult{
					models.MediaTypeEbook: {{
						GUID: "g-usenet", Title: "Frank Herbert Dune epub", NZBURL: "http://127.0.0.1:1/dune.nzb",
						Protocol: "usenet", IndexerID: &idx.ID, IndexerName: "stub", Size: 2 << 20,
					}},
				}},
				indexers: indexers, authors: authors, settings: db.NewSettingsRepo(database),
				blocklist: db.NewBlocklistRepo(database), downloads: db.NewDownloadRepo(database),
				clients: clients, profiles: db.NewMetadataProfileRepo(database),
			}
			store := searchruns.NewStore(10, searchruns.DefaultTTL)
			s.WithSearchRuns(store)
			rctx, id := runCtx(store, 0, book.ID)

			s.SearchAndGrabBook(rctx, book)

			r, _ := store.Get(id, 0)
			if r.State != searchruns.StateFinished || r.Outcome != tc.want {
				t.Fatalf("want finished/%q, got %+v", tc.want, r)
			}
			if r.Grabbed != nil {
				t.Fatalf("nothing can be grabbed without a matching client: %+v", r.Grabbed)
			}
		})
	}
}
