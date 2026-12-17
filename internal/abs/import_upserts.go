package abs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/db"
	"github.com/vavallee/bindery/internal/indexer"
	"github.com/vavallee/bindery/internal/isbnutil"
	"github.com/vavallee/bindery/internal/models"
	"github.com/vavallee/bindery/internal/seriesmatch"
	"github.com/vavallee/bindery/internal/textutil"
)

type bookUpsertResult struct {
	row       *models.Book
	matchedBy string
}

type seriesUpsertResult struct {
	SeriesID             int64
	IdentityExternalID   string
	MembershipExternalID string
	CountKey             string
	CreatedSeries        bool
	MembershipCreated    bool
	Linked               bool
	MatchedBy            string
}

func (i *Importer) resolveAuthor(ctx context.Context, cfg ImportConfig, runID int64, item NormalizedLibraryItem, allowCreate bool, matcher *authorMatcher, stats *ImportStats) (*models.Author, bool, string, metadataMergeResult, error) {
	if len(item.Authors) == 0 {
		return nil, false, "", metadataMergeResult{}, errors.New("item has no authors")
	}
	primary := item.Authors[0]
	name := strings.TrimSpace(primary.Name)
	if name == "" {
		return nil, false, "", metadataMergeResult{}, errors.New("primary author name is empty")
	}
	if strings.TrimSpace(item.ResolvedAuthorForeignID) != "" || strings.TrimSpace(item.ResolvedAuthorName) != "" {
		return i.resolveManualAuthor(ctx, cfg, runID, item, matcher)
	}
	if matcher == nil {
		loaded, err := i.newAuthorMatcher(ctx)
		if err != nil {
			return nil, false, "", metadataMergeResult{}, err
		}
		matcher = loaded
	}
	externalID := authorExternalID(primary)
	if i.provenance != nil {
		if link, err := i.provenance.GetByExternal(ctx, cfg.SourceID, item.LibraryID, entityTypeAuthor, externalID); err != nil {
			return nil, false, "", metadataMergeResult{}, err
		} else if link != nil {
			existing, err := i.authors.GetByID(ctx, link.LocalID)
			if err != nil {
				return nil, false, "", metadataMergeResult{}, err
			}
			if existing != nil {
				matches, err := matcher.authorMatchesABSName(ctx, existing, name)
				if err != nil {
					return nil, false, "", metadataMergeResult{}, err
				}
				if matches {
					if !cfg.DryRun {
						if err := i.upsertProvenance(ctx, &models.ABSProvenance{
							SourceID:    cfg.SourceID,
							LibraryID:   item.LibraryID,
							EntityType:  entityTypeAuthor,
							ExternalID:  externalID,
							LocalID:     existing.ID,
							ItemID:      item.ItemID,
							ImportRunID: ptrInt64(runID),
						}); err != nil {
							return nil, false, "", metadataMergeResult{}, err
						}
					}
					if cfg.DryRun {
						_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, externalID, existing.ID, itemOutcomeLinked, nil)
						return existing, false, "provenance", metadataMergeResult{}, nil
					}
					if err := i.recordAuthorBeforeSnapshot(ctx, runID, cfg, item, externalID, existing, itemOutcomeLinked, nil); err != nil {
						slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", err)
					}
					metaResult, err := i.enrichAuthor(ctx, cfg, item, existing, matcher)
					if perr := i.recordAuthorAfterSnapshot(ctx, runID, cfg, item, externalID, existing.ID, itemOutcomeLinked, nil); perr != nil {
						slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", perr)
					}
					return existing, false, "provenance", metaResult, err
				}
				slog.Info("abs import: ignored stale author provenance",
					"author", name,
					"authorID", existing.ID,
					"externalID", externalID)
			}
		}
	}

	absAuthorForeignID := absForeignID("author", item.LibraryID, externalID)
	if existing, err := i.authors.GetByAnyForeignID(ctx, absAuthorForeignID); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	} else if existing != nil {
		if !cfg.DryRun {
			if err := i.upsertProvenance(ctx, &models.ABSProvenance{
				SourceID:    cfg.SourceID,
				LibraryID:   item.LibraryID,
				EntityType:  entityTypeAuthor,
				ExternalID:  externalID,
				LocalID:     existing.ID,
				ItemID:      item.ItemID,
				ImportRunID: ptrInt64(runID),
			}); err != nil {
				return nil, false, "", metadataMergeResult{}, err
			}
			if normalizeAuthorName(name) != normalizeAuthorName(existing.Name) {
				i.recordAuthorVariantAlias(ctx, existing.ID, name, matcher)
			}
		}
		if cfg.DryRun {
			_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, externalID, existing.ID, itemOutcomeLinked, nil)
			return existing, false, "foreign_id", metadataMergeResult{}, nil
		}
		if err := i.recordAuthorBeforeSnapshot(ctx, runID, cfg, item, externalID, existing, itemOutcomeLinked, nil); err != nil {
			slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", err)
		}
		metaResult, err := i.enrichAuthor(ctx, cfg, item, existing, matcher)
		if perr := i.recordAuthorAfterSnapshot(ctx, runID, cfg, item, externalID, existing.ID, itemOutcomeLinked, nil); perr != nil {
			slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", perr)
		}
		return existing, false, "foreign_id", metaResult, err
	}

	if existing, matchedBy, ambiguous, err := matcher.findAuthorByName(ctx, name); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	} else if existing != nil {
		if !cfg.DryRun {
			if err := i.upsertProvenance(ctx, &models.ABSProvenance{
				SourceID:    cfg.SourceID,
				LibraryID:   item.LibraryID,
				EntityType:  entityTypeAuthor,
				ExternalID:  externalID,
				LocalID:     existing.ID,
				ItemID:      item.ItemID,
				ImportRunID: ptrInt64(runID),
			}); err != nil {
				return nil, false, "", metadataMergeResult{}, err
			}
			if shouldRecordAuthorVariantAlias(matchedBy) {
				i.recordAuthorVariantAlias(ctx, existing.ID, name, matcher)
			}
		}
		if cfg.DryRun {
			_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, externalID, existing.ID, itemOutcomeLinked, nil)
			return existing, false, matchedBy, metadataMergeResult{}, nil
		}
		if err := i.recordAuthorBeforeSnapshot(ctx, runID, cfg, item, externalID, existing, itemOutcomeLinked, nil); err != nil {
			slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", err)
		}
		metaResult, err := i.enrichAuthor(ctx, cfg, item, existing, matcher)
		if perr := i.recordAuthorAfterSnapshot(ctx, runID, cfg, item, externalID, existing.ID, itemOutcomeLinked, nil); perr != nil {
			slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", perr)
		}
		return existing, false, matchedBy, metaResult, err
	} else if ambiguous && !allowCreate {
		return nil, false, "", metadataMergeResult{}, reviewRequiredError{Reason: reviewReasonAmbiguousAuthor}
	}

	// No local author matched. Previously a non-ASIN item (allowCreate=false)
	// was parked in the review queue here, which sent the great majority of a
	// folder-backed ABS library to review even for unambiguous, well-known
	// authors (#762). An unmatched author is not an uncertain match: the local
	// matcher found nothing close, so the correct outcome is to create the
	// author. enrichAuthor (below) still performs a confidence-gated upstream
	// lookup and relinks the new row to the metadata provider when it finds a
	// confident match, so import quality is preserved. Only an *ambiguous*
	// author (handled above) still requires human review.

	if cfg.DryRun {
		// The real run adds each author it creates to the matcher, so a later
		// spelling of the name ("Austen, Jane" after "Jane Austen") links to
		// it. A dry run creates nothing, so it asks the same matcher logic
		// over the authors it would have created.
		if planned, matchedBy, plannedAmbiguous, err := stats.matchDryRunAuthor(ctx, name); err != nil {
			return nil, false, "", metadataMergeResult{}, err
		} else if planned != nil {
			_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, externalID, 0, itemOutcomeLinked, nil)
			return planned, false, matchedBy, metadataMergeResult{}, nil
		} else if plannedAmbiguous && !allowCreate {
			return nil, false, "", metadataMergeResult{}, reviewRequiredError{Reason: reviewReasonAmbiguousAuthor}
		}
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, externalID, 0, itemOutcomeCreated, nil)
		planned := &models.Author{
			ForeignID:        absForeignID("author", item.LibraryID, externalID),
			Name:             name,
			SortName:         textutil.SortName(name),
			Monitored:        true,
			MetadataProvider: providerAudiobookshelf,
		}
		stats.rememberDryRunAuthor(planned)
		return planned, true, "created", metadataMergeResult{}, nil
	}

	author := &models.Author{
		ForeignID: absForeignID("author", item.LibraryID, externalID),
		Name:      name,
		SortName:  textutil.SortName(name),
		Monitored: true,
		// Import-created authors start with a partial catalogue; a later
		// refresh/relink discovering the full back-catalogue must not
		// mass-monitor it (issue #1348).
		MonitorNewItems:  models.AuthorMonitorNewItemsNone,
		MetadataProvider: providerAudiobookshelf,
	}
	// An import carries no per-author monitor choice, so honour the install-wide
	// default rather than letting the column default stamp "all" (#1666).
	db.ApplyAuthorCreateDefaults(ctx, i.settings, author)
	if err := i.authors.Create(ctx, author); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	}
	matcher.addAuthor(author)
	if err := i.upsertProvenance(ctx, &models.ABSProvenance{
		SourceID:    cfg.SourceID,
		LibraryID:   item.LibraryID,
		EntityType:  entityTypeAuthor,
		ExternalID:  externalID,
		LocalID:     author.ID,
		ItemID:      item.ItemID,
		ImportRunID: ptrInt64(runID),
	}); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	}
	_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, externalID, author.ID, itemOutcomeCreated, nil)
	metaResult, err := i.enrichAuthor(ctx, cfg, item, author, matcher)
	return author, true, "created", metaResult, err
}

func (i *Importer) resolveManualAuthor(ctx context.Context, cfg ImportConfig, runID int64, item NormalizedLibraryItem, matcher *authorMatcher) (*models.Author, bool, string, metadataMergeResult, error) {
	primary := item.Authors[0]
	absName := strings.TrimSpace(primary.Name)
	absExternalID := authorExternalID(primary)
	foreignID := strings.TrimSpace(item.ResolvedAuthorForeignID)
	name := strings.TrimSpace(item.ResolvedAuthorName)
	if foreignID == "" || name == "" {
		return nil, false, "", metadataMergeResult{}, errors.New("resolved author requires foreignAuthorId and authorName")
	}
	if matcher == nil {
		loaded, err := i.newAuthorMatcher(ctx)
		if err != nil {
			return nil, false, "", metadataMergeResult{}, err
		}
		matcher = loaded
	}

	if existing, err := i.authors.GetByAnyForeignID(ctx, foreignID); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	} else if existing != nil {
		if !cfg.DryRun {
			if err := i.authors.UpsertAuthorIdentifier(ctx, existing.ID, foreignID); err != nil {
				return nil, false, "", metadataMergeResult{}, err
			}
			if err := i.upsertProvenance(ctx, &models.ABSProvenance{
				SourceID:    cfg.SourceID,
				LibraryID:   item.LibraryID,
				EntityType:  entityTypeAuthor,
				ExternalID:  absExternalID,
				LocalID:     existing.ID,
				ItemID:      item.ItemID,
				ImportRunID: ptrInt64(runID),
			}); err != nil {
				return nil, false, "", metadataMergeResult{}, err
			}
			if normalizeAuthorName(absName) != normalizeAuthorName(existing.Name) {
				i.recordAuthorVariantAlias(ctx, existing.ID, absName, matcher)
			}
		}
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, absExternalID, existing.ID, itemOutcomeLinked, map[string]string{"matchedBy": "manual_author"})
		return existing, false, "manual_author", metadataMergeResult{}, nil
	}

	if existing, _, ambiguous, err := matcher.findAuthorByName(ctx, name); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	} else if ambiguous {
		return nil, false, "", metadataMergeResult{}, reviewRequiredError{Reason: reviewReasonAmbiguousAuthor}
	} else if existing != nil {
		manualMeta := map[string]string{"matchedBy": "manual_author_name"}
		if cfg.DryRun {
			_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, absExternalID, existing.ID, itemOutcomeLinked, manualMeta)
			return existing, false, "manual_author", metadataMergeResult{}, nil
		}
		if err := i.recordAuthorBeforeSnapshot(ctx, runID, cfg, item, absExternalID, existing, itemOutcomeLinked, map[string]any{"matchedBy": "manual_author_name"}); err != nil {
			slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", err)
		}
		if err := i.authors.UpsertAuthorIdentifier(ctx, existing.ID, foreignID); err != nil {
			return nil, false, "", metadataMergeResult{}, err
		}
		if models.CanReplaceAuthorIdentity(existing) {
			replaced, err := i.replaceAuthorIdentity(ctx, existing.ID, foreignID)
			if err != nil {
				return nil, false, "", metadataMergeResult{}, err
			}
			existing = replaced
			matcher.addAuthor(existing)
		}
		if err := i.upsertProvenance(ctx, &models.ABSProvenance{
			SourceID:    cfg.SourceID,
			LibraryID:   item.LibraryID,
			EntityType:  entityTypeAuthor,
			ExternalID:  absExternalID,
			LocalID:     existing.ID,
			ItemID:      item.ItemID,
			ImportRunID: ptrInt64(runID),
		}); err != nil {
			return nil, false, "", metadataMergeResult{}, err
		}
		if normalizeAuthorName(absName) != normalizeAuthorName(existing.Name) {
			i.recordAuthorVariantAlias(ctx, existing.ID, absName, matcher)
		}
		if perr := i.recordAuthorAfterSnapshot(ctx, runID, cfg, item, absExternalID, existing.ID, itemOutcomeLinked, map[string]any{"matchedBy": "manual_author_name"}); perr != nil {
			slog.Warn("abs import: persist author rollback snapshot failed", "authorID", existing.ID, "runID", runID, "error", perr)
		}
		return existing, false, "manual_author", metadataMergeResult{}, nil
	}

	author := &models.Author{
		ForeignID: foreignID,
		Name:      name,
		SortName:  textutil.SortName(name),
		Monitored: true,
		// Import-created authors start with a partial catalogue (#1348).
		MonitorNewItems:  models.AuthorMonitorNewItemsNone,
		MetadataProvider: models.AuthorProviderFromForeignID(foreignID),
	}
	if i.meta != nil && !cfg.DryRun {
		if full, err := i.meta.GetAuthor(ctx, foreignID); err == nil && full != nil {
			author = full
			if author.Name == "" {
				author.Name = name
			}
			if author.SortName == "" {
				author.SortName = textutil.SortName(author.Name)
			}
			author.ForeignID = foreignID
			author.Monitored = true
			// author = full replaced the struct above; keep the
			// import-created policy (#1348).
			author.MonitorNewItems = models.AuthorMonitorNewItemsNone
			if author.MetadataProvider == "" {
				author.MetadataProvider = models.AuthorProviderFromForeignID(foreignID)
			}
		} else if err != nil {
			slog.Warn("abs import: manual author metadata fetch failed", "foreignID", foreignID, "error", err)
		}
	}
	if cfg.DryRun {
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, absExternalID, 0, itemOutcomeCreated, map[string]string{"matchedBy": "manual_author"})
		return author, true, "manual_author", metadataMergeResult{}, nil
	}
	// An import carries no per-author monitor choice, so honour the install-wide
	// default rather than letting the column default stamp "all" (#1666).
	db.ApplyAuthorCreateDefaults(ctx, i.settings, author)
	if err := i.authors.Create(ctx, author); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	}
	matcher.addAuthor(author)
	if err := i.upsertProvenance(ctx, &models.ABSProvenance{
		SourceID:    cfg.SourceID,
		LibraryID:   item.LibraryID,
		EntityType:  entityTypeAuthor,
		ExternalID:  absExternalID,
		LocalID:     author.ID,
		ItemID:      item.ItemID,
		ImportRunID: ptrInt64(runID),
	}); err != nil {
		return nil, false, "", metadataMergeResult{}, err
	}
	if normalizeAuthorName(absName) != normalizeAuthorName(author.Name) {
		i.recordAuthorVariantAlias(ctx, author.ID, absName, matcher)
	}
	_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeAuthor, absExternalID, author.ID, itemOutcomeCreated, map[string]string{"matchedBy": "manual_author"})
	return author, true, "manual_author", metadataMergeResult{}, nil
}

func (i *Importer) enrichAuthor(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem, author *models.Author, matcher *authorMatcher) (metadataMergeResult, error) {
	if i.meta == nil || author == nil || len(item.Authors) == 0 {
		return metadataMergeResult{}, nil
	}
	// An author already linked to the primary provider has nothing to be
	// linked, and the lookup below spends an upstream request to find that out
	// again. A re-run of a large import would pay that for every author it had
	// finished before the quota ran out (#4264). cfg.Full runs it anyway.
	if !cfg.Full && i.authorLinkedToPrimary(author) {
		return metadataMergeResult{}, nil
	}

	full, ambiguous, err := i.lookupUpstreamAuthor(ctx, item.Authors[0].Name)
	if err != nil {
		// A primary provider that did not answer is reported to the operator
		// rather than buried in the log, because the visible symptom of
		// #2271 was that nothing said anything: 38 of 42 authors quietly
		// landed on the fallback provider and the import summary was clean.
		var unavailable *PrimaryProviderUnavailableError
		if errors.As(err, &unavailable) {
			slog.Warn("abs import: author left unlinked, primary metadata provider unavailable",
				"author", item.Authors[0].Name, "error", err)
			return metadataMergeResult{Messages: []string{
				"author left unlinked: " + unavailable.Error() + ", so it was not bound to a fallback provider",
			}}, nil
		}
		slog.Warn("abs import: author metadata lookup failed", "author", item.Authors[0].Name, "error", err)
		return metadataMergeResult{}, nil
	}
	if ambiguous {
		// Ambiguity only matters to an author that was waiting for a provider
		// identity. One that already has its own is not asking to be relinked,
		// so saying the match was unclear would only read as a fault, on every
		// book it has.
		if !models.CanReplaceAuthorIdentity(author) {
			slog.Debug("abs import: author lookup ambiguous, author already has a provider identity",
				"author", item.Authors[0].Name, "foreignId", author.ForeignID)
			return metadataMergeResult{}, nil
		}
		return metadataMergeResult{Messages: []string{authorAmbiguousMessage}}, nil
	}
	if full == nil {
		return metadataMergeResult{}, nil
	}
	return i.mergeUpstreamAuthor(ctx, cfg, item, author, full, matcher)
}

// mergeUpstreamAuthor merges an upstream author record onto author and writes
// it, under the same rules as mergeUpstreamBook (#2926): the write is guarded
// on author's updated_at, a lost guard merges the record already in hand once
// more onto a fresh read, and a second loss drops the merge for this import.
// The variant alias, the identifier and the conflict rows are recorded only
// for a merge that was written, or that needed no write.
func (i *Importer) mergeUpstreamAuthor(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem, author *models.Author, full *models.Author, matcher *authorMatcher) (metadataMergeResult, error) {
	if author.UpdatedAtRaw == "" {
		if err := i.reloadAuthor(ctx, author); err != nil {
			return mergeReloadFailed(entityTypeAuthor, author.ID, err)
		}
	}
	for attempt := 1; ; attempt++ {
		merged := *author
		plan, err := i.planUpstreamAuthorMerge(ctx, cfg, item, &merged, full, matcher)
		if err != nil {
			return metadataMergeResult{}, err
		}
		if plan.write {
			now := time.Now().UTC()
			merged.LastMetadataRefreshAt = &now
			written, err := i.authors.UpdateIfUnchanged(ctx, &merged, author.UpdatedAtRaw)
			if err != nil {
				return metadataMergeResult{}, err
			}
			if !written {
				if err := i.reloadAuthor(ctx, author); err != nil {
					return mergeReloadFailed(entityTypeAuthor, author.ID, err)
				}
				if attempt < 2 {
					continue
				}
				slog.Info("abs import: upstream author merge skipped, the author kept changing during the import; the next import retries it",
					"authorId", author.ID, "author", author.Name, "upstreamForeignId", full.ForeignID)
				return metadataMergeResult{Messages: []string{
					"author metadata merge skipped: the author changed while this import was running, the next import retries it",
				}}, nil
			}
			*author = merged
		}
		if err := i.recordAuthorMergeBookkeeping(ctx, cfg, author.ID, plan, matcher); err != nil {
			return metadataMergeResult{}, err
		}
		if plan.write {
			matcher.addAuthor(author)
		}
		return plan.result, nil
	}
}

// authorMergePlan is one attempt of mergeUpstreamAuthor.
type authorMergePlan struct {
	result metadataMergeResult
	write  bool
	// aliasName is the local name a rename replaces, kept as a variant alias.
	aliasName string
	// identifier is an upstream id to attach without relinking, for an
	// author whose identity is not replaceable.
	identifier string
	conflicts  []*models.ABSMetadataConflict
}

// planUpstreamAuthorMerge applies full onto author in memory. It reads the
// database but writes nothing.
func (i *Importer) planUpstreamAuthorMerge(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem, author *models.Author, full *models.Author, matcher *authorMatcher) (authorMergePlan, error) {
	// Checked on every attempt: an edit that renamed the author may mean the
	// ABS name no longer belongs to it.
	matches, err := matcher.authorMatchesABSName(ctx, author, item.Authors[0].Name)
	if err != nil {
		return authorMergePlan{}, err
	}
	if !matches {
		return authorMergePlan{result: metadataMergeResult{Messages: []string{"author relink skipped: ABS author no longer matches local author"}}}, nil
	}

	plan := authorMergePlan{result: metadataMergeResult{Matched: 1}}
	changed := false
	if name := strings.TrimSpace(full.Name); name != "" && strings.TrimSpace(author.Name) != name {
		plan.aliasName = author.Name
		author.Name = name
		if full.SortName != "" {
			author.SortName = full.SortName
		}
		changed = true
	}
	if full.ForeignID != "" && author.ForeignID != full.ForeignID {
		existing, err := i.authors.GetByAnyForeignID(ctx, full.ForeignID)
		if err != nil {
			return authorMergePlan{}, err
		}
		if existing != nil && existing.ID != author.ID {
			plan.result.Messages = append(plan.result.Messages, "author relink skipped: upstream author already exists locally")
		} else if !models.CanReplaceAuthorIdentity(author) {
			plan.identifier = full.ForeignID
			plan.result.Messages = append(plan.result.Messages, "author relink skipped: existing metadata identity is not replaceable")
		} else {
			author.ForeignID = full.ForeignID
			if full.MetadataProvider != "" {
				author.MetadataProvider = full.MetadataProvider
			} else {
				author.MetadataProvider = models.AuthorProviderFromForeignID(full.ForeignID)
			}
			plan.result.Relinked++
			changed = true
		}
	}
	for _, field := range authorConflictFields {
		// A credited photo or bio (an enricher's, #3287) on either side is
		// not an ABS conflict: it follows the merge rule every refresh uses,
		// so it never displaces the library's own value and its credit
		// always travels with it.
		if applied, ok := mergeCreditedAuthorField(author, full, field); ok {
			changed = changed || applied
			continue
		}
		fieldResult, fieldChanged, conflict, err := i.planConflictField(ctx, cfg, item, entityTypeAuthor, author.ID, field,
			SerializeAuthorConflictValue(author, field),
			SerializeAuthorConflictValue(full, field),
			func(value string) error { return ApplyAuthorConflictValue(author, field, value) },
			func() string { return SerializeAuthorConflictValue(author, field) },
		)
		if err != nil {
			return authorMergePlan{}, err
		}
		plan.result.Matched += fieldResult.Matched
		plan.result.Relinked += fieldResult.Relinked
		plan.result.Conflicts += fieldResult.Conflicts
		plan.result.AutoResolved += fieldResult.AutoResolved
		plan.result.Messages = append(plan.result.Messages, fieldResult.Messages...)
		if conflict != nil {
			plan.conflicts = append(plan.conflicts, conflict)
		}
		changed = changed || fieldChanged
	}
	r := plan.result
	plan.write = changed || r.Conflicts != 0 || r.AutoResolved != 0 || r.Relinked != 0
	return plan, nil
}

// recordAuthorMergeBookkeeping writes what an author merge records beside the
// author row, once that row is written. Failures are handled as before the
// split: a failed alias is logged, a failed identifier or conflict write
// fails the merge.
func (i *Importer) recordAuthorMergeBookkeeping(ctx context.Context, cfg ImportConfig, authorID int64, plan authorMergePlan, matcher *authorMatcher) error {
	if plan.aliasName != "" && !cfg.DryRun {
		i.recordAuthorVariantAlias(ctx, authorID, plan.aliasName, matcher)
	}
	if plan.identifier != "" && !cfg.DryRun {
		if err := i.authors.UpsertAuthorIdentifier(ctx, authorID, plan.identifier); err != nil {
			return err
		}
	}
	for _, conflict := range plan.conflicts {
		if err := i.conflicts.Upsert(ctx, conflict); err != nil {
			return err
		}
	}
	return nil
}

// mergeReloadFailed handles a failed re-read during a guarded merge. A row
// deleted while the upstream lookup ran is not an import failure: the merge
// has nothing left to apply to, so it is skipped. Anything else is an error.
func mergeReloadFailed(entityType string, id int64, err error) (metadataMergeResult, error) {
	if !errors.Is(err, sql.ErrNoRows) {
		return metadataMergeResult{}, err
	}
	slog.Info("abs import: upstream metadata merge skipped, the row was deleted during the import",
		"entity", entityType, "id", id)
	return metadataMergeResult{Messages: []string{
		entityType + " metadata merge skipped: it was deleted while this import was running",
	}}, nil
}

// reloadAuthor replaces author with the stored row, keeping the transport
// only provider identifiers while the identity is unchanged.
func (i *Importer) reloadAuthor(ctx context.Context, author *models.Author) error {
	current, err := i.authors.GetByID(ctx, author.ID)
	if err != nil {
		return fmt.Errorf("reload author %d: %w", author.ID, err)
	}
	if current == nil {
		return fmt.Errorf("reload author %d: %w", author.ID, sql.ErrNoRows)
	}
	if current.ForeignID == author.ForeignID {
		current.ProviderIdentifiers = author.ProviderIdentifiers
	}
	*author = *current
	return nil
}

// What a user reads when a lookup found several equally good upstream records
// for something that has no provider identity yet. Nothing failed: the item
// imported and was left with the details the source gave it.
const (
	authorAmbiguousMessage = "author not linked to a metadata provider: several authors match this name equally well, so none was picked"
	bookAmbiguousMessage   = "book not linked to a metadata provider: several works by this author share its title, so none was picked"
)

// bookWantsProviderIdentity reports whether book still carries the placeholder
// identity an import gives it, as opposed to one a metadata provider (or the
// user) set.
func bookWantsProviderIdentity(book *models.Book) bool {
	if book == nil {
		return false
	}
	foreignID := strings.ToLower(strings.TrimSpace(book.ForeignID))
	provider := strings.ToLower(strings.TrimSpace(book.MetadataProvider))
	return foreignID == "" ||
		strings.HasPrefix(foreignID, "abs:") ||
		strings.HasPrefix(foreignID, "calibre:") ||
		provider == providerAudiobookshelf ||
		provider == "calibre"
}

// authorLinkedToPrimary reports whether author already has the identity the
// configured primary metadata provider gave it. A lookup would find that same
// record again. An author on another provider still goes through it, since it
// can pick up the primary's identifier or relink.
func (i *Importer) authorLinkedToPrimary(author *models.Author) bool {
	if i.meta == nil || author == nil || models.CanReplaceAuthorIdentity(author) {
		return false
	}
	primary := i.meta.PrimaryProviderName()
	return primary != "" && models.AuthorProviderFromForeignID(author.ForeignID) == primary
}

// bookLinkedToPrimary is authorLinkedToPrimary for a book.
func (i *Importer) bookLinkedToPrimary(book *models.Book) bool {
	if i.meta == nil || book == nil || bookWantsProviderIdentity(book) {
		return false
	}
	primary := i.meta.PrimaryProviderName()
	return primary != "" && models.BookProviderFromForeignID(book.ForeignID) == primary
}

func (i *Importer) enrichBook(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem, author *models.Author, book *models.Book) (metadataMergeResult, error) {
	if i.meta == nil || book == nil {
		return metadataMergeResult{}, nil
	}
	// A book added by hand (#3840) is not a placeholder waiting for a
	// provider: the user typed it because no provider has it, or has it badly.
	// A title match from an import must not relink it to whatever the lookup
	// finds. Re-bind does that when the user wants it.
	if models.IsManualForeignID(book.ForeignID) || strings.EqualFold(strings.TrimSpace(book.MetadataProvider), models.ManualMetadataProvider) {
		slog.Debug("abs import: book was added by hand, left on its own identity", "title", item.Title, "bookId", book.ID)
		return metadataMergeResult{}, nil
	}
	// As for authors: a book already linked to the primary provider is not
	// looked up again on a re-run (#4264). cfg.Full runs the lookup anyway.
	if !cfg.Full && i.bookLinkedToPrimary(book) {
		return metadataMergeResult{}, nil
	}

	full, matchedBy, ambiguous, err := i.lookupUpstreamBook(ctx, author, item)
	if err != nil {
		// A primary provider that did not answer is reported to the operator
		// rather than buried in the log, as on the author side: relinking to
		// the fallback's record would make it the book's provider for good
		// (#2642).
		var unavailable *PrimaryProviderUnavailableError
		if errors.As(err, &unavailable) {
			slog.Warn("abs import: book left on its current identity, primary metadata provider unavailable",
				"title", item.Title, "error", err)
			return metadataMergeResult{Messages: []string{
				"book relink skipped: " + unavailable.Error() + ", so it was not relinked to a fallback provider",
			}}, nil
		}
		slog.Warn("abs import: book metadata lookup failed", "title", item.Title, "error", err)
		return metadataMergeResult{}, nil
	}
	if ambiguous {
		// As for authors: only a book still wearing the importer's placeholder
		// id is waiting for a provider identity, so only it has anything to
		// report. A book that already has one is left alone without a word.
		if !bookWantsProviderIdentity(book) {
			slog.Debug("abs import: book lookup ambiguous, book already has a provider identity",
				"title", item.Title, "foreignId", book.ForeignID)
			return metadataMergeResult{}, nil
		}
		return metadataMergeResult{Messages: []string{bookAmbiguousMessage}}, nil
	}
	if full == nil {
		return metadataMergeResult{}, nil
	}

	return i.mergeUpstreamBook(ctx, cfg, item, book, full, matchedBy)
}

// mergeUpstreamBook merges an upstream record onto book and writes it.
//
// full was fetched after book was read, so the write is guarded on book's
// updated_at: an edit saved during the lookup must not be undone by writing
// back the older row (#2926). On a lost guard the same upstream record is
// merged once more onto a fresh read, since it is already in hand. If that
// loses too the merge is dropped for this import and the next one retries it.
// The conflict rows are recorded only for a merge that was written, so they
// always describe the stored row; the ABS id a relink replaces is kept first.
// Either way book ends up holding the stored row, which the rest of the
// import works from.
func (i *Importer) mergeUpstreamBook(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem, book *models.Book, full *models.Book, matchedBy string) (metadataMergeResult, error) {
	if book == nil || full == nil {
		return metadataMergeResult{}, nil
	}
	if book.UpdatedAtRaw == "" {
		if err := i.books.ReloadHydratedBook(ctx, book); err != nil {
			return mergeReloadFailed(entityTypeBook, book.ID, err)
		}
	}
	for attempt := 1; ; attempt++ {
		merged := *book
		plan, err := i.planUpstreamBookMerge(ctx, cfg, item, &merged, full, matchedBy)
		if err != nil {
			return metadataMergeResult{}, err
		}
		if plan.write {
			// The ABS id goes into the identity table before the relink
			// overwrites foreign_id, not after: a crash between the two must
			// not leave a row that no lookup can find by its ABS key (#1691).
			// If the write then loses, the identifier still names this row's
			// current id, so it is harmless.
			i.preserveRelinkedBookIdentifier(ctx, book.ID, plan.previousForeignID)
			now := time.Now().UTC()
			merged.LastMetadataRefreshAt = &now
			written, err := i.books.UpdateIfUnchanged(ctx, &merged, book.UpdatedAtRaw)
			if err != nil {
				return metadataMergeResult{}, err
			}
			if !written {
				if err := i.books.ReloadHydratedBook(ctx, book); err != nil {
					return mergeReloadFailed(entityTypeBook, book.ID, err)
				}
				if attempt < 2 {
					continue
				}
				slog.Info("abs import: upstream metadata merge skipped, the book kept changing during the import; the next import retries it",
					"bookId", book.ID, "title", item.Title, "upstreamForeignId", full.ForeignID)
				return metadataMergeResult{Messages: []string{
					"book metadata merge skipped: the book changed while this import was running, the next import retries it",
				}}, nil
			}
			*book = merged
		}
		if err := i.recordBookMergeBookkeeping(ctx, plan); err != nil {
			return metadataMergeResult{}, err
		}
		return plan.result, nil
	}
}

// bookMergePlan is one attempt of mergeUpstreamBook: what the merge did to
// its copy of the row, and what to record once that copy is written.
type bookMergePlan struct {
	result metadataMergeResult
	// write is false when the merge changed nothing worth a write.
	write bool
	// previousForeignID is the id a relink replaces, kept as an identifier.
	previousForeignID string
	conflicts         []*models.ABSMetadataConflict
}

// planUpstreamBookMerge applies full onto book in memory. It reads the
// database but writes nothing, so a merge whose write loses the guard leaves
// no trace.
func (i *Importer) planUpstreamBookMerge(ctx context.Context, cfg ImportConfig, item NormalizedLibraryItem, book *models.Book, full *models.Book, matchedBy string) (bookMergePlan, error) {
	plan := bookMergePlan{result: metadataMergeResult{Matched: 1}}
	changed := false
	if full.ForeignID != "" && book.ForeignID != full.ForeignID {
		existing, err := i.books.GetByForeignID(ctx, full.ForeignID)
		if err != nil {
			return bookMergePlan{}, err
		}
		if existing != nil && existing.ID != book.ID {
			plan.result.Messages = append(plan.result.Messages, "book relink skipped: upstream book already exists locally")
			return plan, nil
		}
		// Keep the ABS id this row was created with before overwriting it
		// (#1691, on top of #1705's identity table). Once ForeignID becomes
		// the upstream id, the abs: key that step 2 of the match ladder looks
		// for is gone, so a provenance miss drops straight to the title path,
		// and a title path that has just been invalidated by a rename in ABS
		// mints a duplicate. Recording the old id keeps that second lookup
		// able to find the row.
		plan.previousForeignID = strings.TrimSpace(book.ForeignID)
		book.ForeignID = full.ForeignID
		if full.MetadataProvider != "" {
			book.MetadataProvider = full.MetadataProvider
		}
		plan.result.Relinked++
		changed = true
	}
	for _, field := range bookConflictFields {
		fieldResult, fieldChanged, conflict, err := i.planConflictField(ctx, cfg, item, entityTypeBook, book.ID, field,
			bookABSCandidateValue(book, item, field),
			SerializeBookConflictValue(full, field),
			func(value string) error { return ApplyBookConflictValue(book, field, value) },
			func() string { return SerializeBookConflictValue(book, field) },
		)
		if err != nil {
			return bookMergePlan{}, err
		}
		plan.result.Matched += fieldResult.Matched
		plan.result.Relinked += fieldResult.Relinked
		plan.result.Conflicts += fieldResult.Conflicts
		plan.result.AutoResolved += fieldResult.AutoResolved
		plan.result.Messages = append(plan.result.Messages, fieldResult.Messages...)
		if conflict != nil {
			plan.conflicts = append(plan.conflicts, conflict)
		}
		changed = changed || fieldChanged
	}
	if matchedBy != "" && plan.result.Relinked > 0 {
		plan.result.Messages = append(plan.result.Messages, fmt.Sprintf("book relinked by %s metadata match", matchedBy))
	}
	r := plan.result
	plan.write = changed || r.Conflicts != 0 || r.AutoResolved != 0 || r.Relinked != 0
	return plan, nil
}

// preserveRelinkedBookIdentifier keeps the id a relink is about to replace in
// the identity table. A failure is only logged, as it always was.
func (i *Importer) preserveRelinkedBookIdentifier(ctx context.Context, bookID int64, previousForeignID string) {
	if previousForeignID == "" {
		return
	}
	if err := i.books.UpsertBookIdentifier(ctx, bookID, previousForeignID); err != nil {
		slog.Warn("could not preserve the ABS book identifier across a relink",
			"bookId", bookID, "foreignId", previousForeignID, "error", err)
	}
}

// recordBookMergeBookkeeping records a merge's conflict rows once the book
// row is written. A failed conflict write fails the merge, as it always did.
func (i *Importer) recordBookMergeBookkeeping(ctx context.Context, plan bookMergePlan) error {
	for _, conflict := range plan.conflicts {
		if err := i.conflicts.Upsert(ctx, conflict); err != nil {
			return err
		}
	}
	return nil
}

func (i *Importer) lookupUpstreamBook(ctx context.Context, author *models.Author, item NormalizedLibraryItem) (*models.Book, string, bool, error) {
	if isbn := absLookupISBN(item.ISBN); isbn != "" {
		match, outcome, err := i.meta.GetBookByISBNWithOutcome(ctx, isbn)
		if err != nil {
			return nil, "", false, err
		}
		if match != nil {
			// The ISBN walk steps past a primary that timed out, so a
			// fallback's record can win here only because the primary never
			// answered. Writing its id onto the row re-links the book to that
			// provider for good, and a later lookup by the primary's key then
			// misses it, which is how the duplicates start (#2117, #2271,
			// #2332, #2642). Leaving the row on its current identity costs a
			// relink this run and nothing permanent.
			if !outcome.SafeToBind(match.ForeignID) {
				slog.Warn("abs import: refusing to relink book to a fallback provider",
					"title", item.Title, "isbn", isbn, "primary", outcome.Primary,
					"failed", outcome.FailureSummary(), "wouldHaveLinked", match.ForeignID)
				return nil, "", false, &PrimaryProviderUnavailableError{
					Primary: outcome.Primary,
					Failed:  outcome.FailureSummary(),
					Err:     outcome.FirstErr,
				}
			}
			return match, "isbn", false, nil
		}
	}
	if asin := isbnutil.NormalizeASIN(item.ASIN); asin != "" {
		match, err := i.meta.GetCanonicalBookByASIN(ctx, asin)
		if err != nil {
			return nil, "", false, err
		}
		if match != nil {
			return match, "asin", false, nil
		}
	}
	if author == nil || author.ForeignID == "" || author.MetadataProvider == providerAudiobookshelf {
		return nil, "", false, nil
	}
	// Unenriched: this only matches a title against the list. GetAuthorWorks
	// would first run the aggregator's per-work cover enrichment over every
	// coverless work, which for a prolific author (OpenLibrary's 2,000 work
	// cap) is thousands of rate-limited requests inside one ABS item (#2578).
	works, err := i.meta.GetAuthorWorksUnenriched(ctx, author.ForeignID)
	if err != nil {
		return nil, "", false, err
	}
	// Title match against the provider's works. indexer.CompareTitles rather
	// than raw key equality: the canonical key no longer truncates at ": ", so
	// an ABS "Pandora's Star: A Novel [Unabridged]" and a provider
	// "Pandora's Star" hold different keys while still being one work (#2042).
	// Exact matches shadow subtitle-divergent ones, so a near-miss can never
	// make an otherwise unambiguous lookup ambiguous.
	var match *models.Book
	var exactMatches, nearMatches []*models.Book
	for idx := range works {
		switch indexer.CompareTitles(item.Title, works[idx].Title) {
		case indexer.TitlesSame:
			work := works[idx]
			exactMatches = append(exactMatches, &work)
		case indexer.TitlesNeedCorroboration:
			work := works[idx]
			nearMatches = append(nearMatches, &work)
		}
	}
	candidates := exactMatches
	if len(candidates) == 0 {
		candidates = nearMatches
	}
	if len(candidates) > 1 {
		return nil, "", true, nil
	}
	if len(candidates) == 1 {
		match = candidates[0]
	}
	if match == nil {
		return nil, "", false, nil
	}
	full, err := i.meta.GetBook(ctx, match.ForeignID)
	if err != nil {
		return nil, "", false, err
	}
	if full != nil {
		return full, "title", false, nil
	}
	return match, "title", false, nil
}

func (i *Importer) upsertBook(ctx context.Context, cfg ImportConfig, runID int64, author *models.Author, item NormalizedLibraryItem, allowCreate bool, stats *ImportStats) (*bookUpsertResult, bool, bool, metadataMergeResult, error) {
	title := strings.TrimSpace(item.Title)
	if title == "" {
		return nil, false, false, metadataMergeResult{}, errors.New("item title is empty")
	}
	externalID := item.ItemID
	if strings.TrimSpace(item.ResolvedBookForeignID) != "" || strings.TrimSpace(item.ResolvedBookTitle) != "" {
		return i.upsertManualBook(ctx, cfg, runID, author, item)
	}
	var bookLink *models.ABSProvenance
	if i.provenance != nil {
		if link, err := i.provenance.GetByExternal(ctx, cfg.SourceID, item.LibraryID, entityTypeBook, externalID); err != nil {
			return nil, false, false, metadataMergeResult{}, err
		} else if link != nil {
			bookLink = link
			existing, err := i.books.GetByID(ctx, link.LocalID)
			if err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if existing != nil {
				if !cfg.DryRun {
					if err := i.recordBookBeforeSnapshot(ctx, runID, cfg, item, externalID, existing, itemOutcomeUpdated, nil); err != nil {
						return nil, false, false, metadataMergeResult{}, err
					}
					if err := i.applyLinkedBookFields(ctx, cfg, existing, author.ID, item, link); err != nil {
						return nil, false, false, metadataMergeResult{}, err
					}
					if err := i.upsertBookProvenance(ctx, cfg, runID, existing.ID, item); err != nil {
						return nil, false, false, metadataMergeResult{}, err
					}
				}
				_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, externalID, existing.ID, itemOutcomeUpdated, nil)
				if cfg.DryRun {
					return &bookUpsertResult{row: existing, matchedBy: "provenance"}, false, false, metadataMergeResult{}, nil
				}
				metaResult, err := i.enrichBook(ctx, cfg, item, author, existing)
				return &bookUpsertResult{row: existing, matchedBy: "provenance"}, false, false, metaResult, err
			}
		}
	}

	fid := absForeignID("book", item.LibraryID, externalID)
	// GetByAnyForeignID rather than GetByForeignID: once mergeUpstreamBook has
	// relinked a row to its upstream id, this abs: key only survives as a
	// recorded identifier (#1691, using #1705's table). Without that, the only
	// remaining fallback is the normalized title, which a rename in ABS has
	// just invalidated, which is how a retitle mints a duplicate.
	if existing, err := i.books.GetByAnyForeignID(ctx, fid); err != nil {
		return nil, false, false, metadataMergeResult{}, err
	} else if existing != nil {
		if !cfg.DryRun {
			if err := i.recordBookBeforeSnapshot(ctx, runID, cfg, item, externalID, existing, itemOutcomeUpdated, nil); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := i.applyLinkedBookFields(ctx, cfg, existing, author.ID, item, bookLink); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := i.upsertBookProvenance(ctx, cfg, runID, existing.ID, item); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
		}
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, externalID, existing.ID, itemOutcomeUpdated, nil)
		if cfg.DryRun {
			return &bookUpsertResult{row: existing, matchedBy: "foreign_id"}, false, false, metadataMergeResult{}, nil
		}
		metaResult, err := i.enrichBook(ctx, cfg, item, author, existing)
		return &bookUpsertResult{row: existing, matchedBy: "foreign_id"}, false, false, metaResult, err
	}

	// The item's files, before its title (#1691). Neither key above finds a
	// book Bindery had before this ABS item was ever imported, such as one it
	// downloaded itself, or one whose ABS item was re-created. If such a book
	// already tracks the very file this item points at, it is this item's
	// book, whatever either side calls it now. Matching only on the title
	// here used to create a second, wanted row beside the owned one whenever
	// the titles disagreed ("Chapterhouse: Dune" against "Chapter House
	// Dune"), and that row could never take the file, so it stayed wanted.
	//
	// The book keeps its own author and title. It was not made from this item,
	// so the item's spelling of either is not a correction, and the rung only
	// fires when the two authors are the same person (see findBookByItemFiles).
	if existing, bookAuthor, err := i.findBookByItemFiles(ctx, cfg, author, item); err != nil {
		return nil, false, false, metadataMergeResult{}, err
	} else if existing != nil {
		if !cfg.DryRun {
			if err := i.recordBookBeforeSnapshot(ctx, runID, cfg, item, externalID, existing, itemOutcomeLinked, nil); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := i.applyBookFieldsTo(ctx, cfg, existing, existing.AuthorID, item, true); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := i.upsertBookProvenanceKeeping(ctx, cfg, runID, existing.ID, item, true); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
		}
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, externalID, existing.ID, itemOutcomeLinked, map[string]string{"matchedBy": "file_path"})
		if cfg.DryRun {
			return &bookUpsertResult{row: existing, matchedBy: "file_path"}, false, true, metadataMergeResult{}, nil
		}
		metaResult, err := i.enrichBook(ctx, cfg, item, bookAuthor, existing)
		return &bookUpsertResult{row: existing, matchedBy: "file_path"}, false, true, metaResult, err
	}

	var planned []*plannedBook
	if cfg.DryRun {
		planned = stats.dryRunBooksFor(author)
	}
	match, ambiguous, err := i.findBookByNormalizedTitle(ctx, author.ID, item.Title, item.Series, planned...)
	if err != nil {
		return nil, false, false, metadataMergeResult{}, err
	}
	if ambiguous {
		if !allowCreate {
			return nil, false, false, metadataMergeResult{}, reviewRequiredError{Reason: reviewReasonAmbiguousBook}
		}
	} else if match != nil {
		if !cfg.DryRun {
			if err := i.recordBookBeforeSnapshot(ctx, runID, cfg, item, externalID, match, itemOutcomeLinked, nil); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := i.applyBookFieldsTo(ctx, cfg, match, author.ID, item, false); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := i.upsertBookProvenance(ctx, cfg, runID, match.ID, item); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
		}
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, externalID, match.ID, itemOutcomeLinked, nil)
		if cfg.DryRun {
			if match.ID == 0 {
				stats.linkDryRunItemToPlannedBook(author, match.ForeignID, item.ItemID)
			}
			return &bookUpsertResult{row: match, matchedBy: "author+normalized_title"}, false, true, metadataMergeResult{}, nil
		}
		metaResult, err := i.enrichBook(ctx, cfg, item, author, match)
		return &bookUpsertResult{row: match, matchedBy: "author+normalized_title"}, false, true, metaResult, err
	}
	// No local book matched for this author. As with the author path above,
	// an unmatched book is not an uncertain match and no longer parks the item
	// in the review queue for non-ASIN items (#762): the book is created and
	// enrichBook performs a confidence-gated upstream lookup. Only an
	// *ambiguous* book (handled above) still requires human review.

	if cfg.DryRun {
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, externalID, 0, itemOutcomeCreated, nil)
		plannedBook := &models.Book{
			ForeignID:        fid,
			AuthorID:         author.ID,
			Title:            title,
			SortTitle:        title,
			Description:      textutil.CleanDescription(item.Description),
			ReleaseDate:      parseABSDate(item.PublishedDate, item.PublishedYear),
			Genres:           cleanStrings(item.Genres),
			Monitored:        true,
			Status:           models.BookStatusWanted,
			AnyEditionOK:     true,
			Language:         normalizeLanguage(item.Language),
			MediaType:        deriveMediaType(item),
			Narrator:         joinNarrators(item.Narrators),
			DurationSeconds:  int(math.Round(item.DurationSeconds)),
			ASIN:             isbnutil.NormalizeASIN(item.ASIN),
			MetadataProvider: providerAudiobookshelf,
		}
		stats.rememberDryRunBook(author, plannedBook, item.ItemID, item.Series)
		return &bookUpsertResult{row: plannedBook, matchedBy: "created"}, true, false, metadataMergeResult{}, nil
	}

	book := &models.Book{
		ForeignID:   fid,
		AuthorID:    author.ID,
		OwnerUserID: author.OwnerUserID, // tenancy (#1457): inherit author's owner

		Title:            title,
		SortTitle:        title,
		Description:      textutil.CleanDescription(item.Description),
		ReleaseDate:      parseABSDate(item.PublishedDate, item.PublishedYear),
		Genres:           cleanStrings(item.Genres),
		Monitored:        true,
		Status:           models.BookStatusWanted,
		AnyEditionOK:     true,
		Language:         normalizeLanguage(item.Language),
		MediaType:        deriveMediaType(item),
		Narrator:         joinNarrators(item.Narrators),
		DurationSeconds:  int(math.Round(item.DurationSeconds)),
		ASIN:             isbnutil.NormalizeASIN(item.ASIN),
		MetadataProvider: providerAudiobookshelf,
	}
	if err := i.books.Create(ctx, book); err != nil {
		return nil, false, false, metadataMergeResult{}, err
	}
	if err := i.upsertBookProvenance(ctx, cfg, runID, book.ID, item); err != nil {
		return nil, false, false, metadataMergeResult{}, err
	}
	_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, externalID, book.ID, itemOutcomeCreated, nil)
	metaResult, err := i.enrichBook(ctx, cfg, item, author, book)
	return &bookUpsertResult{row: book, matchedBy: "created"}, true, false, metaResult, err
}

func (i *Importer) upsertManualBook(ctx context.Context, cfg ImportConfig, runID int64, author *models.Author, item NormalizedLibraryItem) (*bookUpsertResult, bool, bool, metadataMergeResult, error) {
	foreignID := strings.TrimSpace(item.ResolvedBookForeignID)
	title := strings.TrimSpace(firstNonEmpty(item.ResolvedBookTitle, item.EditedTitle, item.Title))
	if foreignID == "" || title == "" {
		return nil, false, false, metadataMergeResult{}, errors.New("resolved book requires foreignBookId and title")
	}
	if existing, err := i.books.GetByForeignID(ctx, foreignID); err != nil {
		return nil, false, false, metadataMergeResult{}, err
	} else if existing != nil {
		if !cfg.DryRun {
			if err := i.recordBookBeforeSnapshot(ctx, runID, cfg, item, item.ItemID, existing, itemOutcomeLinked, map[string]any{"matchedBy": "manual_book"}); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := skipLostWrite(i.books.UpdateKeepingLocks(ctx, existing, func(b *models.Book) {
				b.AuthorID = author.ID
				i.applyABSFormatFields(b, item)
			}), existing); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
			if err := i.upsertBookProvenance(ctx, cfg, runID, existing.ID, item); err != nil {
				return nil, false, false, metadataMergeResult{}, err
			}
		}
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, item.ItemID, existing.ID, itemOutcomeLinked, map[string]string{"matchedBy": "manual_book"})
		return &bookUpsertResult{row: existing, matchedBy: "manual_book"}, false, true, metadataMergeResult{}, nil
	}

	book := &models.Book{
		ForeignID:        foreignID,
		AuthorID:         author.ID,
		OwnerUserID:      author.OwnerUserID, // tenancy (#1457): inherit author's owner
		Title:            title,
		SortTitle:        title,
		Description:      textutil.CleanDescription(item.Description),
		ReleaseDate:      parseABSDate(item.PublishedDate, item.PublishedYear),
		Genres:           cleanStrings(item.Genres),
		Monitored:        true,
		Status:           models.BookStatusWanted,
		AnyEditionOK:     true,
		Language:         normalizeLanguage(item.Language),
		MediaType:        deriveMediaType(item),
		Narrator:         joinNarrators(item.Narrators),
		DurationSeconds:  int(math.Round(item.DurationSeconds)),
		ASIN:             isbnutil.NormalizeASIN(item.ASIN),
		MetadataProvider: "openlibrary",
	}
	if i.meta != nil && !cfg.DryRun {
		if full, err := i.meta.GetBook(ctx, foreignID); err == nil && full != nil {
			book = full
			book.ForeignID = foreignID
			book.AuthorID = author.ID
			book.OwnerUserID = author.OwnerUserID // tenancy (#1457)
			if book.Title == "" {
				book.Title = title
			}
			if book.SortTitle == "" {
				book.SortTitle = book.Title
			}
			book.Monitored = true
			book.Status = models.BookStatusWanted
			book.AnyEditionOK = true
			if book.MetadataProvider == "" {
				book.MetadataProvider = "openlibrary"
			}
			i.applyABSFormatFields(book, item)
		} else if err != nil {
			slog.Warn("abs import: manual book metadata fetch failed", "foreignID", foreignID, "error", err)
		}
	}
	if cfg.DryRun {
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, item.ItemID, 0, itemOutcomeCreated, map[string]string{"matchedBy": "manual_book"})
		return &bookUpsertResult{row: book, matchedBy: "manual_book"}, true, false, metadataMergeResult{}, nil
	}
	if err := i.books.Create(ctx, book); err != nil {
		return nil, false, false, metadataMergeResult{}, err
	}
	if err := i.upsertBookProvenance(ctx, cfg, runID, book.ID, item); err != nil {
		return nil, false, false, metadataMergeResult{}, err
	}
	_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeBook, item.ItemID, book.ID, itemOutcomeCreated, map[string]string{"matchedBy": "manual_book"})
	return &bookUpsertResult{row: book, matchedBy: "manual_book"}, true, false, metadataMergeResult{Matched: 1}, nil
}

func (i *Importer) applyABSFormatFields(book *models.Book, item NormalizedLibraryItem) {
	// observedMediaType, not deriveMediaType: this book already exists, and a
	// merge only ever widens. An item whose files we were never told about must
	// not read as an audiobook the book then permanently wants (#2169).
	if mediaType := observedMediaType(item); mediaType != "" {
		book.MediaType = mergeMediaType(book.MediaType, mediaType)
	}
	// A recording field the user set by hand is locked; ABS writes only the
	// unlocked ones.
	if narrator := joinNarrators(item.Narrators); narrator != "" && book.CanWrite(models.BookFieldNarrator) {
		book.Narrator = narrator
	}
	if item.DurationSeconds > 0 && book.CanWrite(models.BookFieldDurationSeconds) {
		book.DurationSeconds = int(math.Round(item.DurationSeconds))
	}
	if asin := isbnutil.NormalizeASIN(item.ASIN); asin != "" && book.CanWrite(models.BookFieldASIN) {
		book.ASIN = asin
	}
	if lang := normalizeLanguage(item.Language); lang != "" && book.Language == "" {
		book.Language = lang
	}
}

func (i *Importer) upsertBookProvenance(ctx context.Context, cfg ImportConfig, runID, bookID int64, item NormalizedLibraryItem) error {
	return i.upsertBookProvenanceKeeping(ctx, cfg, runID, bookID, item, false)
}

// upsertBookProvenanceKeeping records the item's link to bookID. keepIdentity
// marks a link made through a file the book already tracked (#1691); the flag
// then survives later imports through the same link.
func (i *Importer) upsertBookProvenanceKeeping(ctx context.Context, cfg ImportConfig, runID, bookID int64, item NormalizedLibraryItem, keepIdentity bool) error {
	return i.upsertProvenance(ctx, &models.ABSProvenance{
		SourceID:     cfg.SourceID,
		LibraryID:    item.LibraryID,
		EntityType:   entityTypeBook,
		ExternalID:   item.ItemID,
		LocalID:      bookID,
		ItemID:       item.ItemID,
		FileIDs:      itemFileIDs(item),
		ImportRunID:  ptrInt64(runID),
		KeepIdentity: keepIdentity,
	})
}

// applyLinkedBookFields applies the item to a book it is already linked to.
// A link made by a file match keeps the book's own author and title (#1691);
// any other link applies the item as it always did.
func (i *Importer) applyLinkedBookFields(ctx context.Context, cfg ImportConfig, book *models.Book, authorID int64, item NormalizedLibraryItem, link *models.ABSProvenance) error {
	if link != nil && link.KeepIdentity && link.LocalID == book.ID {
		return i.applyBookFieldsTo(ctx, cfg, book, book.AuthorID, item, true)
	}
	return i.applyBookFieldsTo(ctx, cfg, book, authorID, item, false)
}

// findBookByNormalizedTitle binds an incoming ABS item to an existing local
// book for the same author using the stored canonical dedup_key (#940). Both
// the Calibre importer and book-create paths persist the same key via
// indexer.CanonicalDedupKey, so this now binds across sources regardless of
// import order instead of re-normalizing raw titles in memory with a scheme
// that disagreed with Calibre's raw LOWER(title) match.
//
// Returns (match, ambiguous, err). ambiguous is true when more than one local
// row shares the key — the caller routes that to review rather than guessing.
//
// incomingSeries carries the series memberships of the item being imported.
// The canonical dedup key strips a ": subtitle" tail, so a series whose volumes
// are titled "Series: Volume" collapses every volume onto one key — importing
// volume 2 would otherwise link onto volume 1 (or hit ambiguity once several
// exist) instead of creating a distinct row. Any candidate that is a *different
// volume of one of the incoming series* (same series title, both sequence
// numbers present and unequal) is a distinct work and is dropped before the
// match/ambiguous decision, so the create path runs for it.
func (i *Importer) findBookByNormalizedTitle(ctx context.Context, authorID int64, title string, incomingSeries []NormalizedSeries, planned ...*plannedBook) (*models.Book, bool, error) {
	books, err := i.books.FindAllByAuthorAndDedupKey(ctx, authorID, title)
	if err != nil {
		return nil, false, err
	}
	if len(incomingSeries) > 0 {
		filtered := books[:0]
		for _, b := range books {
			conflict, err := i.candidateSeriesConflicts(ctx, b.ID, incomingSeries)
			if err != nil {
				return nil, false, err
			}
			if !conflict {
				filtered = append(filtered, b)
			}
		}
		books = filtered
	}
	// A dry run writes nothing, so the books an earlier item of the same run
	// would have created are not in the database. They join the candidates
	// here, tiered and filtered as stored rows are, so the preview matches
	// the way the real run will.
	if len(planned) > 0 {
		books = mergePlannedCandidates(books, planned, title, incomingSeries)
	}
	switch len(books) {
	case 0:
		return nil, false, nil
	case 1:
		match := books[0]
		return &match, false, nil
	default:
		return nil, true, nil
	}
}

// mergePlannedCandidates adds the planned (dry run only) books that describe
// the same work as title to the stored candidates, keeping the stored lookup's
// rule that an exact title match shadows a subtitle-divergent one.
func mergePlannedCandidates(stored []models.Book, planned []*plannedBook, title string, incomingSeries []NormalizedSeries) []models.Book {
	// The stored lookup refuses the plain title against a numbered title of a
	// set (indexer.VolumeSets, #4500). Planned books get the same rule, judged
	// on the titles this call can see.
	sets := indexer.NewVolumeSets()
	sets.Add(title)
	for _, b := range stored {
		sets.Add(b.Title)
	}
	for _, p := range planned {
		sets.Add(p.book.Title)
	}
	var exact, near []models.Book
	for _, b := range stored {
		switch indexer.CompareTitles(title, b.Title) {
		case indexer.TitlesSame:
			exact = append(exact, b)
		case indexer.TitlesNeedCorroboration:
			near = append(near, b)
		}
	}
	for _, p := range planned {
		if len(incomingSeries) > 0 && seriesConflictWith(p.seriesTitle, p.seriesSequence, incomingSeries) {
			continue
		}
		switch indexer.CompareTitles(title, p.book.Title) {
		case indexer.TitlesSame:
			exact = append(exact, *p.book)
		case indexer.TitlesNeedCorroboration:
			if sets.Separates(title, p.book.Title) {
				continue
			}
			near = append(near, *p.book)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return near
}

// candidateSeriesConflicts reports whether an existing local book is a different
// volume of one of the incoming item's series: its primary series title matches
// an incoming series name and both sequence numbers are present but unequal.
// Such a book shares the incoming item's subtitle-collapsed dedup key yet is a
// distinct work, so it must not be treated as a dedup match. A candidate with no
// recorded primary series, or one whose sequence or the incoming sequence is
// blank, is not a conflict (no positive evidence they differ).
func (i *Importer) candidateSeriesConflicts(ctx context.Context, bookID int64, incoming []NormalizedSeries) (bool, error) {
	if i.series == nil {
		return false, nil
	}
	candTitle, candPos, err := i.series.GetPrimarySeriesForBook(ctx, bookID)
	if err != nil {
		return false, err
	}
	return seriesConflictWith(candTitle, candPos, incoming), nil
}

// seriesConflictWith is the pure half of candidateSeriesConflicts: a candidate
// whose primary series is candTitle at candPos conflicts with an incoming
// series of the same name at a different, non-blank sequence.
func seriesConflictWith(candTitle, candPos string, incoming []NormalizedSeries) bool {
	candTitle = strings.TrimSpace(candTitle)
	candPos = strings.TrimSpace(candPos)
	if candTitle == "" || candPos == "" {
		return false
	}
	for _, s := range incoming {
		name := strings.TrimSpace(s.Name)
		seq := strings.TrimSpace(s.Sequence)
		if name == "" || seq == "" {
			continue
		}
		if strings.EqualFold(name, candTitle) && !sequencesEqual(seq, candPos) {
			return true
		}
	}
	return false
}

// sequencesEqual compares two series sequence strings. Numerically equal values
// are equal ("1" == "1.0" == "01"); otherwise it falls back to a trimmed,
// case-insensitive string compare so non-numeric sequences ("1a") still match.
func sequencesEqual(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if fa, errA := strconv.ParseFloat(a, 64); errA == nil {
		if fb, errB := strconv.ParseFloat(b, 64); errB == nil {
			return fa == fb
		}
	}
	return strings.EqualFold(a, b)
}

func (i *Importer) applyBookFields(ctx context.Context, book *models.Book, authorID int64, item NormalizedLibraryItem) error {
	return i.applyBookFieldsTo(ctx, ImportConfig{}, book, authorID, item, false)
}

// applyBookFieldsTo applies item to book. keepTitle is set for a book matched
// by its files rather than by this item (#1691): the author and title stay as
// they are, and everything else follows the same rules.
func (i *Importer) applyBookFieldsTo(ctx context.Context, cfg ImportConfig, book *models.Book, authorID int64, item NormalizedLibraryItem, keepTitle bool) error {
	fillOnly, err := i.bookFieldsToFillOnly(ctx, cfg, book)
	if err != nil {
		return err
	}
	return skipLostWrite(i.books.UpdateKeepingLocks(ctx, book, func(b *models.Book) {
		i.mergeBookFieldsFilling(b, authorID, item, keepTitle, fillOnly)
	}), book)
}

// providerMergedBookFields are the book fields the source writes here and the
// upstream merge in enrichBook used to put back from the provider.
var providerMergedBookFields = []string{"description", "release_date", "language"}

// bookFieldsToFillOnly returns the fields the source may only fill when they
// are empty, because enrichBook will skip the lookup for this book (#4264).
// Without it the source's description, date and language would stay
// over the provider's for good, since no merge follows to put them back. A
// field whose stored conflict prefers the source is left out, so the source
// still wins there, as the merge would have let it.
func (i *Importer) bookFieldsToFillOnly(ctx context.Context, cfg ImportConfig, book *models.Book) (map[string]bool, error) {
	if cfg.Full || !i.bookLinkedToPrimary(book) || book.ID == 0 {
		return nil, nil
	}
	fillOnly := make(map[string]bool, len(providerMergedBookFields))
	for _, field := range providerMergedBookFields {
		if i.conflicts != nil {
			conflict, err := i.conflicts.GetByEntityField(ctx, entityTypeBook, book.ID, field)
			if err != nil {
				return nil, err
			}
			if conflict != nil && conflict.PreferredSource == MetadataSourceABS {
				continue
			}
		}
		fillOnly[field] = true
	}
	return fillOnly, nil
}

// skipLostWrite turns a lost guarded write into a skip for the item: the
// import carries on and the next run retries the book. Any other error is
// returned as is.
func skipLostWrite(err error, book *models.Book) error {
	if errors.Is(err, db.ErrBookKeptChanging) {
		slog.Info("abs import: book write skipped, the book kept changing during the import; the next import retries it", "bookId", book.ID, "title", book.Title)
		return nil
	}
	return err
}

// mergeBookFields applies an item's fields to book in memory, honoring the
// locks book carries. The caller writes the result.
func (i *Importer) mergeBookFields(book *models.Book, authorID int64, item NormalizedLibraryItem, keepTitle bool) {
	i.mergeBookFieldsFilling(book, authorID, item, keepTitle, nil)
}

// mergeBookFieldsFilling is mergeBookFields where a field named in fillOnly is
// written only while the book has no value for it (see bookFieldsToFillOnly).
func (i *Importer) mergeBookFieldsFilling(book *models.Book, authorID int64, item NormalizedLibraryItem, keepTitle bool, fillOnly map[string]bool) {
	book.AuthorID = authorID
	// Locked fields (#1237): a manual edit survives ABS re-imports.
	if !keepTitle && !book.IsFieldLocked(models.BookFieldTitle) {
		book.Title = strings.TrimSpace(item.Title)
		book.SortTitle = book.Title
	}
	if desc := textutil.CleanDescription(item.Description); desc != "" && !book.IsFieldLocked(models.BookFieldDescription) &&
		(!fillOnly["description"] || strings.TrimSpace(book.Description) == "") {
		book.Description = desc
	}
	if rd := parseABSDate(item.PublishedDate, item.PublishedYear); rd != nil && !book.IsFieldLocked(models.BookFieldReleaseDate) &&
		(!fillOnly["release_date"] || book.ReleaseDate == nil) {
		book.ReleaseDate = rd
	}
	if genres := cleanStrings(item.Genres); len(genres) > 0 && !book.IsFieldLocked(models.BookFieldGenres) {
		book.Genres = genres
	}
	if lang := normalizeLanguage(item.Language); lang != "" && !book.IsFieldLocked(models.BookFieldLanguage) &&
		(!fillOnly["language"] || strings.TrimSpace(book.Language) == "") {
		book.Language = lang
	}
	// A recording field the user set by hand is locked; ABS writes only the
	// unlocked ones.
	if narrator := joinNarrators(item.Narrators); narrator != "" && book.CanWrite(models.BookFieldNarrator) {
		book.Narrator = narrator
	}
	if item.DurationSeconds > 0 && book.CanWrite(models.BookFieldDurationSeconds) {
		book.DurationSeconds = int(math.Round(item.DurationSeconds))
	}
	if asin := isbnutil.NormalizeASIN(item.ASIN); asin != "" && book.CanWrite(models.BookFieldASIN) {
		book.ASIN = asin
	}
	// observedMediaType, not deriveMediaType — see applyABSFormatFields (#2169).
	book.MediaType = mergeMediaType(book.MediaType, observedMediaType(item))
	// Monitored is deliberately not touched (#2632): this is the update path
	// for a book the user already has, and re-monitoring it undid deliberate
	// unmonitoring across a whole library in one run. Only the create paths
	// stamp Monitored, same decision as the list syncer in #2221.
	if book.Status == "" {
		book.Status = models.BookStatusWanted
	}
	if book.MetadataProvider == "" {
		book.MetadataProvider = providerAudiobookshelf
	}
}

func (i *Importer) upsertSeries(ctx context.Context, cfg ImportConfig, runID, bookID int64, itemID string, ref NormalizedSeries, stats *ImportStats) (seriesUpsertResult, error) {
	title := strings.TrimSpace(ref.Name)
	if title == "" {
		return seriesUpsertResult{}, nil
	}
	externalID := seriesExternalID(ref)
	var existing *models.Series
	var identityLink *models.ABSProvenance
	if i.provenance != nil {
		if link, err := i.provenance.GetByExternal(ctx, cfg.SourceID, cfg.LibraryID, entityTypeSeries, externalID); err != nil {
			return seriesUpsertResult{}, err
		} else if link != nil {
			identityLink = link
			existing, err = i.series.GetByID(ctx, link.LocalID)
			if err != nil {
				return seriesUpsertResult{}, err
			}
		}
	}
	matchedBy := ""
	if existing == nil {
		match, ambiguous, err := i.findSeriesByTitle(ctx, title, bookID)
		if err != nil {
			return seriesUpsertResult{}, err
		}
		if ambiguous {
			return seriesUpsertResult{}, fmt.Errorf("%w for %q", errAmbiguousSeriesMatch, title)
		}
		if match != nil {
			existing = match
			matchedBy = "normalized_title"
		}
	}
	created := false
	if existing == nil {
		if cfg.DryRun && stats != nil && stats.dryRunSeriesAlreadyPlanned(externalID, title) {
			countKey := seriesMembershipCountKey(0, title, externalID, bookID, stats.membershipItemID(bookID, itemID))
			membershipCreated := !stats.dryRunSeriesMembershipAlreadyPlanned(countKey)
			membershipExternalID := seriesMembershipExternalID(externalID, bookID, itemID)
			if membershipCreated {
				metadata := map[string]any{
					"bookId":   bookID,
					"sequence": strings.TrimSpace(ref.Sequence),
				}
				_ = i.recordRunEntity(ctx, runID, cfg, cfg.LibraryID, itemID, entityTypeSeries, membershipExternalID, 0, itemOutcomeLinked, metadata)
				stats.rememberDryRunSeriesMembership(countKey)
			}
			return seriesUpsertResult{
				IdentityExternalID:   externalID,
				MembershipExternalID: membershipExternalID,
				CountKey:             countKey,
				MembershipCreated:    membershipCreated,
				Linked:               true,
				MatchedBy:            "planned",
			}, nil
		}
		existing = &models.Series{
			ForeignID:   absForeignID("series", cfg.LibraryID, externalID),
			Title:       title,
			Description: "",
		}
		if !cfg.DryRun {
			if err := i.series.CreateOrGet(ctx, existing); err != nil {
				return seriesUpsertResult{}, err
			}
		}
		created = true
		matchedBy = "created"
	}
	localID := existing.ID
	if cfg.DryRun && created {
		localID = 0
	}
	countKey := seriesMembershipCountKey(localID, title, externalID, bookID, stats.membershipItemID(bookID, itemID))
	membershipExternalID := seriesMembershipExternalID(externalID, bookID, itemID)
	metadata := map[string]any{
		"bookId":   bookID,
		"sequence": strings.TrimSpace(ref.Sequence),
	}
	membershipCreated := false
	if cfg.DryRun {
		if stats == nil || !stats.dryRunSeriesMembershipAlreadyPlanned(countKey) {
			membershipCreated = true
			outcome := itemOutcomeLinked
			if created {
				outcome = itemOutcomeCreated
			}
			_ = i.recordRunEntity(ctx, runID, cfg, cfg.LibraryID, itemID, entityTypeSeries, membershipExternalID, localID, outcome, metadata)
			if stats != nil {
				stats.rememberDryRunSeriesMembership(countKey)
			}
		}
		if created && stats != nil {
			stats.rememberDryRunSeries(externalID, title)
		}
		return seriesUpsertResult{
			SeriesID:             localID,
			IdentityExternalID:   externalID,
			MembershipExternalID: membershipExternalID,
			CountKey:             countKey,
			CreatedSeries:        created,
			MembershipCreated:    membershipCreated,
			Linked:               true,
			MatchedBy:            matchedBy,
		}, nil
	}
	identityChanged := identityLink == nil || identityLink.LocalID != existing.ID
	if identityChanged {
		if err := i.upsertProvenance(ctx, &models.ABSProvenance{
			SourceID:    cfg.SourceID,
			LibraryID:   cfg.LibraryID,
			EntityType:  entityTypeSeries,
			ExternalID:  externalID,
			LocalID:     existing.ID,
			ItemID:      "",
			ImportRunID: ptrInt64(runID),
		}); err != nil {
			return seriesUpsertResult{}, err
		}
		outcome := itemOutcomeLinked
		if created {
			outcome = itemOutcomeCreated
		}
		_ = i.recordRunEntity(ctx, runID, cfg, cfg.LibraryID, "", entityTypeSeries, externalID, existing.ID, outcome, map[string]any{
			"matchedBy": matchedBy,
			"identity":  true,
		})
	}
	membershipCreated, err := i.series.LinkBookPreservingPrimary(ctx, existing.ID, bookID, strings.TrimSpace(ref.Sequence))
	if err != nil {
		return seriesUpsertResult{}, err
	}
	if membershipCreated {
		if err := i.upsertProvenance(ctx, &models.ABSProvenance{
			SourceID:    cfg.SourceID,
			LibraryID:   cfg.LibraryID,
			EntityType:  entityTypeSeries,
			ExternalID:  membershipExternalID,
			LocalID:     existing.ID,
			ItemID:      itemID,
			ImportRunID: ptrInt64(runID),
		}); err != nil {
			return seriesUpsertResult{}, err
		}
		outcome := itemOutcomeLinked
		if created {
			outcome = itemOutcomeCreated
		}
		_ = i.recordRunEntity(ctx, runID, cfg, cfg.LibraryID, itemID, entityTypeSeries, membershipExternalID, existing.ID, outcome, metadata)
	}
	return seriesUpsertResult{
		SeriesID:             existing.ID,
		IdentityExternalID:   externalID,
		MembershipExternalID: membershipExternalID,
		CountKey:             countKey,
		CreatedSeries:        created,
		MembershipCreated:    membershipCreated,
		Linked:               true,
		MatchedBy:            matchedBy,
	}, nil
}

func seriesMembershipExternalID(seriesExternalID string, bookID int64, itemID string) string {
	seriesExternalID = strings.TrimSpace(seriesExternalID)
	if bookID <= 0 {
		itemID = strings.TrimSpace(itemID)
		if itemID == "" {
			return seriesExternalID + ":book:planned"
		}
		return seriesExternalID + ":item:" + itemID
	}
	return fmt.Sprintf("%s:book:%d", seriesExternalID, bookID)
}

func seriesMembershipCountKey(seriesID int64, title, externalID string, bookID int64, itemID string) string {
	bookKey := strings.TrimSpace(itemID)
	if bookID > 0 {
		bookKey = fmt.Sprintf("book:%d", bookID)
	} else if bookKey != "" {
		bookKey = "item:" + bookKey
	} else {
		bookKey = "book:planned"
	}
	if seriesID > 0 {
		return fmt.Sprintf("series:%d:%s", seriesID, bookKey)
	}
	if titleKey := normalizeSeriesName(title); titleKey != "" {
		return "title:" + titleKey + ":" + bookKey
	}
	return "external:" + strings.TrimSpace(externalID) + ":" + bookKey
}

func (s *ImportStats) dryRunSeriesAlreadyPlanned(externalID, title string) bool {
	if s == nil {
		return false
	}
	if _, ok := s.dryRunSeriesExternalIDs[strings.TrimSpace(externalID)]; ok {
		return true
	}
	if _, ok := s.dryRunSeriesTitles[normalizeTitle(title)]; ok {
		return true
	}
	return false
}

func (s *ImportStats) rememberDryRunSeries(externalID, title string) {
	if s.dryRunSeriesExternalIDs == nil {
		s.dryRunSeriesExternalIDs = make(map[string]struct{})
	}
	if s.dryRunSeriesTitles == nil {
		s.dryRunSeriesTitles = make(map[string]struct{})
	}
	s.dryRunSeriesExternalIDs[strings.TrimSpace(externalID)] = struct{}{}
	s.dryRunSeriesTitles[normalizeTitle(title)] = struct{}{}
}

func (s *ImportStats) dryRunSeriesMembershipAlreadyPlanned(key string) bool {
	if s == nil {
		return false
	}
	_, ok := s.dryRunSeriesMemberships[strings.TrimSpace(key)]
	return ok
}

func (s *ImportStats) rememberDryRunSeriesMembership(key string) {
	if s.dryRunSeriesMemberships == nil {
		s.dryRunSeriesMemberships = make(map[string]struct{})
	}
	s.dryRunSeriesMemberships[strings.TrimSpace(key)] = struct{}{}
}

// errAmbiguousSeriesMatch is returned when more than one local series has the
// title being linked and nothing picks between them (#2173).
var errAmbiguousSeriesMatch = errors.New("ambiguous existing series match")

// findSeriesByTitle returns the one local series whose normalized title is
// title. When several share it, which happens on installs where the Calibre
// and ABS imports each created a row for the same series, the one bookID
// already belongs to wins (#2173). Anything else stays ambiguous: guessing
// would put the book in a series the user may be about to merge or delete.
func (i *Importer) findSeriesByTitle(ctx context.Context, title string, bookID int64) (*models.Series, bool, error) {
	all, err := i.series.List(ctx)
	if err != nil {
		return nil, false, err
	}
	key := seriesmatch.LookupKey(title)
	var matches []models.Series
	for idx := range all {
		if seriesmatch.LookupKey(all[idx].Title) == key {
			matches = append(matches, all[idx])
		}
	}
	switch {
	case len(matches) == 0:
		return nil, false, nil
	case len(matches) == 1:
		return &matches[0], false, nil
	case bookID == 0:
		return nil, true, nil
	}
	memberOf, err := i.series.GetSeriesIDsForBook(ctx, bookID)
	if err != nil {
		return nil, false, err
	}
	var held *models.Series
	for idx := range matches {
		if !slices.Contains(memberOf, matches[idx].ID) {
			continue
		}
		if held != nil {
			return nil, true, nil
		}
		held = &matches[idx]
	}
	if held == nil {
		return nil, true, nil
	}
	return held, false, nil
}

func (i *Importer) upsertEditions(ctx context.Context, cfg ImportConfig, runID, bookID int64, item NormalizedLibraryItem) (int, error) {
	added := 0
	for _, format := range deriveEditionFormats(item) {
		externalID := fmt.Sprintf("%s:%s", item.ItemID, format)
		prior, err := i.editions.GetByForeignID(ctx, absForeignID("edition", item.LibraryID, externalID))
		if err != nil {
			return added, err
		}
		edition := &models.Edition{
			ForeignID:   absForeignID("edition", item.LibraryID, externalID),
			BookID:      bookID,
			Title:       item.Title,
			ISBN13:      isbn13Ptr(item.ISBN),
			ISBN10:      isbn10Ptr(item.ISBN),
			ASIN:        ptrString(isbnutil.NormalizeASIN(item.ASIN)),
			Publisher:   strings.TrimSpace(item.Publisher),
			PublishDate: parseABSDate(item.PublishedDate, item.PublishedYear),
			Format:      strings.ToUpper(format),
			Language:    normalizeLanguage(item.Language),
			IsEbook:     format == models.MediaTypeEbook,
			EditionInfo: "Imported from Audiobookshelf",
			Monitored:   true,
		}
		if format == models.MediaTypeAudiobook {
			// The recording's narrators and edition type (#1358). Narrators
			// arrive as a list already. The type is read from a delimited
			// marker in the title or subtitle ("[Unabridged]"); with
			// no known book title a bare word is never read, so a book called
			// "The Abridged History of Rome" stays unknown.
			edition.Narrators = cleanStrings(item.Narrators)
			edition.EditionType = indexer.ParseNarration(item.Title+" "+item.Subtitle, nil, nil).EditionType
		}
		if !cfg.DryRun {
			if err := i.editions.Upsert(ctx, edition); err != nil {
				return added, err
			}
		}
		if prior == nil {
			added++
		}
		if !cfg.DryRun {
			if err := i.upsertProvenance(ctx, &models.ABSProvenance{
				SourceID:    cfg.SourceID,
				LibraryID:   item.LibraryID,
				EntityType:  entityTypeEdition,
				ExternalID:  externalID,
				LocalID:     edition.ID,
				ItemID:      item.ItemID,
				Format:      format,
				FileIDs:     itemFileIDs(item),
				ImportRunID: ptrInt64(runID),
			}); err != nil {
				return added, err
			}
		}
		outcome := itemOutcomeUpdated
		if prior == nil {
			outcome = itemOutcomeCreated
		}
		localID := edition.ID
		if cfg.DryRun && prior == nil {
			localID = 0
		}
		_ = i.recordRunEntity(ctx, runID, cfg, item.LibraryID, item.ItemID, entityTypeEdition, externalID, localID, outcome, map[string]any{"format": format, "bookId": bookID})
	}
	return added, nil
}

func (i *Importer) upsertProvenance(ctx context.Context, p *models.ABSProvenance) error {
	if i.provenance == nil {
		return nil
	}
	return i.provenance.Upsert(ctx, p)
}

func (i *Importer) deleteProvenanceByLocal(ctx context.Context, entityType string, localID int64) (int, error) {
	if i.provenance == nil || localID == 0 {
		return 0, nil
	}
	count, err := i.provenance.DeleteByLocal(ctx, entityType, localID)
	return int(count), err
}

// replaceAuthorIdentityAttempts bounds the re-reads when the author keeps
// changing under the import; each attempt is one read and one guarded write.
const replaceAuthorIdentityAttempts = 3

// replaceAuthorIdentity points the author with a replaceable synthetic id at
// foreignID. It re-reads the row rather than writing the author matcher's
// copy, which is as old as the import, and writes with UpdateIfUnchanged, so
// a bio, photo or other edit saved while the import runs is kept (#3407).
// When the row moves between the read and the write it reads again.
func (i *Importer) replaceAuthorIdentity(ctx context.Context, authorID int64, foreignID string) (*models.Author, error) {
	for range replaceAuthorIdentityAttempts {
		current, err := i.authors.GetByID(ctx, authorID)
		if err != nil {
			return nil, err
		}
		if current == nil {
			return nil, fmt.Errorf("author %d was deleted during the import", authorID)
		}
		if !models.CanReplaceAuthorIdentity(current) {
			return current, nil
		}
		current.ForeignID = foreignID
		current.MetadataProvider = models.AuthorProviderFromForeignID(foreignID)
		written, err := i.authors.UpdateIfUnchanged(ctx, current, current.UpdatedAtRaw)
		if err != nil {
			return nil, err
		}
		if written {
			return current, nil
		}
	}
	return nil, fmt.Errorf("author %d kept changing during the import", authorID)
}
