// Package openlibrary provides the primary book metadata client. It uses
// OpenLibrary's documented public APIs to fetch authors, works, and editions.
package openlibrary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/vavallee/bindery/internal/concurrency"
	"github.com/vavallee/bindery/internal/httpsec"
	"github.com/vavallee/bindery/internal/metadata/providererr"
	"github.com/vavallee/bindery/internal/metadata/providerhttp"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/textutil"
)

// ErrNotFound signals a 404 from OpenLibrary. Callers use errors.Is to
// distinguish "this ISBN/work doesn't exist in the catalog" from genuine
// upstream failures so the UI can show a friendly message.
var ErrNotFound = errors.New("not found")

// ErrRateLimited is providererr.ErrRateLimited, re-exported so callers of this
// package can name it here. getJSON marks an HTTP 429 that is still a 429
// after its retries with it (#2236), and a request the client's refusal hold
// would have kept past the caller's deadline.
var ErrRateLimited = providererr.ErrRateLimited

// ErrUnavailable is providererr.ErrUnavailable: getJSON marks a server error
// (HTTP 5xx) that is still one after its retries with it (#2236).
var ErrUnavailable = providererr.ErrUnavailable

const (
	baseURL  = "https://openlibrary.org"
	coverURL = "https://covers.openlibrary.org"
)

// editionSampleCap bounds how many editions we fetch per work when deriving
// work-level fields from the edition list. Two derivations share this sample:
// the work language (OpenLibrary works carry none of their own, so the
// foreign-language filter has to sample editions — #891) and a missing cover
// (OL attaches covers to editions far more consistently than to works —
// #1748). The cap is deliberately small: the endpoint is expensive enough that
// OL throttles per-UA, so we keep the round trip cheap (limit=N) rather than
// paging the full edition list the way GetEditions does.
//
// The cost of that is accuracy. OpenLibrary returns editions in no meaningful
// order, so a handful of them is a sample rather than the leading editions, and
// a work whose first few happen to be translations can be read as
// foreign-language or pick up a foreign cover. That is why the sample is now
// the fallback: sampleWorkEditions asks the work's featured cover_edition
// first and only samples for what it does not supply (#1779).
//
// The two derivations used to be separate samplers with separate caches, which
// meant a work missing both language and cover cost TWO round trips to the
// byte-identical URL. An author refresh runs both phases over the same work
// list, so that doubled the pre-loop cost of every refresh (#1888).
const editionSampleCap = 5

// authorWorkSampleConcurrency bounds how many works are edition-sampled at
// once. The sampling loops used to be strictly sequential, so a 65-work author
// paid 65 serial OpenLibrary round trips per phase and a slow (or timing-out)
// OL turned an author refresh into an hour of wall clock (#1888). Four in
// flight is the pace the rest of the codebase already uses for provider
// fan-out (authorAutoSearchConcurrency, seriesFillSearchConcurrency) and stays
// well inside what a single browser would open against the same host.
const authorWorkSampleConcurrency = 4

// authorWorksPageSize is the per-request limit for the /authors/{id}/works
// endpoint, and authorWorksMaxFetch bounds total pagination so an author with
// an enormous (or maliciously inflated) catalogue can't trigger unbounded
// requests. 2000 covers even the most prolific real authors at 20 requests.
const (
	authorWorksPageSize = 100
	authorWorksMaxFetch = 2000
)

// editionsPageSize is the per-request limit for the /works/{id}/editions.json
// endpoint, and editionsMaxFetch bounds total pagination so a work with an
// enormous edition count can't trigger unbounded requests.
//
// 200 is chosen so the overwhelming majority of works still cost exactly one
// round trip: OpenLibrary honours a limit that high (verified against
// /works/OL45804W/editions.json, size 139, returned in full at limit=200), and
// works past that are rare enough that paying an extra request for them is the
// right trade. 1000 covers even the most reprinted titles at five requests.
const (
	editionsPageSize = 200
	editionsMaxFetch = 1000
)

// workEditionSample is everything one edition-list sample derives for a work.
// Both fields may be empty: an empty value is a real answer ("the sampled
// editions carry no language / no cover") and is cached as such.
type workEditionSample struct {
	language string
	cover    string
}

// Client implements the metadata.Provider interface for OpenLibrary.
type Client struct {
	http *http.Client
	// gate holds every request this client makes while OpenLibrary is
	// refusing. Nil (a zero value Client in tests) holds each call on its own.
	gate *providerhttp.Gate

	// workSampleCache memoizes the edition-derived (language, cover) pair keyed
	// on work ID so a later refresh pass — or the second derivation in the same
	// pass, or a second author sharing the work — doesn't re-hit the editions
	// endpoint. A zero-valued entry records a sample that yielded neither, so we
	// don't retry it within the process lifetime.
	workSampleMu    sync.Mutex
	workSampleCache map[string]workEditionSample

	// seriesNames caches the name of each structured series record by key
	// ("/series/OL327402L"), "" for one OpenLibrary doesn't have, so an author
	// sync asks about each series once per process however many works share it.
	// seriesFailed remembers when a lookup last failed, so during an outage
	// the works sharing a series don't each retry it (see seriesRetryAfter).
	seriesNamesMu sync.Mutex
	seriesNames   map[string]string
	seriesFailed  map[string]time.Time
}

// seriesRetryAfter is how long a failed series lookup is remembered. A 5xx
// costs a request and its retries, and holds the whole client, so an author
// whose 200 works share one series must not ask about it 200 times.
var seriesRetryAfter = 5 * time.Minute

// maxSeriesNameRunes caps a series name read from a network record.
const maxSeriesNameRunes = 255

// New creates a new OpenLibrary client.
func New() *Client {
	return &Client{
		http:            &http.Client{Timeout: 15 * time.Second, Transport: httpsec.MetadataTransport()},
		gate:            providerhttp.NewGate(),
		workSampleCache: map[string]workEditionSample{},
	}
}

func (c *Client) Name() string { return "openlibrary" }

func (c *Client) SearchAuthors(ctx context.Context, query string) ([]models.Author, error) {
	u := fmt.Sprintf("%s/search/authors.json?q=%s&limit=20", baseURL, url.QueryEscape(query))
	var resp authorSearchResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		return nil, fmt.Errorf("search authors: %w", err)
	}

	authors := make([]models.Author, 0, len(resp.Docs))
	for _, doc := range resp.Docs {
		a := models.Author{
			ForeignID:        doc.Key,
			Name:             doc.Name,
			SortName:         sortName(doc.Name),
			Disambiguation:   doc.TopWork,
			AverageRating:    doc.RatingsAvg,
			RatingsCount:     doc.RatingsCount,
			MetadataProvider: "openlibrary",
			Monitored:        true,
		}
		a.Statistics = &models.AuthorStats{
			BookCount: doc.WorkCount,
		}
		authors = append(authors, a)
	}
	return authors, nil
}

func (c *Client) SearchBooks(ctx context.Context, query string) ([]models.Book, error) {
	// OpenLibrary's JSON search API is /search.json (now backed by FastAPI).
	// /search (without .json) is the HTML web-UI path (Solr-backed) and
	// returns HTTP 500 "DEPRECATED ENDPOINT ACCESSED" for API consumers
	// since their FastAPI rollout completed (see issue #462, follow-up to #408).
	u := fmt.Sprintf("%s/search.json?q=%s&fields=key,title,author_name,author_key,first_publish_year,cover_i,isbn,subject,ratings_average,ratings_count&limit=20",
		baseURL, url.QueryEscape(query))
	var resp searchResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		return nil, fmt.Errorf("search books: %w", err)
	}

	books := make([]models.Book, 0, len(resp.Docs))
	for _, doc := range resp.Docs {
		doc.Title = olDisplayTitle(doc.Title)
		workID := strings.TrimPrefix(doc.Key, "/works/")
		b := models.Book{
			ForeignID:        workID,
			Title:            olTitle(doc.Title),
			SortTitle:        olTitle(doc.Title),
			Genres:           truncateSlice(doc.Subject, 10),
			AverageRating:    doc.RatingsAvg,
			RatingsCount:     doc.RatingsCount,
			ProviderISBNs:    doc.ISBN,
			MetadataProvider: "openlibrary",
			Monitored:        true,
			Status:           models.BookStatusWanted,
		}
		if doc.CoverI != nil {
			b.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, *doc.CoverI)
		}
		if doc.FirstPublishYear > 0 {
			t := time.Date(doc.FirstPublishYear, 1, 1, 0, 0, 0, 0, time.UTC)
			b.ReleaseDate = &t
		}
		if len(doc.AuthorName) > 0 {
			b.Author = &models.Author{
				Name:     doc.AuthorName[0],
				SortName: sortName(doc.AuthorName[0]),
			}
			if len(doc.AuthorKey) > 0 {
				b.Author.ForeignID = doc.AuthorKey[0]
				b.Author.MetadataProvider = "openlibrary"
			}
		}
		books = append(books, b)
	}
	return books, nil
}

func (c *Client) GetAuthor(ctx context.Context, foreignID string) (*models.Author, error) {
	// foreignID is like "OL123A"
	u := fmt.Sprintf("%s/authors/%s.json", baseURL, url.PathEscape(foreignID))
	var resp authorResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		return nil, fmt.Errorf("get author %s: %w", foreignID, err)
	}

	name := resp.Name
	if name == "" {
		name = resp.PersonalName
	}

	a := &models.Author{
		ForeignID:        foreignID,
		Name:             name,
		SortName:         sortName(name),
		Description:      extractText(resp.Bio),
		MetadataProvider: "openlibrary",
		Monitored:        true,
	}

	if len(resp.Photos) > 0 && resp.Photos[0] > 0 {
		a.ImageURL = fmt.Sprintf("%s/a/id/%d-L.jpg", coverURL, resp.Photos[0])
	}

	a.AlternateNames = resp.AlternateNames

	return a, nil
}

func (c *Client) GetBook(ctx context.Context, foreignID string) (*models.Book, error) {
	u := fmt.Sprintf("%s/works/%s.json", baseURL, url.PathEscape(foreignID))
	var resp workResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		return nil, fmt.Errorf("get book %s: %w", foreignID, err)
	}
	resp.Title = olDisplayTitle(resp.Title)

	b := &models.Book{
		ForeignID:        foreignID,
		Title:            olTitle(resp.Title),
		SortTitle:        olTitle(resp.Title),
		Description:      extractText(resp.Description),
		Genres:           truncateSlice(resp.Subjects, 10),
		MetadataProvider: "openlibrary",
		Monitored:        true,
		Status:           models.BookStatusWanted,
	}

	if len(resp.Covers) > 0 && resp.Covers[0] > 0 {
		b.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, resp.Covers[0])
	} else if resp.CoverEdition != nil {
		// A work record often has no cover of its own while the edition its
		// page features does (#1779). One request, only in that case, and
		// best effort: a failure leaves the cover to the enrichers as before.
		if key := strings.TrimPrefix(strings.TrimSpace(resp.CoverEdition.Key), "/books/"); key != "" {
			var featured editionEntry
			if err := c.getJSON(ctx, fmt.Sprintf("%s/books/%s.json", baseURL, key), &featured); err != nil {
				slog.Debug("openlibrary: cover edition fetch failed", "work", foreignID, "edition", key, "error", err)
			} else {
				b.ImageURL = firstEditionCover([]editionEntry{featured})
			}
		}
	}

	// Parse series membership.
	for _, s := range c.resolveSeriesKeys(ctx, resp.Series) {
		if s == "" {
			continue
		}
		ref, ok := parseSeriesRef(s)
		if !ok {
			continue
		}
		// Primary tracks the first ref actually KEPT, not input index i: if the
		// first entry is dropped for having no usable slug, the next one is the
		// primary series rather than the book having none at all (#1645).
		ref.Primary = len(b.SeriesRefs) == 0
		b.SeriesRefs = append(b.SeriesRefs, ref)
	}

	// Resolve author
	if len(resp.Authors) > 0 {
		authorKey := strings.TrimPrefix(resp.Authors[0].Author.Key, "/authors/")
		author, err := c.GetAuthor(ctx, authorKey)
		if err != nil {
			slog.Warn("failed to resolve author", "key", authorKey, "error", err)
		} else {
			b.Author = author
			b.AuthorID = author.ID
		}
	}

	// The work record carries neither a publication date nor a language, so
	// fill both from the search index before returning (#2306).
	c.enrichWorkFromSearch(ctx, foreignID, b)

	return b, nil
}

// enrichWorkFromSearch fills the fields /works/{id}.json does not carry.
//
// An OpenLibrary work record has no publication date and no language. For
// OL1000175W ("Paying the Piper") the endpoint returns only authors, covers,
// description, key, subjects and title, while the search index reports
// first_publish_year 2002 and language ["eng"] for that same work. Because
// GetBook is what Re-bind fetches through, a re-bound book kept whatever stale
// date and language the record it replaced had left behind (#2306).
//
// This is the same enrichment GetAuthorWorks already applies to every work it
// returns, so a re-bound book now agrees with what an author sync would have
// produced for it rather than being a second-class record.
//
// Best-effort by design: the search index is a secondary source, so a failed
// or empty lookup leaves the fields as they were instead of failing the whole
// GetBook. Existing values are never overwritten.
func (c *Client) enrichWorkFromSearch(ctx context.Context, foreignID string, b *models.Book) {
	if b == nil || foreignID == "" {
		return
	}
	if b.ReleaseDate != nil && b.Language != "" {
		return
	}
	q := url.Values{
		"q":      {"key:/works/" + foreignID},
		"fields": {"key,first_publish_year,language"},
		"limit":  {"1"},
	}
	var resp searchResponse
	if err := c.getJSON(ctx, baseURL+"/search.json?"+q.Encode(), &resp); err != nil {
		slog.Debug("openlibrary: work search enrichment failed", "foreignId", foreignID, "error", err)
		markDateAndLanguageUnknown(b)
		return
	}
	if len(resp.Docs) == 0 {
		markDateAndLanguageUnknown(b)
		return
	}
	doc := resp.Docs[0]
	// The search index matches on more than an exact key, so confirm the doc
	// returned is the work asked for before copying anything off it.
	if strings.TrimPrefix(doc.Key, "/works/") != foreignID {
		slog.Debug("openlibrary: work search enrichment returned a different work",
			"want", foreignID, "got", doc.Key)
		markDateAndLanguageUnknown(b)
		return
	}
	if b.ReleaseDate == nil && doc.FirstPublishYear > 0 {
		t := time.Date(doc.FirstPublishYear, 1, 1, 0, 0, 0, 0, time.UTC)
		b.ReleaseDate = &t
	}
	if b.Language == "" {
		b.Language = pickPreferredLanguage(doc.Language)
	}
}

// markDateAndLanguageUnknown records that the search lookup did not answer, so
// a still-empty release date or language means "not determined", not "the work
// has none". A rebind reads it to avoid erasing the old values (#3104).
func markDateAndLanguageUnknown(b *models.Book) {
	if b.ReleaseDate == nil {
		b.UnknownFields = append(b.UnknownFields, models.BookFieldReleaseDate)
	}
	if b.Language == "" {
		b.UnknownFields = append(b.UnknownFields, models.BookFieldLanguage)
	}
}

// GetAuthorWorks fetches all works by an author. It merges two OpenLibrary
// endpoints: the /authors/{id}/works endpoint is the primary source because it
// includes series membership data — critical for series reconciliation — and is
// the stable, non-deprecated API; the /search endpoint (new FastAPI version,
// formerly /search.json) is a secondary source that enriches books with
// language, cover image, and first-publish-year metadata not available from the
// works list.
//
// Previously the search index was primary and /authors/{id}/works was a
// backfill. This was reversed when OpenLibrary deprecated /search.json (HTTP
// 500 "DEPRECATED ENDPOINT ACCESSED"), which broke series reconciliation for
// all users (issue #408). The works endpoint now leads; the search endpoint
// enriches when available.
//
// Noise (study guides, screenplay companions, film adaptations, etc.) is
// filtered at this layer so the authors-ingestion pipeline never sees it.
// Both upstream calls are best-effort: as long as one returns, we proceed —
// the other's failure is logged.
func (c *Client) GetAuthorWorks(ctx context.Context, authorForeignID string) ([]models.Book, error) {
	books, _, err := c.GetAuthorWorksSnapshot(ctx, authorForeignID)
	return books, err
}

// GetAuthorWorksSnapshot is the reconciliation-aware form of GetAuthorWorks.
// OpenLibrary's works and search endpoints are intentionally best-effort for a
// normal refresh, but a successful half-result must not be treated as proof
// that absent local books are stale.
func (c *Client) GetAuthorWorksSnapshot(ctx context.Context, authorForeignID string) ([]models.Book, bool, error) {
	books, complete, _, err := c.authorWorks(ctx, authorForeignID)
	return books, complete, err
}

// GetAuthorWorksForRefresh is the form of GetAuthorWorks an explicit author
// refresh uses to decide whether the answer may replace a cached catalogue
// (#2601). intact is false when an upstream call failed: the works endpoint,
// the search endpoint, or a later works page. That answer is short or missing
// the search fields for a reason the next call will not repeat.
//
// It differs from the snapshot's complete flag on purpose. complete is also
// false for a catalogue that is short by design, such as any author with more
// than 200 works in the search index or more than authorWorksMaxFetch works,
// and those get the same answer on every call, so replacing a cached copy
// with it loses nothing.
func (c *Client) GetAuthorWorksForRefresh(ctx context.Context, authorForeignID string) ([]models.Book, bool, error) {
	books, _, intact, err := c.authorWorks(ctx, authorForeignID)
	return books, intact, err
}

// authorWorks merges the works and search endpoints for GetAuthorWorks and
// its variants. complete reports that neither list was cut short for any
// reason; intact reports that no upstream call failed.
func (c *Client) authorWorks(ctx context.Context, authorForeignID string) (books []models.Book, complete, intact bool, err error) {
	var (
		primary            []authorWorkEntry
		primaryComplete    bool
		primaryInterrupted bool
		primaryErr         error
		enrichment         []models.Book
		enrichComplete     bool
		enrichErr          error
		wg                 sync.WaitGroup
	)

	wg.Add(2)
	go func() {
		defer wg.Done()
		primary, primaryComplete, primaryInterrupted, primaryErr = c.authorWorksBackfill(ctx, authorForeignID)
	}()
	go func() {
		defer wg.Done()
		enrichment, enrichComplete, enrichErr = c.searchAuthorWorks(ctx, authorForeignID)
	}()
	wg.Wait()

	if primaryErr != nil {
		slog.Warn("openlibrary: author works endpoint failed", "author", authorForeignID, "error", primaryErr)
	}
	if enrichErr != nil {
		slog.Debug("openlibrary: author search enrichment failed", "author", authorForeignID, "error", enrichErr)
	}
	if primaryErr != nil && enrichErr != nil {
		return nil, false, false, fmt.Errorf("get author works %s: primary=%w enrichment=%w", authorForeignID, primaryErr, enrichErr)
	}

	// Build enrichment index: workID → search result for fast lookup.
	enrichIndex := make(map[string]int, len(enrichment))
	for i, b := range enrichment {
		enrichIndex[b.ForeignID] = i
	}

	// index maps workID → position in `books`.
	index := make(map[string]int, len(primary))
	books = make([]models.Book, 0, len(primary)+len(enrichment))
	subtitles := make(map[string]string)

	for _, entry := range primary {
		workID := strings.TrimPrefix(entry.Key, "/works/")
		if workID == "" || entry.Title == "" {
			continue
		}
		if shouldFilterOLNoise(entry.Title, entry.Subjects) {
			continue
		}
		// After the noise check, which still needs to see "(Audio CD)".
		entry.Title = olDisplayTitle(entry.Title)
		b := models.Book{
			ForeignID:        workID,
			Title:            olTitle(entry.Title),
			SortTitle:        olTitle(entry.Title),
			Description:      extractText(entry.Description),
			Genres:           truncateSlice(entry.Subjects, 10),
			SeriesRefs:       seriesRefsFrom(c.resolveSeriesKeys(ctx, entry.Series)),
			MetadataProvider: "openlibrary",
			Monitored:        true,
			Status:           models.BookStatusWanted,
			Author: &models.Author{
				ForeignID:        authorForeignID,
				MetadataProvider: "openlibrary",
			},
		}
		for _, a := range entry.Authors {
			if key := strings.TrimPrefix(a.Author.Key, "/authors/"); key != "" {
				b.CreditedAuthorForeignIDs = append(b.CreditedAuthorForeignIDs, key)
			}
		}
		if len(entry.Covers) > 0 && entry.Covers[0] > 0 {
			b.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, entry.Covers[0])
		}
		// Enrich with data the search endpoint carries that works endpoint omits.
		if i, ok := enrichIndex[workID]; ok {
			e := enrichment[i]
			if b.ImageURL == "" && e.ImageURL != "" {
				b.ImageURL = e.ImageURL
			}
			if e.Language != "" {
				b.Language = e.Language
			}
			if b.ReleaseDate == nil {
				b.ReleaseDate = e.ReleaseDate
			}
			if e.RatingsCount > 0 {
				b.RatingsCount = e.RatingsCount
				b.AverageRating = e.AverageRating
			}
			// Older works records sometimes omit the authors array; the
			// search index's author_key list fills the gap (#1405).
			if len(b.CreditedAuthorForeignIDs) == 0 {
				b.CreditedAuthorForeignIDs = e.CreditedAuthorForeignIDs
			}
		}
		subtitles[workID] = strings.TrimSpace(entry.Subtitle)
		index[workID] = len(books)
		books = append(books, b)
	}

	// Append enrichment-only entries: works in the search index that the
	// /authors/{id}/works endpoint hasn't returned (can happen when the works
	// API is paginated or temporarily behind).
	for _, e := range enrichment {
		if _, ok := index[e.ForeignID]; ok {
			continue // already handled above
		}
		if shouldFilterOLNoise(e.Title, e.Genres) {
			continue
		}
		e.Title = olDisplayTitle(e.Title)
		e.SortTitle = e.Title
		e.Author = &models.Author{
			ForeignID:        authorForeignID,
			MetadataProvider: "openlibrary",
		}
		index[e.ForeignID] = len(books)
		books = append(books, e)
	}

	c.addVolumeSubtitles(ctx, books, subtitles)

	intact = primaryErr == nil && enrichErr == nil && !primaryInterrupted
	return books, intact && primaryComplete && enrichComplete, intact, nil
}

// searchAuthorWorks queries the OL search endpoint for all works by the given
// author. It returns one Book per indexed work, pre-populated with the fields
// the search index exposes (title, language, subjects, cover, first year).
// Series membership is not in the search response — callers get it from
// authorWorksBackfill (the /authors/{id}/works endpoint).
//
// Uses /search.json (FastAPI-backed JSON API). /search without .json is the
// HTML web-UI path still served by Solr, which returns HTTP 500
// "DEPRECATED ENDPOINT ACCESSED" for API consumers (issue #462).
func (c *Client) searchAuthorWorks(ctx context.Context, authorForeignID string) ([]models.Book, bool, error) {
	const resultLimit = 200
	u := fmt.Sprintf("%s/search.json?author_key=%s&fields=key,title,language,edition_count,first_publish_year,cover_i,isbn,subject,ratings_count,ratings_average,author_key&limit=200",
		baseURL, authorForeignID)
	var resp struct {
		NumFound int `json:"numFound"`
		Docs     []struct {
			Key              string      `json:"key"`
			Title            string      `json:"title"`
			Language         []string    `json:"language"`
			EditionCount     int         `json:"edition_count"`
			FirstPublishYear int         `json:"first_publish_year"`
			CoverI           *int        `json:"cover_i"`
			ISBN             []string    `json:"isbn"`
			Subject          subjectList `json:"subject"`
			RatingsCount     int         `json:"ratings_count"`
			RatingsAverage   float64     `json:"ratings_average"`
			AuthorKey        []string    `json:"author_key"`
		} `json:"docs"`
	}
	if err := c.getJSON(ctx, u, &resp); err != nil {
		return nil, false, err
	}
	books := make([]models.Book, 0, len(resp.Docs))
	for _, doc := range resp.Docs {
		workID := strings.TrimPrefix(doc.Key, "/works/")
		if workID == "" || doc.Title == "" {
			continue
		}
		b := models.Book{
			ForeignID:                workID,
			Title:                    olTitle(doc.Title),
			SortTitle:                olTitle(doc.Title),
			Genres:                   truncateSlice(doc.Subject, 10),
			Language:                 pickPreferredLanguage(doc.Language),
			RatingsCount:             doc.RatingsCount,
			AverageRating:            doc.RatingsAverage,
			ProviderISBNs:            doc.ISBN,
			MetadataProvider:         "openlibrary",
			Monitored:                true,
			Status:                   models.BookStatusWanted,
			CreditedAuthorForeignIDs: doc.AuthorKey,
		}
		if doc.CoverI != nil && *doc.CoverI > 0 {
			b.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, *doc.CoverI)
		}
		if doc.FirstPublishYear > 0 {
			t := time.Date(doc.FirstPublishYear, 1, 1, 0, 0, 0, 0, time.UTC)
			b.ReleaseDate = &t
		}
		books = append(books, b)
	}
	complete := len(resp.Docs) < resultLimit || (resp.NumFound > 0 && len(resp.Docs) >= resp.NumFound)
	return books, complete, nil
}

// authorWorksBackfill fetches the author's works list from OpenLibrary's
// /authors/{id}/works endpoint. The raw entries are returned so the caller
// can decide how to merge them with the primary search-index results.
//
// The endpoint is paginated: it returns at most authorWorksPageSize entries
// per call and advertises the catalogue total in the response's Size field.
// Previously only the first page was fetched, so authors with more than one
// page of works had their catalogue silently truncated (issue: users seeing a
// hard cap of 100 books on prolific authors). We now page through until the
// catalogue is exhausted, bounded by authorWorksMaxFetch to keep pathological
// or maliciously large responses from running away.
//
// complete reports that the whole list was collected. interrupted reports
// the one way it can come up short because of a failure rather than by
// design: a later page erroring after earlier pages succeeded (#2601).
func (c *Client) authorWorksBackfill(ctx context.Context, authorForeignID string) (entries []authorWorkEntry, complete, interrupted bool, err error) {
	for offset := 0; offset < authorWorksMaxFetch; offset += authorWorksPageSize {
		u := fmt.Sprintf("%s/authors/%s/works.json?limit=%d&offset=%d",
			baseURL, authorForeignID, authorWorksPageSize, offset)
		var resp authorWorksResponse
		if err := c.getJSON(ctx, u, &resp); err != nil {
			if offset == 0 {
				return nil, false, false, err
			}
			// A later page failing shouldn't discard the works already
			// collected — return what we have and let enrichment fill gaps.
			slog.Warn("openlibrary: author works pagination stopped early",
				"author", authorForeignID, "offset", offset, "error", err)
			interrupted = true
			break
		}
		entries = append(entries, resp.Entries...)
		// Stop on a short page (end of list) or once we've collected the
		// advertised total. Size is omitted (0) by older/partial responses,
		// in which case the short-page check is the authoritative terminator.
		if resp.Size > 0 {
			if len(entries) >= resp.Size {
				complete = true
				break
			}
			if len(resp.Entries) < authorWorksPageSize {
				// The provider advertised more works than it returned. Keep the
				// usable page, but do not make absence authoritative.
				break
			}
		} else if len(resp.Entries) < authorWorksPageSize {
			complete = true
			break
		}
	}
	if !complete && len(entries) >= authorWorksMaxFetch {
		slog.Warn("openlibrary: author works hit pagination cap; catalogue may be truncated",
			"author", authorForeignID, "cap", authorWorksMaxFetch)
	}
	return entries, complete, interrupted, nil
}

// pickPreferredLanguage returns "eng" if present in the list, otherwise the
// first entry. Empty list returns "". Books with an empty language still pass
// through the profile language filter via the unknown-language fallback.
func pickPreferredLanguage(langs []string) string {
	if len(langs) == 0 {
		return ""
	}
	if slices.Contains(langs, "eng") {
		return "eng"
	}
	return langs[0]
}

// resolveSeriesKeys replaces each structured series entry ("/series/OL…L #21",
// see flexStringSlice) with its series name ("Vindserien #21"), so it reaches
// parseSeriesRef like the plain string form and the same series gets the same
// ol-series id either way. An entry whose name can't be found is dropped.
func (c *Client) resolveSeriesKeys(ctx context.Context, series []string) []string {
	out := series[:0:0]
	for _, s := range series {
		key, pos, _ := strings.Cut(s, " #")
		if !seriesKeyRe.MatchString(key) {
			out = append(out, s)
			continue
		}
		name := c.seriesName(ctx, key)
		if name == "" {
			continue
		}
		if pos != "" {
			name += " #" + pos
		}
		out = append(out, name)
	}
	return out
}

// seriesName returns the name of a structured series record, from the cache
// or /series/<id>.json. A record OpenLibrary doesn't have is cached as "";
// any other failure isn't cached, so a later sync asks again.
func (c *Client) seriesName(ctx context.Context, key string) string {
	c.seriesNamesMu.Lock()
	name, ok := c.seriesNames[key]
	failedAt, failed := c.seriesFailed[key]
	c.seriesNamesMu.Unlock()
	if ok {
		return name
	}
	if failed && time.Since(failedAt) < seriesRetryAfter {
		return ""
	}
	var rec struct {
		Name string `json:"name"`
	}
	err := c.getJSON(ctx, baseURL+key+".json", &rec)
	c.seriesNamesMu.Lock()
	defer c.seriesNamesMu.Unlock()
	if err != nil && !errors.Is(err, ErrNotFound) {
		slog.Debug("openlibrary: series lookup failed", "series", key, "error", err)
		if c.seriesFailed == nil {
			c.seriesFailed = map[string]time.Time{}
		}
		c.seriesFailed[key] = time.Now()
		return ""
	}
	name = strings.TrimSpace(rec.Name)
	if r := []rune(name); len(r) > maxSeriesNameRunes {
		name = strings.TrimSpace(string(r[:maxSeriesNameRunes]))
	}
	if c.seriesNames == nil {
		c.seriesNames = map[string]string{}
	}
	c.seriesNames[key] = name
	delete(c.seriesFailed, key)
	return name
}

// seriesRefsFrom parses the OL series strings attached to a works-endpoint
// entry into SeriesRefs, flagging the first KEPT entry Primary. Entries whose
// title yields no usable slug are dropped rather than sharing a ForeignID
// (#1645).
func seriesRefsFrom(series []string) []models.SeriesRef {
	if len(series) == 0 {
		return nil
	}
	refs := make([]models.SeriesRef, 0, len(series))
	for _, s := range series {
		if s == "" {
			continue
		}
		ref, ok := parseSeriesRef(s)
		if !ok {
			continue
		}
		// See GetBook: primary is the first ref KEPT, not input index (#1645).
		ref.Primary = len(refs) == 0
		refs = append(refs, ref)
	}
	return refs
}

// olNoiseSubjects are case-insensitive substrings in an OL work's subjects
// array that signal companion material, criticism, or adaptations rather
// than a primary authored work.
var olNoiseSubjects = []string{
	"study guides",
	"study and teaching",
	"literary criticism",
	"criticism and interpretation",
	"cliffsnotes",
	"sparknotes",
	"motion picture adaptations",
	"film adaptations",
	"television adaptations",
	"screenplays",
	// "history and criticism" is the LoC subject phrase OL attaches to
	// secondary works (companion guides, art books, critical studies) about
	// an author rather than by them — distinct from "literary criticism" /
	// "criticism and interpretation" above, which use different word order
	// and were confirmed (via a real author's catalogue) not to substring-match
	// it.
	"history and criticism",
	// "authors, biography" is OL's subject tag for a biography written about
	// an author. Deliberately not bare "biography": that substring also
	// appears inside "autobiography", which is legitimately self-authored
	// and must not be filtered.
	"authors, biography",
}

// olNoiseTitleFragments are case-insensitive substrings in a work title that
// flag summaries, study guides, or audio-only physical editions that OL
// sometimes represents as separate Works rather than editions.
var olNoiseTitleFragments = []string{
	"summary and analysis",
	"summary & analysis",
	"summary of",
	"study guide",
	"reader's guide",
	"reading guide",
	"teacher's guide",
	"cliffsnotes",
	"sparknotes",
	"supersummary",
	"instaread",
	"workbook",
	"audio cd",
}

// shouldFilterOLNoise returns true when an OpenLibrary work looks like
// companion material (study guide, summary, adaptation, audio-CD edition)
// rather than a real authored work. The goal is to keep an author's
// catalogue clean without being aggressive enough to drop legitimate works.
func shouldFilterOLNoise(title string, subjects []string) bool {
	lt := strings.ToLower(title)
	for _, f := range olNoiseTitleFragments {
		if strings.Contains(lt, f) {
			return true
		}
	}
	for _, s := range subjects {
		ls := strings.ToLower(s)
		for _, n := range olNoiseSubjects {
			if strings.Contains(ls, n) {
				return true
			}
		}
	}
	return false
}

// GetEditions fetches a work's editions from /works/{id}/editions.json.
//
// The endpoint is paginated the same way /authors/{id}/works is: it returns at
// most `limit` entries per call and advertises the work's edition total in
// Size. This used to request one limit=50 page, so a work with more editions
// than that reported only 50 of them, in whatever order OpenLibrary happened to
// return — which is neither publication nor popularity order (#1779).
//
// The truncation reached further than a short list. The MinPages and
// SkipMissingISBN metadata-profile filters ask whether ANY edition carries a
// page count or an ISBN, so a work whose qualifying editions all sat past
// position 50 was dropped from the author's library on sync. Fantastic Mr Fox
// (OL45804W) is the case from the report: 139 editions, 76 of them carrying a
// page count, and more than half of those past the old cap.
//
// Pagination stops on a short page, on reaching the advertised Size, or at
// editionsMaxFetch. A first-page failure is returned to the caller; a later
// page failing keeps the editions already collected rather than discarding
// them, matching authorWorksBackfill.
func (c *Client) GetEditions(ctx context.Context, bookForeignID string) ([]models.Edition, error) {
	editions := make([]models.Edition, 0, editionsPageSize)
	for offset := 0; offset < editionsMaxFetch; offset += editionsPageSize {
		u := fmt.Sprintf("%s/works/%s/editions.json?limit=%d&offset=%d",
			baseURL, bookForeignID, editionsPageSize, offset)
		var resp editionsResponse
		if err := c.getJSON(ctx, u, &resp); err != nil {
			if offset == 0 {
				return nil, fmt.Errorf("get editions for %s: %w", bookForeignID, err)
			}
			slog.Warn("openlibrary: edition pagination stopped early",
				"work", bookForeignID, "offset", offset, "error", err)
			break
		}

		for _, e := range resp.Entries {
			editions = append(editions, editionFromEntry(e))
		}

		if len(resp.Entries) < editionsPageSize ||
			(resp.Size > 0 && len(editions) >= resp.Size) {
			break
		}
	}
	if len(editions) >= editionsMaxFetch {
		slog.Warn("openlibrary: editions hit pagination cap; edition list may be truncated",
			"work", bookForeignID, "cap", editionsMaxFetch)
	}
	return editions, nil
}

// editionFromEntry maps one /works/{id}/editions.json entry onto an Edition.
func editionFromEntry(e editionEntry) models.Edition {
	ed := models.Edition{
		ForeignID: strings.TrimPrefix(e.Key, "/books/"),
		Title:     e.Title,
		Publisher: first(e.Publishers),
		Format:    e.PhysicalFormat,
		NumPages:  nilIfZero(e.NumberOfPages),
		Monitored: true,
	}
	if len(e.ISBN13) > 0 {
		ed.ISBN13 = &e.ISBN13[0]
	}
	if len(e.ISBN10) > 0 {
		ed.ISBN10 = &e.ISBN10[0]
	}
	if len(e.Languages) > 0 {
		ed.Language = strings.TrimPrefix(e.Languages[0].Key, "/languages/")
	}
	if len(e.Covers) > 0 && e.Covers[0] > 0 {
		ed.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, e.Covers[0])
	}
	format := strings.ToLower(ed.Format)
	ed.IsEbook = strings.Contains(format, "ebook") || strings.Contains(format, "kindle")
	return ed
}

// FillMissingWorkLanguages derives a language for any book that arrived with an
// empty Language by sampling its OpenLibrary editions. OL works carry no
// language at the work level; the /search.json enricher only backfills language
// for works it indexes, so a tail of works (often translations) reach the
// allowed_languages filter with Language="" and pass through the
// unknown-language fallback (#891).
//
// For each such book it fetches /works/{id}/editions.json?limit=N (N capped by
// editionSampleCap) and takes the majority edition language. Results are
// memoized per work ID so refresh passes — and the cover derivation, which
// reads the same sample — don't re-fetch. The mutation is done in place.
// Per-work fetch failures are logged at debug and leave Language="" so the
// caller's unknown-language behavior still applies.
//
// Sampling runs authorWorkSampleConcurrency works at a time: each book is
// written by exactly one goroutine and the sample cache is mutex-guarded, so
// the fan-out is a pure latency win over the previous strictly-serial loop
// (#1888).
//
// Callers should only invoke this when the active metadata profile actually
// restricts language (allowed_languages != "any"); there is no point spending
// the editions round-trips when the filter would pass everything anyway.
// It returns the number of books whose Language was populated from sampling so
// callers can surface it in their filter-decision logs.
func (c *Client) FillMissingWorkLanguages(ctx context.Context, books []models.Book) int {
	targets := make([]int, 0, len(books))
	for i := range books {
		if books[i].Language != "" || !ownsWork(books[i]) {
			continue
		}
		targets = append(targets, i)
	}

	var filled atomic.Int64
	concurrency.RunBounded(ctx, targets, authorWorkSampleConcurrency, func(ctx context.Context, i int) {
		if lang := c.sampleWorkEditions(ctx, books[i].ForeignID).language; lang != "" {
			books[i].Language = lang
			filled.Add(1)
		}
	})
	return int(filled.Load())
}

// ownsWork reports whether book is an OpenLibrary work, the only kind with a
// /works/{id}/editions.json to sample. A work merged in from another provider
// (Hardcover "hc:", Audible "audible:", DNB "dnb:") is skipped: asking
// OpenLibrary for it is a guaranteed "not found", one wasted request per work
// on every pass (#3091). The provider prefix is the test, with the book's
// MetadataProvider as a second one for a supplement that left the prefix off.
func ownsWork(book models.Book) bool {
	id := strings.TrimSpace(book.ForeignID)
	if id == "" || strings.Contains(id, ":") {
		return false
	}
	p := strings.TrimSpace(book.MetadataProvider)
	return p == "" || strings.EqualFold(p, "openlibrary")
}

// sampleWorkEditions returns the language and cover derived for a work.
// Results (including the all-empty result) are cached per work ID, so the
// language and cover derivations share one derivation between them rather
// than paying for one each (#1888).
//
// The work's cover_edition comes first (#1779). It is the edition
// OpenLibrary's own work page features, so it is what a user comparing
// Bindery with openlibrary.org expects, and unlike the editions endpoint,
// whose order means nothing, it does not change with how many translations
// a work has. The work record and that one edition are both plain document
// fetches. Only what the cover edition does not supply is then taken from an
// editionSampleCap sample of the editions list, as before: the majority
// language, and a cover from an edition in that language where the sample has
// one. A work-level cover, which the work record carries for free, is
// preferred to a sampled one.
//
// Cost, against the single editions sample this used to make: up to two
// extra requests per sampled work.
//   - featured edition with both a language and a cover: work record and
//     featured edition, two requests (the sample is skipped).
//   - featured edition missing either one: work record, featured edition and
//     the sample, three requests.
//   - no featured edition, or the work record fails: work record and the
//     sample, two requests.
//
// Each is made once per work per run and shared by both derivations.
func (c *Client) sampleWorkEditions(ctx context.Context, workID string) workEditionSample {
	if sample, ok := c.cachedWorkSample(workID); ok {
		return sample
	}

	var sample workEditionSample
	var work workResponse
	if err := c.getJSON(ctx, fmt.Sprintf("%s/works/%s.json", baseURL, workID), &work); err != nil {
		slog.Debug("openlibrary: work record fetch for edition sampling failed", "work", workID, "error", err)
	} else {
		if work.CoverEdition != nil {
			if key := strings.TrimPrefix(strings.TrimSpace(work.CoverEdition.Key), "/books/"); key != "" {
				var featured editionEntry
				if err := c.getJSON(ctx, fmt.Sprintf("%s/books/%s.json", baseURL, key), &featured); err != nil {
					slog.Debug("openlibrary: cover edition fetch failed", "work", workID, "edition", key, "error", err)
				} else {
					sample.language = majorityEditionLanguage([]editionEntry{featured})
					sample.cover = firstEditionCover([]editionEntry{featured})
				}
			}
		}
		if sample.cover == "" && len(work.Covers) > 0 && work.Covers[0] > 0 {
			sample.cover = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, work.Covers[0])
		}
	}
	if sample.language != "" && sample.cover != "" {
		c.setCachedWorkSample(workID, sample)
		return sample
	}

	u := fmt.Sprintf("%s/works/%s/editions.json?limit=%d", baseURL, url.PathEscape(workID), editionSampleCap)
	var resp editionsResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		slog.Debug("openlibrary: edition sampling failed", "work", workID, "error", err)
		// Cache what we have, a miss included, so a flaky or expensive call
		// is not retried this run.
		c.setCachedWorkSample(workID, sample)
		return sample
	}

	if sample.language == "" {
		sample.language = majorityEditionLanguage(resp.Entries)
	}
	if sample.cover == "" {
		sample.cover = editionCoverInLanguage(resp.Entries, sample.language)
	}
	c.setCachedWorkSample(workID, sample)
	return sample
}

// editionCoverInLanguage returns the cover of the first sampled edition in
// language that has one, so a work read as English does not take the cover
// of a translation that happened to come first (#1779). Failing that it takes
// the first cover of an edition with no language recorded, and only then any
// cover at all, as firstEditionCover always did.
func editionCoverInLanguage(entries []editionEntry, language string) string {
	if language != "" {
		var inLanguage, unknown []editionEntry
		for _, e := range entries {
			switch langs := entryLanguages(e); {
			case len(langs) == 0:
				unknown = append(unknown, e)
			case slices.Contains(langs, language):
				inLanguage = append(inLanguage, e)
			}
		}
		if cover := firstEditionCover(inLanguage); cover != "" {
			return cover
		}
		if cover := firstEditionCover(unknown); cover != "" {
			return cover
		}
	}
	return firstEditionCover(entries)
}

// entryLanguages returns an edition's language codes ("eng"), without the
// "/languages/" prefix.
func entryLanguages(e editionEntry) []string {
	out := make([]string, 0, len(e.Languages))
	for _, l := range e.Languages {
		if code := strings.TrimPrefix(l.Key, "/languages/"); code != "" {
			out = append(out, code)
		}
	}
	return out
}

// majorityEditionLanguage returns the most common language across the sampled
// editions, preferring "eng" on a tie so an author's English work isn't
// reclassified by a couple of foreign editions. Empty languages are ignored;
// "" is returned when no edition carries a language.
func majorityEditionLanguage(entries []editionEntry) string {
	counts := map[string]int{}
	for _, e := range entries {
		for _, l := range e.Languages {
			code := strings.TrimPrefix(l.Key, "/languages/")
			if code != "" {
				counts[code]++
			}
		}
	}
	if len(counts) == 0 {
		return ""
	}
	best := ""
	bestN := 0
	for code, n := range counts {
		if n > bestN || (n == bestN && code == "eng") {
			best, bestN = code, n
		}
	}
	return best
}

func (c *Client) cachedWorkSample(workID string) (workEditionSample, bool) {
	if c.workSampleCache == nil {
		return workEditionSample{}, false
	}
	c.workSampleMu.Lock()
	defer c.workSampleMu.Unlock()
	sample, ok := c.workSampleCache[workID]
	return sample, ok
}

func (c *Client) setCachedWorkSample(workID string, sample workEditionSample) {
	if c.workSampleCache == nil {
		return
	}
	c.workSampleMu.Lock()
	defer c.workSampleMu.Unlock()
	c.workSampleCache[workID] = sample
}

// FillMissingWorkCovers backfills a cover for any book that arrived with an
// empty ImageURL by sampling its OpenLibrary editions. Work records frequently
// carry no cover even when their editions do (#1748); the /search.json and
// /works enrichers only ever read the work-level cover, so those books reach
// the UI with image_url="". For each such book it fetches
// /works/{id}/editions.json?limit=N (N capped by editionSampleCap) and takes
// the first edition that has a cover. Results are memoized per work ID
// (including misses) and shared with the language derivation, so a refresh that
// runs both phases samples each work once (#1888). The mutation is in place and
// runs authorWorkSampleConcurrency works at a time.
//
// Only OpenLibrary works are sampled: a book merged in from another provider
// (Hardcover "hc:", DNB "dnb:", Audible "audible:") has no OL editions endpoint
// and would 404, so it is skipped. It returns the number of books whose cover
// was populated.
func (c *Client) FillMissingWorkCovers(ctx context.Context, books []models.Book) int {
	targets := make([]int, 0, len(books))
	for i := range books {
		if books[i].ImageURL != "" || !ownsWork(books[i]) {
			continue
		}
		targets = append(targets, i)
	}

	var filled atomic.Int64
	concurrency.RunBounded(ctx, targets, authorWorkSampleConcurrency, func(ctx context.Context, i int) {
		if cover := c.sampleWorkEditions(ctx, books[i].ForeignID).cover; cover != "" {
			books[i].ImageURL = cover
			filled.Add(1)
		}
	})
	return int(filled.Load())
}

// firstEditionCover returns the cover URL of the first sampled edition that has
// one, or "" when none of them carries a cover.
//
// It used to say the entries arrive "most-held printings first". They do not:
// /works/{id}/editions.json takes no sort parameter and its order is neither
// publication nor popularity order, so which edition this lands on is not
// meaningful (#1779). sampleWorkEditions therefore asks the work's
// cover_edition first and, failing that, prefers an edition in the sampled
// language (editionCoverInLanguage); this is the last resort.
func firstEditionCover(entries []editionEntry) string {
	for _, e := range entries {
		if len(e.Covers) > 0 && e.Covers[0] > 0 {
			return fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, e.Covers[0])
		}
	}
	return ""
}

// GetSubjectBooks fetches the top books for an OpenLibrary subject.
// subject should be a lowercase slug using underscores, e.g. "science_fiction" or "fantasy".
// Returns candidates suitable for use as genre-popular recommendations.
func (c *Client) GetSubjectBooks(ctx context.Context, subject string, limit int) ([]models.RecommendationCandidate, error) {
	if limit <= 0 {
		limit = 20
	}
	u := fmt.Sprintf("%s/subjects/%s.json?limit=%d", baseURL, url.PathEscape(subject), limit)
	var resp subjectBooksResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		return nil, fmt.Errorf("get subject books %q: %w", subject, err)
	}

	candidates := make([]models.RecommendationCandidate, 0, len(resp.Works))
	for _, w := range resp.Works {
		w.Title = olDisplayTitle(w.Title)
		workID := strings.TrimPrefix(w.Key, "/works/")
		cand := models.RecommendationCandidate{
			ForeignID: workID,
			Title:     olTitle(w.Title),
			Genres:    truncateSlice(w.Subject, 10),
			MediaType: models.MediaTypeEbook,
		}
		if w.CoverID != nil && *w.CoverID > 0 {
			cand.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, *w.CoverID)
		}
		if w.FirstPublishYear > 0 {
			t := time.Date(w.FirstPublishYear, 1, 1, 0, 0, 0, 0, time.UTC)
			cand.ReleaseDate = &t
		}
		if len(w.Authors) > 0 {
			cand.AuthorName = w.Authors[0].Name
		}
		candidates = append(candidates, cand)
	}
	return candidates, nil
}

// GetBookByISBN resolves an ISBN to a Book. When the edition record links a
// work, the work is authoritative and is fetched in full. Otherwise the Book is
// built from the edition record itself, with the author resolved from the
// edition's author key — the same extra round trip the work path already pays
// inside GetBook. A 404 means "not in OpenLibrary's catalog" and returns
// (nil, nil), not an error.
func (c *Client) GetBookByISBN(ctx context.Context, isbn string) (*models.Book, error) {
	u := fmt.Sprintf("%s/isbn/%s.json", baseURL, isbn)
	var resp isbnResponse
	if err := c.getJSON(ctx, u, &resp); err != nil {
		// Treat 404 as "no such ISBN" rather than an upstream error so the
		// API layer can respond with a friendly message (issue #284).
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("isbn lookup %s: %w", isbn, err)
	}

	// If we have a work reference, get the full work
	if len(resp.Works) > 0 {
		workID := strings.TrimPrefix(resp.Works[0].Key, "/works/")
		return c.GetBook(ctx, workID)
	}
	resp.Title = olDisplayTitle(resp.Title)

	// Fallback: construct from ISBN response
	b := &models.Book{
		ForeignID:        strings.TrimPrefix(resp.Key, "/books/"),
		Title:            olTitle(resp.Title),
		SortTitle:        olTitle(resp.Title),
		MetadataProvider: "openlibrary",
		Monitored:        true,
		Status:           models.BookStatusWanted,
	}
	if len(resp.Covers) > 0 && resp.Covers[0] > 0 {
		b.ImageURL = fmt.Sprintf("%s/b/id/%d-L.jpg", coverURL, resp.Covers[0])
	}

	// Resolve the author from the edition record. Editions with no /works/
	// link still name their authors, and nothing downstream fills this in:
	// cacheISBNBook and enrichBook cover description, cover, rating, genres
	// and language, never the author. Without this the result renders
	// authorless and the caller has no author to add the book under (#2187).
	//
	// Best-effort, mirroring GetBook's own author resolution: a missing or
	// unresolvable author must not sink an otherwise good ISBN lookup, so the
	// failure is logged and the book returned without one.
	if len(resp.Authors) > 0 {
		authorKey := strings.TrimPrefix(resp.Authors[0].Key, "/authors/")
		if authorKey != "" {
			author, err := c.GetAuthor(ctx, authorKey)
			if err != nil {
				slog.Warn("openlibrary: failed to resolve isbn edition author",
					"isbn", isbn, "key", authorKey, "error", err)
			} else {
				b.Author = author
				b.AuthorID = author.ID
			}
		}
	}

	return b, nil
}

// getJSON fetches rawURL and decodes it into target through the request loop
// every HTTP metadata provider shares (package providerhttp): retries with
// Retry-After and jittered backoff, a refusal that holds every request this
// client makes rather than just the refused one, and the providererr marks on
// what is left. OpenLibrary throttles per user agent, and a bulk author import
// used to storm it until the 429s became timeouts and connection refusals
// (#2075). A 404 is ErrNotFound.
//
// Transport errors keep their chain ("openlibrary request: %w"): callers and
// tests rely on errors.Is(err, context.Canceled) and DeadlineExceeded to
// classify them. OpenLibrary is keyless, so the URL a transport error embeds
// carries no secret to redact (#1144 added redaction here, but it matched
// nothing in OL URLs and only flattened the chain).
func (c *Client) getJSON(ctx context.Context, rawURL string, target interface{}) error {
	resp, err := providerhttp.Do(ctx, c.http, c.gate, providerhttp.Request{
		Provider: "openlibrary",
		URL:      rawURL,
		Header:   http.Header{"Accept": {"application/json"}},
		Pass:     []int{http.StatusNotFound},
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

// extractText handles OpenLibrary's description field which can be a string
// or an object like {"type": "/type/text", "value": "..."}. A double quote
// left unpaired at either end is dropped (trimUnmatchedQuote).
func extractText(v interface{}) string {
	switch t := v.(type) {
	case string:
		return trimUnmatchedQuote(t)
	case map[string]interface{}:
		if val, ok := t["value"]; ok {
			if s, ok := val.(string); ok {
				return trimUnmatchedQuote(s)
			}
		}
	}
	return ""
}

func sortName(name string) string {
	return textutil.SortName(name)
}

func first(s []string) string {
	if len(s) > 0 {
		return s[0]
	}
	return ""
}

func nilIfZero(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}

func truncateSlice(s []string, max int) []string {
	if s == nil {
		return []string{}
	}
	if len(s) > max {
		return s[:max]
	}
	return s
}

// rePoundPos matches a series position suffix like "#1" or "#1.5".
var rePoundPos = regexp.MustCompile(`\s*#(\d+(?:\.\d+)?)\s*$`)

// reBookPos matches variants like ", Book 1", " -- Book 2", " Book 3".
var reBookPos = regexp.MustCompile(`(?:,?\s*-{1,2}\s*|,\s*|\s+)[Bb]ook\s+(\d+(?:\.\d+)?)\s*$`)

// parseSeriesRef parses an OpenLibrary series string (e.g. "Dune Chronicles #1")
// into a SeriesRef with a stable ForeignID slug, extracted title, and position.
//
// Reports ok=false when the title yields no usable slug, in which case the
// caller must DROP the ref. Emitting a prefix-only "ol-series:" ForeignID would
// make every such series collide onto one row (#1645).
func parseSeriesRef(raw string) (models.SeriesRef, bool) {
	title := strings.TrimSpace(raw)
	position := ""

	if m := rePoundPos.FindStringSubmatchIndex(title); m != nil {
		position = title[m[2]:m[3]]
		title = strings.TrimSpace(title[:m[0]])
	} else if m := reBookPos.FindStringSubmatchIndex(title); m != nil {
		position = title[m[2]:m[3]]
		title = strings.TrimSpace(title[:m[0]])
	}

	slug := seriesSlug(title)
	if slug == "" {
		return models.SeriesRef{}, false
	}
	return models.SeriesRef{
		ForeignID: "ol-series:" + slug,
		Title:     title,
		Position:  position,
	}, true
}

// seriesSlug converts a series title to a lowercase slug suitable for use as a
// foreign_id (e.g. "Dune Chronicles" → "dune-chronicles").
// seriesSlug builds the stable identity part of a series ForeignID.
//
// It NFD-decomposes and drops combining marks, so accented Latin folds to its
// base letters ("Ödland" → "odland"), then keeps Unicode letters and numbers
// and collapses everything else to a single "-".
//
// Both of those matter (#1645). The previous version kept only ASCII [a-z0-9]
// and dropped every other rune, which produced two distinct failures:
//
//   - A title with NO ASCII alphanumerics slugged to the empty string, so the
//     ForeignID degenerated to the bare prefix "ol-series:". Since
//     SeriesRepo.CreateOrGet is INSERT OR IGNORE keyed on foreign_id, the first
//     non-Latin series to arrive claimed that row and every later Japanese,
//     Chinese, Russian, Greek, Hebrew or Arabic series bound to it — one row
//     holding books from every unrelated series.
//   - Accented Latin silently collided: "Ödland" and "Ådland" both dropped
//     their leading rune and slugged to "dland".
//
// Keeping \p{L}/\p{N} rather than transliterating means "三体" stays "三体".
// That is fine for an identity key — it only has to be stable and distinct, not
// readable — and it is what makes non-Latin series distinguishable at all.
//
// Returns "" when the title carries no letters or digits at all (pure
// punctuation or emoji). Callers MUST treat that as "no usable identity" and
// skip the series rather than emitting a prefix-only ForeignID.
func seriesSlug(title string) string {
	var b strings.Builder
	prevDash := false
	// textutil.FoldForSlug has already NFC-composed, lowercased, and stripped
	// diacritics from Latin and Greek. Marks that survive it belong to scripts
	// where they are letters rather than accents (kana dakuten, Devanagari
	// vowel signs, Hebrew niqqud), so they count as word characters here —
	// treating them as separators shatters one title into fragments and lets
	// unrelated titles collide, which is what this slug exists to prevent.
	for _, r := range textutil.FoldForSlug(title) {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r) ||
			unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r):
			b.WriteRune(r)
			prevDash = false
		default:
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}
