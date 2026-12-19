package abs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/vavallee/bindery/internal/importrollback"
	"github.com/vavallee/bindery/internal/models"
)

// Errors a rollback or its preview returns for a request that cannot be
// carried out, as opposed to a storage fault. The API maps these to 404 and
// 503 and answers anything else with a generic 500.
var (
	// ErrRunNotFound is returned when the run id names no import run.
	ErrRunNotFound = errors.New("abs import run not found")
	// ErrRollbackUnavailable is returned when the importer was built without
	// the repositories a rollback needs.
	ErrRollbackUnavailable = errors.New("abs rollback is unavailable")
)

type RollbackStats struct {
	ActionsPlanned     int `json:"actionsPlanned"`
	EntitiesDeleted    int `json:"entitiesDeleted"`
	ProvenanceUnlinked int `json:"provenanceUnlinked"`
	// FilesRetained counts files Bindery placed for a run created book after
	// the run finished. Each keeps its book, so the file is not orphaned.
	FilesRetained int `json:"filesRetained"`
	Skipped       int `json:"skipped"`
	Failed        int `json:"failed"`
}

type RollbackAction struct {
	EntityType  string `json:"entityType"`
	ExternalID  string `json:"externalId"`
	LocalID     int64  `json:"localId"`
	DisplayName string `json:"displayName,omitempty"`
	Outcome     string `json:"outcome"`
	Action      string `json:"action"`
	Reason      string `json:"reason,omitempty"`
}

type RollbackResult struct {
	RunID   int64            `json:"runId"`
	Preview bool             `json:"preview"`
	DryRun  bool             `json:"dryRun"`
	Status  string           `json:"status"`
	Stats   RollbackStats    `json:"stats"`
	Actions []RollbackAction `json:"actions"`
	// FilesOnDiskWarning is set when a book the run created was kept because
	// it holds files Bindery imported after the run.
	FilesOnDiskWarning string    `json:"filesOnDiskWarning,omitempty"`
	Finished           time.Time `json:"finishedAt"`
}

func (i *Importer) RecentRuns(ctx context.Context, limit int) ([]models.ABSImportRun, error) {
	return i.RunsPage(ctx, limit, 0)
}

// RunsPage lists recorded runs newest first, skipping offset of them. Each
// row is one library of an import, so a large multi library import needs
// more than one page (#2173).
func (i *Importer) RunsPage(ctx context.Context, limit, offset int) ([]models.ABSImportRun, error) {
	if i.runs == nil {
		return nil, nil
	}
	if i.runSourceID != "" {
		return i.runs.ListPageBySource(ctx, i.runSourceID, limit, offset)
	}
	return i.runs.ListPage(ctx, limit, offset)
}

func HydrateRun(run models.ABSImportRun) PersistedImportRun {
	out := PersistedImportRun{
		ID:          run.ID,
		SourceID:    run.SourceID,
		SourceLabel: run.SourceLabel,
		BaseURL:     run.BaseURL,
		LibraryID:   run.LibraryID,
		Status:      run.Status,
		DryRun:      run.DryRun,
		StartedAt:   run.StartedAt,
		FinishedAt:  run.FinishedAt,
		Source: ImportSourceSnapshot{
			SourceID:  run.SourceID,
			Label:     run.SourceLabel,
			BaseURL:   run.BaseURL,
			LibraryID: run.LibraryID,
			DryRun:    run.DryRun,
		},
		Summary: ImportSummary{DryRun: run.DryRun},
	}
	if strings.TrimSpace(run.SourceConfigJSON) != "" {
		_ = json.Unmarshal([]byte(run.SourceConfigJSON), &out.Source)
	}
	if strings.TrimSpace(run.CheckpointJSON) != "" && strings.TrimSpace(run.CheckpointJSON) != "{}" {
		var checkpoint ImportCheckpoint
		if err := json.Unmarshal([]byte(run.CheckpointJSON), &checkpoint); err == nil {
			out.Checkpoint = &checkpoint
		}
	}
	if strings.TrimSpace(run.SummaryJSON) != "" {
		_ = json.Unmarshal([]byte(run.SummaryJSON), &out.Summary)
	}
	return out
}

func (i *Importer) GetRun(ctx context.Context, runID int64) (*models.ABSImportRun, error) {
	if i.runs == nil {
		return nil, nil
	}
	return i.runs.GetByID(ctx, runID)
}

func (i *Importer) RollbackPreview(ctx context.Context, runID int64) (*RollbackResult, error) {
	return i.rollback(ctx, runID, true)
}

func (i *Importer) Rollback(ctx context.Context, runID int64) (*RollbackResult, error) {
	return i.rollback(ctx, runID, false)
}

func (i *Importer) rollback(ctx context.Context, runID int64, preview bool) (*RollbackResult, error) {
	if i.runs == nil || i.runEntities == nil {
		return nil, ErrRollbackUnavailable
	}
	// Nil-repo guards: every case below relies on at least one of these, and a
	// silent nil-deref would turn "safe rollback" into a crash that leaves the
	// run in an inconsistent half-rolled state.
	if i.provenance == nil || i.books == nil || i.authors == nil || i.series == nil || i.editions == nil {
		return nil, fmt.Errorf("%w: one or more repositories are not configured", ErrRollbackUnavailable)
	}
	run, err := i.runs.GetByID(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, fmt.Errorf("%w: %d", ErrRunNotFound, runID)
	}
	result := &RollbackResult{
		RunID:   runID,
		Preview: preview,
		DryRun:  run.DryRun,
		Status:  run.Status,
		// Never nil: the UI reads actions.length, and a nil slice
		// marshals as null for a run with nothing to undo.
		Actions:  []RollbackAction{},
		Finished: time.Now().UTC(),
	}
	if run.DryRun {
		return result, nil
	}
	entities, err := i.runEntities.ListByRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(entities, func(a, b int) bool {
		return rollbackEntityRank(entities[a]) < rollbackEntityRank(entities[b])
	})
	type set map[int64]struct{}
	deletedBooks := make(set)
	// retainedFiles maps a kept book to its files imported after the run; the
	// author pass sees the same book again, so it is a map and not a counter.
	retainedFiles := make(map[int64]int)
	createdBookEntities := make(map[int64]models.ABSImportRunEntity)
	runCreatedSeries := make(set)
	seriesIdentityEntities := make(set)
	runSeriesMemberships := make(map[int64]set)
	seriesDeleteMembershipEntityID := make(map[int64]int64)
	for _, entity := range entities {
		if entity.EntityType == entityTypeBook && entity.Outcome == itemOutcomeCreated && entity.LocalID != 0 {
			createdBookEntities[entity.LocalID] = entity
		}
		if entity.EntityType != entityTypeSeries || entity.LocalID == 0 {
			continue
		}
		metadata := runEntityMetadataData(entity.MetadataJSON)
		bookID := metadataBookID(metadata)
		if entity.Outcome == itemOutcomeCreated {
			runCreatedSeries[entity.LocalID] = struct{}{}
		}
		if bookID > 0 {
			if runSeriesMemberships[entity.LocalID] == nil {
				runSeriesMemberships[entity.LocalID] = make(set)
			}
			runSeriesMemberships[entity.LocalID][bookID] = struct{}{}
			if entity.Outcome == itemOutcomeCreated && entity.ID > seriesDeleteMembershipEntityID[entity.LocalID] {
				seriesDeleteMembershipEntityID[entity.LocalID] = entity.ID
			}
		} else {
			seriesIdentityEntities[entity.LocalID] = struct{}{}
		}
	}
	for _, entity := range entities {
		if entity.Outcome == itemOutcomeFailed {
			// A failed item wrote nothing (#4077): the row only exists so
			// the run lists what failed. There is nothing to roll back,
			// and listing it as "already rolled back" would be noise.
			continue
		}
		current, err := i.provenance.GetByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID)
		if err != nil {
			result.Stats.Failed++
			result.Actions = append(result.Actions, RollbackAction{
				EntityType:  entity.EntityType,
				ExternalID:  entity.ExternalID,
				LocalID:     entity.LocalID,
				DisplayName: i.rollbackActionDisplayName(ctx, entity),
				Outcome:     entity.Outcome,
				Action:      "inspect",
				Reason:      err.Error(),
			})
			continue
		}
		// NOTE: Intentionally no blanket "current owner must equal runID" gate
		// here. A shared-entity restore (book/author snapshot) is safe to run
		// field-by-field even if the provenance now points to another run —
		// restoreFromSnapshot only reverts fields where current == after, so
		// post-import edits or later re-imports stay intact. Destructive cases
		// (delete_book, delete_edition, delete_author, unlink_provenance) still
		// check ownership per-case below.
		if current == nil {
			result.Stats.Skipped++
			result.Actions = append(result.Actions, RollbackAction{
				EntityType:  entity.EntityType,
				ExternalID:  entity.ExternalID,
				LocalID:     entity.LocalID,
				DisplayName: i.rollbackActionDisplayName(ctx, entity),
				Outcome:     entity.Outcome,
				Action:      "skip",
				Reason:      "already rolled back",
			})
			continue
		}
		currentMatchesEntity := current.LocalID == entity.LocalID
		ownedByRun := currentMatchesEntity && current.ImportRunID != nil && *current.ImportRunID == runID
		if !currentMatchesEntity {
			result.Stats.Skipped++
			result.Actions = append(result.Actions, RollbackAction{
				EntityType:  entity.EntityType,
				ExternalID:  entity.ExternalID,
				LocalID:     entity.LocalID,
				DisplayName: i.rollbackActionDisplayName(ctx, entity),
				Outcome:     entity.Outcome,
				Action:      "skip",
				Reason:      "provenance now points to a different local entity",
			})
			continue
		}

		action := RollbackAction{
			EntityType:  entity.EntityType,
			ExternalID:  entity.ExternalID,
			LocalID:     entity.LocalID,
			DisplayName: i.rollbackActionDisplayName(ctx, entity),
			Outcome:     entity.Outcome,
		}
		metadata := runEntityMetadataData(entity.MetadataJSON)
		bookBefore, bookAfter, hasBookSnapshot := bookRollbackSnapshotFromMetadata(entity.MetadataJSON)
		authorBefore, authorAfter, hasAuthorSnapshot := authorRollbackSnapshotFromMetadata(entity.MetadataJSON)
		switch {
		case entity.EntityType == entityTypeBook && entity.Outcome == itemOutcomeCreated:
			if !ownedByRun {
				action.Action = "skip"
				action.Reason = "run is no longer the current provenance owner for this book"
				result.Stats.Skipped++
				result.Actions = append(result.Actions, action)
				continue
			}
			retainLocal, err := i.hasProvenanceOutsideRun(ctx, entity.EntityType, entity.LocalID, runID)
			if err != nil {
				action.Action = "skip"
				action.Reason = err.Error()
				result.Stats.Failed++
				result.Actions = append(result.Actions, action)
				continue
			}
			retainReason := "local book retained because another ABS import link references it"
			if !retainLocal {
				// A file Bindery imported after the run is not the run's to
				// undo. Deleting the book would cascade its book_files row
				// away and leave that file on disk tracked by nothing.
				later, err := i.filesAddedAfterRun(ctx, entity.LocalID, run)
				if err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				if later > 0 {
					retainLocal = true
					retainReason = fmt.Sprintf("local book retained because it holds %d file(s) Bindery imported after this run; the book and its files are kept", later)
					retainedFiles[entity.LocalID] = later
					result.FilesOnDiskWarning = "One or more books created by this run were kept because Bindery imported files for them after the run. Remove those books from the library if you want them gone."
				}
			}
			if retainLocal {
				action.Action = "unlink_provenance"
				action.Reason = retainReason
				result.Stats.ActionsPlanned++
				if !preview {
					if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					result.Stats.ProvenanceUnlinked++
				}
				result.Actions = append(result.Actions, action)
				continue
			}
			action.Action = "delete_book"
			result.Stats.ActionsPlanned++
			if !preview {
				if err := i.books.Delete(ctx, entity.LocalID); err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				unlinked, err := i.deleteProvenanceByLocal(ctx, entity.EntityType, entity.LocalID)
				if err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				deletedBooks[entity.LocalID] = struct{}{}
				result.Stats.EntitiesDeleted++
				result.Stats.ProvenanceUnlinked += unlinked
			}
		case entity.EntityType == entityTypeBook && hasBookSnapshot:
			// Snapshot restore is safe to attempt regardless of provenance
			// ownership: restoreBookFromSnapshot only reverts fields where the
			// current value still equals the post-import ("after") snapshot,
			// so post-import user edits stay intact and a shared canonical book
			// owned by another run isn't harmed.
			action.Action = "restore_book"
			result.Stats.ActionsPlanned++
			if !preview {
				book, err := i.books.GetByID(ctx, entity.LocalID)
				if err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				if book == nil {
					action.Action = "skip"
					action.Reason = "book no longer exists"
					result.Stats.Skipped++
					result.Actions = append(result.Actions, action)
					continue
				}
				if restoreBookFromSnapshot(book, bookBefore, bookAfter) {
					if err := i.books.UpdateKeepingLocks(ctx, book, func(b *models.Book) {
						restoreBookFromSnapshot(b, bookBefore, bookAfter)
					}); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
				}
				if ownedByRun {
					if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					result.Stats.ProvenanceUnlinked++
				}
			}
		case entity.EntityType == entityTypeAuthor && entity.Outcome == itemOutcomeCreated:
			if !ownedByRun {
				action.Action = "skip"
				action.Reason = "run is no longer the current provenance owner for this author"
				result.Stats.Skipped++
				result.Actions = append(result.Actions, action)
				continue
			}
			books, err := i.books.ListByAuthorIncludingExcluded(ctx, entity.LocalID)
			if err != nil {
				action.Action = "skip"
				action.Reason = err.Error()
				result.Stats.Failed++
				result.Actions = append(result.Actions, action)
				continue
			}
			remaining := 0
			blocked := false
			for _, book := range books {
				if _, ok := deletedBooks[book.ID]; ok {
					continue
				}
				if bookEntity, ok := createdBookEntities[book.ID]; ok {
					bookCurrent, err := i.provenance.GetByExternal(ctx, bookEntity.SourceID, bookEntity.LibraryID, bookEntity.EntityType, bookEntity.ExternalID)
					if err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						blocked = true
						break
					}
					if bookCurrent != nil && bookCurrent.ImportRunID != nil && *bookCurrent.ImportRunID == runID {
						if later, ferr := i.filesAddedAfterRun(ctx, book.ID, run); ferr != nil {
							action.Action = "skip"
							action.Reason = ferr.Error()
							result.Stats.Failed++
							blocked = true
							break
						} else if later > 0 {
							// Kept with its files, so the author keeps it too.
							remaining++
							retainedFiles[book.ID] = later
							result.FilesOnDiskWarning = "One or more books created by this run were kept because Bindery imported files for them after the run. Remove those books from the library if you want them gone."
							continue
						}
						if !preview {
							if err := i.books.Delete(ctx, book.ID); err != nil {
								action.Action = "skip"
								action.Reason = err.Error()
								result.Stats.Failed++
								blocked = true
								break
							}
							unlinked, err := i.deleteProvenanceByLocal(ctx, bookEntity.EntityType, book.ID)
							if err != nil {
								action.Action = "skip"
								action.Reason = err.Error()
								result.Stats.Failed++
								blocked = true
								break
							}
							deletedBooks[book.ID] = struct{}{}
							result.Stats.EntitiesDeleted++
							result.Stats.ProvenanceUnlinked += unlinked
						}
						continue
					}
				}
				remaining++
			}
			if blocked {
				result.Actions = append(result.Actions, action)
				continue
			}
			if remaining > 0 {
				action.Action = "unlink_provenance"
				action.Reason = "local author retained because it still has linked books"
				result.Stats.ActionsPlanned++
				if !preview {
					if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					result.Stats.ProvenanceUnlinked++
				}
				result.Actions = append(result.Actions, action)
				continue
			}
			retainLocal, err := i.hasProvenanceOutsideRun(ctx, entity.EntityType, entity.LocalID, runID)
			if err != nil {
				action.Action = "skip"
				action.Reason = err.Error()
				result.Stats.Failed++
				result.Actions = append(result.Actions, action)
				continue
			}
			if retainLocal {
				action.Action = "unlink_provenance"
				action.Reason = "local author retained because another ABS import link references it"
				result.Stats.ActionsPlanned++
				if !preview {
					if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					result.Stats.ProvenanceUnlinked++
				}
				result.Actions = append(result.Actions, action)
				continue
			}
			action.Action = "delete_author"
			result.Stats.ActionsPlanned++
			if !preview {
				if err := i.authors.Delete(ctx, entity.LocalID); err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				unlinked, err := i.deleteProvenanceByLocal(ctx, entity.EntityType, entity.LocalID)
				if err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				result.Stats.EntitiesDeleted++
				result.Stats.ProvenanceUnlinked += unlinked
			}
		case entity.EntityType == entityTypeAuthor && hasAuthorSnapshot:
			// Same safety argument as the book snapshot case: field-level
			// restore preserves post-import author edits and won't trample
			// canonical shared data owned by another run.
			action.Action = "restore_author"
			result.Stats.ActionsPlanned++
			if !preview {
				author, err := i.authors.GetByID(ctx, entity.LocalID)
				if err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				if author == nil {
					action.Action = "skip"
					action.Reason = "author no longer exists"
					result.Stats.Skipped++
					result.Actions = append(result.Actions, action)
					continue
				}
				if restoreAuthorFromSnapshot(author, authorBefore, authorAfter) {
					if err := i.authors.Update(ctx, author); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
				}
				if err := i.rollbackAuthorIdentifiers(ctx, author, authorBefore, authorAfter); err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				if ownedByRun {
					if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					result.Stats.ProvenanceUnlinked++
				}
			}
		case entity.EntityType == entityTypeEdition && entity.Outcome == itemOutcomeCreated:
			if bookID, _ := metadata["bookId"].(float64); int64(bookID) != 0 {
				if _, ok := deletedBooks[int64(bookID)]; ok {
					action.Action = "skip"
					action.Reason = "parent book rollback removes this edition implicitly"
					result.Stats.Skipped++
					result.Actions = append(result.Actions, action)
					continue
				}
			}
			if !ownedByRun {
				action.Action = "skip"
				action.Reason = "run is no longer the current provenance owner for this edition"
				result.Stats.Skipped++
				result.Actions = append(result.Actions, action)
				continue
			}
			action.Action = "delete_edition"
			result.Stats.ActionsPlanned++
			if !preview {
				if err := i.editions.Delete(ctx, entity.LocalID); err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				unlinked, err := i.deleteProvenanceByLocal(ctx, entity.EntityType, entity.LocalID)
				if err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				result.Stats.EntitiesDeleted++
				result.Stats.ProvenanceUnlinked += unlinked
			}
		case entity.EntityType == entityTypeSeries:
			if !ownedByRun {
				action.Action = "skip"
				action.Reason = "run is no longer the current provenance owner for this series"
				result.Stats.Skipped++
				result.Actions = append(result.Actions, action)
				continue
			}
			bookID := metadataBookID(metadata)
			if bookID > 0 {
				action.Action = "unlink_series"
				result.Stats.ActionsPlanned++
				retainMembership, err := i.hasMatchingProvenanceOutsideRun(ctx, entity, runID)
				if err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				if !retainMembership {
					retainBook, err := i.hasProvenanceOutsideRun(ctx, entityTypeBook, int64(bookID), runID)
					if err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					retainSeries, err := i.hasProvenanceOutsideRun(ctx, entity.EntityType, entity.LocalID, runID)
					if err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					retainMembership = retainBook && retainSeries
				}
				if retainMembership {
					action.Action = "unlink_provenance"
					action.Reason = "series membership retained because another ABS import link references it"
					if !preview {
						if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
							action.Action = "skip"
							action.Reason = err.Error()
							result.Stats.Failed++
							result.Actions = append(result.Actions, action)
							continue
						}
						result.Stats.ProvenanceUnlinked++
					}
					result.Actions = append(result.Actions, action)
					continue
				}
				_, createdByRun := runCreatedSeries[entity.LocalID]
				_, hasIdentityEntity := seriesIdentityEntities[entity.LocalID]
				deleteSeries := false
				if createdByRun && !hasIdentityEntity && seriesDeleteMembershipEntityID[entity.LocalID] == entity.ID {
					remaining, err := i.remainingSeriesBooksAfterRunRollback(ctx, entity.LocalID, runSeriesMemberships[entity.LocalID])
					if err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					retainSeries, err := i.hasProvenanceOutsideRun(ctx, entity.EntityType, entity.LocalID, runID)
					if err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					if remaining <= 0 && !retainSeries {
						action.Action = "delete_series"
						deleteSeries = true
					}
				}
				if !preview {
					if err := i.series.UnlinkBook(ctx, entity.LocalID, int64(bookID)); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					if deleteSeries {
						if err := i.series.Delete(ctx, entity.LocalID); err != nil {
							action.Action = "skip"
							action.Reason = err.Error()
							result.Stats.Failed++
							result.Actions = append(result.Actions, action)
							continue
						}
						unlinked, err := i.deleteProvenanceByLocal(ctx, entity.EntityType, entity.LocalID)
						if err != nil {
							action.Action = "skip"
							action.Reason = err.Error()
							result.Stats.Failed++
							result.Actions = append(result.Actions, action)
							continue
						}
						result.Stats.EntitiesDeleted++
						result.Stats.ProvenanceUnlinked += unlinked
					} else if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					} else {
						result.Stats.ProvenanceUnlinked++
					}
				}
			} else {
				action.Action = "unlink_provenance"
				if entity.Outcome == itemOutcomeCreated {
					retainSeries, err := i.hasProvenanceOutsideRun(ctx, entity.EntityType, entity.LocalID, runID)
					if err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					if retainSeries {
						action.Reason = "local series retained because another ABS import link references it"
						result.Stats.ActionsPlanned++
						if !preview {
							if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
								action.Action = "skip"
								action.Reason = err.Error()
								result.Stats.Failed++
								result.Actions = append(result.Actions, action)
								continue
							}
							result.Stats.ProvenanceUnlinked++
						}
						result.Actions = append(result.Actions, action)
						continue
					}
					remaining, err := i.remainingSeriesBooksAfterRunRollback(ctx, entity.LocalID, runSeriesMemberships[entity.LocalID])
					if err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					}
					if remaining <= 0 {
						action.Action = "delete_series"
					}
				}
				result.Stats.ActionsPlanned++
				if !preview {
					if action.Action == "delete_series" {
						if err := i.series.Delete(ctx, entity.LocalID); err != nil {
							action.Action = "skip"
							action.Reason = err.Error()
							result.Stats.Failed++
							result.Actions = append(result.Actions, action)
							continue
						}
						unlinked, err := i.deleteProvenanceByLocal(ctx, entity.EntityType, entity.LocalID)
						if err != nil {
							action.Action = "skip"
							action.Reason = err.Error()
							result.Stats.Failed++
							result.Actions = append(result.Actions, action)
							continue
						}
						result.Stats.EntitiesDeleted++
						result.Stats.ProvenanceUnlinked += unlinked
					} else if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
						action.Action = "skip"
						action.Reason = err.Error()
						result.Stats.Failed++
						result.Actions = append(result.Actions, action)
						continue
					} else {
						result.Stats.ProvenanceUnlinked++
					}
				}
			}
		default:
			if !ownedByRun {
				action.Action = "skip"
				action.Reason = "run is no longer the current provenance owner for this entity"
				result.Stats.Skipped++
				result.Actions = append(result.Actions, action)
				continue
			}
			action.Action = "unlink_provenance"
			result.Stats.ActionsPlanned++
			if !preview {
				if err := i.provenance.DeleteByExternal(ctx, entity.SourceID, entity.LibraryID, entity.EntityType, entity.ExternalID); err != nil {
					action.Action = "skip"
					action.Reason = err.Error()
					result.Stats.Failed++
					result.Actions = append(result.Actions, action)
					continue
				}
				result.Stats.ProvenanceUnlinked++
			}
		}
		result.Actions = append(result.Actions, action)
	}
	for _, n := range retainedFiles {
		result.Stats.FilesRetained += n
	}
	if !preview && result.Stats.Failed == 0 {
		if err := i.runs.UpdateStatus(ctx, runID, runStatusRolledBack); err != nil {
			return nil, err
		}
		result.Status = runStatusRolledBack
	}
	return result, nil
}

// restoreTimePtr is importrollback.RestoreTimePtr plus the UTC normalisation
// ABS always applied to a restored time. The shared clone keeps the zone, so
// without this a snapshot carrying an offset would write back a differently
// zoned value than before the extraction. A value left alone (edited after the
// run) is not touched.
func restoreTimePtr(target **time.Time, before, after *time.Time, changed *bool) {
	restored := importrollback.EqualTimePtr(*target, after)
	importrollback.RestoreTimePtr(target, before, after, changed)
	if restored {
		*target = cloneTimePtr(*target)
	}
}

func restoreBookFromSnapshot(book *models.Book, before, after *bookRollbackSnapshot) bool {
	if book == nil || before == nil || after == nil {
		return false
	}
	changed := false
	// Only the recording fields are skipped when locked. Every import writer
	// of those honors the lock, so a lock rollback meets was set after
	// the run (a read-and-write-back PUT locks without changing the value)
	// and the value is the user's decision. The upstream metadata merge can
	// still overwrite a locked work field, and rollback is the way back from
	// that, so those restore as they always did.
	importrollback.RestoreString(&book.ForeignID, before.ForeignID, after.ForeignID, &changed)
	importrollback.RestoreInt64(&book.AuthorID, before.AuthorID, after.AuthorID, &changed)
	importrollback.RestoreString(&book.Title, before.Title, after.Title, &changed)
	importrollback.RestoreString(&book.SortTitle, before.SortTitle, after.SortTitle, &changed)
	importrollback.RestoreString(&book.OriginalTitle, before.OriginalTitle, after.OriginalTitle, &changed)
	importrollback.RestoreString(&book.Description, before.Description, after.Description, &changed)
	importrollback.RestoreString(&book.ImageURL, before.ImageURL, after.ImageURL, &changed)
	restoreTimePtr(&book.ReleaseDate, before.ReleaseDate, after.ReleaseDate, &changed)
	importrollback.RestoreStrings(&book.Genres, before.Genres, after.Genres, &changed)
	importrollback.RestoreFloat64(&book.AverageRating, before.AverageRating, after.AverageRating, &changed)
	importrollback.RestoreInt(&book.RatingsCount, before.RatingsCount, after.RatingsCount, &changed)
	importrollback.RestoreBool(&book.Monitored, before.Monitored, after.Monitored, &changed)
	importrollback.RestoreString(&book.Status, before.Status, after.Status, &changed)
	importrollback.RestoreBool(&book.AnyEditionOK, before.AnyEditionOK, after.AnyEditionOK, &changed)
	importrollback.RestoreInt64Ptr(&book.SelectedEditionID, before.SelectedEditionID, after.SelectedEditionID, &changed)
	importrollback.RestoreLanguage(&book.Language, before.Language, after.Language, &changed)
	importrollback.RestoreString(&book.MediaType, before.MediaType, after.MediaType, &changed)
	if book.CanWrite(models.BookFieldNarrator) {
		importrollback.RestoreString(&book.Narrator, before.Narrator, after.Narrator, &changed)
	}
	if book.CanWrite(models.BookFieldDurationSeconds) {
		importrollback.RestoreInt(&book.DurationSeconds, before.DurationSeconds, after.DurationSeconds, &changed)
	}
	if book.CanWrite(models.BookFieldASIN) {
		importrollback.RestoreString(&book.ASIN, before.ASIN, after.ASIN, &changed)
	}
	importrollback.RestoreInt64Ptr(&book.CalibreID, before.CalibreID, after.CalibreID, &changed)
	importrollback.RestoreString(&book.MetadataProvider, before.MetadataProvider, after.MetadataProvider, &changed)
	restoreTimePtr(&book.LastMetadataRefreshAt, before.LastMetadataRefreshAt, after.LastMetadataRefreshAt, &changed)
	return changed
}

// restoreAuthorFromSnapshot mirrors restoreBookFromSnapshot: it only touches
// fields the importer writes, and only when the current value still matches
// the post-import snapshot (so a post-import user edit stays intact).
func restoreAuthorFromSnapshot(author *models.Author, before, after *authorRollbackSnapshot) bool {
	if author == nil || before == nil || after == nil {
		return false
	}
	changed := false
	importrollback.RestoreString(&author.ForeignID, before.ForeignID, after.ForeignID, &changed)
	importrollback.RestoreString(&author.Name, before.Name, after.Name, &changed)
	importrollback.RestoreString(&author.SortName, before.SortName, after.SortName, &changed)
	importrollback.RestoreString(&author.Description, before.Description, after.Description, &changed)
	importrollback.RestoreString(&author.ImageURL, before.ImageURL, after.ImageURL, &changed)
	importrollback.RestoreString(&author.Disambiguation, before.Disambiguation, after.Disambiguation, &changed)
	importrollback.RestoreString(&author.MetadataProvider, before.MetadataProvider, after.MetadataProvider, &changed)
	restoreTimePtr(&author.LastMetadataRefreshAt, before.LastMetadataRefreshAt, after.LastMetadataRefreshAt, &changed)
	return changed
}

func (i *Importer) rollbackAuthorIdentifiers(ctx context.Context, author *models.Author, before, after *authorRollbackSnapshot) error {
	if i.authors == nil || author == nil || before == nil || after == nil {
		return nil
	}
	// DeleteAuthorIdentifier is keyed on this author, so it removes only
	// this author's row and is a no op when the author does not hold the
	// id. Asking GetAuthorIdentifier who holds it is not enough since
	// several accounts' authors can hold one id (#3555).
	for _, foreignID := range importrollback.IdentifiersToRemove(before.IdentifierForeignIDs, after.IdentifierForeignIDs, author.ForeignID) {
		if err := i.authors.DeleteAuthorIdentifier(ctx, author.ID, foreignID); err != nil {
			return err
		}
	}
	return nil
}

func (i *Importer) rollbackActionDisplayName(ctx context.Context, entity models.ABSImportRunEntity) string {
	if entity.LocalID == 0 {
		return ""
	}
	switch entity.EntityType {
	case entityTypeBook:
		if i.books == nil {
			return ""
		}
		book, err := i.books.GetByID(ctx, entity.LocalID)
		if err != nil || book == nil {
			return ""
		}
		return strings.TrimSpace(book.Title)
	case entityTypeAuthor:
		if i.authors == nil {
			return ""
		}
		author, err := i.authors.GetByID(ctx, entity.LocalID)
		if err != nil || author == nil {
			return ""
		}
		return strings.TrimSpace(author.Name)
	case entityTypeSeries:
		if i.series == nil {
			return ""
		}
		series, err := i.series.GetByID(ctx, entity.LocalID)
		if err != nil || series == nil {
			return ""
		}
		return strings.TrimSpace(series.Title)
	case entityTypeEdition:
		if i.editions == nil {
			return ""
		}
		edition, err := i.editions.GetByForeignID(ctx, absForeignID("edition", entity.LibraryID, entity.ExternalID))
		if err != nil || edition == nil {
			return ""
		}
		return strings.TrimSpace(edition.Title)
	default:
		return ""
	}
}

func metadataBookID(metadata map[string]any) int64 {
	switch value := metadata["bookId"].(type) {
	case float64:
		return int64(value)
	case int64:
		return value
	case int:
		return int64(value)
	case json.Number:
		parsed, _ := value.Int64()
		return parsed
	default:
		return 0
	}
}

func (i *Importer) hasProvenanceOutsideRun(ctx context.Context, entityType string, localID, runID int64) (bool, error) {
	if i.provenance == nil || localID == 0 {
		return false, nil
	}
	links, err := i.provenance.ListByLocal(ctx, entityType, localID)
	if err != nil {
		return false, err
	}
	for _, link := range links {
		if link.ImportRunID == nil || *link.ImportRunID != runID {
			return true, nil
		}
	}
	return false, nil
}

func (i *Importer) hasMatchingProvenanceOutsideRun(ctx context.Context, entity models.ABSImportRunEntity, runID int64) (bool, error) {
	if i.provenance == nil || entity.LocalID == 0 {
		return false, nil
	}
	links, err := i.provenance.ListByLocal(ctx, entity.EntityType, entity.LocalID)
	if err != nil {
		return false, err
	}
	for _, link := range links {
		if link.ExternalID != entity.ExternalID {
			continue
		}
		if link.ImportRunID == nil || *link.ImportRunID != runID {
			return true, nil
		}
	}
	return false, nil
}

func (i *Importer) remainingSeriesBooksAfterRunRollback(ctx context.Context, seriesID int64, runOwnedBookIDs map[int64]struct{}) (int, error) {
	// Count every book still in the series, including excluded ones: an excluded
	// book left behind still keeps the series non-empty (#2302).
	books, err := i.series.ListBooksInSeriesIncludingExcluded(ctx, seriesID)
	if err != nil {
		return 0, err
	}
	remaining := 0
	for _, book := range books {
		if _, ok := runOwnedBookIDs[book.ID]; ok {
			continue
		}
		remaining++
	}
	return remaining, nil
}

// rollbackEntityRank orders entities for rollback so children (editions) are
// unwound before parents (books, series, authors). Editions first avoids
// leaving dangling edition→book FK references while we restore the book;
// authors last so book-count preconditions have already been reduced by
// prior book-delete steps.
func rollbackEntityRank(entity models.ABSImportRunEntity) int {
	switch entity.EntityType {
	case entityTypeEdition:
		return 0
	case entityTypeBook:
		return 1
	case entityTypeSeries:
		if metadataBookID(runEntityMetadataData(entity.MetadataJSON)) > 0 {
			return 2
		}
		return 3
	case entityTypeAuthor:
		return 4
	default:
		return 5
	}
}

// filesAddedAfterRun counts the book_files rows of bookID that were recorded
// after run finished, which is to say files Bindery imported for a book the
// run created, not files the run registered. The run does not store the paths
// it registered, so the timestamp is the boundary: a row stamped after the
// run's finish time is not the run's. A run with no finish time (still
// recorded as running or interrupted) has no boundary, so nothing counts.
// Timestamps are written by Bindery in Go, so the comparison is exact to the
// nanosecond, not to a database second.
func (i *Importer) filesAddedAfterRun(ctx context.Context, bookID int64, run *models.ABSImportRun) (int, error) {
	if run == nil || run.FinishedAt == nil {
		return 0, nil
	}
	files, err := i.books.ListBookFiles(ctx, bookID)
	if err != nil {
		return 0, fmt.Errorf("list files of book %d: %w", bookID, err)
	}
	n := 0
	for _, f := range files {
		if f.CreatedAt.After(*run.FinishedAt) {
			n++
		}
	}
	return n, nil
}
