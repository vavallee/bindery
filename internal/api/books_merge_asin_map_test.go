package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

// asinMapProvider answers every book search with the one canonical work, so the
// audnex ASIN lookup resolves to it.
type asinMapProvider struct{ stubMetaProvider }

func (p *asinMapProvider) SearchBooks(context.Context, string) ([]models.Book, error) {
	return []models.Book{{
		ForeignID: "OL-IRON", Title: "Iron Flame", EditionCount: 42, MetadataProvider: "openlibrary",
		Author: &models.Author{ForeignID: "OL1A", Name: "Test Author"},
	}}, nil
}

// "Enrich audiobook" rewrites a book's identity to the canonical work its ASIN
// resolves to, with UpdateIfUnchanged, which never asks the merge tombstone. A
// work merged away by hand must not come back through it (#1358). The first
// case is the control: with no merge the same setup does remap the book, so
// the second case is stopped by the guard and not by the setup.
func TestEnrichAudiobook_ASINMapSkipsAMergedAwayWork(t *testing.T) {
	for _, tc := range []struct {
		name       string
		merged     string // foreign id of the book merged away, "" for none
		wantRemap  bool
		wantStatus int
	}{
		{"control: canonical work is free", "", true, http.StatusOK},
		{"canonical work was merged away", "OL-IRON", false, http.StatusOK},
		{"canonical work's Hardcover id was merged away", "hc:iron", false, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &asinMapProvider{stubMetaProvider{name: "openlibrary", getBookByID: map[string]*models.Book{
				"OL-IRON": {ForeignID: "OL-IRON", HardcoverForeignID: "hc:iron", Title: "Iron Flame", MetadataProvider: "openlibrary",
					Author: &models.Author{ForeignID: "OL1A", Name: "Test Author"}},
			}}}
			client := &editingAudnexClient{title: "Iron Flame", author: "Test Author"}
			h, books, authors, author, ctx := bookFixture(t)
			h.meta = metadata.NewAggregator(provider).WithAudnexClient(client)
			h.authors = authors // the ASIN map checks the book's author against the canonical one
			book := &models.Book{
				ForeignID: "B1", AuthorID: author.ID, Title: "T", SortTitle: "t",
				Status: models.BookStatusWanted, MediaType: models.MediaTypeAudiobook, ASIN: "B000000001",
				Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true,
			}
			if err := books.Create(ctx, book); err != nil {
				t.Fatal(err)
			}
			if tc.merged != "" {
				winner := &models.Book{ForeignID: "OL-WIN", AuthorID: book.AuthorID, Title: "Winner", SortTitle: "winner",
					Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
				loser := &models.Book{ForeignID: tc.merged, AuthorID: book.AuthorID, Title: "Iron Flame", SortTitle: "iron flame",
					Status: models.BookStatusWanted, MediaType: models.MediaTypeEbook, Genres: []string{}, MetadataProvider: "openlibrary", Monitored: true}
				for _, b := range []*models.Book{winner, loser} {
					if err := books.Create(ctx, b); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := books.MergeBooks(ctx, winner.ID, loser.ID, db.BookMergeOptions{}); err != nil {
					t.Fatal(err)
				}
			}

			rec := postEnrichAudiobook(h, book.ID)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			stored, err := books.GetByID(ctx, book.ID)
			if err != nil || stored == nil {
				t.Fatalf("reload: %v", err)
			}
			if remapped := stored.ForeignID == "OL-IRON"; remapped != tc.wantRemap {
				t.Errorf("foreign id = %q, remapped = %v, want %v", stored.ForeignID, remapped, tc.wantRemap)
			}
			if !tc.wantRemap && stored.ForeignID != "B1" {
				t.Errorf("foreign id = %q, want the book left on B1", stored.ForeignID)
			}
		})
	}
}
