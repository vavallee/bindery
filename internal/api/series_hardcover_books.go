package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/auth"
	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/seriesmatch"
	"github.com/vavallee/bindery/internal/textutil"
)

// createMissingHardcoverBooks creates every missing catalogue book of a
// series, and reports how many the metadata profile filtered out.
// It also returns catalogue positions for use when filtering stored books.
func (h *SeriesHandler) createMissingHardcoverBooks(ctx context.Context, seriesID int64, format requestedFormat) (int, map[string][]string, error) {
	if !h.enhancedHardcoverEnabled(ctx) {
		return 0, nil, nil
	}
	if h.meta == nil || h.authors == nil {
		return 0, nil, nil
	}
	series, err := h.series.GetByID(ctx, seriesID)
	if err != nil {
		return 0, nil, err
	}
	if series == nil || series.HardcoverLink == nil {
		return 0, nil, nil
	}
	catalog, err := h.meta.GetSeriesCatalog(ctx, series.HardcoverLink.HardcoverSeriesID)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", errSeriesMetadataProvider, err)
	}
	if catalog == nil {
		return 0, nil, nil
	}
	positions := catalogSeriesPositions(catalog)
	filtered := 0
	// Write path: only ForeignBookID/Position are consumed below, so skip the
	// per-row library cross-reference by passing a nil books repo.
	diff := buildHardcoverDiff(ctx, nil, 0, series, series.HardcoverLink, catalog)
	for _, missing := range diff.Missing {
		catalogBook, ok := findCatalogBook(catalog.Books, missing.ForeignBookID, missing.Position)
		if !ok {
			continue
		}
		if _, err := h.ensureHardcoverCatalogBook(ctx, series, catalog.AuthorName, catalogBook, format, true, false); err != nil {
			if errors.Is(err, errSeriesBookFilteredByProfile) {
				filtered++
				continue
			}
			// One bad volume must not truncate the rest of the series
			// (#1682). This used to return, so a single failure part-way
			// through silently abandoned every remaining volume and the user
			// saw a partial fill with no indication anything went wrong.
			// Matches the log-and-continue the queue loop in Fill already
			// uses. An upstream metadata failure still propagates, since that
			// is a whole-catalog problem rather than one book's.
			if errors.Is(err, errSeriesMetadataProvider) {
				return filtered, positions, err
			}
			slog.Warn("series fill: failed to create catalog book; continuing",
				"seriesID", seriesID, "foreignBookID", missing.ForeignBookID,
				"position", missing.Position, "error", err)
			continue
		}
	}
	return filtered, positions, nil
}

func catalogSeriesPositions(catalog *metadata.SeriesCatalog) map[string][]string {
	positions := make(map[string][]string, len(catalog.Books))
	for _, cb := range catalog.Books {
		bookPositions := append(bookSeriesPositions(&cb.Book), cb.Position)
		for _, id := range []string{cb.ForeignID, cb.Book.ForeignID} {
			if id != "" {
				positions[id] = bookPositions
			}
		}
	}
	return positions
}

func (h *SeriesHandler) createMissingHardcoverBook(ctx context.Context, seriesID int64, selector seriesFillRequest) (*models.Book, error) {
	if h.meta == nil {
		return nil, errors.New("metadata aggregator is not configured")
	}
	if h.authors == nil {
		return nil, errors.New("author repository is not configured")
	}
	series, err := h.series.GetByID(ctx, seriesID)
	if err != nil {
		return nil, err
	}
	if series == nil {
		return nil, errSeriesNotFound
	}
	if series.HardcoverLink == nil {
		return nil, errSeriesCatalogBookNotFound
	}
	catalog, err := h.meta.GetSeriesCatalog(ctx, series.HardcoverLink.HardcoverSeriesID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errSeriesMetadataProvider, err)
	}
	if catalog == nil {
		return nil, errSeriesCatalogBookNotFound
	}
	// Write path: enrichment is unused here, so pass a nil books repo.
	diff := buildHardcoverDiff(ctx, nil, 0, series, series.HardcoverLink, catalog)
	for _, missing := range diff.Missing {
		if !selector.matchesDiffBook(missing) {
			continue
		}
		catalogBook, ok := findCatalogBook(catalog.Books, missing.ForeignBookID, missing.Position)
		if !ok {
			return nil, errSeriesCatalogBookNotFound
		}
		return h.ensureHardcoverCatalogBook(ctx, series, catalog.AuthorName, catalogBook, selector.format(), false, true)
	}
	return nil, errSeriesCatalogBookNotFound
}

// findCatalogBook resolves one catalog entry from a foreign ID, falling back
// to the series position when the catalog carries no matching ID.
//
// The two tests run as separate passes on purpose (#2238). Interleaved in one
// loop, an earlier entry that matched only on position returned before a later
// entry whose foreign ID matched exactly, and Hardcover routinely files
// several books at one position: a box set, a novella and the real volume all
// at position 1. Clicking add on the real volume created whichever of them
// Hardcover happened to list first. An exact identifier the caller supplied
// must beat an approximate match, the same way ensureHardcoverCatalogBook
// already reasons about its own tie-breaks.
func findCatalogBook(books []metadata.SeriesCatalogBook, foreignID, position string) (metadata.SeriesCatalogBook, bool) {
	if foreignID != "" {
		for _, book := range books {
			if foreignID == book.ForeignID || foreignID == book.Book.ForeignID {
				return book, true
			}
		}
	}
	for _, book := range books {
		if seriesmatch.SamePosition(position, book.Position) {
			return book, true
		}
	}
	return metadata.SeriesCatalogBook{}, false
}

// ensureHardcoverCatalogBook resolves one catalogue book to a library book,
// creating it when the library has none. applyProfile screens a book it is
// about to create through the author's metadata profile (#2208), returning
// errSeriesBookFilteredByProfile when a filter rejects it. A bulk fill sets
// it and an explicit single add does not. A book that already exists is
// linked whatever the profile says, the same way an author sync keeps
// maintaining books it already has.
//
// explicit marks the user asking for this one book (the Add button), as
// opposed to a bulk fill. It forgets a record of the user having taken the
// book out of this series before linking it, the way adding by hand does;
// without it the exclusion silently refused the link and the book stayed
// missing for good (#2554). A bulk fill keeps honouring the exclusion.
func (h *SeriesHandler) ensureHardcoverCatalogBook(ctx context.Context, series *models.Series, fallbackAuthor string, catalogBook metadata.SeriesCatalogBook, format requestedFormat, applyProfile, explicit bool) (*models.Book, error) {
	if series == nil {
		return nil, errSeriesNotFound
	}
	link := func(target *models.Book) error {
		if explicit {
			if err := h.series.ClearBookSeriesExclusion(ctx, series.ID, target.ID); err != nil {
				return err
			}
		}
		_, err := h.series.LinkBookPreservingPrimary(ctx, series.ID, target.ID, catalogBook.Position)
		return err
	}
	// A series catalog is a metadata ingestion source like an author
	// catalogue, so the unconditional bundle prune (#1780) has to apply here
	// too. It did not, and a fill created "<Series> 3 Books Collection Set"
	// as a monitored, wanted book that then went looking for releases
	// (#2239). Same exported detector as the author-catalogue path, so there
	// is one keyword list rather than two.
	if title := firstNonEmpty(catalogBook.Book.Title, catalogBook.Title); metadata.IsUnambiguousBundleTitle(title) {
		slog.Debug("series fill: skipping catalog entry whose title names a box set rather than a book",
			"seriesID", series.ID, "title", title, "foreignID", catalogBook.ForeignID)
		return nil, nil
	}
	book := catalogBook.Book
	book.ForeignID = firstNonEmpty(book.ForeignID, catalogBook.ForeignID)
	if book.ForeignID == "" {
		book.ForeignID = "hc:" + catalogBook.ProviderID
	}
	// GetByAnyForeignID, not GetByForeignID: a book the library already holds
	// under a different provider's id carries that id in book_identifiers
	// (#1705), and matching only the primary column made Fill create a second
	// row for the same work and queue it for download. Raised in #2524.
	if existing, err := h.books.GetByAnyForeignID(ctx, book.ForeignID); err != nil {
		return nil, err
	} else if existing != nil {
		if existing.Excluded || !seriesJobMayUse(ctx, existing.OwnerUserID) {
			return nil, nil
		}
		// The book already exists, so it may already be filed under its real
		// series; do not promote this one over it (#2525).
		slog.Debug("series fill: catalog entry resolved to an existing book by identity",
			"seriesID", series.ID,
			"requestedTitle", firstNonEmpty(book.Title, catalogBook.Title),
			"requestedForeignID", book.ForeignID,
			"requestedPosition", catalogBook.Position,
			"matchedBookID", existing.ID,
			"matchedTitle", existing.Title,
			"matchedForeignID", existing.ForeignID,
			"matchedStatus", existing.Status,
			"matchedBy", "identity")
		return existing, link(existing)
	}

	author := book.Author
	if author == nil {
		author = &models.Author{
			ForeignID:        hardcoverAuthorFallbackID(fallbackAuthor),
			Name:             fallbackAuthor,
			SortName:         sortName(fallbackAuthor),
			MetadataProvider: "hardcover",
		}
	}
	if strings.TrimSpace(author.Name) == "" {
		author.Name = "Unknown Author"
	}
	if strings.TrimSpace(author.SortName) == "" {
		author.SortName = sortName(author.Name)
	}
	if strings.TrimSpace(author.ForeignID) == "" {
		author.ForeignID = hardcoverAuthorFallbackID(author.Name)
	}
	if strings.TrimSpace(author.MetadataProvider) == "" {
		author.MetadataProvider = "hardcover"
	}
	// Left to the author repo's install default (#4132).
	author.MetadataProfileID = nil

	storedAuthor, skip, err := h.resolveHardcoverCatalogAuthor(ctx, series, author)
	if err != nil {
		return nil, err
	}
	if skip || (storedAuthor != nil && !seriesJobMayUse(ctx, storedAuthor.OwnerUserID)) {
		return nil, nil
	}
	profileFiltered := func(profileAuthor *models.Author) bool {
		if !applyProfile {
			return false
		}
		candidate := book
		candidate.Title = firstNonEmpty(book.Title, catalogBook.Title)
		// Include the catalogue slot even when the book omits that membership.
		candidate.SeriesRefs = append(append([]models.SeriesRef(nil), book.SeriesRefs...),
			models.SeriesRef{ForeignID: series.ForeignID, Title: series.Title, Position: catalogBook.Position})
		p := effectiveMetadataProfile(ctx, h.profiles, profileAuthor)
		reason := catalogBookProfileFilter(ctx, h.meta, p, &candidate)
		if reason == "" {
			return false
		}
		slog.Debug("series fill: not creating a catalog book the metadata profile filters out",
			"seriesID", series.ID, "title", candidate.Title, "foreignID", candidate.ForeignID,
			"position", catalogBook.Position, "filter", reason)
		return true
	}
	if storedAuthor == nil {
		// A brand new author has no books for the title match below to
		// find, so screen now, before creating an author row for a book that
		// will not be created.
		if profileFiltered(author) {
			return nil, errSeriesBookFilteredByProfile
		}
		applyProfile = false
		// Backfilled from a series catalogue, so there is no user monitor
		// choice to carry — take the install-wide default (#1666).
		db.ApplyAuthorCreateDefaults(ctx, h.settings, author)
		if err := h.authors.CreateForUser(ctx, author, seriesJobOwner(ctx)); err != nil {
			return nil, err
		}
		storedAuthor = author
	}

	existingByTitle, err := h.books.ListByAuthorIncludingExcluded(ctx, storedAuthor.ID)
	if err != nil {
		return nil, err
	}
	blockedByExcludedTitle := false
	incomingTitle := firstNonEmpty(book.Title, catalogBook.Title)
	// Where each existing book already sits in THIS series. A book filed at
	// position 1 cannot also be the catalogue's volume 13, however its title
	// scores: "The Primal Hunter" against "The Primal Hunter 13" scores 95,
	// and the bare-number veto below cannot fire because only one side
	// carries a number (#2538, reported by magrhino).
	seriesPosition := make(map[int64]string, len(series.Books))
	for _, member := range series.Books {
		seriesPosition[member.BookID] = strings.TrimSpace(member.PositionInSeries)
	}
	wantPosition := strings.TrimSpace(catalogBook.Position)
	var best *models.Book
	bestScore := 0
	for i := range existingByTitle {
		existing := &existingByTitle[i]
		if have := seriesPosition[existing.ID]; have != "" && wantPosition != "" && !seriesmatch.SamePosition(have, wantPosition) {
			continue
		}
		// Volume numbers veto the similarity score (#1682). Fuzzy title
		// matching cannot separate the volumes of a light novel or manga
		// series — they differ by one number in an otherwise identical string,
		// so every pair scores 93-100 and sails past this threshold. Without
		// this check, volume 1 gets created and every later volume "matches"
		// it, getting linked to volume 1's row at its own position instead of
		// creating a row: "Add all" on a 13-volume series yielded exactly one
		// book. Titles without an explicit volume marker are unaffected.
		if seriesmatch.DifferentVolumes(existing.Title, incomingTitle) {
			continue
		}
		score := seriesmatch.TitleScore(existing.Title, incomingTitle)
		if score < 92 {
			continue
		}
		if existing.Excluded {
			// Only meaningful when nothing has matched yet — the caller
			// returns via the best!=nil branch below without ever
			// consulting this flag, so setting it once a real best exists
			// would be dead state, reachable now that the loop scans every
			// candidate instead of stopping at the first match (vavallee,
			// PR review). Guarding the set keeps that invariant true by
			// construction rather than by the caller's branch order.
			//
			// The block is scoped to a candidate that really is the same
			// title (#2239). A >=92 fuzzy score is far too wide for this:
			// TitleScore's PartialRatio/TokenSetRatio components score a
			// substring at a perfect 100, so an excluded box set whose title
			// contains the target ("... Carl Series by ... Collection Set"
			// against "... Carl") blocked the whole call and made the real
			// volume impossible to create for as long as the box set
			// existed. Excluding a book must suppress re-adding THAT book,
			// not a differently titled sibling it happens to shadow. Re-adding
			// the same record by identity is still blocked earlier, by the
			// GetByForeignID branch at the top of this function.
			if best == nil && sameCleanedTitle(existing.Title, incomingTitle) {
				blockedByExcludedTitle = true
			}
			continue
		}
		// Keep the best match seen so far, not the first one over the
		// threshold. TitleScore's PartialRatio/TokenSetRatio components
		// score a substring match as a perfect 100 regardless of how much
		// surrounding text there is, so a box-set/omnibus title containing
		// the target as a substring (e.g. "Boxed Set: ... Abaddon's Gate")
		// ties an exact match ("Abaddon's Gate") at the same score —
		// first-match-wins let the omnibus silently win that tie and get
		// linked to a slot it doesn't actually satisfy, leaving the real
		// book unmatched. Break ties with titleTiebreakWins rather than raw
		// length-closeness — see its doc comment for why length alone gets
		// the inverted case backwards.
		if best == nil || score > bestScore ||
			(score == bestScore && titleTiebreakWins(existing.Title, best.Title, incomingTitle)) {
			bestScore = score
			best = existing
		}
	}
	if best != nil {
		// #2538: this return is why "Add" on a missing volume answered
		// queued:0 with nothing in the logs to say why. A fuzzy title match
		// picking the wrong volume looks identical from outside to a book
		// that genuinely already exists, so the score and both identities
		// have to be on the record.
		slog.Debug("series fill: catalog entry resolved to an existing book by title",
			"seriesID", series.ID,
			"requestedTitle", incomingTitle,
			"requestedForeignID", book.ForeignID,
			"requestedPosition", catalogBook.Position,
			"matchedBookID", best.ID,
			"matchedTitle", best.Title,
			"matchedForeignID", best.ForeignID,
			"matchedStatus", best.Status,
			"matchedBy", "title",
			"score", bestScore)
		return best, link(best)
	}
	if blockedByExcludedTitle {
		return nil, nil
	}
	if profileFiltered(storedAuthor) {
		return nil, errSeriesBookFilteredByProfile
	}

	book.AuthorID = storedAuthor.ID
	// Tenancy (#1457): inherit the author's owner.
	book.OwnerUserID = storedAuthor.OwnerUserID
	book.Author = nil
	book.Title = firstNonEmpty(book.Title, catalogBook.Title)
	book.SortTitle = firstNonEmpty(book.SortTitle, book.Title)
	book.Status = models.BookStatusWanted
	book.Monitored = true
	book.AnyEditionOK = true
	// The caller's requested media type wins over the catalog default; it has
	// already been validated and defaults to ebook when omitted.
	book.MediaType = firstNonEmpty(format.mediaType, models.MediaTypeEbook)
	book.Language = firstNonEmpty(book.Language, "eng")
	book.MetadataProvider = firstNonEmpty(book.MetadataProvider, "hardcover")
	if series.GenreOverrideSet {
		book.Genres = append([]string(nil), series.GenreOverride...)
		book.LockField(models.BookFieldGenres)
	}
	if book.Genres == nil {
		book.Genres = []string{}
	}
	// A scheduled series check holds a future dated book as Upcoming in the
	// create transaction, so it is never wanted and unheld (#2523).
	if seriesJobHoldsUpcoming(ctx) && book.ReleaseDate != nil && book.ReleaseDate.After(time.Now()) {
		until := *book.ReleaseDate
		book.SearchHeldUntil = &until
	}
	if err := h.books.Create(ctx, &book); err != nil {
		// The user merged this entry into another book by hand (#1358). The
		// series slot belongs to the book it was merged into, so link that one
		// rather than creating the entry again.
		if errors.Is(err, db.ErrBookMergedAway) {
			winner, werr := h.books.MergedWinnerVisibleTo(ctx, book.ForeignID, storedAuthor.OwnerUserID)
			if werr != nil || winner == nil {
				return nil, nil
			}
			return winner, link(winner)
		}
		return nil, err
	}
	h.hydrateHardcoverEditions(ctx, &book, format.pinned)
	if _, err := h.series.LinkBookIfMissing(ctx, series.ID, book.ID, catalogBook.Position, true); err != nil {
		return nil, err
	}
	handleNewWantedBook(ctx, h.books, h.series, h.finder, book, storedAuthor.Name)
	return &book, nil
}

func (h *SeriesHandler) resolveHardcoverCatalogAuthor(ctx context.Context, series *models.Series, candidate *models.Author) (*models.Author, bool, error) {
	if candidate == nil || h.authors == nil {
		return nil, false, nil
	}
	// A series check acting for one account under tenancy looks only at what
	// that account can use: its own authors and shared ones. Each account
	// holds its own row for an author (#3555), so another account's Frank
	// Herbert is not a reason to skip the book; the check creates the
	// owner's own row below instead. Everyone else (tenancy off, an admin's
	// fill) keeps the unscoped lookup.
	scope := int64(0)
	if auth.EnforceTenancy() {
		scope = seriesJobOwner(ctx)
	}
	if strings.TrimSpace(candidate.ForeignID) != "" {
		author, err := h.authors.GetByAnyForeignIDForUser(ctx, candidate.ForeignID, scope)
		if err != nil || author != nil {
			return author, false, err
		}
	}
	if strings.TrimSpace(candidate.Name) == "" {
		return nil, false, nil
	}
	if author, ambiguous, err := h.matchSeriesAuthorByName(ctx, series, candidate.Name, scope); err != nil || ambiguous || author != nil {
		return author, ambiguous, err
	}
	return h.matchGlobalAuthorByName(ctx, candidate.Name, scope)
}

// scopeAllows reports whether an author owned by owner (0 = shared) is in the
// scope a name match runs in: everything for scope 0, else the scope's own
// authors and shared ones.
func scopeAllows(scope, owner int64) bool {
	return scope == 0 || owner == 0 || owner == scope
}

func (h *SeriesHandler) matchSeriesAuthorByName(ctx context.Context, series *models.Series, name string, scope int64) (*models.Author, bool, error) {
	if series == nil || h.authors == nil {
		return nil, false, nil
	}
	seen := map[int64]struct{}{}
	var match *models.Author
	for _, seriesBook := range series.Books {
		var author *models.Author
		if seriesBook.Book != nil && seriesBook.Book.AuthorID > 0 {
			if _, ok := seen[seriesBook.Book.AuthorID]; ok {
				continue
			}
			seen[seriesBook.Book.AuthorID] = struct{}{}
			var err error
			author, err = h.authors.GetByID(ctx, seriesBook.Book.AuthorID)
			if err != nil {
				return nil, false, err
			}
		} else if seriesBook.Book != nil && seriesBook.Book.Author != nil {
			author = seriesBook.Book.Author
		}
		if author == nil || author.ID == 0 || !scopeAllows(scope, author.OwnerUserID) {
			continue
		}
		if !trustedAuthorNameMatch(author, name) {
			continue
		}
		if match != nil && match.ID != author.ID {
			return nil, true, nil
		}
		match = author
	}
	return match, false, nil
}

func (h *SeriesHandler) matchGlobalAuthorByName(ctx context.Context, name string, scope int64) (*models.Author, bool, error) {
	if h.authors == nil {
		return nil, false, nil
	}
	authors, err := h.authors.ListByUser(ctx, scope)
	if err != nil {
		return nil, false, err
	}
	var match *models.Author
	for idx := range authors {
		if !trustedAuthorNameMatch(&authors[idx], name) {
			continue
		}
		if match != nil && match.ID != authors[idx].ID {
			return nil, true, nil
		}
		copy := authors[idx]
		match = &copy
	}
	return match, false, nil
}

func trustedAuthorNameMatch(author *models.Author, name string) bool {
	if author == nil {
		return false
	}
	return textutil.MatchAuthorName(author.Name, name).Auto()
}

func hardcoverAuthorFallbackID(name string) string {
	key := strings.ReplaceAll(seriesmatch.CleanTitle(name), " ", "-")
	if key == "" {
		key = "unknown"
	}
	return "hc-author:" + key
}

// titleTiebreakWins reports whether candidate should replace current as the
// best TitleScore-tied match for target. Checked in priority order, each
// tier only consulted when the previous one doesn't distinguish the two:
//
//  1. Exact match after CleanTitle wins outright — nothing else needed.
//  2. A whole-word prefix/suffix match on the cleaned titles: the shape a
//     real book plus an appended or prepended series/volume qualifier takes
//     ("The Way of Kings" + ": The Stormlight Archive, Book One"), as
//     opposed to a coincidental partial overlap anywhere in the middle of an
//     unrelated title.
//  3. seriesmatch.Ratio, TitleScore's non-substring-friendly component:
//     PartialRatio/TokenSetRatio inflate any substring overlap to 100
//     regardless of surrounding text, which is the whole reason two
//     candidates can tie here in the first place.
//  4. Title-length closeness to target, as an absolute last resort.
//
// Tier 2 exists because tier 3 alone does not reliably win the case it looks
// like it should: a short, wrong candidate can score a HIGHER plain Ratio
// against a short target than a long, correct candidate carrying a real
// suffix does, since the extra (correct) characters in the suffix dilute the
// proportion of matching content. Verified empirically — for target "The Way
// of Kings" against "Kings" and "The Way of Kings: The Stormlight Archive,
// Book One" (the maintainer's own counter-example, PR #1969 review),
// Ratio scores 59 and 51 respectively: Ratio alone would pick the wrong one.
// Tier 2 catches this shape directly instead of hoping a similarity score
// does, and tier 3 is left as the fallback for candidates that tie even on
// boundary-match (e.g. neither is a clean prefix/suffix of the target).
func titleTiebreakWins(candidate, current, target string) bool {
	candidateClean := seriesmatch.CleanTitle(candidate)
	currentClean := seriesmatch.CleanTitle(current)
	targetClean := seriesmatch.CleanTitle(target)

	if candidateClean != currentClean {
		if candidateClean == targetClean {
			return true
		}
		if currentClean == targetClean {
			return false
		}
	}

	candidateBoundary := titleBoundaryMatch(candidateClean, targetClean)
	currentBoundary := titleBoundaryMatch(currentClean, targetClean)
	if candidateBoundary != currentBoundary {
		return candidateBoundary
	}

	candidateRatio := seriesmatch.Ratio(candidateClean, targetClean)
	currentRatio := seriesmatch.Ratio(currentClean, targetClean)
	if candidateRatio != currentRatio {
		return candidateRatio > currentRatio
	}

	return titleLengthCloser(candidate, current, target)
}

// sameCleanedTitle reports whether two titles are the same title once
// normalized: case, punctuation and the noise words CleanTitle strips do not
// count, but extra words do. Deliberately an equality test rather than a
// similarity score. Its one caller decides whether an EXCLUDED book means
// "the user already refused this book" (#2239), and a score wide enough to
// tolerate a trailing box-set qualifier is wide enough to block a different
// book.
func sameCleanedTitle(a, b string) bool {
	cleanA := seriesmatch.CleanTitle(a)
	return cleanA != "" && cleanA == seriesmatch.CleanTitle(b)
}

// titleBoundaryMatch reports whether targetClean appears as a whole-word
// prefix or suffix of candidateClean — candidateClean is targetClean plus a
// qualifier appended or prepended at a word boundary, not merely containing
// targetClean's words somewhere in the middle. Both arguments must already
// be CleanTitle-normalized.
func titleBoundaryMatch(candidateClean, targetClean string) bool {
	if targetClean == "" || candidateClean == targetClean {
		return false // equality is handled by the caller's own tier
	}
	return strings.HasPrefix(candidateClean, targetClean+" ") ||
		strings.HasSuffix(candidateClean, " "+targetClean)
}

// titleLengthCloser reports whether candidate's title length is closer to
// target's length than current's is. Last-resort tiebreak in
// titleTiebreakWins, kept for the rare case two candidates tie on every
// earlier tier too.
func titleLengthCloser(candidate, current, target string) bool {
	targetLen := len([]rune(target))
	candidateDiff := absInt(len([]rune(candidate)) - targetLen)
	currentDiff := absInt(len([]rune(current)) - targetLen)
	return candidateDiff < currentDiff
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
