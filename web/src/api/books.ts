import { request } from './core'
import type { Author, MediaType } from './authors'
import type { Page } from './common'

export interface BookFile {
  id: number
  bookId: number
  format: 'ebook' | 'audiobook'
  path: string
  sizeBytes: number
  createdAt: string
}

export interface BookFileNames {
  files: { name: string; sizeBytes: number }[]
  truncated: boolean
}

// One provider's id for a book, from the identity map added in #1705.
export interface BookIdentifier {
  bookId: number
  provider: string
  foreignBookId: string
  createdAt: string
  updatedAt: string
}

export interface Book {
  id: number
  foreignBookId: string
  // Which provider this book's metadata came from (#1707). Populated on every
  // book; older rows created before the column existed may be empty, in which
  // case the provider is inferred from the foreign id prefix.
  metadataProvider?: string
  // Every other provider id the same book is known by (#1705). Only populated
  // on the single-book GET.
  identifiers?: BookIdentifier[]
  authorId: number
  title: string
  sortTitle?: string
  description: string
  imageUrl: string
  releaseDate?: string
  createdAt?: string
  // When this book's metadata was last fetched from its provider (a rebind);
  // null until then. Shown with the BnF credit (#3144).
  lastMetadataRefreshAt?: string | null
  // Fields a rebind emptied because the new record had none (rebind response only).
  cleared?: string[]
  genres: string[]
  // Community rating from the metadata providers; 0 when none is known.
  averageRating?: number
  ratingsCount?: number
  monitored: boolean
  status: string
  filePath: string
  mediaType: MediaType
  // Per-format file paths for dual-format books (mediaType='both').
  ebookFilePath: string
  audiobookFilePath: string
  // All on-disk files tracked in book_files (populated on single-book GET).
  bookFiles?: BookFile[]
  // True on a single-book response while a download for the book is still on
  // its way into the library. The book page refreshes itself while it is set
  // (#2423).
  importInFlight?: boolean
  // Link to this book in BookOrbit's web UI. Only present on the single-book
  // response for an admin, and only for a book a BookOrbit import matched or
  // created.
  bookOrbitUrl?: string
  excluded: boolean
  // Fields manually edited by the user and locked against metadata refresh
  // (#1237, #1446): title | description | genres | language | releaseDate.
  lockedFields?: string[]
  narrator?: string
  // Read only, from the audiobook edition (#1358). Narrator is the editable string.
  narrators?: string[]
  editionType?: string
  durationSeconds?: number
  asin?: string
  // Transient ISBNs reported by metadata providers during search/lookup.
  isbns?: string[]
  // Set on metadata search / lookup results whose foreign id already matches a
  // book the current user owns (#1227). It is the library row id, not `id`.
  libraryBookId?: number
  // Set for a requester only, on a search result for a book they can see in
  // the library that still lacks a format (#3898): the formats ("ebook",
  // "audiobook") a request can still ask for.
  requestableFormats?: string[]
  language?: string
  calibre_id?: number
  // True when this book's author is not monitored, so Bindery will not search
  // for it on its own (#2742). Only the Wanted list computes it; absent
  // everywhere else, which reads as false.
  authorUnmonitored?: boolean
  // True on a Wanted row when Hardcover listed editions and none are audiobooks,
  // and the book still needs an audiobook. Only the Wanted list sets it.
  noAudiobookEdition?: boolean
  // Set on the Wanted list for an Upcoming book (#2523): the scheduled search
  // skips it until this date. Manual search is not affected.
  searchHeldUntil?: string
  author?: Author
}

// Body of the 409 that POST /author/book (and /author/book/manual) answers when
// the book is already in the current user's library (#1227). Mirrors
// AuthorConflictBody.
export interface BookConflictBody {
  error?: string
  existingBookId?: number
  existingBook?: Book
  // Set when this add widened the existing row to both formats (#3482).
  formatWidened?: boolean
}

// What a Soulseek peer reported about an offered folder (#1717). Peer supplied.
export interface SoulseekInfo {
  username: string
  freeSlot: boolean
  queueLength: number
  uploadSpeed: number // bytes per second
  fileCount: number
  format: string
}

export interface SearchResult {
  guid: string
  // null for a result no indexer produced (a Soulseek peer), so it is absent
  // from grab bookkeeping rather than 0.
  indexerId?: number | null
  indexerName: string
  title: string
  size: number
  nzbUrl: string
  infoUrl?: string // human-readable indexer detail/release page (open in new tab); absent when the indexer provides none
  grabs: number
  // Torrent swarm counts from the torznab seeders and peers attributes
  // (#3819); peers is seeders plus leechers. Absent when the indexer does not
  // report them, which every usenet indexer is.
  seeders?: number
  peers?: number
  pubDate: string
  protocol: string   // "usenet", "torrent" or "soulseek"
  soulseek?: SoulseekInfo // set when protocol is "soulseek"
  language?: string  // ISO 639-1 from newznab:attr language (when present)
  mediaType?: string // "ebook" or "audiobook"; set for dual-format book searches
  approved?: boolean
  rejection?: string
  // The words of the release name that make it a pack of several books for
  // the wanted one (#3247). Absent when it is not a pack, and from older servers.
  pack?: string
  // What the release title states about the recording (#1358). Absent when it
  // does not say, and from older servers.
  narrators?: string[]
  editionType?: string
}

export interface SearchQueryDebug {
  title?: string
  author?: string
  year?: number
  isbn?: string
  asin?: string
  mediaType?: string
  allowedLanguages?: string[]
  freeText?: string
}

export interface IndexerDebug {
  indexerId: number
  indexerName: string
  enabled: boolean
  skipped?: boolean
  skipReason?: string
  categories?: number[]
  resultCount: number
  durationMs: number
  error?: string
}

export interface SourceDebug {
  name: string
  resultCount: number
  durationMs: number
  error?: string
}

export interface PipelineDebug {
  rawCount: number
  afterDedupe: number
  afterUsenetJunk: number
  afterRelevance: number
}

export interface FilterDebug {
  title: string
  indexerName?: string
  stage: string
  reason: string
}

export interface SearchDebug {
  query: SearchQueryDebug
  indexers: IndexerDebug[]
  // Non indexer search sources that were asked (Soulseek); absent when none were.
  sources?: SourceDebug[]
  pipeline: PipelineDebug
  filters: FilterDebug[]
  startedAt: string
  durationMs: number
  // Which search this is (#2154): 'interactive' or an automatic origin such
  // as 'scheduled' or 'bulk', the book, and for an automatic search what it
  // did ('grabbed', 'no results', ...).
  origin?: string
  bookId?: number
  userId?: number
  outcome?: string
}

export interface SearchBookResponse {
  results: SearchResult[]
  // Releases the relevance and language filters removed (#2334): same shape as
  // results, approved=false with the filter's reason in rejection, capped by
  // the server. Grab them like any other release. Absent from older servers.
  filtered?: SearchResult[]
  // How many the filters removed before the cap; at least filtered.length.
  filteredTotal?: number
  debug: SearchDebug | null
  // Only on a response to sources=defer: true when a request with sources=only
  // has Soulseek results to add (#4604).
  sourcesPending?: boolean
}

// ReassignPreview is where a Fix Match would move and rename the file (#2055).
// `status` reuses the reorganize vocabulary: "move" (it will be relocated),
// "noop" (it is already at the templated path), "collision", "missing", "error".
export interface ReassignPreview {
  source: string
  destination: string
  format: string
  status: 'move' | 'noop' | 'collision' | 'missing' | 'error'
  message?: string
}

// A series the user took a book out of (#2554), named as it is now (0 and ''
// when the series no longer exists), with the position the book had.
export interface BookSeriesExclusion {
  seriesForeignId: string
  seriesId: number
  seriesTitle: string
  position: string
}

// One language in the caller's library and how many books are in it (#1160).
// An empty code counts the books with no language.
export interface BookLanguageCount {
  code: string
  count: number
}

// Which metadata providers took part in a book search (#4212). Names are the
// short provider keys ("hardcover", "openlibrary"), never URLs or errors.
export interface SearchProviderOutcome {
  answered: string[]
  failed: string[]
  // Why each failed provider dropped out, by provider key.
  failedReasons: Record<string, SearchProviderFailureReason>
  // Not asked because they are not configured (Hardcover without a token).
  skipped: string[]
}

export type SearchProviderFailureReason = 'timeout' | 'rate_limited' | 'token_rejected' | 'error'


export interface BookSearchWithOutcome {
  results: Book[]
  providers: SearchProviderOutcome
}

// One reason POST /book/{id}/merge refuses (#1358). `confirmable` is set on the
// one a request flag lifts (different_language).
export type BookMergeRefusalCode =
  | 'same_book'
  | 'not_found'
  | 'excluded'
  | 'different_author'
  | 'different_owner'
  | 'both_have_files'
  | 'file_tracked_elsewhere'
  | 'different_language'

export interface BookMergeRefusal {
  // A string, not only the known codes, so a code a newer server adds still renders.
  code: BookMergeRefusalCode | (string & {})
  message: string
  confirmable?: boolean
}

// Rows one table gives to the winner, named "table.column" as the server sends it.
export interface BookMergeMoved {
  table: string
  rows: number
}

export interface BookMergePlan {
  winnerId: number
  loserId: number
  winnerTitle?: string
  loserTitle?: string
  moved?: BookMergeMoved[]
  tombstonedForeignIds?: string[]
  refusals?: BookMergeRefusal[]
}

// Answer of POST /book/{id}/merge. A dry run has merged false and dryRun true
// and answers 200 even when the merge would be refused (plan.refusals); a real
// merge that is refused answers 409 with the same plan in the error body.
export interface BookMergeResult {
  merged: boolean
  dryRun?: boolean
  undoable: boolean
  note: string
  plan: BookMergePlan
  // The winner, on a real merge.
  book?: Book
}

export const booksApi = {
  // Metadata search
  searchAuthors: (term: string) => request<Author[]>(`/search/author?term=${encodeURIComponent(term)}`),
  searchBooks: (term: string) => request<Book[]>(`/search/book?term=${encodeURIComponent(term)}`),
  searchBooksWithOutcome: (term: string) =>
    request<BookSearchWithOutcome>(`/search/book?term=${encodeURIComponent(term)}&withOutcome=1`),
  lookupISBN: (isbn: string) => request<Book>(`/book/lookup?isbn=${encodeURIComponent(isbn)}`),
  lookupASIN: (asin: string) => request<Book>(`/book/lookup?asin=${encodeURIComponent(asin)}`),
  // A Hardcover book by its slug, for a book Hardcover has that the title
  // search does not surface (#3839).
  lookupHardcover: (slug: string) => request<Book>(`/book/lookup?hardcover=${encodeURIComponent(slug)}`),

  // Add a single book to wanted (adds author silently if new). mediaType
  // optionally forces ebook/audiobook/both; empty keeps the provider value /
  // default.media_type setting (#1397).
  addBook: (data: { foreignBookId: string; foreignAuthorId: string; authorName?: string; searchOnAdd?: boolean; mediaType?: string }) =>
    request<Book>('/author/book', { method: 'POST', body: JSON.stringify(data) }),

  // Add a book no metadata provider knows, exactly as typed (#3840). The
  // author is the library author authorId names, else a library author with
  // authorName, else a new author made by hand. A 409 carries the existing
  // row, as addBook's does.
  addManualBook: (data: { title: string; authorId?: number; authorName?: string; seriesTitle?: string; seriesPosition?: string; mediaType?: string; searchOnAdd?: boolean }) =>
    request<Book>('/author/book/manual', { method: 'POST', body: JSON.stringify(data) }),

  // Fix Match (#1238): move a mis-matched file to a different book. The file is
  // detached from its current book and re-imported into the target's folder.
  // This MOVES AND RENAMES the file on disk and returns 202 before the move
  // runs, so there is nothing to undo against. Call reassignFilePreview first
  // and let the user confirm (#2055).
  // relocate false corrects the match only: the file stays where it is and the
  // answer is 200 once the link has moved. relocate true (or absent) runs the
  // full import and answers 202 with the import record (#2055).
  reassignFile: (data: { path: string; targetBookId: number; format?: string; relocate?: boolean }) =>
    request<{ id?: number; relocated?: boolean; targetBookId?: number }>('/queue/manual-import/reassign', { method: 'POST', body: JSON.stringify(data) }),

  // Read-only: where reassignFile would put this file. Computed server-side by
  // the same renamer the import uses, so the path shown is the path written.
  reassignFilePreview: (data: { path: string; targetBookId: number; format?: string }) => {
    const q = new URLSearchParams({ path: data.path, targetBookId: String(data.targetBookId) })
    if (data.format) q.set('format', data.format)
    return request<ReassignPreview>(`/queue/manual-import/reassign/preview?${q.toString()}`)
  },

  // Books
  listBooks: (params?: { authorId?: number; status?: string; monitored?: boolean; includeExcluded?: boolean; limit?: number; offset?: number; search?: string; mediaType?: string; sort?: string; releaseFrom?: string; releaseBefore?: string; language?: string }) => {
    const q = new URLSearchParams()
    if (params?.authorId) q.set('authorId', String(params.authorId))
    if (params?.status) q.set('status', params.status)
    if (params?.monitored !== undefined) q.set('monitored', String(params.monitored))
    if (params?.includeExcluded) q.set('includeExcluded', 'true')
    if (params?.limit !== undefined) q.set('limit', String(params.limit))
    if (params?.offset !== undefined) q.set('offset', String(params.offset))
    if (params?.search) q.set('search', params.search)
    if (params?.mediaType) q.set('mediaType', params.mediaType)
    if (params?.sort) q.set('sort', params.sort)
    if (params?.releaseFrom) q.set('releaseFrom', params.releaseFrom)
    if (params?.releaseBefore) q.set('releaseBefore', params.releaseBefore)
    if (params?.language) q.set('language', params.language)
    const qs = q.toString()
    return request<Page<Book>>(`/book${qs ? '?' + qs : ''}`)
  },
  // The languages the Books page language filter offers: what the caller's
  // library actually holds, most common first.
  bookLanguages: () => request<BookLanguageCount[]>('/book/languages'),
  // listAllBooks pages through the server until the full set is collected. For
  // callers that need every book (calendar month, author detail, series book
  // picker) rather than one display page. Heavy on very large libraries by
  // design — prefer paginated listBooks for browse views; use this only when
  // the query itself is bounded (one author, one month, ...).
  listAllBooks: async (params?: { authorId?: number; search?: string; status?: string; mediaType?: string; sort?: string; includeExcluded?: boolean; releaseFrom?: string; releaseBefore?: string }): Promise<Book[]> => {
    const pageSize = 500
    let offset = 0
    const all: Book[] = []
    for (;;) {
      const { items, total } = await booksApi.listBooks({ ...params, limit: pageSize, offset })
      all.push(...items)
      offset += items.length
      if (items.length === 0 || all.length >= total) break
    }
    return all
  },
  getBook: (id: number) => request<Book>(`/book/${id}`),
  updateBook: (id: number, data: Partial<Book>) => request<Book>(`/book/${id}`, { method: 'PUT', body: JSON.stringify(data) }),
  getBookSeriesExclusions: (id: number) => request<BookSeriesExclusion[]>(`/book/${id}/series-exclusions`),
  // The image is the request body; the server sniffs and caps it (#3017).
  uploadBookCover: (id: number, image: Blob) =>
    request<Book>(`/book/${id}/cover`, { method: 'POST', body: image, headers: { 'Content-Type': image.type || 'application/octet-stream' } }),
  deleteBook: (id: number, deleteFiles = false) =>
    request<void>(`/book/${id}${deleteFiles ? '?deleteFiles=true' : ''}`, { method: 'DELETE' }),
  deleteBookFile: (id: number, queryParams = '') => request<Book>(`/book/${id}/file${queryParams}`, { method: 'DELETE' }),
  // The files behind one tracked book_files row: every part of an audiobook
  // folder, or the single file of any other row (#3579).
  getBookFileNames: (id: number, path: string) =>
    request<BookFileNames>(`/book/${id}/files?path=${encodeURIComponent(path)}`),
  // sources: 'defer' asks the indexers only and says in sourcesPending whether
  // Soulseek has more; 'only' then asks Soulseek only (#4604). Without it the
  // call answers once, with both. The signal aborts the request, which cancels
  // the server's pending Soulseek search.
  searchBook: (id: number, opts?: { sources?: 'defer' | 'only'; signal?: AbortSignal }) =>
    request<SearchBookResponse>(`/book/${id}/search${opts?.sources ? `?sources=${opts.sources}` : ''}`, { method: 'POST', signal: opts?.signal }),
  getLastSearchDebug: () => request<SearchDebug>(`/search/last-debug`),
  enrichAudiobook: (id: number) => request<Book>(`/book/${id}/enrich-audiobook`, { method: 'POST' }),
  toggleExcluded: (id: number) => request<Book>(`/book/${id}/exclude`, { method: 'PUT' }),
  // Merge the book in the path (the loser, which is deleted) into winnerId
  // (#1358). Admin only and not undoable. Call it with dryRun first.
  mergeBook: (loserId: number, data: { winnerId: number; confirmLanguage?: boolean; dryRun?: boolean }) =>
    request<BookMergeResult>(`/book/${loserId}/merge`, { method: 'POST', body: JSON.stringify(data) }),
  rebindBook: (id: number, provider: 'openlibrary' | 'hardcover', foreignId: string, force = false) =>
    request<Book>(`/book/${id}/rebind`, { method: 'POST', body: JSON.stringify({ provider, foreign_id: foreignId, force }) }),
}
