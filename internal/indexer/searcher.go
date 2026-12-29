// Package indexer coordinates book searches across multiple Newznab/Torznab
// indexers, filters and ranks the returned releases, and exposes a release-
// name parser shared by the filter pipeline and the import path.
package indexer

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/models"
)

// searchBookTimeout is the outer deadline applied to a full SearchBook call.
// Each per-indexer BookSearch may issue up to 4 sequential HTTP calls; with a
// 30 s transport timeout per call the theoretical maximum is 4 × 30 s = 120 s
// per indexer. 60 s is a pragmatic bound that still allows a slow indexer to
// respond on tier 1 while preventing a hung connection from blocking the caller
// for multiple minutes.
const searchBookTimeout = 60 * time.Second

// Searcher coordinates searches across multiple Newznab indexers.
type Searcher struct {
	// newClient is the factory used to create per-indexer newznab clients
	// on a cache miss. nil uses newznab.New, which builds a client with the
	// SSRF-hardened transport. Tests that run against httptest servers can
	// inject a factory that bypasses the dialer.
	newClient func(baseURL, apiKey string) *newznab.Client

	// cache pools *newznab.Client instances across calls so connection
	// reuse via the shared transport actually pays off (finding 9, Wave 3
	// deep audit). Lazily initialised on first SearchBook / SearchQuery so
	// tests that mutate Searcher.newClient before any call still get a
	// cache that respects their factory.
	cacheOnce sync.Once
	cache     *clientCache

	// cooldowns holds the indexers that have answered a search with a
	// rate-limit rejection, so we stop asking until the deadline they gave
	// us passes (#1934). The zero value is ready to use.
	cooldowns indexerCooldowns

	// health persists whether each indexer answered its last search, so a
	// suspended account or a revoked key is visible in Settings instead of
	// only in an interactive search panel (#1935). nil disables recording,
	// which is what every caller that has not been wired up gets.
	health *indexerHealth

	// quota enforces the per-indexer daily query cap, so one wanted sweep
	// cannot spend a tracker's whole API allowance (#2312). nil disables the
	// cap entirely, same as health.
	quota *indexerQuota

	// timeout overrides searchBookTimeout; zero uses it. Only tests set it,
	// so the outer deadline can be exercised without waiting a minute.
	timeout time.Duration
}

// NewSearcher creates a new multi-indexer searcher.
func NewSearcher() *Searcher {
	return &Searcher{}
}

// MatchCriteria describes what we're searching for. Year and ISBN are
// optional and only used for ranking — they never cause a result to be
// rejected. MediaType filters the indexer category set; "audiobook" narrows
// to the Newznab audiobook subcategory (303x, primarily 3030), anything else
// narrows to the ebook subcategory (702x, primarily 7020). The broad parent
// categories 7000 and 3000 are only sent for indexers that explicitly opt in
// (Indexer.IncludeParentCategories); they can find releases missed by an
// incomplete category mapping but are often noisy.
// AllowedLanguages is the author's metadata-profile language list; callers
// apply it to results via FilterByAllowedLanguages (releases tagged with a
// language outside the set are dropped). scoreResult also gives a release
// tagged with an allowed language a bonus (#4130). Recorded here so search
// debug output shows which set was in force.
type MatchCriteria struct {
	Title            string
	Author           string
	Year             int
	ISBN             string
	ASIN             string   // for audiobook ASIN anchoring
	MediaType        string   // models.MediaTypeEbook or models.MediaTypeAudiobook
	AllowedLanguages []string // from author's MetadataProfile; empty = no filter
	AuthorAliases    []string // alternate names (e.g. latin-script romanisations for non-latin authors)
	// Profile is the author's quality profile. Its stored order ranks the
	// results, top is best, per media type (see quality_order.go). nil, or a
	// profile with no entry for the media type in question, ranks by
	// models.QualityRank as before.
	Profile *models.QualityProfile
	// DurationSeconds is the book's stored runtime, applied to every candidate
	// for that book. Indexer feeds carry no per-release runtime, so this is the
	// only figure ranking has. Zero means the runtime is unknown, and the size
	// term keeps the flat, capped bonus it has always used rather than
	// dividing by zero.
	DurationSeconds int
	// SeriesPosition is the wanted book's position in its primary series as
	// stored ("3", "1-3", ""). The relevance filter uses it to tell a release
	// that names the wanted book's own number from one that names a later book
	// (#3268). Empty when the book has no series position; the filter then
	// judges a numbered release on the release name alone.
	SeriesPosition string
	// SeriesTitle is the title of the wanted book's primary series. The
	// relevance filter never reads a library title that equals, contains or is
	// contained in it as "another title", because releases name their series
	// (#3268). Empty when the book has no series.
	SeriesTitle string
	// AuthorTitles are the titles of the author's OTHER books in the library
	// (not the wanted book). The relevance filter rejects a release that goes
	// on to name one of them after the wanted title (#3268). Empty disables
	// that rule only.
	AuthorTitles []string
	// RejectWords are the install wide words and phrases a release title may
	// not contain (#3416). See ParseRejectWords. Empty disables the rule.
	RejectWords []string
}

// CriteriaISBN picks the ISBN to put in MatchCriteria.ISBN for a book, given
// that book's edition rows. Callers that skip it leave MatchCriteria.ISBN
// empty and the exact-match bonus in scoreResult can never fire (#1724).
//
// The returned value is digits-only ISBN-13 — the same shape ParseRelease
// produces — because a release name can only ever yield an ISBN-13 (the
// parser's regex requires a 978/979 prefix). An edition recorded with only an
// isbn_10 is converted rather than dropped, so those books still match.
//
// A book can have many editions and MatchCriteria carries one ISBN, so the
// book's selected edition wins when it has one. Otherwise the first edition
// with a usable ISBN in the book's own language does, then the first with no
// language recorded, in the order the caller supplied. An edition known to be
// in another language is never used: its ISBN would rank a translation above
// the book itself, and earn it the language bonus too (see languageScore), so
// no ISBN is better. A book whose own language is unknown takes the first
// edition with a usable ISBN.
//
// Book.ProviderISBNs is deliberately not consulted: it is transport-only
// metadata filled in by providers during ingestion and is never read back out
// of the books table, so it is always empty on a book loaded from the database
// (#1893).
func CriteriaISBN(book *models.Book, editions []models.Edition) string {
	if book == nil {
		return ""
	}
	want := knownLanguage(book.Language)
	own, unknown := "", ""
	for _, e := range editions {
		isbn := editionISBN13(e)
		if isbn == "" {
			continue
		}
		if book.SelectedEditionID != nil && e.ID == *book.SelectedEditionID {
			return isbn
		}
		lang := knownLanguage(e.Language)
		switch {
		case want == "" || lang == want:
			if own == "" {
				own = isbn
			}
		case lang == "":
			if unknown == "" {
				unknown = isbn
			}
		}
	}
	if own != "" {
		return own
	}
	return unknown
}

// knownLanguage normalises a language code, and returns "" for one that names
// no single language, such as "und" (undetermined) or "mul" (several).
func knownLanguage(code string) string {
	code = models.NormalizeLanguageCode(code)
	if code == "mul" || models.IsUndeterminedLanguage(code) {
		return ""
	}
	return code
}

// editionISBN13 returns the edition's ISBN in ISBN-13 form, preferring the
// isbn_13 column and falling back to a converted isbn_10.
func editionISBN13(e models.Edition) string {
	if e.ISBN13 != nil {
		if v := isbnutil.ToISBN13(*e.ISBN13); v != "" {
			return v
		}
	}
	if e.ISBN10 != nil {
		if v := isbnutil.ToISBN13(*e.ISBN10); v != "" {
			return v
		}
	}
	return ""
}

// makeClient returns a (possibly cached) newznab client for the given
// indexer config. The pool is keyed on (baseURL, apiKey) so successive
// searches against the same indexer reuse the same *Client (and therefore
// the same connection-keep-alive state on the shared transport). On a
// cache miss the injected newClient factory is used, falling back to
// newznab.New (SSRF-hardened transport) when none is set.
func (s *Searcher) makeClient(baseURL, apiKey string) *newznab.Client {
	s.cacheOnce.Do(func() {
		s.cache = newClientCache(s.newClient)
	})
	return s.cache.get(baseURL, apiKey)
}

// filterCategoriesForMedia returns the subset of configured indexer
// categories relevant to the requested media type. If the indexer has no
// categories matching the needed prefix (e.g. pre-v0.5.0 indexer configs
// that only list 7000/7020 but the user is searching for an audiobook),
// we substitute the standard Newznab category for that media type rather
// than silently sending an ebook query — otherwise the search appears to
// succeed but returns the wrong kind of release.
//
// Indexers with non-standard taxonomies (category IDs > 9999, e.g. MaM's
// 100xxx subcategories) are passed through as-is when no standard-range
// match exists. So are the Newznab "Other" IDs (8xxx): an indexer whose list
// has nothing in the requested media's thousand but does name 8000 is searched
// under 8000 rather than under a standard ID it never listed. Substituting a standard fallback ID (3030, 7020) on such
// indexers returns unrelated results because the standard IDs do not cover
// the indexer's extended subcategory tree.
//
// When includeParentCategories is true (the per-indexer opt-in for trackers
// that file releases loosely under the parent), the media-specific parent is
// prepended even if it is absent from cats — existing rows may not have it
// stored because Prowlarr sync strips it. Two guards keep the opt-in from
// widening a search into a bucket the indexer does not serve:
//
//   - The parent is only added when the indexer carries at least one category
//     in that thousand. A books-only indexer opted in must not receive 3000 on
//     an audiobook search, or it returns its entire music surface.
//   - The parent is never added on the non-standard-taxonomy path. Injecting
//     7000 into a MaM-style indexer is the same mistake as substituting 7020
//     there: the standard ID does not address the extended subcategory tree.
//
// Note the interaction with the query cascade: broadening the category list
// makes an early text tier likelier to come back with junk. That used to stop
// the ladder — tiers 2-4 returned on ANY result, before filterRelevant ran —
// leaving an opted-in indexer with fewer good results than a narrow list would
// have produced. Every tier now gates on relevance before short-circuiting, so
// a junk tier falls through to the more specific ones (#1891).
func filterCategoriesForMedia(cats []int, mediaType string, includeParentCategories bool) []int {
	// Newznab category convention: 7xxx is the Books parent (7020 ebook,
	// 7030 magazines), 3xxx is Audio (3030 audiobook). The bare parents
	// (7000 / 3000) are dropped by default: Prowlarr reports them for generic
	// book trackers and sending them as-is returns the entire books or audio
	// surface, which is noise. The per-indexer opt-in adds the relevant parent
	// back after filtering, subject to the guards above.
	//
	// Beyond that, every non-parent subcategory in the matching bucket is
	// trusted: the user explicitly added it to the indexer's category list
	// in Settings → Indexers. Previously the filter narrowly matched
	// 702x / 303x and silently dropped foreign-language IDs like 7120
	// (German ebooks), 7150, 7180, and any 31xx audiobook variants (#851),
	// leaving non-English users searching only the English bucket. Now any
	// 7xxx (except 7000) flows through for ebook search, and any 3xxx
	// (except 3000) flows through for audiobook search. Standard 7020 /
	// 3030 remain the fallback for empty input or zero matches.
	wantThousand := 7
	parent := 7000
	fallback := []int{7020}
	if mediaType == "audiobook" {
		wantThousand = 3
		parent = 3000
		fallback = []int{3030}
	}
	if len(cats) == 0 {
		return fallback
	}
	var out []int
	var other []int
	hasNonStandard := false
	// carriesMedia records whether the indexer lists anything at all in the
	// requested media's thousand — the parent itself counts. It gates the
	// opt-in so the parent is only ever sent to an indexer that serves it.
	carriesMedia := false
	for _, c := range cats {
		if c/1000 == wantThousand {
			carriesMedia = true
			if c != parent {
				out = append(out, c)
			}
		}
		if c > 9999 {
			hasNonStandard = true
		}
		// Newznab files "Other" under 8xxx, and trackers that do not map their
		// books file them there. A user who typed 8000 into an indexer's
		// categories chose it, so it is not ours to replace with 7020 (#3169).
		if c/1000 == 8 {
			other = append(other, c)
		}
	}
	if len(out) == 0 {
		if hasNonStandard {
			// Non-standard taxonomy: pass through untouched, opt-in included.
			return cats
		}
		if len(other) > 0 {
			// Nothing in the requested media's thousand, but the indexer
			// lists the Other bucket: search that, not a standard ID the
			// indexer was never given. The opt-in parent does not apply, since
			// the indexer does not carry the media's thousand.
			return other
		}
		out = append([]int(nil), fallback...)
	}
	if includeParentCategories && carriesMedia {
		out = append([]int{parent}, out...)
	}
	return out
}

// SearchBook queries all enabled indexers and returns deduplicated, filtered,
// ranked results.
//
// An outer context.WithTimeout of searchBookTimeout is applied to the whole
// operation so that a slow or hung indexer cannot block the caller indefinitely.
// The timeout is additional to any deadline already on ctx — whichever fires
// first wins.
func (s *Searcher) SearchBook(ctx context.Context, indexers []models.Indexer, c MatchCriteria) []newznab.SearchResult {
	timeout := searchBookTimeout
	if s.timeout > 0 {
		timeout = s.timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		mu      sync.Mutex
		results []newznab.SearchResult
		wg      sync.WaitGroup
	)
	waitSources := startSources(ctx, SourceQuery{Title: c.Title, Author: c.Author, MediaType: c.MediaType})

	for _, idx := range indexers {
		if !idx.Enabled {
			continue
		}
		if reason, held := s.cooldownActive(idx); held {
			slog.Debug("skipping indexer in rate-limit cooldown", "indexer", idx.Name, "reason", reason)
			continue
		}
		if reason, held := s.quotaHold(ctx, idx); held {
			slog.Debug("skipping indexer at its daily query cap", "indexer", idx.Name, "reason", reason)
			continue
		}
		wg.Add(1)
		go func(idx models.Indexer) {
			defer wg.Done()
			defer s.flushQuota(ctx, idx, false)

			client := s.makeClient(idx.URL, idx.APIKey)
			cats := filterCategoriesForMedia(idx.Categories, c.MediaType, idx.IncludeParentCategories)
			qctx := newznab.WithQueryBudget(ctx, s.quotaBudget(idx))
			start := time.Now()
			hits, trace, err := client.BookSearchTraced(qctx, c.Title, c.Author, cats)
			observeSearch(idx, start, err)
			if trace.BudgetExhausted {
				s.flushQuota(ctx, idx, true)
			}
			if err != nil {
				if budgetExhausted(err) {
					s.flushQuota(ctx, idx, true)
					slog.Debug("indexer hit its daily query cap mid-search", "indexer", idx.Name)
					return
				}
				s.noteIndexerError(idx, err)
				s.health.recordFailure(ctx, idx, err)
				slog.Warn("indexer search failed", "indexer", idx.Name, "error", err)
				return
			}
			s.noteIndexerSuccess(ctx, idx)

			protocol := protocolForType(idx.Type)
			for i := range hits {
				hits[i].IndexerID = &idx.ID
				hits[i].IndexerName = idx.Name
				hits[i].Protocol = protocol
				hits[i].IndexerPriority = idx.Priority
			}

			mu.Lock()
			results = append(results, hits...)
			mu.Unlock()

			slog.Debug("indexer returned results", "indexer", idx.Name, "count", len(hits))
		}(idx)
	}

	wg.Wait()

	results = dedupe(results)
	results = filterUsenetJunk(results, junkScope{MediaType: c.MediaType, WantedTitle: c.Title})
	results = filterNonBookContent(results)
	// Sources join after the two filters above, which target indexer feed
	// junk (usenet article parts, video categories) that a peer's folder is
	// not. They go through the relevance filter and the ranker like the rest.
	srcResults, _ := waitSources()
	results = append(results, srcResults...)
	results, _ = filterRelevantWithContext(results, c.Title, c.Author, c.AuthorAliases, c.context())
	rankResults(results, c)
	return results
}

// SearchQuery performs a generic text search across all enabled indexers.
//
// The per-indexer parent-category opt-in does not apply here: it selects a
// parent from the requested media type, and a freeform query has none.
// Configured categories are sent as-is.
//
// The content guards SearchBook applies are applied here too: some indexers
// ignore category filters on q= searches and return movies and raw per-article
// usenet postings alongside books, and this endpoint backs the /search page,
// whose results each carry a Grab button. Without them the #1591 video guard
// was reachable by hand from the UI even after it was added to both book-search
// pipelines.
//
// filterRelevant is deliberately NOT applied. It scores a result against a
// known book's title and author, and a freeform query has neither — the user
// typed the search themselves, so relevance is their call, not ours. Only the
// query-independent content filters belong here.
func (s *Searcher) SearchQuery(ctx context.Context, indexers []models.Indexer, query string) []newznab.SearchResult {
	var (
		mu      sync.Mutex
		results []newznab.SearchResult
		wg      sync.WaitGroup
	)
	waitSources := startSources(ctx, SourceQuery{Text: query})

	for _, idx := range indexers {
		if !idx.Enabled {
			continue
		}
		if reason, held := s.cooldownActive(idx); held {
			slog.Debug("skipping indexer in rate-limit cooldown", "indexer", idx.Name, "reason", reason)
			continue
		}
		if reason, held := s.quotaHold(ctx, idx); held {
			slog.Debug("skipping indexer at its daily query cap", "indexer", idx.Name, "reason", reason)
			continue
		}
		wg.Add(1)
		go func(idx models.Indexer) {
			defer wg.Done()
			defer s.flushQuota(ctx, idx, false)

			client := s.makeClient(idx.URL, idx.APIKey)
			qctx := newznab.WithQueryBudget(ctx, s.quotaBudget(idx))
			start := time.Now()
			hits, err := client.Search(qctx, query, searchQueryCategories(idx.Categories, idx.IncludeParentCategories))
			observeSearch(idx, start, err)
			if err != nil {
				if budgetExhausted(err) {
					s.flushQuota(ctx, idx, true)
					slog.Debug("indexer hit its daily query cap mid-search", "indexer", idx.Name)
					return
				}
				s.noteIndexerError(idx, err)
				s.health.recordFailure(ctx, idx, err)
				slog.Warn("indexer search failed", "indexer", idx.Name, "error", err)
				return
			}
			s.noteIndexerSuccess(ctx, idx)

			protocol := protocolForType(idx.Type)
			for i := range hits {
				hits[i].IndexerID = &idx.ID
				hits[i].IndexerName = idx.Name
				hits[i].Protocol = protocol
				hits[i].IndexerPriority = idx.Priority
			}

			mu.Lock()
			results = append(results, hits...)
			mu.Unlock()
		}(idx)
	}

	wg.Wait()

	results = dedupe(results)
	results = filterUsenetJunk(results, junkScope{})
	results = filterNonBookContent(results)
	srcResults, _ := waitSources()
	results = append(results, srcResults...)
	rankResults(results, MatchCriteria{Title: query})
	return results
}

// DedupeResults removes duplicate search results (by GUID, falling back to
// title+URL when the GUID is empty). Callers fanning out multiple SearchBook
// calls (e.g. dual-format books) use this to merge the per-format result sets.
func DedupeResults(results []newznab.SearchResult) []newznab.SearchResult {
	return dedupe(results)
}

func dedupe(results []newznab.SearchResult) []newznab.SearchResult {
	seen := make(map[string]bool)
	deduped := make([]newznab.SearchResult, 0, len(results))
	for _, r := range results {
		key := r.GUID
		if key == "" {
			key = r.Title + r.NZBURL
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, r)
	}
	return deduped
}

// protocolForType maps an indexer type string to its protocol name.
func protocolForType(t string) string {
	if t == "torznab" {
		return "torrent"
	}
	return "usenet"
}
