package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
)

type SearchHandler struct {
	meta *metadata.Aggregator
	// books and authors are consulted to stamp each metadata result with the
	// library row it already corresponds to (#1227). Either may be nil, in
	// which case results are returned unstamped.
	books   *db.BookRepo
	authors *db.AuthorRepo
}

// bookSearchResult exposes transient provider identifiers without adding them
// to every Book response. ProviderISBNs exists only while metadata is being
// searched; persisted books load their identifiers from the editions table.
//
// LibraryBookID is set when the result's foreign id already resolves to a book
// the requesting user owns, so the client can offer "open" instead of "add"
// (#1227). It is the book row's id, distinct from the embedded Book.ID, which
// is the provider's transient value (usually 0) on a search result.
type bookSearchResult struct {
	models.Book
	ISBNs         []string `json:"isbns,omitempty"`
	LibraryBookID *int64   `json:"libraryBookId,omitempty"`
	// RequestableFormats is set for a requester only, on a book they can see
	// in the library that still lacks a format (#3898): the formats a request
	// can ask for. It is never set for a book the stamp would not have
	// covered, so it says nothing about another account's book.
	RequestableFormats []string `json:"requestableFormats,omitempty"`
}

// authorSearchResult is the author counterpart of bookSearchResult.
// LibraryAuthorID is set when the result's foreign id matches a library author
// visible to the requesting user, by primary id or alternate identifier.
type authorSearchResult struct {
	models.Author
	LibraryAuthorID *int64 `json:"libraryAuthorId,omitempty"`
}

// stampLibraryBooks fills LibraryBookID on every result whose foreign id the
// requesting user already owns, with one query for the whole list. A lookup
// failure is logged and leaves the results unstamped: the upstream search
// succeeded and that is what the caller asked for.
func (h *SearchHandler) stampLibraryBooks(ctx context.Context, results []bookSearchResult) {
	if h.books == nil || len(results) == 0 {
		return
	}
	ids := make([]string, 0, len(results))
	for i := range results {
		if results[i].ForeignID != "" {
			ids = append(ids, results[i].ForeignID)
		}
	}
	found, err := h.books.LibraryIDsByForeignIDsForUser(ctx, ids, auth.ListScopeUserID(ctx))
	if err != nil {
		slog.Warn("search: library book lookup failed, results left unstamped", "error", err)
		return
	}
	for i := range results {
		if id, ok := found[results[i].ForeignID]; ok {
			libraryID := id
			results[i].LibraryBookID = &libraryID
		}
	}
	h.unstampRequestableBooks(ctx, results)
}

// unstampRequestableBooks drops the stamp, for a requester, from a book the
// library holds without every format (#3898). The stamp reads "In your
// library" and leaves a requester no action, so it is kept only when both
// formats are covered (file on disk or monitored) and no request could be
// accepted. A requester picks the format in the confirm step, so one missing
// format is enough to offer the book, and RequestableFormats tells the dialog
// which ones are left. Admins and users keep the stamp, since they get an Open
// link either way.
//
// Only stamped rows are looked at, and the stamp is scoped to what the caller
// may see, so a book held by another account is never described here.
func (h *SearchHandler) unstampRequestableBooks(ctx context.Context, results []bookSearchResult) {
	if auth.UserRoleFromContext(ctx) != auth.RoleRequester {
		return
	}
	var ids []string
	for i := range results {
		if results[i].LibraryBookID != nil {
			ids = append(ids, results[i].ForeignID)
		}
	}
	if len(ids) == 0 {
		return
	}
	held, err := h.books.GetByForeignIDs(ctx, ids)
	if err != nil {
		slog.Warn("search: requester library lookup failed, stamps kept", "error", err)
		return
	}
	for i := range results {
		book := held[results[i].ForeignID]
		if book == nil || results[i].LibraryBookID == nil {
			continue
		}
		missingEbook, missingAudio := missingRequestFormats(book, models.MediaTypeBoth)
		if !missingEbook && !missingAudio {
			continue
		}
		results[i].LibraryBookID = nil
		if missingEbook {
			results[i].RequestableFormats = append(results[i].RequestableFormats, models.MediaTypeEbook)
		}
		if missingAudio {
			results[i].RequestableFormats = append(results[i].RequestableFormats, models.MediaTypeAudiobook)
		}
	}
}

// stampLibraryAuthors is stampLibraryBooks for author results.
func (h *SearchHandler) stampLibraryAuthors(ctx context.Context, results []authorSearchResult) {
	if h.authors == nil || len(results) == 0 {
		return
	}
	ids := make([]string, 0, len(results))
	for i := range results {
		if results[i].ForeignID != "" {
			ids = append(ids, results[i].ForeignID)
		}
	}
	found, err := h.authors.LibraryIDsByAnyForeignIDsForUser(ctx, ids, auth.ListScopeUserID(ctx))
	if err != nil {
		slog.Warn("search: library author lookup failed, results left unstamped", "error", err)
		return
	}
	for i := range results {
		if id, ok := found[strings.TrimSpace(results[i].ForeignID)]; ok {
			libraryID := id
			results[i].LibraryAuthorID = &libraryID
		}
	}
}

// libraryAuthorsFirst moves the results already in the caller's library to the
// top, keeping the ranking's order within each group (#4657). The aggregator
// ranks by how well the name matches the query, so an author the user already
// has under a name in another script (村上春樹 for "Haruki Murakami") scored
// zero and came last, below small Latin duplicates. Runs after
// stampLibraryAuthors, so it sees only the stamps the caller may see.
func libraryAuthorsFirst(results []authorSearchResult) {
	slices.SortStableFunc(results, func(a, b authorSearchResult) int {
		switch {
		case a.LibraryAuthorID != nil && b.LibraryAuthorID == nil:
			return -1
		case a.LibraryAuthorID == nil && b.LibraryAuthorID != nil:
			return 1
		}
		return 0
	})
}

const maxBookSearchISBNs = 100

func newBookSearchResult(book models.Book) bookSearchResult {
	capacity := min(maxBookSearchISBNs, len(book.ProviderISBNs)+len(book.Editions)*2)
	isbns := make([]string, 0, capacity)
	seen := make(map[string]bool, capacity)
	add := func(raw string) {
		if len(isbns) >= maxBookSearchISBNs {
			return
		}
		normalized := isbnutil.Normalize(raw)
		if isbnutil.ToISBN13(normalized) == "" || seen[normalized] {
			return
		}
		seen[normalized] = true
		isbns = append(isbns, normalized)
	}

	for _, isbn := range book.ProviderISBNs {
		add(isbn)
	}
	for _, edition := range book.Editions {
		if edition.ISBN13 != nil {
			add(*edition.ISBN13)
		}
		if edition.ISBN10 != nil {
			add(*edition.ISBN10)
		}
	}

	return bookSearchResult{Book: book, ISBNs: isbns}
}

// NewSearchHandler wires the metadata aggregator plus the library repos used to
// mark results that are already in the requesting user's library. books and
// authors may be nil (tests, or callers that do not want stamping).
func NewSearchHandler(meta *metadata.Aggregator, books *db.BookRepo, authors *db.AuthorRepo) *SearchHandler {
	return &SearchHandler{meta: meta, books: books, authors: authors}
}

// writeUpstreamError responds with 502 Bad Gateway and a message that makes
// it obvious the failure is on the metadata provider side (OpenLibrary,
// Google Books, Hardcover), not inside Bindery. Using 500 for this conflates
// provider outages with real server bugs and trains users to ignore 500s.
//
// The client-facing message is intentionally generic and never includes the
// underlying err string. Transport errors from the metadata clients wrap a
// *url.Error whose Error() embeds the full upstream request URL, and the
// Google Books URL carries the API key (?key=...) in the query string plus the
// internal DNS resolver IP. Echoing err.Error() back to the caller therefore
// leaked the API key and internal infra (#1144). The full error is still
// logged server-side so operators keep the detail for debugging.
func writeUpstreamError(w http.ResponseWriter, err error) {
	slog.Warn("metadata provider request failed", "error", err)
	writeJSON(w, http.StatusBadGateway, map[string]string{
		"error": upstreamErrorMessage(err),
	})
}

// upstreamErrorMessage is the client-facing text for a metadata failure. It is
// generic, except for a provider hold (a daily quota or a rejected token): that
// is Bindery's own state, not the provider's words, and the user needs it to
// know the call will keep failing until the reset time or a new token. The
// token case is rebuilt here rather than relayed, since its Error() carries the
// provider's answer.
func upstreamErrorMessage(err error) string {
	var daily *metadata.DailyQuotaError
	if errors.As(err, &daily) {
		return daily.Error()
	}
	var rejected *metadata.TokenRejectedError
	if errors.As(err, &rejected) {
		provider := rejected.Provider
		if provider == "" {
			provider = "the metadata provider"
		}
		return provider + " rejected the API token; requests are paused until the token is changed in Settings"
	}
	return "metadata provider unavailable"
}

func (h *SearchHandler) SearchAuthors(w http.ResponseWriter, r *http.Request) {
	term := r.URL.Query().Get("term")
	if term == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "term parameter required"})
		return
	}

	authors, err := h.meta.SearchAuthors(r.Context(), term)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}

	results := make([]authorSearchResult, len(authors))
	for i := range authors {
		results[i] = authorSearchResult{Author: authors[i]}
	}
	h.stampLibraryAuthors(r.Context(), results)
	libraryAuthorsFirst(results)
	writeJSON(w, http.StatusOK, results)
}

func (h *SearchHandler) SearchBooks(w http.ResponseWriter, r *http.Request) {
	term := r.URL.Query().Get("term")
	if term == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "term parameter required"})
		return
	}

	books, outcome, err := h.meta.SearchBooksWithOutcome(r.Context(), term)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}

	results := make([]bookSearchResult, len(books))
	for i := range books {
		results[i] = newBookSearchResult(books[i])
	}
	h.stampLibraryBooks(r.Context(), results)
	// The bare array stays the default so existing callers (ABS settings,
	// the book lookup helpers) keep working. withOutcome=1 opts into an
	// envelope that also says which providers took part (#4212).
	if r.URL.Query().Get("withOutcome") == "1" {
		writeJSON(w, http.StatusOK, bookSearchEnvelope{
			Results:   results,
			Providers: newProviderOutcome(outcome),
		})
		return
	}
	writeJSON(w, http.StatusOK, results)
}

// providerOutcome is the user-facing view of a SearchOutcome: normalized
// provider names ("hardcover") and failure categories only, never URLs,
// tokens or error text. It holds no settings value, so it is safe for any
// signed in user, requesters included.
type providerOutcome struct {
	// Answered providers returned without error, match or not.
	Answered []string `json:"answered"`
	// Failed providers errored or timed out; FailedReasons gives each one's
	// metadata.FailureReason category ("timeout", "rate_limited",
	// "token_rejected", "error").
	Failed        []string          `json:"failed"`
	FailedReasons map[string]string `json:"failedReasons"`
	// Skipped providers were never asked because they are not configured
	// (for Hardcover, no API token).
	Skipped []string `json:"skipped"`
}

type bookSearchEnvelope struct {
	Results   []bookSearchResult `json:"results"`
	Providers providerOutcome    `json:"providers"`
}

func newProviderOutcome(o metadata.SearchOutcome) providerOutcome {
	nonNil := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	reasons := map[string]string{}
	for _, name := range o.FailedProviders {
		reason := o.FailureReasons[name]
		if reason == "" {
			reason = metadata.FailureError
		}
		reasons[name] = reason
	}
	return providerOutcome{
		Answered:      nonNil(o.Answered),
		Failed:        nonNil(o.FailedProviders),
		FailedReasons: reasons,
		Skipped:       nonNil(o.Skipped),
	}
}

// lookupResult wraps a single lookup hit the same way SearchBooks wraps a
// list, including the library stamp.
func (h *SearchHandler) lookupResult(ctx context.Context, book models.Book) bookSearchResult {
	results := []bookSearchResult{newBookSearchResult(book)}
	h.stampLibraryBooks(ctx, results)
	return results[0]
}

// Lookup resolves a single book by a stable identifier passed as a query
// param: `isbn` (the original behavior), `asin` (an Audible/audiobook
// identifier) or `hardcover` (a Hardcover book slug, #3839). The route is
// shared (`/book/lookup`) so existing ISBN callers keep working unchanged.
func (h *SearchHandler) Lookup(w http.ResponseWriter, r *http.Request) {
	asin := strings.TrimSpace(r.URL.Query().Get("asin"))
	isbn := r.URL.Query().Get("isbn")
	hardcover := strings.TrimSpace(r.URL.Query().Get("hardcover"))

	switch {
	case asin != "":
		h.lookupByASIN(w, r, asin)
	case isbn != "":
		h.lookupByISBN(w, r, isbn)
	case hardcover != "":
		h.lookupByHardcover(w, r, hardcover)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "isbn, asin or hardcover parameter required"})
	}
}

// interactiveLookupTimeout bounds a whole ISBN or ASIN lookup from the Add
// Book dialog. The lookup walks the providers one after another, and each now
// retries a refusal or an outage, so two dead providers used to run past the
// server's 120s write timeout and the dialog got a dropped connection instead
// of an error. The provider clients fail fast once a retry or hold would
// outlast this deadline. A var so tests can shorten it.
var interactiveLookupTimeout = 20 * time.Second

func (h *SearchHandler) lookupByISBN(w http.ResponseWriter, r *http.Request, isbn string) {
	ctx, cancel := context.WithTimeout(r.Context(), interactiveLookupTimeout)
	defer cancel()
	book, outcome, err := h.meta.GetBookByISBNWithOutcome(ctx, isbn)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	// This lookup feeds the Add Book dialog, and adding what it returns makes
	// the record's provider permanent for the book and its author. A fallback
	// that only won because the primary never answered is refused, the rule
	// #2610 applies to the importers. A primary that answered without the ISBN
	// still lets the fallback through (#2237).
	if book != nil && !outcome.SafeToBind(book.ForeignID) {
		writePrimaryProviderUnavailable(w, outcome.Primary)
		return
	}
	if book == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("No book found for ISBN %s. Check the number, or try searching by title instead.", isbn),
		})
		return
	}

	writeJSON(w, http.StatusOK, h.lookupResult(r.Context(), *book))
}

func (h *SearchHandler) lookupByASIN(w http.ResponseWriter, r *http.Request, asin string) {
	ctx, cancel := context.WithTimeout(r.Context(), interactiveLookupTimeout)
	defer cancel()
	book, err := h.meta.GetCanonicalBookByASIN(ctx, asin)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if book == nil && h.meta.AudnexDisabled() {
		// The lookup was skipped, not empty: say so rather than claim no book.
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("ASIN %s could not be looked up because the audnex source is turned off in Settings, Metadata. Turn it on, or try searching by title instead.", asin),
		})
		return
	}
	if book == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("No book found for ASIN %s. Check the identifier, or try searching by title instead.", asin),
		})
		return
	}

	// The resolver canonicalizes the ASIN against the primary provider, so the
	// returned book carries the canonical foreignBookId (keep it) but loses the
	// ASIN-origin shape. Re-stamp the ASIN and audiobook media type so the Add
	// Book modal renders it as the audiobook edition the user searched for.
	if book.ASIN == "" {
		book.ASIN = asin
	}
	book.MediaType = models.MediaTypeAudiobook

	writeJSON(w, http.StatusOK, h.lookupResult(r.Context(), *book))
}

// hardcoverSlugRE is the shape of a Hardcover book slug, the last segment of a
// hardcover.app/books/<slug> address: letters, digits and hyphens, the shape
// Fix Match accepts for a Hardcover id too. A numeric value passes, and GetBook
// falls back to the book's database id when no slug matches it.
var hardcoverSlugRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// lookupByHardcover fetches one Hardcover book by its slug, for a book whose
// Hardcover page exists but that the title search does not surface (#3839).
// The `hc:` prefix Bindery stores Hardcover ids under is accepted and dropped.
// The result is the record a Hardcover search hit would be, so adding it goes
// through the normal add path.
func (h *SearchHandler) lookupByHardcover(w http.ResponseWriter, r *http.Request, ref string) {
	slug := strings.TrimPrefix(ref, "hc:")
	if !hardcoverSlugRE.MatchString(slug) {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "hardcover must be a Hardcover book slug, the last part of a hardcover.app/books/ address, such as howl-of-the-hearthworld",
		})
		return
	}
	// A provider turned off is not registered at all, so the aggregator would
	// find nobody to ask and report a miss. Say why instead.
	if !slices.Contains(h.meta.ProviderNames(), "hardcover") {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("Hardcover book %s could not be looked up because the Hardcover source is turned off in Settings, Metadata. Turn it on, or try searching by title instead.", slug),
		})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), interactiveLookupTimeout)
	defer cancel()
	book, err := h.meta.GetBook(ctx, "hc:"+slug)
	if errors.Is(err, metadata.ErrProviderNotConfigured) {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("Hardcover book %s could not be looked up because no Hardcover API token is saved. Add one in Settings, API Keys, or try searching by title instead.", slug),
		})
		return
	}
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if book == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("No Hardcover book found for %s. Check the address, or try searching by title instead.", slug),
		})
		return
	}

	writeJSON(w, http.StatusOK, h.lookupResult(r.Context(), *book))
}

// writeServerError logs the underlying error server-side (with request
// context) and returns a generic 500 body, so internal details like SQL
// text or filesystem paths never reach the client.
func writeServerError(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
}

func writeJSON(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		slog.Warn("failed to encode JSON response", "status", status, "error", err)
	}
}
