package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/vavallee/bindery/internal/decision"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// storePending records a delay-rejected release in pending_releases.
// mediaType ("ebook" or "audiobook") is stored so that a successful grab of
// one format does not delete the other format's pending entries for a
// dual-format book (see #707).
func (s *Scheduler) storePending(ctx context.Context, bookID int64, mediaType string, res newznab.SearchResult, reason string) {
	blob, err := json.Marshal(res)
	if err != nil {
		return
	}
	pr := &models.PendingRelease{
		BookID:      bookID,
		MediaType:   mediaType,
		Title:       res.Title,
		GUID:        res.GUID,
		Protocol:    res.Protocol,
		Size:        res.Size,
		AgeMinutes:  decision.PubDateToAge(res.PubDate),
		Quality:     indexer.ParseRelease(res.Title).Format,
		Reason:      reason,
		ReleaseJSON: string(blob),
	}
	if res.IndexerID != nil && *res.IndexerID != 0 {
		pr.IndexerID = copyIndexerID(res.IndexerID)
	}
	if err := s.pending.Upsert(ctx, pr); err != nil {
		slog.Warn("failed to store pending release", "guid", res.GUID, "error", err)
	}
}

// checkPendingReleases re-evaluates existing pending releases for a book and
// format. Only releases whose MediaType matches are considered, so a dual-format
// book's ebook and audiobook pending entries are evaluated independently.
// If any now passes the decision engine it is returned for immediate grab.
func (s *Scheduler) checkPendingReleases(ctx context.Context, book models.Book, mediaType string, dm *decision.DecisionMaker) *newznab.SearchResult {
	res, _, _ := s.pendingApproved(ctx, book, mediaType, dm, nil)
	return res
}

// pendingApproved is checkPendingReleases with a gate. accept, when set, is
// asked about each approved release before it is taken: it returns the client to
// use, whether to skip the release, or an error that stops the sweep. A skipped
// release stays pending, untouched, for the next sweep (a pinned client that is
// down must not cost the user a held release), and the next approved row is
// tried. Only a release that is taken is deleted from pending, and one accept
// refuses with errDropPending, which can never be taken for this book.
func (s *Scheduler) pendingApproved(ctx context.Context, book models.Book, mediaType string, dm *decision.DecisionMaker,
	accept func(*newznab.SearchResult) (*models.DownloadClient, bool, error)) (*newznab.SearchResult, *models.DownloadClient, error) {
	if s.pending == nil {
		return nil, nil, nil
	}
	pendingList, err := s.pending.ListByBookAndMediaType(ctx, book.ID, mediaType)
	if err != nil || len(pendingList) == 0 {
		return nil, nil, nil
	}

	// Re-hydrate stored releases and re-evaluate with current age.
	for i := range pendingList {
		var res newznab.SearchResult
		if err := json.Unmarshal([]byte(pendingList[i].ReleaseJSON), &res); err != nil {
			continue
		}
		// Age is recalculated from PubDate by ReleaseFromSearchResult.
		rel := decision.ReleaseFromSearchResult(res)
		decisions := dm.Evaluate([]decision.Release{rel}, book)
		if len(decisions) > 0 && decisions[0].Approved {
			var client *models.DownloadClient
			if accept != nil {
				c, skip, err := accept(&res)
				if errors.Is(err, errDropPending) {
					if err := s.pending.DeleteByID(ctx, pendingList[i].ID); err != nil {
						slog.Warn("failed to drop a pending release another book has imported",
							"pending_id", pendingList[i].ID, "book_id", book.ID, "guid", res.GUID, "error", err)
					}
					continue
				}
				if err != nil {
					return nil, nil, err
				}
				if skip {
					continue
				}
				client = c
			}
			if err := s.pending.DeleteByID(ctx, pendingList[i].ID); err != nil {
				// If the entry survives it is re-approved and re-grabbed on the
				// next cycle — duplicate grabs with no visible cause.
				slog.Warn("failed to delete pending release after approval",
					"pending_id", pendingList[i].ID, "book_id", book.ID, "guid", res.GUID, "error", err)
			}
			return &res, client, nil
		}
	}
	return nil, nil, nil
}
