package api

import (
	"context"
	"net/http"
	"strconv"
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
	// yearCache holds year recap blocks apart from cache, with its own cap
	// and oldest first eviction, so one user stepping through years can
	// only push out year blocks, never anyone's base figures.
	yearCache map[statsCacheKey]statsCacheEntry
	// builds counts uncached computations; tests read it to tell a hit from
	// a rebuild.
	builds int
	now    func() time.Time
}

// statsCacheKey names one cached computation. year 0 is the base figures;
// any other year is that year's recap block alone, so switching years
// reuses the base figures and caches each year separately.
type statsCacheKey struct {
	scope     int64
	hardcover bool
	year      int
}

type statsCacheEntry struct {
	stamp string
	at    time.Time
	resp  collectionStatsResponse
	year  *db.YearCollection
}

const (
	// statsCacheTTL bounds how long a response is trusted when the stamp has
	// not moved, for the changes it cannot see (a series relink, a refreshed
	// Hardcover count).
	statsCacheTTL = 2 * time.Minute
	// statsCacheMaxEntries is one per owner scope: one on a single user
	// install, one per non-admin user with tenancy on.
	statsCacheMaxEntries = 32
	// statsYearCacheMaxEntries caps the year blocks across every scope.
	statsYearCacheMaxEntries = 16
	// statsYearMin is the earliest year the recap accepts.
	statsYearMin     = 1970
	statsRecentLimit = 12
)

// NewStatsHandler builds the dashboard handler. settings may be nil, which
// leaves Hardcover counts out of series totals.
func NewStatsHandler(stats *db.StatsRepo, books *db.BookRepo, settings *db.SettingsRepo, hardcoverEnv bool) *StatsHandler {
	return &StatsHandler{
		stats: stats, books: books, settings: settings, hardcoverEnv: hardcoverEnv,
		cache: map[statsCacheKey]statsCacheEntry{}, yearCache: map[statsCacheKey]statsCacheEntry{}, now: time.Now,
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
	// Year is the recap block, present only when ?year= was given.
	Year *db.YearCollection `json:"year,omitempty"`
}

// Collection answers GET /stats/collection: library totals, the format
// split, monthly acquisitions, series completeness, the top authors and the
// recently added books. Under tenancy a non-admin sees figures for their own
// and unowned rows only (auth.ListScopeUserID); requesters cannot reach the
// route, since it is not in auth.RequesterAllowList.
//
// ?year=YYYY adds the year recap block (db.StatsRepo.YearStats) for that UTC
// calendar year. A year outside 1970 to next year, or one that is not a
// number, is a 400.
func (h *StatsHandler) Collection(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	year := 0
	if raw := r.URL.Query().Get("year"); raw != "" {
		y, err := strconv.Atoi(raw)
		if err != nil || y < statsYearMin || y > h.now().UTC().Year()+1 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "year must be a year between 1970 and next year"})
			return
		}
		year = y
	}
	key := statsCacheKey{scope: auth.ListScopeUserID(ctx), hardcover: h.hardcoverTotals(ctx)}
	resp, err := h.collection(ctx, key)
	if err != nil {
		writeServerError(w, r, err)
		return
	}
	if year != 0 {
		key.year = year
		if resp.Year, err = h.yearBlock(ctx, key, resp.Series); err != nil {
			writeServerError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// cached returns the entry for key when the stamp has not moved and it is
// younger than statsCacheTTL.
func (h *StatsHandler) cached(key statsCacheKey, stamp string) (statsCacheEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.cacheFor(key)[key]
	if ok && entry.stamp == stamp && h.now().Sub(entry.at) < statsCacheTTL {
		return entry, true
	}
	return statsCacheEntry{}, false
}

// cacheFor is the map key lives in: year blocks apart from base figures.
// The caller holds h.mu.
func (h *StatsHandler) cacheFor(key statsCacheKey) map[statsCacheKey]statsCacheEntry {
	if key.year != 0 {
		return h.yearCache
	}
	return h.cache
}

// store records a fresh computation. A full base cache drops an arbitrary
// entry (there is one per scope, so that only happens past 32 users); a
// full year cache drops its oldest entry, and only ever a year entry.
func (h *StatsHandler) store(key statsCacheKey, entry statsCacheEntry) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.builds++
	m, limit := h.cacheFor(key), statsCacheMaxEntries
	if key.year != 0 {
		limit = statsYearCacheMaxEntries
	}
	if _, exists := m[key]; !exists && len(m) >= limit {
		var victim statsCacheKey
		first := true
		for k, e := range m {
			if first || (key.year != 0 && e.at.Before(m[victim].at)) {
				victim, first = k, false
			}
			if key.year == 0 {
				break
			}
		}
		delete(m, victim)
	}
	m[key] = entry
}

// yearBlock is the recap for key.year, cached under its own key and the
// same stamp as the base figures. series is the base figures' series section,
// whose complete series the recap dates. Cover URLs are proxied.
func (h *StatsHandler) yearBlock(ctx context.Context, key statsCacheKey, series db.CollectionSeries) (*db.YearCollection, error) {
	stamp, err := h.stats.CollectionStamp(ctx)
	if err != nil {
		return nil, err
	}
	if entry, ok := h.cached(key, stamp); ok {
		return entry.year, nil
	}
	y, err := h.stats.YearStats(ctx, key.scope, key.year, series)
	if err != nil {
		return nil, err
	}
	for i := range y.Covers {
		y.Covers[i].ImageURL = ProxyImageURL(y.Covers[i].ImageURL)
	}
	h.store(key, statsCacheEntry{stamp: stamp, at: h.now(), year: y})
	return y, nil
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
	if entry, ok := h.cached(key, stamp); ok {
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
	books, err := h.stats.RecentlyAcquired(ctx, key.scope, statsRecentLimit)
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

	h.store(key, statsCacheEntry{stamp: stamp, at: h.now(), resp: resp})
	return resp, nil
}
