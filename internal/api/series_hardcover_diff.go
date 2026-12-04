package api

import (
	"context"
	"log/slog"
	"maps"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/metadata"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/seriesmatch"
)

// buildHardcoverDiff classifies the catalog against the local series. The
// Missing set is then enriched: a catalog book the user has NOT linked to this
// series may still already exist in their library (added standalone, or linked
// to a different series). When books is non-nil we cross-reference each Missing
// row against the requesting user's library so the frontend can render a link
// to the existing /book/:id instead of an "add" button (#1210).
//
// The cross-reference is ownership-scoped via GetByForeignIDForUser: userID is
// the caller's list scope (auth.ListScopeUserID), so 0 for admins and with
// tenancy off, and otherwise the caller's id, in which case a match owned by a
// different user is never surfaced (cross-tenant guard). Callers without a DB/user context (e.g. the
// create-missing write path) pass a nil books repo to skip enrichment.
func buildHardcoverDiff(ctx context.Context, books *db.BookRepo, userID int64, series *models.Series, link *models.SeriesHardcoverLink, catalog *metadata.SeriesCatalog) seriesHardcoverDiffResponse {
	diff := seriesHardcoverDiffResponse{
		SeriesID:  series.ID,
		Link:      link,
		Present:   []seriesHardcoverDiffBook{},
		Missing:   []seriesHardcoverDiffBook{},
		LocalOnly: []seriesHardcoverDiffBook{},
		Uncertain: []seriesHardcoverDiffBook{},
		Covered:   []seriesHardcoverDiffBook{},
	}
	// matchedCatalog doubles as the exclusion set for bestCatalogMatch: a
	// catalog entry a previous local book already claimed is off the table for
	// every later one (#2343). Without it two locals could resolve to the same
	// index, which duplicated the row in Present, over-counted PresentCount,
	// and pushed the second local's real catalog entry into Missing behind an
	// Add button that ensureHardcoverCatalogBook's guards then refuse.
	matchedCatalog := make(map[int]struct{})
	// presentWholes collects the subset of Present rows eligible to cover a
	// split-edition part (#2524/#3048): not excluded, and imported or
	// monitored, the same gate db.ListCoveredSplitEditionParts applies to
	// stored rows, so the diff and that sweep never disagree about which
	// wholes cover which parts.
	presentWholes := make([]presentWhole, 0, len(series.Books))
	// Identities bind first (#2553). Assigning in library order let an
	// earlier local's fuzzy title match claim the catalogue slot that a later
	// local owned by foreign ID: "He Who Fights with Monsters 4" took volume
	// 9 at 0.87, and the real volume 9, carrying volume 9's exact foreign ID,
	// was left Local only. An explicit identity is never outranked by a title
	// heuristic, so it must not be outrun by one either.
	identity := make(map[int]catalogMatch, len(series.Books))
	// holder records which local holds each bound catalogue entry, so a local
	// that lost an entry can be compared with the book that took it.
	holder := make(map[int]int, len(catalog.Books))
	for li, local := range series.Books {
		if local.Book == nil || local.Book.ForeignID == "" {
			continue
		}
		for ci, candidate := range catalog.Books {
			if _, taken := matchedCatalog[ci]; taken {
				continue
			}
			if local.Book.ForeignID == candidate.ForeignID || local.Book.ForeignID == candidate.Book.ForeignID {
				identity[li] = catalogMatch{index: ci, score: 100, foreignID: true}
				matchedCatalog[ci] = struct{}{}
				holder[ci] = li
				break
			}
		}
	}
	// Title matches bind in order of each local's best score, ties in library
	// order. A local whose best entry is already taken falls through to its
	// next best, as it always has, unless it is a second copy of a book that
	// already bound, and then it is Local only (#2410). Falling through sent
	// the second of two rows for The Way of Kings, an ebook and an audiobook,
	// to "The Way of Kings Prime" at 0.90, which showed Prime as owned and
	// hid it from Missing and so from series fill.
	//
	// Whether a local is a copy is read from the two local titles, not from
	// the scores, because a real book loses its best entry to a different
	// book all the time: "He Who Fights with Monsters 4" scores 0.96 against
	// the umbrella title that volume 1 holds and 0.90 against its own entry,
	// and has to fall through to it. Refusing every weaker fallback starved
	// those books, listed owned volumes as Missing, and series fill then
	// created them again. See boundCopyOf.
	matches := make(map[int]catalogMatch, len(series.Books))
	preferred := make(map[int]catalogMatch, len(series.Books))
	byTitle := make([]int, 0, len(series.Books))
	for li, local := range series.Books {
		if local.Book == nil {
			continue
		}
		if match, ok := identity[li]; ok {
			matches[li] = match
			continue
		}
		preferred[li] = bestCatalogMatch(local, catalog.Books, nil)
		byTitle = append(byTitle, li)
	}
	sort.SliceStable(byTitle, func(a, b int) bool {
		return preferred[byTitle[a]].score > preferred[byTitle[b]].score
	})
	for _, li := range byTitle {
		local := series.Books[li]
		match := bestCatalogMatch(local, catalog.Books, matchedCatalog)
		if entry, twin, score := boundCopyOf(local, series.Books, catalog.Books, holder, match.score); entry >= 0 {
			c := catalog.Books[entry]
			slog.Debug("series diff: local book is a second copy of a book already bound, left Local only",
				"seriesID", series.ID, "localBookID", local.Book.ID, "localTitle", local.Book.Title,
				"boundBookID", series.Books[twin].Book.ID, "catalogForeignID", firstNonEmpty(c.ForeignID, c.Book.ForeignID),
				"score", score, "fallbackScore", match.score)
			match = catalogMatch{index: -1}
		}
		if match.index >= 0 && match.score >= 70 {
			matchedCatalog[match.index] = struct{}{}
			holder[match.index] = li
		}
		matches[li] = match
	}
	for li, local := range series.Books {
		if local.Book == nil {
			continue
		}
		match := matches[li]
		logDiffDecision(series.ID, local, catalog.Books, match)
		localItem := localDiffBook(local)
		if match.index < 0 {
			diff.LocalOnly = append(diff.LocalOnly, localItem)
			continue
		}
		item := catalogDiffBook(catalog.Books[match.index], catalog.AuthorName)
		item.LocalBookID = &local.Book.ID
		item.LocalTitle = local.Book.Title
		item.LocalStatus = local.Book.Status
		item.MatchConfidence = float64(match.score) / 100
		if match.score >= 90 || match.foreignID {
			diff.Present = append(diff.Present, item)
			matchedCatalog[match.index] = struct{}{}
			if eligibleSplitEditionWhole(local.Book) {
				presentWholes = append(presentWholes, presentWhole{
					position:    item.Position,
					title:       item.Title,
					localBookID: local.Book.ID,
					localTitle:  local.Book.Title,
				})
			}
		} else if match.score >= 70 {
			diff.Uncertain = append(diff.Uncertain, item)
			matchedCatalog[match.index] = struct{}{}
		} else {
			diff.LocalOnly = append(diff.LocalOnly, localItem)
		}
	}
	for i, book := range catalog.Books {
		if _, ok := matchedCatalog[i]; ok {
			continue
		}
		// The same unconditional bundle prune the add path applies (#2239).
		// Without it the diff offered an Add button on a box set that
		// fillHardcoverCatalogBook then silently refused, and counted it in
		// "N missing" so a complete series never read as complete. Reported
		// by magrhino in #2524 against a real Stormlight catalogue.
		if title := firstNonEmpty(book.Book.Title, book.Title); metadata.IsUnambiguousBundleTitle(title) {
			continue
		}
		if whole, ok := splitEditionWhole(book, presentWholes); ok {
			item := catalogDiffBook(book, catalog.AuthorName)
			id := whole.localBookID
			item.LocalBookID = &id
			item.LocalTitle = whole.localTitle
			diff.Covered = append(diff.Covered, item)
			continue
		}
		item := catalogDiffBook(book, catalog.AuthorName)
		enrichMissingDiffBook(ctx, books, userID, book, &item)
		diff.Missing = append(diff.Missing, item)
	}
	diff.PresentCount = len(diff.Present)
	diff.MissingCount = len(diff.Missing)
	return diff
}

// presentWhole is the subset of a Present row that splitEditionWhole needs:
// a catalogue diff row the library holds, eligible to cover a split-edition
// part (#2524/#3048). Kept separate from seriesHardcoverDiffBook so the
// eligibility gate (not excluded, imported or monitored) is decided once,
// where local.Book is still in scope, rather than re-derived from the API
// response shape.
type presentWhole struct {
	position    string
	title       string
	localBookID int64
	localTitle  string
}

// eligibleSplitEditionWhole reports whether book is a book the user actually
// has or wants, so it is allowed to cover a split-edition part (#3048): not
// excluded, and imported or monitored.
//
// This MUST stay in agreement with the SQL predicate in
// db.ListCoveredSplitEditionParts (internal/db/split_edition_parts.go),
// which applies the identical rule to rows already stored. The two cannot
// share one literal implementation across the SQL/Go boundary, so an
// eligibility change here needs the same change made there, and vice versa,
// or the catalogue diff and the stored-row sweep will disagree about which
// wholes cover which parts.
func eligibleSplitEditionWhole(b *models.Book) bool {
	return !b.Excluded && (b.Status == models.BookStatusImported || b.Monitored)
}

// splitEditionWhole reports whether book is a split-edition part of some
// already-present, eligible whole work, and if so returns that whole.
//
// #2524/#3048: some Hardcover catalogues list a novel AND its split parts at
// fractional positions under the novel's own position — Stormlight's "The
// Way of Kings" at 1 alongside "…, Part 1" and "…, Part 2" at 1.1 and 1.2.
// Owning the whole novel should not leave its own parts reading as missing
// volumes, counting against the series, and sitting behind an Add button
// that would create and queue a download for text already on the shelf.
//
// The two-signal rule itself is seriesmatch.SplitEditionPartOf, shared with
// db.ListCoveredSplitEditionParts (#3048), which applies the same rule to
// rows already stored for an install that filled before this landed. A
// series represented ONLY by its split parts — Wheel of Time's "Two Volume
// Edition", where there is no unsplit whole at the integer position — never
// matches this, because there is no eligible whole to match against; its
// parts are the real volumes and stay Missing.
//
// wholes is pre-filtered to Present rows that are also eligible (not
// excluded, imported or monitored), so an excluded or purely-wanted,
// unmonitored Present row covers nothing — the same gate the stored-row
// sweep applies, so the two never disagree about which wholes cover which
// parts.
func splitEditionWhole(book metadata.SeriesCatalogBook, wholes []presentWhole) (presentWhole, bool) {
	partTitle := firstNonEmpty(book.Book.Title, book.Title)
	for _, whole := range wholes {
		if seriesmatch.SplitEditionPartOf(partTitle, book.Position, whole.title, whole.position) {
			return whole, true
		}
	}
	return presentWhole{}, false
}

// logDiffDecision records which catalogue entry a local series book bound
// to, and how. The diff matcher had no logging at all, so a wrong binding
// could only be diagnosed by rebuilding the library in a scratch container
// (#2553, where magrhino had DEBUG on and found nothing to read).
func logDiffDecision(seriesID int64, local models.SeriesBook, books []metadata.SeriesCatalogBook, match catalogMatch) {
	if local.Book == nil {
		return
	}
	if match.index < 0 {
		slog.Debug("series diff: local book matched no catalogue entry",
			"seriesID", seriesID, "localBookID", local.Book.ID, "localTitle", local.Book.Title,
			"localPosition", local.PositionInSeries)
		return
	}
	c := books[match.index]
	matchedBy := "title"
	if match.foreignID {
		matchedBy = "identity"
	}
	slog.Debug("series diff: local book bound to catalogue entry",
		"seriesID", seriesID, "localBookID", local.Book.ID, "localTitle", local.Book.Title,
		"localForeignID", local.Book.ForeignID, "localPosition", local.PositionInSeries,
		"catalogTitle", firstNonEmpty(c.Title, c.Book.Title), "catalogForeignID", firstNonEmpty(c.ForeignID, c.Book.ForeignID),
		"catalogPosition", c.Position, "matchedBy", matchedBy, "score", match.score)
}

type catalogMatch struct {
	index     int
	score     int
	foreignID bool
}

// bestCatalogMatch picks the catalog entry a local series book corresponds to.
// claimed holds the indices earlier local books already took; they are skipped
// so one catalog entry cannot back two Present rows (#2343). Pass nil when
// there is nothing to exclude.
func bestCatalogMatch(local models.SeriesBook, books []metadata.SeriesCatalogBook, claimed map[int]struct{}) catalogMatch {
	best := catalogMatch{index: -1}
	if local.Book == nil {
		return best
	}
	for i, candidate := range books {
		if _, taken := claimed[i]; taken {
			continue
		}
		candidateTitle := firstNonEmpty(candidate.Title, candidate.Book.Title)
		foreignMatch := local.Book.ForeignID != "" && (local.Book.ForeignID == candidate.ForeignID || local.Book.ForeignID == candidate.Book.ForeignID)
		score := 0
		if foreignMatch {
			score = 100
		} else {
			// Volume numbers veto the similarity score, the same way the add
			// path at ensureHardcoverCatalogBook does (#1682). TitleScore
			// cannot separate the volumes of a light novel or manga series:
			// "… Vol. 1" against "… Vol. 13" scores 100 because PartialRatio
			// reads "vol 1" as a substring of "vol 13". A local book imported
			// from ABS or Calibre usually carries no PositionInSeries, so the
			// SamePosition boost below never fires and nothing else separates
			// them. Because `score > best.score` keeps the first index on a
			// tie, the collapse runs toward the low volume: owning Vol. 13
			// showed catalog Vol. 1 as Present carrying Vol. 13's local
			// title, while Vol. 13 itself stayed in Missing (#2343). Only
			// numbers that carry an earlier number as a digit prefix collide
			// this way, 10 through 19 against 1, 21 against 2, and so on.
			//
			// Only on the title path. A foreign-ID match is an explicit
			// identity and outranks any title heuristic.
			if seriesmatch.DifferentVolumes(local.Book.Title, candidateTitle) {
				continue
			}
			// A book this series already files at one position cannot be the
			// catalogue's entry at another, however the titles score (#2553).
			// "He Who Fights with Monsters 4" scored 0.87 against catalogue
			// volume 9 and "He Who Fights with Monsters 12: A LitRPG
			// Adventure" 0.90 against volume 1, and neither title carries a
			// marker DifferentVolumes can compare. The stored position is the
			// evidence that does separate them. Same rule the add path
			// applies (#2538).
			if local.PositionInSeries != "" && candidate.Position != "" &&
				!seriesmatch.SamePosition(local.PositionInSeries, candidate.Position) {
				continue
			}
			score = seriesmatch.TitleScore(local.Book.Title, candidateTitle)
			if seriesmatch.SamePosition(local.PositionInSeries, candidate.Position) && score >= 70 {
				score = max(score, 90)
			}
		}
		if score > best.score {
			best = catalogMatch{index: i, score: score, foreignID: foreignMatch}
		}
	}
	return best
}

// boundCopyOf reports whether local is a second copy of a book that already
// bound (#2410). It is when a catalogue entry that local scores above its
// fallback is held by a local with the same title: both titles carry the
// same set of numbers, and they score against each other at least as well as
// local scores on the entry. The numbers keep "He Who Fights with Monsters:
// A LitRPG Adventure" from reading as a copy of "He Who Fights with Monsters
// 12: A LitRPG Adventure", whose entry it scores 0.97 against on the shared
// subtitle. Every such entry is checked, not only local's best, because a
// copy's best entry can be held by a different book while its twin holds
// the next one. It returns the entry, the holder's index into locals and
// local's score on the entry, or -1s when local is not a copy.
func boundCopyOf(local models.SeriesBook, locals []models.SeriesBook, books []metadata.SeriesCatalogBook, holder map[int]int, fallback int) (entry, twin, score int) {
	for ci := range books {
		hi, held := holder[ci]
		if !held {
			continue
		}
		// One entry at a time, under bestCatalogMatch's own vetoes and
		// position rule.
		s := bestCatalogMatch(local, books[ci:ci+1], nil).score
		if s <= fallback {
			continue
		}
		other := locals[hi].Book
		if sameTitleNumbers(local.Book.Title, other.Title) && seriesmatch.TitleScore(local.Book.Title, other.Title) >= s {
			return ci, hi, s
		}
	}
	return -1, -1, 0
}

// titleNumberRe matches every number a title carries.
var titleNumberRe = regexp.MustCompile(`\d+(?:\.\d+)?`)

// sameTitleNumbers reports whether two titles carry the same set of numbers,
// compared by value so "Book 07" and "Book 7" agree.
func sameTitleNumbers(a, b string) bool {
	return maps.Equal(titleNumbers(a), titleNumbers(b))
}

func titleNumbers(title string) map[string]struct{} {
	numbers := map[string]struct{}{}
	for _, n := range titleNumberRe.FindAllString(title, -1) {
		if f, err := strconv.ParseFloat(n, 64); err == nil {
			n = strconv.FormatFloat(f, 'f', -1, 64)
		}
		numbers[n] = struct{}{}
	}
	return numbers
}

func catalogDiffBook(book metadata.SeriesCatalogBook, fallbackAuthor string) seriesHardcoverDiffBook {
	title := firstNonEmpty(book.Title, book.Book.Title)
	author := fallbackAuthor
	if book.Book.Author != nil && strings.TrimSpace(book.Book.Author.Name) != "" {
		author = book.Book.Author.Name
	}
	return seriesHardcoverDiffBook{
		ForeignBookID: firstNonEmpty(book.ForeignID, book.Book.ForeignID),
		ProviderID:    book.ProviderID,
		Title:         title,
		Subtitle:      book.Subtitle,
		Position:      book.Position,
		ImageURL:      book.Book.ImageURL,
		AuthorName:    author,
		ReleaseDate:   book.Book.ReleaseDate,
		UsersCount:    book.UsersCount,
	}
}

// enrichMissingDiffBook cross-references a Missing catalog row against the
// requesting user's library and, on a match, sets LocalBookID (plus LocalTitle/
// LocalStatus for parity with Present rows) so the frontend renders a link to
// the existing book instead of an "add" button (#1210). The row stays in the
// Missing set; only the link metadata is added.
//
// Matching is foreign-ID-first, mirroring ensureHardcoverCatalogBook's add-path
// precedent: derive the catalog book's foreign id exactly as the write path
// does (firstNonEmpty(Book.ForeignID, catalog.ForeignID), then the "hc:"+
// providerID fallback) and look it up ownership-scoped via
// GetByForeignIDForUser.
//
// We deliberately do NOT fall back to FindByAuthorAndDedupKey here: that lookup
// needs a *local* author id, but a Missing (unlinked) catalog book carries only
// a provider author *name*, not a resolved local author row, so there is no
// reliable authorID to scope the dedup-key query. An unscoped or
// name-guessed-author dedup match would also be ambiguous (FindAllByAuthorAndDedupKey
// exists precisely because the key can collide across editions) and could link
// the wrong edition, so we skip it rather than guess.
func enrichMissingDiffBook(ctx context.Context, books *db.BookRepo, userID int64, catalogBook metadata.SeriesCatalogBook, item *seriesHardcoverDiffBook) {
	if books == nil || ctx == nil {
		return
	}
	foreignID := firstNonEmpty(catalogBook.Book.ForeignID, catalogBook.ForeignID)
	if foreignID == "" && strings.TrimSpace(catalogBook.ProviderID) != "" {
		foreignID = "hc:" + catalogBook.ProviderID
	}
	if foreignID == "" {
		return
	}
	existing, err := books.GetByForeignIDForUser(ctx, foreignID, userID)
	if err != nil || existing == nil {
		return
	}
	id := existing.ID
	item.LocalBookID = &id
	item.LocalTitle = existing.Title
	item.LocalStatus = existing.Status
}

func localDiffBook(local models.SeriesBook) seriesHardcoverDiffBook {
	item := seriesHardcoverDiffBook{Position: local.PositionInSeries}
	if local.Book == nil {
		return item
	}
	item.ForeignBookID = local.Book.ForeignID
	item.Title = local.Book.Title
	item.ImageURL = ProxyImageURL(local.Book.ImageURL)
	item.ReleaseDate = local.Book.ReleaseDate
	item.LocalBookID = &local.Book.ID
	item.LocalTitle = local.Book.Title
	item.LocalStatus = local.Book.Status
	return item
}
