package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/decision"
	"github.com/vavallee/bindery/internal/downloader"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/indexer/newznab"
	"github.com/vavallee/bindery/internal/metrics"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/notifier"
	"github.com/vavallee/bindery/internal/searchruns"
)

// resolveSeedLimits looks up the per-indexer seed ratio (#883) and seed time
// (#2206) overrides for the indexer a release was grabbed from. Each is nil
// (no override) when the indexer repo is unset, the id is zero, the lookup
// fails, or the indexer has none stored, so the download client keeps its own
// rule.
func (s *Scheduler) resolveSeedLimits(ctx context.Context, indexerID int64) downloader.SeedLimits {
	if s.indexers == nil || indexerID == 0 {
		return downloader.SeedLimits{}
	}
	idx, err := s.indexers.GetByID(ctx, indexerID)
	if err != nil {
		return downloader.SeedLimits{}
	}
	return downloader.SeedLimitsFor(idx)
}

// freeleechOnlyIndexerIDs returns the set of indexer ids whose freeleech-only
// policy is enabled. Returns nil when none are, so the caller can skip adding
// the specification entirely and leave the decision path untouched for the
// (overwhelmingly common) case where nobody uses a private tracker.
func freeleechOnlyIndexerIDs(idxs []models.Indexer) map[int64]bool {
	var out map[int64]bool
	for _, idx := range idxs {
		if !idx.FreeleechOnly {
			continue
		}
		if out == nil {
			out = make(map[int64]bool)
		}
		out[idx.ID] = true
	}
	return out
}

// searchAndGrabFormat searches for and grabs a specific format of a book.
// mediaType must be MediaTypeEbook or MediaTypeAudiobook.
//
// reached reports whether the search was sent to at least one indexer; see
// searchAndGrabFormats for what the callers do with it. It is settled as soon
// as the indexers have answered, so nothing that happens to the results
// afterwards (filters, the decision, a failed grab) changes it.
func (s *Scheduler) searchAndGrabFormat(ctx context.Context, book models.Book, mediaType string, sweep *sweepContext) (reached bool) {
	// #2154: a search that found nothing used to log nothing at all, so "the
	// sweep never ran" and "the sweep ran and found nothing" were
	// indistinguishable from the outside. Every return path below now leaves
	// exactly one INFO line. The counters are filled in as the search
	// progresses, so a path that returns early leaves them at zero, which is
	// the honest reading of how far it got.
	started := time.Now()
	outcome := "aborted"
	var indexerCount, rawResults, afterFilters, approved int
	// grabbed is the release this search sent to a download client, for the
	// run record (#3133). Title and indexer only; never the URL or GUID.
	var grabbed *searchruns.Release
	// dbg is the search's audit trail, set only when there is a debug log to
	// record it in. It is recorded on the way out, with the outcome, so
	// GET /search/last-debug shows automatic searches too (#2154).
	var dbg *indexer.SearchDebug
	defer func() {
		if dbg != nil {
			dbg.Origin = string(indexer.SearchOriginFrom(ctx))
			dbg.BookID = book.ID
			dbg.Outcome = outcome
			s.debugLog.RecordBackground(book.OwnerUserID, dbg)
		}
		s.searchRuns.Record(searchruns.RunIDFrom(ctx), searchruns.Result{
			Outcome: outcome, Indexers: indexerCount, RawResults: rawResults,
			AfterFilters: afterFilters, Approved: approved,
			ElapsedMs: time.Since(started).Milliseconds(), Grabbed: grabbed,
		})
		slog.Info("book search finished",
			"origin", string(indexer.SearchOriginFrom(ctx)),
			"book", book.Title,
			"book_id", book.ID,
			"format", mediaType,
			"indexers", indexerCount,
			"raw_results", rawResults,
			"after_filters", afterFilters,
			"approved", approved,
			"outcome", outcome,
			"elapsed_ms", time.Since(started).Milliseconds())
	}()

	idxs, err := s.sweepIndexers(ctx, sweep)
	if err != nil {
		slog.Error("SearchAndGrabBook: failed to list indexers", "error", err)
		outcome = "indexer list failed"
		return
	}
	indexerCount = len(idxs)

	lang := s.sweepPreferredLanguage(ctx, sweep)

	authorName := ""
	var authorAliases []string
	var allowedLangs []string
	var qualityProfile *models.QualityProfile
	if s.authors != nil {
		if a, err := s.authors.GetByID(ctx, book.AuthorID); err != nil {
			slog.Warn("failed to load author for search", "author_id", book.AuthorID, "error", err)
		} else if a != nil {
			authorName = a.Name
			allowedLangs = book.WithLockedLanguage(s.resolveAllowedLanguages(ctx, a))
			qualityProfile = db.ResolveAuthorQualityProfile(ctx, s.qualityProfiles, a)
			if s.aliases != nil {
				if aliases, err := s.aliases.ListByAuthor(ctx, a.ID); err == nil {
					for _, al := range aliases {
						authorAliases = append(authorAliases, al.Name)
					}
				}
			}
		}
	}
	crit := indexer.MatchCriteria{
		Title:            indexer.SearchTitle(book, allowedLangs),
		Author:           authorName,
		MediaType:        mediaType,
		ASIN:             book.ASIN,
		AuthorAliases:    authorAliases,
		AllowedLanguages: allowedLangs,
		// Ranked by the profile's order (#2733). The grab below takes the
		// first approved release in ranked order, so this is what decides
		// which format the sweep picks.
		Profile: qualityProfile,
		// The book's stored runtime lets the size term score an audio release
		// by its density instead of its total size; zero keeps the flat bonus
		// (#2740).
		DurationSeconds: book.DurationSeconds,
	}
	if book.ReleaseDate != nil {
		crit.Year = book.ReleaseDate.Year()
	}
	// Install wide rejected title words (#3416), the same list the interactive
	// search reads. A failed read rejects nothing.
	if s.settings != nil {
		if rw, err := s.settings.Get(ctx, indexer.SettingRejectWords); err == nil && rw != nil {
			crit.RejectWords = indexer.ParseRejectWords(rw.Value)
		}
	}
	// What the library knows about the wanted book lets the relevance filter
	// tell a release of this book from the next one in its series (#3268).
	// Two reads per search, never per release; a missing repo or a failed
	// read only leaves the rules that need it quiet.
	indexer.WarnLibraryContextMissing(&s.libraryContextWarn, "scheduler", s.series == nil, s.books == nil)
	var seriesRead indexer.SeriesReader
	if s.series != nil {
		seriesRead = s.series.GetPrimarySeriesForBook
	}
	var booksRead indexer.AuthorBooksReader
	if s.books != nil {
		// The wanted book's owner scopes the author's titles, as the
		// interactive search scopes them to the caller. No owner means no
		// scope, the same fallback ListByAuthorAndUser applies to user 0.
		booksRead = func(ctx context.Context, authorID int64) ([]models.Book, error) {
			return s.books.ListByAuthorAndUser(ctx, authorID, book.OwnerUserID)
		}
	}
	crit.SetLibraryContext(ctx, book, seriesRead, booksRead)
	if s.editions != nil {
		if eds, err := s.editions.ListByBook(ctx, book.ID); err != nil {
			slog.Warn("failed to load editions for search ISBN", "book_id", book.ID, "error", err)
		} else {
			crit.ISBN = indexer.CriteriaISBN(&book, eds)
		}
	}

	results, outcomes, searchDbg := s.searchBookWithOutcomes(ctx, idxs, crit)
	dbg = searchDbg
	rawResults = len(results)
	// A searcher that reports no per indexer outcomes cannot say whether it
	// was refused, so it reads as reached: the alternative is a book that is
	// never stamped and holds the front of the wanted queue for good.
	reached = ctx.Err() == nil && (outcomes == nil || indexer.Attempted(outcomes) > 0)
	// An indexer that failed contributed zero results and is otherwise
	// indistinguishable from one that answered with nothing, so a grab decided
	// on a shrunken pool used to leave no trace at all. Recording only: what
	// gets grabbed is unchanged (#1936, option 1).
	failedIndexers := indexer.HardFailures(outcomes)
	attemptedIndexers := indexer.Attempted(outcomes)
	if len(failedIndexers) > 0 {
		names := make([]string, 0, len(failedIndexers))
		for _, f := range failedIndexers {
			names = append(names, f.IndexerName)
		}
		slog.Info("searching with an incomplete indexer pool",
			"book", book.Title,
			"failed", len(failedIndexers),
			"attempted", attemptedIndexers,
			"indexers", strings.Join(names, ", "))
	}
	// Author profile takes precedence over the global preferred-language
	// setting, mirroring the interactive SearchBook endpoint (Discussion
	// #1572: auto-grab previously ignored the profile entirely).
	// A locked book language is allowed on top of either (#4383).
	filterLangs := allowedLangs
	if len(filterLangs) == 0 && lang == "en" {
		filterLangs = book.WithLockedLanguage([]string{"eng"})
	}
	results, langDropped := indexer.SplitByAllowedLanguages(results, filterLangs)
	indexer.ObserveLanguageDrops(langDropped)
	if dbg != nil && len(results) < rawResults {
		dbg.Filters = append(dbg.Filters, indexer.FilterDebug{
			Stage:  "language",
			Reason: "release name or indexer language attribute outside the profile",
			Title:  "(" + strconv.Itoa(rawResults-len(results)) + " result(s) dropped)",
		})
	}
	afterFilters = len(results)

	var specs []decision.Specification
	if entries, ok := s.sweepBlocklist(ctx, sweep); ok {
		specs = append(specs, decision.NewBlocklistedSpec(entries))
	}
	if guid := stalledReleaseFrom(ctx); guid != "" {
		specs = append(specs, stalledReleaseSpec{guid: guid})
	}
	// Multi-book pack guard (#2276). A download row carries one BookID and the
	// importer computes one destination from it, so an explicit "Books 1-4"
	// pack has no correct import — the reported case put all 117 files of a
	// four-book release into one book's folder. Automatic selection must not
	// pick one. Interactive search builds this spec only as a label, so a user
	// who wants the pack can still see and grab it; the importer blocks that
	// before it writes anything. The library context lets it recognise the
	// packs named after this book or its series (#3247).
	specs = append(specs, decision.MultiBookPackSpec{SeriesTitle: crit.SeriesTitle, AuthorTitles: crit.AuthorTitles})
	// The author's quality profile "allowed formats" list (#1693). The UI has
	// always presented these checkboxes as a hard allow-list, but the spec that
	// implements them was never constructed anywhere, so nothing stopped a
	// disallowed format being auto-grabbed as the best-scoring candidate.
	// Scoring by models.QualityRank is a preference, not a filter.
	//
	// This runs on the same DecisionMaker that checkPendingReleases re-uses, so
	// a release rejected here keeps failing re-evaluation instead of being
	// grabbed on a later sweep.
	if qualityProfile != nil {
		specs = append(specs, decision.QualityAllowed{Profile: qualityProfile, MediaType: mediaType})
		specs = append(specs, decision.EditionAllowed{Profile: qualityProfile, MediaType: mediaType, Title: crit.Title, Authors: append([]string{crit.Author}, crit.AuthorAliases...)})
	}
	// An upgrade search (#2420) takes only a release that would beat the
	// ebook the book already has. The profile is the one the sweep resolved,
	// which is the one this search resolved too.
	upgrade := upgradeBaselineFrom(ctx)
	if upgrade != nil && mediaType == models.MediaTypeEbook {
		specs = append(specs, decision.EbookUpgrade{Profile: upgrade.profile, ExistingPaths: upgrade.paths})
	} else {
		upgrade = nil
	}
	var delayProfile *models.DelayProfile
	if profiles := s.sweepDelayProfiles(ctx, sweep); len(profiles) > 0 {
		delayProfile = &profiles[0]
		specs = append(specs, decision.DelayProfileSpec{Profile: delayProfile})
	}
	// Per-indexer freeleech-only policy: releases that would cost download
	// ratio on a flagged indexer are rejected here and parked in
	// pending_releases below for manual approval. Applied only on this
	// automatic path — interactive search (api/indexers.go) builds its own
	// specification set deliberately without it, so a user can still see and
	// hand-pick a ratio-costing release for a book they care about.
	if freeleechOnly := freeleechOnlyIndexerIDs(idxs); len(freeleechOnly) > 0 {
		specs = append(specs, decision.FreeleechOnlySpec{IndexerIDs: freeleechOnly})
	}
	// Torrents the indexer reports with zero seeders are never auto-grabbed
	// (#3953). Not parked in pending: a dead swarm is not expected to revive,
	// and a later search can find a seeded copy.
	specs = append(specs, decision.DeadTorrentSpec{})
	dm := decision.New(specs...)
	enabledProtocols := map[string]bool{"usenet": true, "torrent": true}
	eligibleProtocols := map[string]bool{"usenet": true, "torrent": true}
	if s.clients != nil {
		enabledClients, err := s.clients.ListEnabled(ctx)
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to list download clients", "error", err)
			outcome = "download client lookup failed"
			return
		}
		enabledProtocols = make(map[string]bool)
		eligibleProtocols = make(map[string]bool)
		for _, client := range enabledClients {
			protocol := downloader.ProtocolForClient(client.Type)
			enabledProtocols[protocol] = true
			if len(db.FilterEligibleForMediaType([]models.DownloadClient{client}, mediaType)) > 0 {
				eligibleProtocols[protocol] = true
			}
		}
	}
	resultProtocolEnabled := false
	for _, result := range results {
		if enabledProtocols[result.Protocol] {
			resultProtocolEnabled = true
			break
		}
	}
	resultCountBeforeClientFilter := len(results)
	filteredResults := results[:0]
	for _, result := range results {
		if eligibleProtocols[result.Protocol] {
			filteredResults = append(filteredResults, result)
		}
	}
	results = filteredResults
	if len(results) == 0 && resultCountBeforeClientFilter > 0 {
		if resultProtocolEnabled {
			slog.Warn("SearchAndGrabBook: no enabled download client eligible for media type", "book", book.Title, "mediaType", mediaType)
			outcome = OutcomeNoClientForMediaType
		} else {
			slog.Warn("SearchAndGrabBook: no enabled download client for protocol", "book", book.Title)
			outcome = OutcomeNoClientForProtocol
		}
		return
	}
	releases := make([]decision.Release, len(results))
	for i, res := range results {
		releases[i] = decision.ReleaseFromSearchResult(res)
	}

	var best *newznab.SearchResult
	// bestClient is the client the best release's indexer is pinned to
	// (#3080), nil for an unpinned indexer. skippedPinned holds the indexers
	// whose pinned client could not take a release this sweep: their other
	// releases would fail the same way, so they are passed over without a second
	// record, and the next approved release from a different indexer is tried.
	// A pinned indexer's release is never sent to another client.
	var bestClient *models.DownloadClient
	skippedPinned := map[int64]bool{}
	// bestExisting is the download row that already names the chosen
	// release's GUID, or nil. heldOutcome names the first approved release
	// passed over because another book's download row holds it (#3564):
	// downloads.guid is unique, so such a release cannot be grabbed for this
	// book while that row is live, and the next approved release is tried
	// instead of ending the search. It becomes the outcome when nothing else
	// is grabbed, in the shape the single release skip has always used.
	// stopOutcome is set when accept fails.
	var bestExisting *models.Download
	heldOutcome := ""
	stopOutcome := ""
	deadSkipped := 0
	accept := func(res *newznab.SearchResult) (*models.DownloadClient, bool, error) {
		c, skip, err := s.checkPin(ctx, book, res, skippedPinned)
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to resolve the indexer's pinned download client", "indexer", res.IndexerName, "error", err)
			stopOutcome = "download client lookup failed"
			return nil, false, err
		}
		if skip {
			return nil, true, nil
		}
		existing, err := s.downloads.GetByGUID(ctx, res.GUID)
		if err != nil {
			slog.Warn("failed to check existing download", "guid", res.GUID, "error", err)
			stopOutcome = "duplicate check failed"
			return nil, false, err
		}
		if reason := heldForAnotherBook(existing, book.ID, time.Now().UTC()); reason != "" {
			if heldOutcome == "" {
				heldOutcome = reason + " (" + string(existing.Status) + ")"
			}
			slog.Info("skipping a release another book's download holds, trying the next one",
				"book", book.Title,
				"release", res.Title,
				"guid", res.GUID,
				"existing_status", string(existing.Status),
				"existing_download_id", existing.ID,
				"reason", reason)
			if dbg != nil {
				dbg.Filters = append(dbg.Filters, indexer.FilterDebug{
					Title:       res.Title,
					IndexerName: res.IndexerName,
					Stage:       "decision",
					Reason:      "another book's download holds this release: " + reason,
				})
			}
			// Another book has imported it: this book can never have it
			// while that import stands, so a pending row for it would sit
			// in Pending for good. errDropPending asks pendingApproved to
			// remove it; on a search result it is an ordinary skip.
			if existing.Status == models.StateImported {
				return nil, true, errDropPending
			}
			return nil, true, nil
		}
		if until, backedOff := s.indexerBackedOff(resultIndexerID(res), time.Now().UTC()); backedOff {
			if heldOutcome == "" {
				heldOutcome = "indexer backing off until " + until.Format(time.RFC3339)
			}
			slog.Info("skipping a release from an indexer that is backing off, trying the next one",
				"book", book.Title, "release", res.Title, "indexer", res.IndexerName, "until", until)
			return nil, true, nil
		}
		bestExisting = existing
		return c, false, nil
	}
	decisions := dm.Evaluate(releases, book)
	// Count every pack the check refused, not only the ones ranked above the
	// release that wins. The first rejecting spec decides, so a pack another
	// spec refused first is not counted here.
	var packs int
	for _, d := range decisions {
		if strings.HasPrefix(d.Rejection, decision.RejectionMultiBookPack) {
			packs++
		}
	}
	metrics.AddSearchDrops(metrics.DropStagePackSpec, metrics.DropReasonMultiBookPack, packs)
	for i, d := range decisions {
		if d.Approved {
			c, skip, err := accept(&results[i])
			if err != nil && !errors.Is(err, errDropPending) {
				outcome = stopOutcome
				return
			}
			if skip {
				continue
			}
			best = &results[i]
			bestClient = c
			break
		}
		if dbg != nil {
			dbg.Filters = append(dbg.Filters, indexer.FilterDebug{
				Title:       results[i].Title,
				IndexerName: results[i].IndexerName,
				Stage:       "decision",
				Reason:      d.Rejection,
			})
		}
		// Store delay-rejected releases so they can be re-evaluated next sweep.
		// The sentinel "delay not met" matches both "usenet delay not met" and
		// "torrent delay not met" produced by DelayProfileSpec. There is no typed
		// flag on Decision today; left as-is per #707 (minor finding).
		// A freeleech hold is stored the same way, but for the opposite reason:
		// a delayed release is expected to pass on a later sweep, whereas a
		// ratio-costing one never will (the same spec runs in
		// checkPendingReleases), so it waits in Pending until the user
		// approves it by hand. Without this it would simply be discarded and
		// the user would never learn the release existed.
		if s.pending != nil && (strings.Contains(d.Rejection, "delay not met") ||
			strings.Contains(d.Rejection, decision.RejectionFreeleechHold)) {
			s.storePending(ctx, book.ID, mediaType, results[i], d.Rejection)
		}
		// A pack is deliberately NOT parked in pending: pending exists for
		// releases that may become grabbable later or on approval, and
		// approving a pack would just walk it into the importer's own block.
		// Log it instead, so "nothing was grabbed" is not silent when the only
		// candidates were packs.
		if strings.Contains(d.Rejection, decision.RejectionDeadTorrent) {
			deadSkipped++
			slog.Info("skipping a torrent with 0 seeders",
				"book", book.Title, "release", results[i].Title, "indexer", results[i].IndexerName)
		}
		if strings.Contains(d.Rejection, decision.RejectionMultiBookPack) {
			slog.Info("skipping a multi-book pack for a single-book search",
				"book", book.Title, "release", results[i].Title, "reason", d.Rejection)
		}
	}
	if best == nil {
		// Re-evaluate any existing pending releases for this book/format with the current age.
		var pendErr error
		best, bestClient, pendErr = s.pendingApproved(ctx, book, mediaType, dm, accept)
		if pendErr != nil {
			outcome = stopOutcome
			return
		}
		if best == nil {
			switch {
			case len(skippedPinned) > 0:
				outcome = "pinned download client unavailable"
			case heldOutcome != "":
				outcome = heldOutcome
			case rawResults == 0:
				outcome = "no results"
			case deadSkipped > 0:
				slog.Info("no seeded torrent found, leaving the book wanted",
					"book", book.Title, "dead_torrents", deadSkipped)
				outcome = "only torrents with 0 seeders"
			default:
				outcome = "nothing approved"
			}
			return
		}
	}
	approved = 1

	// An indexer pinned to a download client (#3080) sends every grab to that
	// client or, above, was skipped. There is deliberately no fallback to the
	// default pick for its releases.
	var candidates []models.DownloadClient
	if bestClient != nil {
		candidates = []models.DownloadClient{*bestClient}
	} else {
		var err error
		candidates, err = s.clients.GetEnabledByProtocol(ctx, best.Protocol)
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to list download clients", "protocol", best.Protocol, "error", err)
			outcome = "download client lookup failed"
			return
		}
	}
	if len(candidates) == 0 {
		slog.Warn("SearchAndGrabBook: no enabled download client for protocol", "book", book.Title, "protocol", best.Protocol)
		outcome = OutcomeNoClientForProtocol
		return
	}
	// No cross-protocol fallback: a usenet release must not be pushed to a
	// torrent client (qBittorrent would accept the .nzb URL, fail to parse it
	// as a torrent, and report "hash could not be determined"), and vice versa.
	eligible := db.FilterEligibleForMediaType(candidates, mediaType)
	if len(eligible) == 0 {
		slog.Warn("SearchAndGrabBook: no enabled download client eligible for media type", "book", book.Title, "protocol", best.Protocol, "mediaType", mediaType)
		outcome = OutcomeNoClientForMediaType
		return
	}
	ranked := db.RankClientsForMediaType(eligible, mediaType)
	client := &ranked[0]

	slog.Info("auto-grabbing book",
		"book", book.Title,
		"author", authorName,
		"format", mediaType,
		"result", best.Title,
		"indexer", best.IndexerName,
		"protocol", best.Protocol,
		"client", ranked[0].Name,
		"size", best.Size,
	)

	// accept read the release's download row before choosing it, and passed
	// over a release another book's live row holds (#3564). What is left
	// here is this book's own row, or a dead row of any book.
	existing := bestExisting
	// Live work blocks the grab; a failed attempt does not (#2710). A failed
	// row is reused once deadRegrabCooldown has passed since it died, and an
	// import whose book has since been deleted is reused whatever its age
	// (#2289). An importBlocked row is left to the manual grab and the
	// queue's Retry import. blockingRegrabReason decides, and names the reason
	// so the skip is not silent: the "auto-grabbing book" line above has
	// already been written by now.
	if reason := blockingRegrabReason(existing, time.Now().UTC()); reason != "" {
		outcome = reason + " (" + string(existing.Status) + ")"
		slog.Info("skipping a release the queue still holds",
			"book", book.Title,
			"release", best.Title,
			"guid", best.GUID,
			"existing_status", string(existing.Status),
			"existing_download_id", existing.ID,
			"reason", reason)
		return
	}

	dl := &models.Download{
		GUID:             best.GUID,
		BookID:           &book.ID,
		OwnerUserID:      book.OwnerUserID, // tenancy (#1457): background grab inherits the book's owner
		IndexerID:        copyIndexerID(best.IndexerID),
		DownloadClientID: &ranked[0].ID,
		Title:            best.Title,
		NZBURL:           best.NZBURL,
		Size:             best.Size,
		Status:           models.StateGrabbed,
		Protocol:         best.Protocol,
		Quality:          indexer.ParseRelease(best.Title).Format,
		MediaType:        mediaType, // the slot this grab fills (#1964)
	}

	if existing != nil {
		// RetryDeadForAutoGrab resets every per grab column, owner and
		// import_path included, so the reused row carries nothing of the
		// attempt it replaces, and the history row and the queue entry below
		// describe this grab alone. It re-checks the same conditions in SQL,
		// so a row a manual grab claimed between the read above and here is a
		// skip rather than a second send to the client.
		dl.ID = existing.ID
		ok, err := claimDeadRowForAutoGrab(ctx, s.downloads, dl, time.Now().UTC().Add(-deadRegrabCooldown))
		if err != nil {
			slog.Error("SearchAndGrabBook: failed to reuse download record", "download_id", existing.ID, "error", err)
			outcome = "download record failed"
			return
		}
		if !ok {
			slog.Info("a concurrent grab claimed the release first",
				"book", book.Title, "guid", best.GUID, "existing_download_id", existing.ID)
			outcome = "claimed by another grab"
			return
		}
	} else if err := s.downloads.Create(ctx, dl); err != nil {
		slog.Error("SearchAndGrabBook: failed to create download record", "error", err)
		outcome = "download record failed"
		return
	}

	sendRes, err := downloader.SendDownload(ctx, client, best.NZBURL, best.Title, downloader.SendOptions{
		MediaType:            mediaType,
		DownloadDir:          s.downloadDir,
		AudiobookDownloadDir: s.audiobookDownloadDir,
		GlobalRemap:          s.downloadPathRemap,
		Source:               metrics.GrabSourceAuto,
	}.WithSeedLimits(s.resolveSeedLimits(ctx, resultIndexerID(best))))
	if err != nil {
		slog.Error("SearchAndGrabBook: failed to send to downloader", "client", client.Type, "client_name", client.Name, "indexer", best.IndexerName, "title", best.Title, "error", err)
		if setErr := s.downloads.SetError(ctx, dl.ID, downloader.SendFailureMessage(err)); setErr != nil {
			slog.Warn("failed to persist download error", "download_id", dl.ID, "error", setErr)
		}
		s.recordSendFailure(ctx, dl, err)
		outcome = "send to downloader failed"
		return
	}
	if sendRes.RemoteID != "" {
		if sendRes.UsesTorrentID {
			normalised := strings.ToLower(sendRes.RemoteID)
			if err := s.downloads.SetTorrentID(ctx, dl.ID, normalised); err != nil {
				slog.Warn("failed to set torrent ID", "download_id", dl.ID, "error", err)
			}
		} else {
			if err := s.downloads.SetNzoID(ctx, dl.ID, sendRes.RemoteID); err != nil {
				slog.Warn("failed to set NZO ID", "download_id", dl.ID, "error", err)
			}
		}
	}
	if err := s.downloads.UpdateStatus(ctx, dl.ID, models.StateDownloading); err != nil {
		slog.Warn("failed to update download status", "download_id", dl.ID, "status", models.StateDownloading, "error", err)
	}
	outcome = "grabbed"
	grabbed = &searchruns.Release{
		Title: best.Title, Indexer: best.IndexerName, Protocol: best.Protocol,
		MediaType: mediaType, Size: best.Size,
	}
	slog.Info("sent to downloader", "client", client.Type, "title", best.Title)
	// Record history for the auto-grab. Without this the History tab is
	// empty for every scheduler-initiated grab (manual grabs via the queue
	// handler already record themselves at queue.go::recordHistory), which
	// the user-visible audit trail makes very confusing: search-and-grab is
	// the only path that produces zero history rows. Surfaced via a user
	// report from ThatGuyHere in Discord, 2026-05-30.
	if s.history != nil {
		payload := map[string]any{
			"guid":      best.GUID,
			"author":    authorName,
			"indexer":   best.IndexerName,
			"indexerId": resultIndexerID(best),
			"protocol":  best.Protocol,
			"size":      best.Size,
			"mediaType": mediaType,
		}
		if upgrade != nil {
			payload["upgrade"] = true
		}
		// Record when this grab was decided on an incomplete pool, so "why did
		// it pick that release" is answerable after the fact rather than being
		// a question with no evidence either way (#1936).
		describeIndexerFailures(payload, failedIndexers, attemptedIndexers)
		data, _ := json.Marshal(payload)
		_ = s.history.Create(ctx, &models.HistoryEvent{
			BookID:      &book.ID,
			EventType:   models.HistoryEventGrabbed,
			SourceTitle: best.Title,
			Data:        string(data),
		})
	}
	// Publish EventGrabbed so user-configured notification webhooks fire for
	// auto-grabs as well as the queue-page manual grabs (issue #849). Payload
	// shape mirrors queue_grab.go's manual-grab Send so existing webhook
	// templates keep working without modification; "author" stays raw and
	// always present on the base payload, and ApplyBookMetadata adds the
	// optional catalogue metadata from records already in memory.
	payload := map[string]interface{}{
		"title":  best.Title,
		"size":   best.Size,
		"author": authorName,
	}
	notifier.ApplyBookMetadata(payload, &book, nil, notifier.BookMetadataOptions{
		MediaType:        mediaType,
		IncludeBookTitle: true,
	})
	s.notify(ctx, notifierEventGrabbed, payload)
	// Scope the deletion to the format just grabbed. Deleting all pending
	// entries for the book would discard the other format's candidates for a
	// dual-format ('both') book, forcing an unnecessary re-search (see #707).
	if s.pending != nil {
		if err := s.pending.DeleteByBookAndMediaType(ctx, book.ID, mediaType); err != nil {
			// A surviving pending entry can be re-approved and re-grabbed on a
			// later cycle, producing duplicate downloads with no visible cause.
			slog.Warn("failed to clear pending releases after grab",
				"book_id", book.ID, "media_type", mediaType, "error", err)
		}
	}
	return reached
}

// describeIndexerFailures annotates a grab's history payload with the part of
// the indexer pool that never answered (#1936).
//
// A failing indexer returns zero results and is otherwise indistinguishable
// from one that genuinely had nothing, so a grab decided on a shrunken pool
// used to leave no evidence at all: no history row, no field on the download,
// nothing above debug in the log. If the better release was on one of the
// indexers that failed, it simply was not grabbed and nothing said why.
//
// This is deliberately a record and not a policy. What gets grabbed is
// unchanged; whether to defer a marginal grab when part of the pool is down is
// a separate decision worth making on purpose rather than as a side effect.
//
// A healthy pool adds no keys at all, so the common case stays clean.
func describeIndexerFailures(payload map[string]any, failed []indexer.IndexerDebug, attempted int) {
	if len(failed) == 0 {
		return
	}
	details := make([]map[string]any, 0, len(failed))
	for _, f := range failed {
		details = append(details, map[string]any{
			"indexerId":   f.IndexerID,
			"indexerName": f.IndexerName,
			"error":       f.Error,
		})
	}
	payload["indexersFailed"] = fmt.Sprintf("%d of %d", len(failed), attempted)
	payload["indexerFailures"] = details
}
