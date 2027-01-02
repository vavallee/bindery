import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { api, Author, Book } from '../api/client'
import type { SearchProviderOutcome } from '../api/client'
import BookRating from './BookRating'
import type { LibraryRequest } from '../api/client'
import { useIsAdmin, useIsRequester } from '../auth/AuthContext'
import { hardcoverSlugFromQuery, isAsinQuery, isbnFromQuery, resolveBookQuery } from '../api/booklookup'
import { splitAuthorSearchResults } from './addAuthorTitleGuard'
import { groupAddResults } from './addToLibraryGrouping'
import type { AddResultFilter } from './addToLibraryGrouping'
import AddAuthorConfirm from './AddAuthorConfirm'
import { AuthorAddDefaults, loadAuthorAddDefaults } from './authorAddDefaults'
import AddBookConfirm from './AddBookConfirm'
import AddManualBook from './AddManualBook'
import { authorProviderKey } from '../util/authorMetadata'
import { calendarYear } from '../util/calendarDate'
import { providerDisplayName } from '../util/metadataSource'
import { useModal } from './useModal'
import CoverImage from './CoverImage'
import { primaryFill } from './buttons'

// What the modal reports back once something is in the library. Callers that
// only refresh a list ignore the payload; the header search navigates to it.
export type AddedToLibrary =
  | { kind: 'author'; author: Author }
  | { kind: 'book'; book: Book }

interface Props {
  onClose: () => void
  onAdded: (added: AddedToLibrary) => void
  // Pre-fills the search box and runs the search on open. The header library
  // search hands its query over this way (#2551) so a miss in the library
  // becomes an add without retyping.
  initialQuery?: string
  // Which button opened the dialog. It sets the placeholder and which results
  // show first (books, authors, or both); the search itself always fans out to
  // authors and books, so the other kind is one click away (#1227).
  mode?: 'author' | 'book'
  // For a requester, called once a request is sent (the confirm steps send a
  // request instead of adding).
  onRequested?: (request: LibraryRequest) => void
  // The dialog is the whole page (the requester's search route) rather than
  // a layer over one, so it adds no history entry of its own.
  standalone?: boolean
}

// manual is the "add by hand" form for a book no provider knows (#3840).
type Selected =
  | { kind: 'author'; author: Author }
  | { kind: 'book'; book: Book }
  | { kind: 'manual' }

function basePath(): string {
  return (window as unknown as { __BINDERY_BASE__?: string }).__BINDERY_BASE__ ?? ''
}

// Below this many result rows the provider note shows: a short list may be
// missing exactly the book a skipped or failed provider holds (#4212). A
// longer list keeps the dialog free of a line that repeats on every search.
const SHORT_RESULT_COUNT = 5

// providerNoteLines names the providers the last book search did not use,
// one line each: skipped for want of credentials, or failed with the reason
// the server reported. Empty when every configured provider answered.
function providerNoteLines(
  outcome: SearchProviderOutcome | null,
  isAdmin: boolean,
  t: TFunction,
): string[] {
  if (!outcome) return []
  const lines: string[] = []
  const skipped = outcome.skipped ?? []
  if (skipped.includes('hardcover')) {
    lines.push(t(isAdmin ? 'addToLibrary.providerSkippedHardcoverAdmin' : 'addToLibrary.providerSkippedHardcover'))
  }
  const otherSkipped = skipped.filter(p => p !== 'hardcover')
  if (otherSkipped.length > 0) {
    lines.push(t('addToLibrary.providerSkipped', { providers: otherSkipped.map(providerDisplayName).join(', ') }))
  }
  for (const p of outcome.failed ?? []) {
    const provider = providerDisplayName(p)
    switch (outcome.failedReasons?.[p]) {
      case 'timeout': lines.push(t('addToLibrary.providerFailedTimeout', { provider })); break
      case 'rate_limited': lines.push(t('addToLibrary.providerFailedRateLimited', { provider })); break
      case 'token_rejected': lines.push(t(isAdmin ? 'addToLibrary.providerFailedTokenRejectedAdmin' : 'addToLibrary.providerFailedTokenRejected', { provider })); break
      default: lines.push(t('addToLibrary.providerFailed', { provider }))
    }
  }
  return lines
}

function isIdentifierQuery(q: string): boolean {
  return isbnFromQuery(q) !== null || isAsinQuery(q) || hardcoverSlugFromQuery(q) !== null
}

// Providers whose author Disambiguation is life dates and occupation.
const authorityFileProviders = new Set(['bnf', 'bne'])

export default function AddToLibraryModal({ onClose, onAdded, initialQuery, mode, onRequested, standalone = false }: Props) {
  const { t } = useTranslation()
  // A requester cannot read profiles, root folders or settings, and never
  // needs them: the admin picks those at approval.
  const isRequester = useIsRequester()
  // The provider note points admins at the setting that fixes it; nobody
  // else can open Settings.
  const isAdmin = useIsAdmin()
  const [query, setQuery] = useState(initialQuery ?? '')
  const [authors, setAuthors] = useState<Author[]>([])
  const [hiddenAuthors, setHiddenAuthors] = useState<Author[]>([])
  const [showHidden, setShowHidden] = useState(false)
  const [filter, setFilter] = useState<AddResultFilter>(mode === 'book' ? 'books' : mode === 'author' ? 'authors' : 'all')
  const [books, setBooks] = useState<Book[]>([])
  const [searched, setSearched] = useState(false)
  const [searching, setSearching] = useState(false)
  const [searchError, setSearchError] = useState<string | null>(null)
  const [partialError, setPartialError] = useState<string | null>(null)
  // Providers the last book search skipped (not configured) or lost, shown
  // when few or no results came back so "no results" is not mistaken for "no
  // such book anywhere" (#4212).
  const [providerNote, setProviderNote] = useState<SearchProviderOutcome | null>(null)
  // True once a search found Hardcover skipped for want of a token, so the
  // description stops offering the Hardcover link paste (#4666). It is kept
  // across searches: providerNote is cleared at the start of each one.
  const [hardcoverSkipped, setHardcoverSkipped] = useState(false)
  const [searchedISBN, setSearchedISBN] = useState<string | null>(null)
  const [selected, setSelected] = useState<Selected | null>(null)
  // The configured primary metadata provider, when one is explicitly set.
  // Used to flag author results that would sync from another provider (#2237).
  const [primaryProvider, setPrimaryProvider] = useState<string | null>(null)
  // What the author confirm step needs, fetched once per open rather than on
  // every row selection. Null until it arrives; the step disables Add
  // meanwhile.
  const [authorDefaults, setAuthorDefaults] = useState<AuthorAddDefaults | null>(null)

  useEffect(() => {
    if (isRequester) return
    let cancelled = false
    loadAuthorAddDefaults().then(d => { if (!cancelled) setAuthorDefaults(d) })
    return () => { cancelled = true }
  }, [isRequester])

  useEffect(() => {
    if (isRequester) return
    api.getSetting('metadata.primary_provider')
      .then(s => {
        const value = (s.value || '').trim().toLowerCase()
        // Mirror MetadataPrimaryProviders on the backend; anything else means
        // no explicit choice, so no notice.
        if (value === 'openlibrary' || value === 'dnb' || value === 'nb' || value === 'bnf' || value === 'bne' || value === 'hardcover') setPrimaryProvider(value)
      })
      .catch(() => { /* unset; no provider notice needed */ })
  }, [isRequester])

  // Provider searches run on Enter or the Search button only, never on a
  // keystroke: every call here is a live request to a metadata provider with
  // no quota of its own.
  const search = async (term = query) => {
    const q = term.trim()
    if (!q || searching) return
    setSearching(true)
    setSearchError(null)
    setPartialError(null)
    setProviderNote(null)
    setShowHidden(false)
    try {
      if (isIdentifierQuery(q)) {
        // An ISBN or ASIN names one edition, and a Hardcover reference one
        // book; the author endpoint has nothing to say about either.
        // resolveBookQuery owns the lookup dispatch so this dialog and Manual
        // Import accept exactly the same inputs.
        const found = await resolveBookQuery(q)
        setAuthors([])
        setHiddenAuthors([])
        setBooks(found)
        setSearchedISBN(isbnFromQuery(q))
        // An identifier never returns an author, so the Authors view would
        // hide the one result there is.
        setFilter(f => (f === 'authors' ? 'books' : f))
      } else {
        let authorError: unknown = null
        let bookError: unknown = null
        const [foundAuthors, bookResult] = await Promise.all([
          api.searchAuthors(q).then(r => r ?? []).catch((err: unknown) => { authorError = err; return [] as Author[] }),
          api.searchBooksWithOutcome(q).catch((err: unknown) => { bookError = err; return null }),
        ])
        const foundBooks = bookResult?.results ?? []
        setProviderNote(bookResult?.providers ?? null)
        if (bookResult?.providers) setHardcoverSkipped((bookResult.providers.skipped ?? []).includes('hardcover'))
        const failure = authorError ?? bookError
        if (failure && foundAuthors.length === 0 && foundBooks.length === 0) {
          throw failure
        }
        // The title guard keeps a book title that the author endpoint echoes
        // back as an "author" out of the author rows; the book itself still
        // shows as a book.
        const split = splitAuthorSearchResults(foundAuthors, foundBooks, q)
        setAuthors(split.visible)
        setHiddenAuthors(split.hidden)
        setBooks(foundBooks)
        setSearchedISBN(null)
        if (failure) {
          setPartialError(failure instanceof Error ? failure.message : String(failure))
        }
      }
    } catch (err) {
      setSearchError(err instanceof Error ? err.message : String(err))
      setAuthors([])
      setHiddenAuthors([])
      setBooks([])
      setSearchedISBN(null)
    } finally {
      setSearched(true)
      setSearching(false)
    }
  }

  const initialSearchRan = useRef(false)
  useEffect(() => {
    if (initialSearchRan.current || !initialQuery?.trim()) return
    initialSearchRan.current = true
    void search(initialQuery)
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const mismatchedProvider = (author: Author): string | null => {
    if (!primaryProvider) return null
    const provider = authorProviderKey(author)
    if (!provider || provider === primaryProvider) return null
    return provider
  }

  // Escape, the focus trap and the back button come from useModal (#3052).
  // As a page of its own (the requester's search) back already leaves the
  // page, which is what the user wants there.
  const { panelProps } = useModal({ onClose, labelledBy: 'add-to-library-title', history: !standalone })

  const description = mode === 'author'
    ? 'addToLibrary.descriptionAuthor'
    : hardcoverSkipped
      ? 'addToLibrary.descriptionNoHardcover'
      : 'addToLibrary.description'

  const placeholder = mode === 'author'
    ? t('addToLibrary.searchPlaceholderAuthor')
    : mode === 'book'
      ? t('addToLibrary.searchPlaceholderBook')
      : t('addToLibrary.searchPlaceholder')

  const shownAuthors = useMemo(
    () => (showHidden ? [...authors, ...hiddenAuthors] : authors),
    [showHidden, authors, hiddenAuthors],
  )
  const rows = useMemo(() => groupAddResults(shownAuthors, books, filter), [shownAuthors, books, filter])
  const hasRows = rows.length > 0
  const resultCount = rows.filter(r => r.kind !== 'divider').length
  const noteLines = searched && !searching && !searchError && resultCount < SHORT_RESULT_COUNT
    ? providerNoteLines(providerNote, isAdmin, t)
    : []
  // The Books view has no author rows, so it has none to reveal either.
  const hiddenCount = filter === 'books' ? 0 : hiddenAuthors.length
  const filterOptions: { value: AddResultFilter; label: string; count: number | null }[] = [
    { value: 'all', label: t('addToLibrary.filter.all'), count: null },
    { value: 'books', label: t('addToLibrary.filter.books'), count: searched ? books.length : null },
    { value: 'authors', label: t('addToLibrary.filter.authors'), count: searched ? shownAuthors.length : null },
  ]

  const badgeClass = 'px-2 py-0.5 rounded-full bg-slate-300/70 dark:bg-zinc-700 text-[11px] font-medium text-slate-700 dark:text-zinc-300'
  const openClass = 'px-3 py-1 rounded text-xs font-medium border border-slate-400 dark:border-zinc-600 hover:bg-slate-200 dark:hover:bg-zinc-800'
  const selectClass = `touch-target px-3 py-1 ${primaryFill} disabled:opacity-50 disabled:cursor-not-allowed rounded text-xs font-medium flex-shrink-0`

  // Keys carry the list index as well as the id: providers occasionally return
  // the same record twice, and a duplicate key makes React drop a row.
  const renderAuthorRow = (author: Author, index: number) => {
    const mismatch = mismatchedProvider(author)
    return (
      <div
        key={`author:${author.foreignAuthorId}:${index}`}
        data-testid="add-result-author"
        className="flex items-center justify-between gap-3 p-3 rounded-md bg-slate-200/50 dark:bg-zinc-800/50 hover:bg-slate-200 dark:hover:bg-zinc-800"
      >
        <div className="min-w-0">
          <div className="font-medium text-sm">{author.authorName}</div>
          <div className="text-xs text-fg-muted flex flex-wrap gap-x-3">
            {author.disambiguation && (
              // An authority file (BnF, BNE) gives life dates and an occupation
              // here, not the author's top work (#4730).
              authorityFileProviders.has(author.metadataProvider ?? '')
                ? <span>{author.disambiguation}</span>
                : <span>{t('addToLibrary.topWork')} {author.disambiguation}</span>
            )}
            {author.statistics?.bookCount ? <span title={t('addToLibrary.booksTooltip')}>{t('addToLibrary.books', { count: author.statistics.bookCount })}</span> : null}
            {author.ratingsCount ? <span>{t('addToLibrary.ratings', { count: author.ratingsCount })}</span> : null}
            {mismatch && <span className="text-warning">{t('addToLibrary.resultProvider', { provider: providerDisplayName(mismatch) })}</span>}
          </div>
        </div>
        {author.libraryAuthorId ? (
          <div className="flex items-center gap-2 flex-shrink-0">
            <span className={badgeClass}>{t('addToLibrary.inLibrary')}</span>
            {!isRequester && <a
              href={`${basePath()}/author/${author.libraryAuthorId}`}
              aria-label={t('addToLibrary.openAuthor', { name: author.authorName })}
              className={openClass}
            >
              {t('addToLibrary.open')}
            </a>}
          </div>
        ) : (
          <button
            type="button"
            onClick={() => setSelected({ kind: 'author', author })}
            aria-label={t('addToLibrary.selectAuthor', { name: author.authorName })}
            className={selectClass}
          >
            {t('addToLibrary.select')}
          </button>
        )}
      </div>
    )
  }

  const renderBookRow = (book: Book, index: number) => {
    const canAdd = !!book.foreignBookId
    return (
      <div
        key={`book:${book.foreignBookId}:${index}`}
        data-testid="add-result-book"
        className="flex items-center gap-3 p-3 rounded-md bg-slate-200/50 dark:bg-zinc-800/50 hover:bg-slate-200 dark:hover:bg-zinc-800"
      >
        <CoverImage src={book.imageUrl} alt="" className="w-14 h-20 object-cover rounded flex-shrink-0"
          fallback={
            <div aria-hidden="true" className="w-14 h-20 rounded bg-slate-300 dark:bg-zinc-800 flex-shrink-0" />
          }
        />
        <div className="flex-1 min-w-0">
          <div className="font-medium text-sm truncate">{book.title}</div>
          {book.author?.authorName && (
            <div className="text-xs text-fg-muted">{book.author.authorName}</div>
          )}
          {book.releaseDate && (
            <div className="text-xs text-fg-muted">{calendarYear(book.releaseDate)}</div>
          )}
          <BookRating book={book} withCount className="block text-xs text-fg-muted" />
        </div>
        {book.libraryBookId ? (
          <div className="flex items-center gap-2 flex-shrink-0">
            <span className={badgeClass}>{t('addToLibrary.inLibrary')}</span>
            {!isRequester && <a
              href={`${basePath()}/book/${book.libraryBookId}`}
              aria-label={t('addToLibrary.openBook', { title: book.title })}
              className={openClass}
            >
              {t('addToLibrary.open')}
            </a>}
          </div>
        ) : (
          <button
            type="button"
            onClick={() => setSelected({ kind: 'book', book })}
            disabled={!canAdd}
            aria-label={canAdd ? t('addToLibrary.selectBook', { title: book.title }) : undefined}
            className={selectClass}
            title={!canAdd ? t('addToLibrary.idMissing') : undefined}
          >
            {t('addToLibrary.select')}
          </button>
        )}
      </div>
    )
  }

  return (
    <div className="modal-overlay fixed inset-0 bg-black/60 flex items-center justify-center p-4 z-50" onClick={onClose}>
      <div {...panelProps} className="bg-slate-100 dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded-lg w-full max-w-lg shadow-2xl modal-max-h flex flex-col" onClick={e => e.stopPropagation()}>
        <div className="p-4 border-b border-slate-200 dark:border-zinc-800">
          <h3 id="add-to-library-title" className="text-lg font-semibold">{t('addToLibrary.title')}</h3>
          <p className="text-xs text-fg-muted mt-0.5">{t(description)}</p>
        </div>

        {selected?.kind === 'author' ? (
          <AddAuthorConfirm
            author={selected.author}
            defaults={authorDefaults}
            primaryProvider={primaryProvider}
            onBack={() => setSelected(null)}
            onClose={onClose}
            onAdded={author => { onAdded({ kind: 'author', author }); onClose() }}
            onRequested={r => { onRequested?.(r); onClose() }}
          />
        ) : selected?.kind === 'book' ? (
          <AddBookConfirm
            book={selected.book}
            searchedISBN={searchedISBN}
            onBack={() => setSelected(null)}
            onClose={onClose}
            onAdded={book => { onAdded({ kind: 'book', book }); onClose() }}
            onRequested={r => { onRequested?.(r); onClose() }}
          />
        ) : selected?.kind === 'manual' ? (
          // An author search names the author; an ISBN, ASIN or Hardcover
          // link is no title.
          <AddManualBook
            initialTitle={mode === 'author' || isIdentifierQuery(query.trim()) ? '' : query.trim()}
            initialAuthor={mode === 'author' ? query.trim() : ''}
            onBack={() => setSelected(null)}
            onClose={onClose}
            onAdded={book => { onAdded({ kind: 'book', book }); onClose() }}
          />
        ) : <>
          <div className="p-4 flex-1 overflow-y-auto">
            <div className="flex gap-2">
              <input
                enterKeyHint="search"
                type="text"
                value={query}
                onChange={e => setQuery(e.target.value)}
                onKeyDown={e => e.key === 'Enter' && void search()}
                placeholder={placeholder}
                className="flex-1 min-w-0 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm"
                autoFocus
              />
              <button
                type="button"
                onClick={() => void search()}
                disabled={searching || !query.trim()}
                className={`px-4 py-2 ${primaryFill} disabled:opacity-50 disabled:cursor-not-allowed rounded-md text-sm font-medium`}
              >
                {searching ? t('addToLibrary.searching') : t('common.search')}
              </button>
            </div>

            <div className="mt-3 flex flex-wrap gap-1" role="group" aria-label={t('addToLibrary.filter.label')}>
              {filterOptions.map(({ value, label, count }) => (
                <button
                  key={value}
                  type="button"
                  aria-pressed={filter === value}
                  onClick={() => setFilter(value)}
                  className={`touch-target px-3 py-1 rounded-full text-xs font-medium border ${filter === value
                    ? 'bg-accent-fill border-accent-fill text-on-fill'
                    : 'border-slate-300 dark:border-zinc-700 text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-200/60 dark:hover:bg-zinc-800/60'}`}
                >
                  {label}{count !== null && ` (${count})`}
                </button>
              ))}
            </div>

            <div className="mt-4 space-y-2 max-h-[50dvh] overflow-y-auto">
              {rows.map((row, i) => {
                if (row.kind === 'author') return renderAuthorRow(row.author, i)
                if (row.kind === 'book') return renderBookRow(row.book, i)
                return (
                  <div key="divider" role="separator" className="flex items-center gap-2 pt-2 text-xs font-medium uppercase tracking-wide text-fg-muted">
                    <span>{t('addToLibrary.booksDivider')}</span>
                    <span className="flex-1 border-t border-slate-300 dark:border-zinc-700" />
                  </div>
                )
              })}
              {hiddenCount > 0 && !showHidden && (
                <button
                  type="button"
                  onClick={() => setShowHidden(true)}
                  className="touch-target w-full px-3 py-2 rounded-md border border-slate-300 dark:border-zinc-700 text-xs font-medium text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-200/60 dark:hover:bg-zinc-800/60 transition-colors"
                >
                  {t('addToLibrary.showHiddenResults', { count: hiddenCount })}
                </button>
              )}
              {partialError && (
                <p className="text-xs text-warning text-center py-2">{t('addToLibrary.partialError', { error: partialError })}</p>
              )}
              {searchError && (
                <p role="alert" className="text-sm text-danger text-center py-4">{t('addToLibrary.searchError', { error: searchError })}</p>
              )}
              {searched && !hasRows && hiddenCount === 0 && !searching && !searchError && (
                <p className="text-sm text-fg-muted text-center py-4">{t('addToLibrary.noResults')}</p>
              )}
              {noteLines.length > 0 && (
                <div role="status" data-testid="provider-note" className="text-xs text-fg-muted text-center pb-2 space-y-1">
                  {noteLines.map(line => <p key={line}>{line}</p>)}
                </div>
              )}
            </div>
          </div>

          <div className="p-4 border-t border-slate-200 dark:border-zinc-800 flex justify-end gap-2">
            {/* A requester asks for books the admin adds, so has no book of
                their own to type in. */}
            {!isRequester && (
              <button
                type="button"
                onClick={() => setSelected({ kind: 'manual' })}
                title={t('addToLibrary.manual.openHint')}
                className="mr-auto px-4 py-2 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white"
              >
                {t('addToLibrary.manual.open')}
              </button>
            )}
            <button type="button" onClick={onClose} className="px-4 py-2 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white">{t('common.cancel')}</button>
          </div>
        </>}
      </div>
    </div>
  )
}
