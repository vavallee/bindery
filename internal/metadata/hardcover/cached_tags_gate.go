package hardcover

import (
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// cachedTagsGenreSelection is how every book query asks for genres: only the
// Genre bucket of the books.cached_tags jsonb column, through Hasura's path
// argument for json fields. Mood, Tag, Group and Content Warning never leave
// Hardcover. Every query must spell it exactly like this, because
// withoutCachedTags removes it by this text.
const cachedTagsGenreSelection = `cached_tags(path: "Genre")`

// cachedTagsSkipWindow is how long the field is left out after Hardcover
// rejected it. A day matches the canary's cadence: the maintainer hears about
// the break from the canary (TestHardcoverGetBookCarriesGenres fails when the
// fallback drops the field, since the retry keeps the lookup itself green),
// and Bindery tries the field again once a day in case Hardcover fixed it.
const cachedTagsSkipWindow = 24 * time.Hour

// cachedTagsGate remembers that Hardcover rejected cached_tags, so the book
// queries leave it out for a day. Without it a schema change on this one
// column (the #669 failure, when books.genres went away) fails book lookups,
// author refreshes, list sync and series catalogues all at once; with it the
// break costs genres only, and each book then reads as "genres unknown", so a
// rebind keeps the genres it has.
//
// One gate is shared by the whole process (defaultCachedTagsGate), like the
// throttle: every client asks the same Hardcover schema. All methods are safe
// for concurrent use and nil safe; a nil gate (a zero value Client in tests)
// remembers nothing, so it still retries once but never skips.
type cachedTagsGate struct {
	mu    sync.Mutex
	now   func() time.Time
	until time.Time
	warn  func(msg string, args ...any)
}

var defaultCachedTagsGate = newCachedTagsGate(time.Now)

func newCachedTagsGate(now func() time.Time) *cachedTagsGate {
	return &cachedTagsGate{now: now, warn: slog.Warn}
}

// skipping reports whether queries should leave cached_tags out right now.
func (g *cachedTagsGate) skipping() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.now().Before(g.until)
}

// trip starts a skip window after Hardcover rejected the field. It warns once
// per window: requests already in flight that fail the same way land inside
// the window and stay quiet.
func (g *cachedTagsGate) trip(cause error) {
	if g == nil {
		return
	}
	g.mu.Lock()
	now := g.now()
	if now.Before(g.until) {
		g.mu.Unlock()
		return
	}
	g.until = now.Add(cachedTagsSkipWindow)
	until := g.until
	g.mu.Unlock()
	g.warn("Hardcover rejected the cached_tags field; book lookups continue without Hardcover genres until the next retry",
		"retry_after", until.UTC().Format(time.RFC3339), "error", cause)
}

// selectsCachedTags reports whether q asks for the cached_tags field.
func selectsCachedTags(q string) bool {
	return strings.Contains(q, cachedTagsGenreSelection)
}

// withoutCachedTags returns q with the cached_tags selection removed.
func withoutCachedTags(q string) string {
	return strings.ReplaceAll(q, cachedTagsGenreSelection, "")
}

// graphQLError is a 200 response whose GraphQL envelope carried errors that
// are not a rate limit. The text is unchanged from before it had a type; the
// type lets query look at the individual errors.
type graphQLError struct {
	errs []gqlError
	msg  string
}

func (e *graphQLError) Error() string { return e.msg }

// namesCachedTags reports whether any error is about the cached_tags field,
// by its message or by the selection path Hasura reports in extensions.path
// ("$.selectionSet.books.selectionSet.cached_tags" for a missing field,
// ending in ".args.path" when the path argument is the problem).
func (e *graphQLError) namesCachedTags() bool {
	for _, ge := range e.errs {
		if strings.Contains(ge.Message, "cached_tags") {
			return true
		}
		if p, ok := ge.Extensions["path"].(string); ok && strings.Contains(p, "cached_tags") {
			return true
		}
	}
	return false
}

// isCachedTagsRejection reports whether err is a GraphQL error about the
// cached_tags field.
func isCachedTagsRejection(err error) bool {
	var gqlErr *graphQLError
	return errors.As(err, &gqlErr) && gqlErr.namesCachedTags()
}
