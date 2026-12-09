package scheduler

import (
	"context"

	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/models"
)

// CalibreSyncer is the narrow interface the scheduler calls to trigger a
// Calibre library import. Implemented by *calibre.Importer; the interface
// keeps the scheduler package free of a direct import of the calibre package.
type CalibreSyncer interface {
	RunSync(ctx context.Context)
}

// CalibreDeliverer runs one pass of the Calibre delivery queue (#2832).
// Implemented by *calibre.Deliverer. A pass returns at once when another is
// already running, so the tick and an import's kick never overlap.
type CalibreDeliverer interface {
	RunDeliveries(ctx context.Context)
}

// bookSearcher is the narrow interface the scheduler uses for indexer
// searches. *indexer.Searcher satisfies it; the interface keeps the scheduler
// testable without real network calls.
type bookSearcher interface {
	SearchBook(ctx context.Context, indexers []models.Indexer, c indexer.MatchCriteria) []newznab.SearchResult
}

// outcomeSearcher is the optional capability of reporting what each indexer
// did, not just what came back (#1936). *indexer.Searcher implements it; the
// scheduler falls back to plain SearchBook when it is absent, which keeps every
// stub that only implements Searcher working.
//
// Same optional-interface shape as librarySnapshotter in internal/api/helpers.go.
type outcomeSearcher interface {
	SearchBookWithOutcomes(ctx context.Context, indexers []models.Indexer, c indexer.MatchCriteria) ([]newznab.SearchResult, []indexer.IndexerDebug)
}

// debugSearcher is the optional capability of returning the whole audit
// trail the interactive search panel shows. The scheduler asks for it only
// when it has a DebugLog to record into, so GET /search/last-debug can show
// an automatic search too (#2154). SearchBookWithOutcomes is a projection of
// the same call, so asking for the trail costs nothing extra.
type debugSearcher interface {
	SearchBookWithDebug(ctx context.Context, indexers []models.Indexer, c indexer.MatchCriteria) ([]newznab.SearchResult, *indexer.SearchDebug)
}

// RecommendationEngine is the narrow interface the scheduler calls to
// regenerate recommendations. *recommender.Engine satisfies it.
type RecommendationEngine interface {
	Run(ctx context.Context, userID int64) error
}

// HCListSyncer is the interface the scheduler calls to sync Hardcover import
// lists. Implemented by *hardcoverlistsyncer.ListSyncer.
type HCListSyncer interface {
	Sync(ctx context.Context) error
}

// TelemetryPinger is the interface the scheduler calls to send the daily
// anonymous install ping. Implemented by *telemetry.Client.
type TelemetryPinger interface {
	Ping(ctx context.Context)
}

// eventNotifier publishes a webhook event for a downstream notification
// target (Discord/ntfy/etc.). Narrow shape of *notifier.Notifier so tests can
// spy on auto-grab Send calls without standing up an HTTP fixture (issue #849).
type eventNotifier interface {
	Send(ctx context.Context, eventType string, payload map[string]interface{})
}

// Event-type strings. Kept in sync with internal/notifier.Event* — declared
// here to avoid having the scheduler import notifier just for two string
// constants (and to keep the eventNotifier interface untied to the real type).
const (
	notifierEventGrabbed        = "grabbed"
	notifierEventDownloadFailed = "downloadFailed"
)
