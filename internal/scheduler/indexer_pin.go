package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// resultIndexerID is the id of the indexer that produced res, or 0 when none
// did. A result from a search source such as Soulseek has a nil IndexerID, and
// no indexer has id 0, so 0 is safe as the "none" key in the pin bookkeeping.
func resultIndexerID(res *newznab.SearchResult) int64 {
	if res == nil || res.IndexerID == nil {
		return 0
	}
	return *res.IndexerID
}

// copyIndexerID returns a pointer to a copy of id, nil for nil or 0, so a
// stored row gets NULL (the downloads.indexer_id foreign key rejects 0) and
// never aliases the search result.
func copyIndexerID(id *int64) *int64 {
	if id == nil || *id == 0 {
		return nil
	}
	v := *id
	return &v
}

// pinnedClient returns the download client the release's indexer is pinned to
// (#3080), or (nil, nil) when the indexer has no pin. A pin that cannot be
// honoured is a *db.PinnedClientError, never a different client.
func (s *Scheduler) pinnedClient(ctx context.Context, res *newznab.SearchResult) (*models.DownloadClient, error) {
	if s.indexers == nil || res.IndexerID == nil || *res.IndexerID == 0 {
		return nil, nil
	}
	idx, err := s.indexers.GetByID(ctx, *res.IndexerID)
	if err != nil {
		return nil, err
	}
	if idx == nil || idx.DownloadClientID == nil {
		return nil, nil
	}
	return s.clients.ResolvePinnedClient(ctx, idx, res.Protocol)
}

// checkPin decides whether an approved release may go ahead. It returns the
// pinned client for a pinned indexer, a nil client for an unpinned one, and
// skip=true when the indexer is pinned to a client that cannot take it. The
// first failure for an indexer is logged and recorded; later releases from the
// same indexer in this sweep are skipped quietly.
func (s *Scheduler) checkPin(ctx context.Context, book models.Book, res *newznab.SearchResult, skipped map[int64]bool) (*models.DownloadClient, bool, error) {
	if skipped[resultIndexerID(res)] {
		return nil, true, nil
	}
	c, err := s.pinnedClient(ctx, res)
	if err == nil {
		return c, false, nil
	}
	var perr *db.PinnedClientError
	if !errors.As(err, &perr) {
		return nil, false, err
	}
	slog.Warn("SearchAndGrabBook: the indexer's pinned download client cannot take the grab, skipping that indexer",
		"book", book.Title, "release", res.Title, "error", perr.Error())
	skipped[resultIndexerID(res)] = true
	s.recordPinnedFailure(ctx, book.ID, res, perr)
	return nil, true, nil
}

// pinnedFailureCode marks a History event written for a pinned client failure.
const pinnedFailureCode = "indexer_client_unavailable"

// pinnedFailureQuietPeriod is how long an identical failure for the same book
// and indexer stays recorded only once. The wanted sweep can run hourly, and a
// down client would otherwise write one row per book per sweep.
const pinnedFailureQuietPeriod = 24 * time.Hour

// recordPinnedFailure writes the refused grab to History and the notifier, so
// it is not only a log line. History is readable by every user and a webhook
// leaves the house, so both name the indexer and not the client; the log line
// carries both. An identical failure for the same book and indexer in the last
// day is not recorded again.
func (s *Scheduler) recordPinnedFailure(ctx context.Context, bookID int64, res *newznab.SearchResult, perr *db.PinnedClientError) {
	if s.history == nil {
		return
	}
	message := perr.Message(false)
	if events, err := s.history.ListByBook(ctx, bookID); err == nil {
		cutoff := time.Now().UTC().Add(-pinnedFailureQuietPeriod)
		for _, e := range events {
			if e.EventType != models.HistoryEventDownloadFailed || e.CreatedAt.Before(cutoff) {
				continue
			}
			var prior struct {
				Code      string `json:"code"`
				IndexerID int64  `json:"indexerId"`
				Message   string `json:"message"`
			}
			if json.Unmarshal([]byte(e.Data), &prior) == nil && prior.Code == pinnedFailureCode &&
				prior.IndexerID == resultIndexerID(res) && prior.Message == message {
				return
			}
		}
	}
	data, _ := json.Marshal(map[string]any{"guid": res.GUID, "message": message, "code": pinnedFailureCode, "indexerId": resultIndexerID(res)})
	_ = s.history.Create(ctx, &models.HistoryEvent{
		BookID:      &bookID,
		EventType:   models.HistoryEventDownloadFailed,
		SourceTitle: res.Title,
		Data:        string(data),
	})
	s.notify(ctx, notifierEventDownloadFailed, map[string]interface{}{"title": res.Title, "message": message})
}
