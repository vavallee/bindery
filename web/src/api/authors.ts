import { request, ApiError } from './core'
import type { Book } from './books'
import type { Series } from './series'
import type { Page } from './common'

// Credit for an author photo or bio that an author enricher filled in from a
// source other than the author's provider (#3287), as that source's licence asks.
export interface ProfileSource {
  provider: string
  url: string
  credit?: string
  license?: string
  licenseUrl?: string
}

export interface Author {
  id: number
  foreignAuthorId: string
  // Set on metadata search results whose foreign id already matches a library
  // author visible to the current user (#1227). It is the library row id.
  libraryAuthorId?: number
  authorName: string
  sortName: string
  description: string
  imageUrl: string
  // Set when the bio or photo came from an author enricher (#3287); absent
  // when it is the provider's own.
  descriptionSource?: ProfileSource
  imageSource?: ProfileSource
  disambiguation: string
  ratingsCount: number
  averageRating: number
  monitored: boolean
  metadataProvider?: string
  createdAt?: string
  // When this author's metadata was last refreshed from its provider; null
  // until the first refresh. Shown with the BnF credit (#3144).
  lastMetadataRefreshAt?: string | null
  monitorMode?: AuthorMonitorMode
  monitorLatestCount?: number
  // Policy for works discovered after the initial sync (#1348): 'all' follows
  // monitorMode (default), 'none' adds refresh-discovered works unmonitored.
  monitorNewItems?: MonitorNewItems
  qualityProfileId?: number | null
  metadataProfileId?: number | null
  rootFolderId?: number | null
  audiobookRootFolderId?: number | null
  books?: Book[]
  statistics?: { bookCount: number; availableBookCount: number; wantedBookCount: number }
  aliases?: AuthorAlias[]
  // Populated by the author Get response when monitorMode === 'series' (#810).
  // The Update endpoint accepts an updated array via UpdateAuthorRequest.
  monitoredSeriesIds?: number[]
  // What the last catalogue sync did with the provider's works (#1889).
  // Absent until the server has synced this author since it last started.
  lastSync?: AuthorSyncSummary
  // True while a catalogue sync for this author is running on the server. Set
  // on GET /author/{id} only; the page polls it after a manual Refresh (#2601).
  syncInProgress?: boolean
  // Set when the stored metadata profile no longer exists (#4132).
  metadataProfileFallback?: { missingProfileId: number; usedProfileId: number; usedProfileName: string }
  // Present on add-flow responses when the linked record syncs from a
  // provider other than the configured primary (#2237).
  providerMismatch?: AuthorProviderMismatch
}

// AuthorProviderMismatch reports that an author's catalogue will sync from a
// different provider than the configured primary (#2237). Both fields carry
// normalized provider keys ('openlibrary', 'hardcover', ...).
export interface AuthorProviderMismatch {
  primaryProvider: string
  linkedProvider: string
}

// AuthorSyncSummary reports how many provider works became books on the last
// refresh and how many each filter dropped. Books removed by the
// allowed-languages filter used to leave no trace outside a Debug log line, so
// a catalogue that had been filtered down to a handful looked identical to an
// author who only wrote a handful (#1889).
export interface AuthorSyncSummary {
  completedAt: string
  total: number
  added: number
  // Works that resolved to a book already in the library, by foreign id, by
  // Hardcover id, or by normalised title. On an established author this is
  // most of `total`, and until #2449 there was no field for it, so
  // total - added - skipped* read as a hole rather than as the shelf.
  matched: number
  // Works that reached the create step and lost the write. Not a policy
  // outcome: the one genuine loss a sync can suffer, and the only counter
  // here that means something went wrong.
  failed?: number
  // Newly discovered works dropped because an excluded book under this author
  // already carries the title. Reported so `total` reconciles, deliberately
  // NOT rendered by the notice: the user excluded that book on purpose.
  skippedExcluded?: number
  skippedLanguage: number
  skippedJunk: number
  skippedMediaType: number
  // Works a refresh found but did not add because the author isn't taking
  // newly discovered books (unmonitored, or Monitor new items = don't add).
  // Absent on syncs that added everything they could (#1815).
  skippedNotAccepted?: number
  // The language set the run applied, and whether it also rejected works the
  // provider reported no language for. Empty means no language filter.
  allowedLanguages?: string[]
  unknownLanguageFail?: boolean
  // The first few dropped titles, capped server-side.
  skippedLanguageSample?: AuthorSyncSkippedBook[]

  // The six fields below back the metadata-profile filters wired into
  // author sync by PRs #1968, #2005, #2006, #2007, #2008, and the
  // min_edition_count filter (#2235). Landed here first so those PRs
  // rebase onto a type and notice that already exist.
  skippedPartBooks?: number
  skippedPartBooksSample?: AuthorSyncSkippedBook[]
  skippedMissingDate?: number
  skippedMissingDateSample?: AuthorSyncSkippedBook[]
  skippedMinPopularity?: number
  skippedMinPopularitySample?: AuthorSyncSkippedBook[]
  skippedMinPages?: number
  skippedMinPagesSample?: AuthorSyncSkippedBook[]
  skippedMissingIsbn?: number
  skippedMissingIsbnSample?: AuthorSyncSkippedBook[]
  // Works dropped because their title cluster reported fewer editions than
  // the profile's minEditionCount floor. A work with no known edition count
  // passes (unknown, not zero), matching skippedMinPages' semantics.
  skippedThinCluster?: number
  skippedThinClusterSample?: AuthorSyncSkippedBook[]
  skippedFractionalPosition?: number
  skippedFractionalPositionSample?: AuthorSyncSkippedBook[]
}

export interface AuthorSyncSkippedBook {
  title: string
  // Empty when the provider reported no language for the work.
  language: string
}

export interface AuthorAlias {
  id: number
  authorId: number
  name: string
  sourceOlId?: string
  createdAt: string
}

export interface AuthorConflictBody {
  error?: string
  canonicalAuthorId?: number
  canonicalAuthor?: Author
}

export interface RelinkAuthorCandidate {
  foreignAuthorId: string
  authorName?: string
}

// RelinkAuthorLinkCandidate is one row of the relink picker. previouslyLinked
// marks a record this author used to be linked to and is no longer (#2688).
// The server returns those rows instead of hiding them, so relinking is not a
// one way door; the flag is a label, not a reason to skip the row.
export interface RelinkAuthorLinkCandidate extends Author {
  previouslyLinked?: boolean
}

export interface MergeAuthorsResult {
  BooksReparented: number
  AliasesMigrated: number
  AliasesCreated: number
  // Names the merge could not record as an alias because another author
  // already holds them. Null or absent when nothing was left out.
  AliasesSkipped?: string[] | null
  // Provider ids of the source not moved because another author in the kept
  // author's account already holds them (#3555). Null or absent when none.
  IdentifiersDropped?: string[] | null
  TargetUpdated: boolean
}

export type CatalogueReconciliationReason =
  | 'not_in_current_catalogue'
  | 'language_not_allowed'
  | 'part_book'
  | 'missing_release_date'
  | 'fractional_series_position'
  | 'below_minimum_pages'
  | 'missing_isbn'
  | 'catalogue_filter'

export interface CatalogueReconciliationCandidate {
  bookId: number
  title: string
  metadataProvider: string
  reason: CatalogueReconciliationReason
}

export type CatalogueReconciliationIndeterminateReason =
  | 'language_unknown'
  | 'language_evidence_lookup_failed'
  | 'edition_evidence_unavailable'
  | 'partial_catalogue'
  | 'unmatched_cross_provider'

export interface CatalogueReconciliationIndeterminateRow {
  bookId: number
  title: string
  metadataProvider: string
  reason: CatalogueReconciliationIndeterminateReason
}

export interface CatalogueReconciliationSummary {
  total: number
  candidates: number
  kept: number
  protected: number
  protectedFiles: number
  protectedImported: number
  protectedStatus: number
  protectedExcluded: number
  indeterminate: number
  reasons: Partial<Record<CatalogueReconciliationReason, number>>
}

export interface CatalogueReconciliation {
  authorId: number
  authorName: string
  provider: string
  providerComplete: boolean
  profileName: string
  warning?: string
  candidates: CatalogueReconciliationCandidate[]
  indeterminateRows: CatalogueReconciliationIndeterminateRow[]
  summary: CatalogueReconciliationSummary
  applied?: { requested: number; deleted: number; skipped: number }
}

// Detection rules for the read-only duplicate-title report (#1970). These are
// the stable identifiers the API returns and the UI translates; the modal
// explains each one in plain language.
export type DuplicateRule =
  | 'alnum-equal'
  | 'article-strip'
  | 'edition-suffix'
  | 'substring'

// Review evidence for one row (#2999), built from data Bindery already
// stores. `format` is the file extension ('epub', 'm4b'); it is empty for an
// audiobook kept as a folder. `isbns` is capped for display; `isbnCount` is
// the full number the comparison used.
export interface DuplicateEvidence {
  files: { kind: 'ebook' | 'audiobook' | string; format: string }[]
  isbns: string[]
  isbnCount: number
  asins: string[]
  series: { seriesId: number; title: string; position: string }[]
  year?: number
}

// Agreement and conflict markers between the rows of a group (#2999).
export type DuplicateSignalKind =
  | 'shared-isbn'
  | 'shared-asin'
  | 'same-series-position'
  | 'series-position-conflict'
  | 'year-conflict'
  | 'language-conflict'

export interface DuplicateSignal {
  kind: DuplicateSignalKind
  conflict: boolean
  bookIds: number[]
  values: string[]
}

export interface DuplicateCandidateMember extends Book {
  rules: DuplicateRule[]
  // Optional so an older server's payload still renders.
  evidence?: DuplicateEvidence
  hasFiles?: boolean
}

export interface DuplicateCandidateGroup {
  key: string
  rules: DuplicateRule[]
  books: DuplicateCandidateMember[]
  authorId?: number
  authorName?: string
  signals?: DuplicateSignal[]
  conflict?: boolean
  // The one non-excluded row with files; absent when none or several have files.
  keeperId?: number
  // The empty rows the server suggests excluding together. Non-empty only
  // with a keeper and no conflict; never contains a row with files.
  suggestedExcludeIds?: number[]
  // Why there is no suggestion, when there is none.
  suggestionWithheld?: 'no-files' | 'several-with-files' | 'conflict' | 'no-evidence'
}

export interface DuplicateCandidates {
  authorId: number
  groups: DuplicateCandidateGroup[]
  count: number
}

export type MediaType = 'ebook' | 'audiobook' | 'both'
export type AuthorMonitorMode = 'all' | 'future' | 'latest' | 'none' | 'series'
export type MonitorNewItems = 'all' | 'none'

export interface AddAuthorRequest {
  foreignAuthorId: string
  authorName: string
  monitored: boolean
  monitorMode?: AuthorMonitorMode
  monitorLatestCount?: number
  monitorNewItems?: MonitorNewItems
  searchOnAdd: boolean
  metadataProfileId?: number | null
  qualityProfileId?: number | null
  rootFolderId?: number | null
  audiobookRootFolderId?: number | null
  mediaType?: MediaType
}

// UpdateAuthorRequest is a partial author patch. clearAudiobookRootFolder is a
// separate flag because a null audiobookRootFolderId is ambiguous over the wire
// (omitted vs. cleared): the backend only resets the per-author audiobook root
// folder when this flag is true.
export interface UpdateAuthorRequest {
  monitored?: boolean
  monitorMode?: AuthorMonitorMode
  monitorLatestCount?: number
  monitorNewItems?: MonitorNewItems
  qualityProfileId?: number | null
  metadataProfileId?: number | null
  rootFolderId?: number | null
  audiobookRootFolderId?: number | null
  clearAudiobookRootFolder?: boolean
  applyMonitorModeToExisting?: boolean
  // monitoredSeriesIds is the per-author series pin set (#810). Only valid
  // when monitorMode === 'series'. Backend rejects ids that don't belong to
  // this author.
  monitoredSeriesIds?: number[]
  // A bio set by hand (#3287). It is kept as the user's own, so no refresh
  // replaces it; an empty string clears it for the provider to fill again.
  description?: string
}

export const authorsApi = {
  // Authors
  listAuthors: (params?: { limit?: number; offset?: number; search?: string; sort?: string; monitored?: boolean }) => {
    const q = new URLSearchParams()
    if (params?.limit !== undefined) q.set('limit', String(params.limit))
    if (params?.offset !== undefined) q.set('offset', String(params.offset))
    if (params?.search) q.set('search', params.search)
    if (params?.sort) q.set('sort', params.sort)
    if (params?.monitored !== undefined) q.set('monitored', String(params.monitored))
    const qs = q.toString()
    return request<Page<Author>>(`/author${qs ? '?' + qs : ''}`)
  },
  // listAllAuthors pages through the server until the full set is collected.
  // For callers that genuinely need every author (merge picker, series book
  // picker, relink candidates) rather than one display page.
  listAllAuthors: async (params?: { search?: string; sort?: string; monitored?: boolean }): Promise<Author[]> => {
    const pageSize = 500
    let offset = 0
    const all: Author[] = []
    for (;;) {
      const { items, total } = await authorsApi.listAuthors({ ...params, limit: pageSize, offset })
      all.push(...items)
      offset += items.length
      if (items.length === 0 || all.length >= total) break
    }
    return all
  },
  getAuthor: (id: number) => request<Author>(`/author/${id}`),
  addAuthor: (data: AddAuthorRequest) => request<Author>('/author', { method: 'POST', body: JSON.stringify(data) }),
  updateAuthor: (id: number, data: UpdateAuthorRequest) => request<Author>(`/author/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
  // The author counterpart of uploadBookCover (#3287): the photo is stored by
  // Bindery and kept as the user's own.
  uploadAuthorPhoto: (id: number, image: Blob) =>
    request<Author>(`/author/${id}/photo`, { method: 'POST', body: image, headers: { 'Content-Type': image.type || 'application/octet-stream' } }),
  // Clears an uploaded photo; the answer carries the provider's or an
  // enricher's photo when one is found straight away.
  clearAuthorPhoto: (id: number) => request<Author>(`/author/${id}/photo`, { method: 'DELETE' }),
  // Genre override (#1446): set + lock the genre list on every book of the
  // author so metadata refresh keeps the user's taxonomy.
  applyAuthorGenres: (id: number, genres: string[]) =>
    request<{ updated: number }>(`/author/${id}/genres`, { method: 'PUT', body: JSON.stringify({ genres }) }),
  deleteAuthor: (id: number, deleteFiles = false) =>
    request<void>(`/author/${id}${deleteFiles ? '?deleteFiles=true' : ''}`, { method: 'DELETE' }),
  refreshAuthor: (id: number) => request<void>(`/author/${id}/refresh`, { method: 'POST' }),
  previewAuthorCatalogueReconciliation: (id: number) =>
    request<CatalogueReconciliation>(`/author/${id}/catalogue-reconciliation`),
  applyAuthorCatalogueReconciliation: (id: number, bookIds: number[]) =>
    request<CatalogueReconciliation>(`/author/${id}/catalogue-reconciliation`, {
      method: 'POST',
      body: JSON.stringify({ bookIds }),
    }),
  listAuthorDuplicateCandidates: (id: number) =>
    request<DuplicateCandidates>(`/author/${id}/duplicate-candidates`),
  searchAuthorLinkCandidates: (id: number, term: string) =>
    request<RelinkAuthorLinkCandidate[]>(`/author/${id}/relink-upstream/candidates?term=${encodeURIComponent(term)}`),
  relinkAuthorUpstream: (id: number, candidate?: RelinkAuthorCandidate) =>
    request<Author>(`/author/${id}/relink-upstream`, {
      method: 'POST',
      body: candidate ? JSON.stringify(candidate) : undefined,
    }),
  // Bulk "change metadata provider" (#4231): a background job that links only
  // what it is sure of and lists the rest for relinkAuthorUpstream.
  startBulkRelink: (ids: number[], provider: string) =>
    request<void>('/author/bulk-relink', { method: 'POST', body: JSON.stringify({ ids, provider }) }),
  bulkRelinkStatus: () => request<BulkRelinkStatus>('/author/bulk-relink'),
  // Stops a running job, or dismisses a finished one. other (admins) stops
  // another user's run instead.
  cancelBulkRelink: (other = false) =>
    request<void>(`/author/bulk-relink${other ? '?other=true' : ''}`, { method: 'DELETE' }),
  listAuthorAliases: (id: number) => request<AuthorAlias[]>(`/author/${id}/aliases`),
  deleteAuthorAlias: (authorId: number, aliasId: number) =>
    request<void>(`/author/${authorId}/aliases/${aliasId}`, { method: 'DELETE' }),
  // listAuthorSeries returns the series the author has books in. Backs the
  // per-author monitor-by-series picker in EditAuthorModal (#810).
  listAuthorSeries: (id: number) => request<Series[]>(`/author/${id}/series`),
  mergeAuthors: (targetId: number, sourceId: number, overwriteDefaults = true) =>
    request<MergeAuthorsResult>(`/author/${targetId}/merge`, {
      method: 'POST',
      body: JSON.stringify({ sourceId, overwriteDefaults }),
    }),

  // Refresh metadata for ALL authors (background job, #863). Distinct from the
  // per-selection bulkActionAuthors('refresh'): this enumerates every author and
  // refreshes sequentially with progress that survives a page reload.
  refreshAllAuthors: () => request<{ message: string }>('/authors/refresh-all', { method: 'POST' }),
  // The backend returns a 200 {status:"idle"} when no refresh has ever run. The
  // 404 fallback is kept for back-compat with older servers that 404'd that
  // case. A stored "running" status is reconciled to "failed" server-side after
  // a restart so the UI banner never hangs.
  refreshAllAuthorsStatus: () =>
    request<AuthorRefreshStatus>('/authors/refresh-all/status').catch((err) => {
      if (err instanceof ApiError && err.status === 404) return null
      throw err
    }),
}

// Progress for the "refresh all authors" background job (#863). status is
// "running" while the job iterates authors, "completed" when done, or "failed"
// (e.g. the author list could not be loaded, or the server restarted mid-job).
export interface AuthorRefreshStatus {
  status: 'idle' | 'running' | 'completed' | 'failed'
  total: number
  done: number
  failed: number
  started_at: string
  completed_at?: string
  message?: string
}

export interface BulkRelinkReview {
  authorId: number
  authorName: string
  reason: 'confirm' | 'ambiguous' | 'no_exact_match' | 'no_match' | 'conflict' | 'error'
  canonicalAuthorId?: number
  candidates: { foreignAuthorId: string; authorName: string; disambiguation?: string; bookCount?: number }[]
  moreCandidates?: boolean
}

export interface BulkRelinkStatus {
  status: 'idle' | 'running' | 'completed' | 'cancelled' | 'failed'
  provider?: string
  total: number
  done: number
  skipped: number
  failed: number
  stopReason?: string
  linked: { authorId: number; authorName: string; foreignAuthorId: string }[]
  review: BulkRelinkReview[]
  // Providers set up on this install.
  providers?: string[]
  // An admin only: another user's run is active.
  otherRunning?: boolean
}
