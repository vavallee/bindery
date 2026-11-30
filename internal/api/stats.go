package api

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
)

// StatsHandler serves the collection dashboard (GET /stats/collection).
type StatsHandler struct {
	stats    *db.StatsRepo
	books    *db.BookRepo
	settings *db.SettingsRepo
	// hardcoverEnv is the BINDERY_ENHANCED_HARDCOVER_API switch, read with
	// the settings to decide whether Hardcover counts raise series totals,
	// exactly as the Series page decides.
	hardcoverEnv bool

	// cache holds one response per owner scope and Hardcover state, keyed on
	// db.StatsRepo.CollectionStamp and expiring after statsCacheTTL.
	mu    sync.Mutex
	cache map[statsCacheKey]statsCacheEntry
	// builds counts uncached computations; tests read it to tell a hit from
	// a rebuild.
	builds int
	now    func() time.Time
}

type statsCacheKey struct {
	scope     int64
	hardcover bool
}

type statsCacheEntry struct {
	stamp string
	at    time.Time
	resp  collectionStatsResponse
}

const (
	// statsCacheTTL bounds how long a response is trusted when the stamp has
	// not moved, for the changes it cannot see (a series relink, a refreshed
	// Hardcover count).
	statsCacheTTL = 2 * time.Minute
	// statsCacheMaxEntries is one per owner scope: one on a single user
	// install, one per non-admin user with tenancy on.
	statsCacheMaxEntries = 32
	statsRecentLimit     = 12
)

// NewStatsHandler builds the dashboard handler. settings may be nil, which
// leaves Hardcover counts out of series totals.
func NewStatsHandler(stats *db.StatsRepo, books *db.BookRepo, settings *db.SettingsRepo, hardcoverEnv bool) *StatsHandler {
	return &StatsHandler{
		stats: stats, books: books, settings: settings, hardcoverEnv: hardcoverEnv,
		cache: map[statsCacheKey]statsCacheEntry{}, now: time.Now,
	}
}

// recentBook is one cover in the dashboard's recently added row.
type recentBook struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	AuthorID   int64  `json:"authorId"`
	AuthorName string `json:"authorName"`
	ImageURL   string `json:"imageUrl"`
	MediaType  string `json:"mediaType"`
}

type collectionStatsResponse struct {
	*db.CollectionStats
	Recent []recentBook `json:"recent"`
}

// Collection answers GET /stats/collection: library totals, the format
// split, monthly acquisitions, series completeness, the top authors and the
// recently added books. Under tenancy a non-admin sees figures for their own
// and unowned rows only (auth.ListScopeUserID); requesters cannot reach the
// route, since it is not in auth.RequesterAllowList.
func (h *StatsHandler) Collection(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := statsCacheKey{scope: auth.ListScopeUserID(ctx), hardcover: h.hardcoverTotals(ctx)}
	resp, err := h.collection(ctx, key)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *StatsHandler) hardcoverTotals(ctx context.Context) bool {
	if h.settings == nil {
		return false
	}
	return HardcoverFeatureStateFor(ctx, h.settings, h.hardcoverEnv).EnhancedHardcoverAPI
}

func (h *StatsHandler) collection(ctx context.Context, key statsCacheKey) (collectionStatsResponse, error) {
	stamp, err := h.stats.CollectionStamp(ctx)
	if err != nil {
		return collectionStatsResponse{}, err
	}
	h.mu.Lock()
	entry, ok := h.cache[key]
	h.mu.Unlock()
	if ok && entry.stamp == stamp && h.now().Sub(entry.at) < statsCacheTTL {
		return entry.resp, nil
	}

	stats, err := h.stats.CollectionStats(ctx, key.scope, db.CollectionStatsOptions{HardcoverTotals: key.hardcover, Now: h.now()})
	if err != nil {
		return collectionStatsResponse{}, err
	}
	for i := range stats.Series.NearlyComplete {
		stats.Series.NearlyComplete[i].CoverURL = ProxyImageURL(stats.Series.NearlyComplete[i].CoverURL)
	}
	for i := range stats.Authors {
		stats.Authors[i].ImageURL = ProxyImageURL(stats.Authors[i].ImageURL)
	}
	books, err := h.books.ListRecentDownloadable(ctx, key.scope, statsRecentLimit)
	if err != nil {
		return collectionStatsResponse{}, err
	}
	recent := make([]recentBook, 0, len(books))
	for _, b := range books {
		rb := recentBook{ID: b.ID, Title: b.Title, AuthorID: b.AuthorID, ImageURL: ProxyImageURL(b.ImageURL), MediaType: b.MediaType}
		if b.Author != nil {
			rb.AuthorName = b.Author.Name
		}
		recent = append(recent, rb)
	}
	resp := collectionStatsResponse{CollectionStats: stats, Recent: recent}

	h.mu.Lock()
	h.builds++
	if _, exists := h.cache[key]; !exists && len(h.cache) >= statsCacheMaxEntries {
		for k := range h.cache {
			delete(h.cache, k)
			break
		}
	}
	h.cache[key] = statsCacheEntry{stamp: stamp, at: h.now(), resp: resp}
	h.mu.Unlock()
	return resp, nil
}
