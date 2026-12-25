import { useEffect, useRef, useState, useCallback } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, ApiError, Book, SearchResult } from '../api/client'
import { useConfirmDialog } from '../components/useConfirmDialog'
import { confirmPackGrab, grabErrorText, grabWithForceConfirm } from '../util/forceGrab'
import { calendarYear, formatCalendarDate } from '../util/calendarDate'
import PackLabel from '../components/PackLabel'
import ReleaseNarration from '../components/ReleaseNarration'
import ReleaseSwarm from '../components/ReleaseSwarm'
import { SoulseekBadge, SoulseekDetail, isSoulseek } from '../components/SoulseekRelease'
import BulkActionBar from '../components/BulkActionBar'
import ImportHints from '../components/ImportHints'
import Pagination from '../components/Pagination'
import { useServerPagination } from '../components/usePagination'
import { oneOf, useListParams, useUrlSearchInput } from '../components/useListParams'
import FilterBar from '../components/FilterBar'
import { FilterGroup } from '../components/FilterPopover'
import { SkeletonRows } from '../components/Skeleton'
import EmptyState from '../components/EmptyState'
import Checkbox from '../components/Checkbox'
import { usePolling } from '../components/usePolling'
import { safeHref } from '../util/safeHref'
import { formatBytes } from '../util/format'
import { searchRefusalMessage } from '../util/autoGrabRefusal'
import CoverImage from '../components/CoverImage'
import { btn, btnSize, primaryFill } from '../components/buttons'
import Alert from '../components/Alert'
import SourcesStatus, { SourcesPhase } from '../components/SourcesStatus'
import { beginSearch, runTwoPhaseSearch } from '../util/twoPhaseSearch'
import { FilteredResultsSection } from './BookDetailPage'
import { errorText } from '../util/errorText'
import CoverPlaceholder from '../components/CoverPlaceholder'
import { useIsAdmin } from '../auth/AuthContext'

// Shared grid template so the header row and every list row line up exactly.
// columns: checkbox · cover · title+author · format · actions
// Below sm the fixed format and action columns left the title about 13px at
// 375px, so a phone gets three columns and the format and actions move to a
// second line under the title (see ROW_CONTROLS). The format column fits the
// longest format name in every locale ("📖 Libro electrónico") plus the room
// index.css keeps for the select's arrow (#3148). Selects keep their own size
// on touch screens too (#3081), so one width serves both.
const ROW_GRID = 'grid grid-cols-[1.5rem_2rem_minmax(0,1fr)] sm:grid-cols-[1.5rem_2rem_1fr_9rem_8.5rem] items-center gap-x-3 gap-y-1.5 sm:gap-3'
// Holds the format select and the actions. A flex line spanning the cover and
// title columns on a phone; display: contents from sm, so its two children
// drop back into their own grid columns.
const ROW_CONTROLS = 'col-start-2 col-span-2 flex flex-wrap items-center gap-2 sm:contents'

// Query-string keys and their defaults; defaults stay out of the URL.
const LIST_DEFAULTS = { q: '', excluded: '', media: '', sort: 'title-az', upcoming: '', noAudio: '' }
const SORT_MODES = ['title-az', 'title-za', 'date-new', 'date-old', 'author-az', 'author-za'] as const
const MEDIA_FILTERS = ['', 'ebook', 'audiobook', 'both'] as const
// Upcoming books (#2523) are held out of the scheduled search until their release date.
const UPCOMING_FILTERS = ['', 'only', 'hide'] as const
// Wanted audiobooks whose Hardcover record lists editions and none are audiobooks (#4687).
const NO_AUDIO_FILTERS = ['', 'only', 'hide'] as const

// The panel is kept short: ten indexer rows and ten Soulseek rows. A single
// cut of the whole list hid every Soulseek row behind a book with ten or more
// indexer hits, because the Soulseek phase appends after the indexer rows.
const PANEL_ROWS = 10
function visibleResults(results: SearchResult[]): SearchResult[] {
  return [
    ...results.filter(r => !isSoulseek(r)).slice(0, PANEL_ROWS),
    ...results.filter(isSoulseek).slice(0, PANEL_ROWS),
  ]
}

export default function WantedPage() {
  const { t } = useTranslation()
  const { confirm, confirmDialog } = useConfirmDialog()
  const isAdmin = useIsAdmin()

  // The current page of wanted books, and how many match the search in all.
  const [books, setBooks] = useState<Book[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [searchingId, setSearchingId] = useState<number | null>(null)
  const [results, setResults] = useState<SearchResult[]>([])
  // Releases the relevance and language filters dropped (#2334, #3364).
  const [filtered, setFiltered] = useState<SearchResult[]>([])
  const [filteredTotal, setFilteredTotal] = useState<number | undefined>(undefined)
  const [showResults, setShowResults] = useState<number | null>(null)
  // The Soulseek phase of the search behind showResults (#4604).
  const [sourcesPhase, setSourcesPhase] = useState<SourcesPhase>('idle')
  const searchAbort = useRef<AbortController | null>(null)
  useEffect(() => () => searchAbort.current?.abort(), [])
  // Page, search and the excluded toggle live in the URL so going back from a
  // book lands on the same page of the same list (#3052).
  const list = useListParams(LIST_DEFAULTS)
  const updateList = list.update
  // The box follows every keystroke; the URL, and with it the server query,
  // catches up once typing pauses, replacing the entry rather than pushing one
  // per keystroke.
  const commitSearch = useCallback((q: string) => updateList({ q, page: null }, { replace: true }), [updateList])
  const [search, setSearch] = useUrlSearchInput(list.values.q, commitSearch)
  const [grabbingGuid, setGrabbingGuid] = useState<string | null>(null)
  const [grabbedGuid, setGrabbedGuid] = useState<string | null>(null)
  const [unmonitoringId, setUnmonitoringId] = useState<number | null>(null)
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set())
  const [bulkBusy, setBulkBusy] = useState(false)
  const showExcluded = list.values.excluded === '1'
  const setShowExcluded = (next: boolean) => updateList({ excluded: next ? '1' : null })
  const [toast, setToast] = useState<{ message: string; success: boolean } | null>(null)
  const [uploadingId, setUploadingId] = useState<number | null>(null)
  const epubPicker = useRef<HTMLInputElement>(null)
  const epubTarget = useRef<Book | null>(null)

  // Set-state-after-unmount guard for the fetches and the poll, which outlive
  // any one effect.
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  // The post-grab "Grabbed" pause (#3607); cleared on unmount so it cannot
  // fire into a page that is gone.
  const grabTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)
  useEffect(() => () => {
    if (grabTimerRef.current) clearTimeout(grabTimerRef.current)
  }, [])

  // The query a total belongs to, minus the page. The snap back to the last
  // page may only use a total fetched for the query on screen (see BooksPage).
  const searchQuery = list.values.q
  const sort = oneOf(list.values.sort, SORT_MODES, 'title-az')
  const mediaFilter = oneOf(list.values.media, MEDIA_FILTERS, '')
  const upcomingFilter = oneOf(list.values.upcoming, UPCOMING_FILTERS, '')
  const noAudioFilter = oneOf(list.values.noAudio, NO_AUDIO_FILTERS, '')
  const queryKey = JSON.stringify([searchQuery, showExcluded, sort, mediaFilter, upcomingFilter, noAudioFilter])
  const [totalKey, setTotalKey] = useState<string | null>(null)
  const { page, pageSize, paginationProps } = useServerPagination(total, 50, 'wanted', {
    page: list.page,
    setPage: list.setPage,
    ready: totalKey === queryKey,
  })

  // The server pages and searches (limit, offset, search), so a library with
  // thousands of wanted books is not serialised on every 5 second poll. Each
  // request takes a number and only the newest may set state: a response that
  // lands after a page change, a newer poll or an unmount is dropped.
  const loadRequestRef = useRef(0)
  const fetchPage = useCallback(() => {
    const request = ++loadRequestRef.current
    return api.listWantedPage({
      limit: pageSize,
      offset: (page - 1) * pageSize,
      search: searchQuery || undefined,
      includeExcluded: showExcluded,
      mediaType: mediaFilter || undefined,
      // The server's default is title order; only send a choice.
      sort: sort === 'title-az' ? undefined : sort,
      upcoming: upcomingFilter || undefined,
      noAudioEdition: noAudioFilter || undefined,
    }).then(({ items, total }) => {
      if (request !== loadRequestRef.current || !mounted.current) return
      setBooks(items)
      setTotal(total)
      setTotalKey(queryKey)
    })
  }, [page, pageSize, searchQuery, showExcluded, sort, mediaFilter, upcomingFilter, noAudioFilter, queryKey])

  const load = () => {
    fetchPage().catch(console.error).finally(() => { if (mounted.current) setLoading(false) })
  }

  useEffect(() => {
    fetchPage()
      .catch(console.error)
      .finally(() => { if (mounted.current) setLoading(false) })
  }, [fetchPage])

  // Poll the wanted list so background auto-grabs (and books leaving as they
  // import) show up without a manual reload (#1161). Mirrors QueuePage's 5s
  // poll. Skips a tick while the user is mid-interaction, a results panel open
  // or a grab/search running, so the list doesn't reshuffle under them.
  //
  // That interaction state used to sit in the effect's deps, which tore the
  // timer down and restarted the 5s window on every hover; usePolling holds the
  // callback in a ref, so the timer survives and only the tick is skipped
  // (#2360). It also pauses entirely while the tab is hidden.
  usePolling(() => {
    if (showResults !== null || grabbingGuid !== null || searchingId !== null || uploadingId !== null) return
    fetchPage().catch(() => {})
  }, 5000)

  useEffect(() => {
    if (!toast) return
    const timer = setTimeout(() => setToast(null), 2500)
    return () => clearTimeout(timer)
  }, [toast])

  const showToast = useCallback((message: string, success = false) => { setToast({ message, success }) }, [])

  const uploadEpub = async (book: Book, files: FileList | null) => {
    if (!files?.length || uploadingId !== null) return
    const file = files[0]
    if (files.length !== 1 || !/\.epub$/i.test(file.name)) {
      showToast(t('wanted.uploadEpubFile'))
      return
    }
    if (file.size > 32 * 1024 * 1024) {
      showToast(t('wanted.uploadEpubSize'))
      return
    }
    setUploadingId(book.id)
    try {
      const result = await api.uploadEpub(book.id, file)
      if (mounted.current) {
        showToast(t(result.status === 'handed-off' ? 'wanted.uploadEpubHandedOff' : 'wanted.uploadEpubSuccess', { title: book.title }), true)
        fetchPage().catch(console.error)
      }
    } catch (err) {
      if (mounted.current) showToast(errorText(err, t('wanted.uploadEpubFailed')))
    } finally {
      if (mounted.current) setUploadingId(null)
    }
  }

  const searchBook = async (book: Book) => {
    // A search for another row, or leaving the page, aborts the one in flight,
    // which also cancels the server's pending Soulseek search.
    const slot = beginSearch(searchAbort)
    setSearchingId(book.id)
    setSourcesPhase('idle')
    // The panel of an earlier search is closed, as the book page clears its
    // list when a new search starts: it would otherwise stay up with a
    // Soulseek part the abort just cancelled.
    setShowResults(null)
    await runTwoPhaseSearch({
      slot,
      fetchPhase: (sources, signal) => api.searchBook(book.id, { sources, signal }),
      onView: (view, stage) => {
        setResults(view.results)
        setFiltered(view.filtered)
        setFilteredTotal(view.filteredTotal)
        if (stage === 1) {
          setShowResults(book.id)
          setSearchingId(null)
        }
      },
      onPhase: setSourcesPhase,
      onFailure: err => {
        console.error(err)
        setSearchingId(null)
      },
    })
  }

  const changeMediaType = async (book: Book, mediaType: 'ebook' | 'audiobook' | 'both') => {
    try {
      const updated = await api.updateBook(book.id, { mediaType })
      setBooks(books.map(b => b.id === book.id ? updated : b))
    } catch (err) {
      alert(errorText(err, t('wanted.updateFailed', 'Failed to update')))
    }
  }

  const unmonitor = async (book: Book) => {
    setUnmonitoringId(book.id)
    const prev = books
    const prevTotal = total
    setBooks(books.filter(b => b.id !== book.id))
    setTotal(Math.max(0, total - 1))
    try {
      await api.updateBook(book.id, { monitored: false })
    } catch {
      setBooks(prev)
      setTotal(prevTotal)
      showToast(t('wanted.unmonitorReverted', 'Couldn\'t update wanted list — reverted.'))
    } finally {
      setUnmonitoringId(null)
    }
  }

  const grab = async (result: SearchResult, book: Book) => {
    // The search this list came from. If another row is searched while the
    // grab runs, the grab must not cancel that one.
    const searchAtGrab = searchAbort.current
    if (result.pack && !await confirmPackGrab(result, confirm, t)) return
    setGrabbingGuid(result.guid)
    try {
      const dl = await grabWithForceConfirm({
        guid: result.guid,
        title: result.title,
        nzbUrl: result.nzbUrl,
        size: result.size,
        bookId: book.id,
        indexerId: result.indexerId ?? undefined,
        protocol: result.protocol,
        // The result's own media type wins over the book's 'both' (#2933).
        mediaType: result.mediaType || book.mediaType,
      }, confirm, t)
      if (!dl) return
      setGrabbedGuid(result.guid)
      // The panel closes after the pause below, so a Soulseek answer still on
      // its way has nothing to be added to: cancel it and drop the status line.
      if (searchAbort.current === searchAtGrab) {
        searchAbort.current?.abort()
        searchAbort.current = null
        setSourcesPhase('idle')
      }
      if (grabTimerRef.current) clearTimeout(grabTimerRef.current)
      grabTimerRef.current = setTimeout(() => {
        grabTimerRef.current = null
        setShowResults(null)
        setGrabbedGuid(null)
        load()
      }, 1200)
    } catch (err: unknown) {
      alert(grabErrorText(err, t))
    } finally {
      setGrabbingGuid(null)
    }
  }

  // This page's loaded ids, in order, handed to BookDetailPage as router
  // state (#2548) for Previous/Next; see BookNavState there. Scoped to this
  // page, the slice the server returned, which matches the "only as far as
  // what's currently loaded" rule used by BooksPage/AuthorDetailPage.
  const pageItems = books
  const pageItemIds = pageItems.map(b => b.id)

  // A selection only means something on the page it was made on.
  useEffect(() => { setSelectedIds(new Set()) }, [list.page, queryKey])

  const allPageSelected = pageItems.length > 0 && pageItems.every(b => selectedIds.has(b.id))
  const somePageSelected = pageItems.some(b => selectedIds.has(b.id)) && !allPageSelected

  useEffect(() => {
    document.title = `${t('nav.wanted', 'Wanted')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  const toggleSelect = (id: number) => {
    setSelectedIds(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  const selectAllOnPage = () => setSelectedIds(new Set(pageItems.map(b => b.id)))
  const clearSelection = () => setSelectedIds(new Set())

  const runBulk = async (action: Parameters<typeof api.bulkActionWanted>[1]) => {
    if (selectedIds.size === 0) return
    setBulkBusy(true)
    try {
      const res = await api.bulkActionWanted([...selectedIds], action)
      // Nothing was searched because automatic grabbing is off (#2669) or no
      // download client is enabled (#4656). Say which and keep the selection,
      // so pressing Search again after fixing it does not mean re-picking
      // every book.
      const refusal = searchRefusalMessage(res, t)
      if (refusal) {
        showToast(refusal)
        return
      }
      clearSelection()
      load()
    } catch (err) {
      alert(errorText(err, t('common.bulkActionFailed', 'Bulk action failed')))
    } finally {
      setBulkBusy(false)
    }
  }


  // Rows on this page whose author is unmonitored (#4535). Only the page is
  // known here: the server marks authorUnmonitored on the rows it returns, so
  // the notice and its action cover this page, not every page of the list.
  const unmonitoredRows = pageItems.filter(b => b.authorUnmonitored)
  const unmonitoredAuthorIds = [...new Set(unmonitoredRows.map(b => b.authorId))]

  const monitorAuthors = async () => {
    const ids = unmonitoredAuthorIds
    if (ids.length === 0) return
    if (!await confirm({
      title: t('common.confirmTitle'),
      body: t('wanted.monitorAuthorsConfirm', {
        count: ids.length,
        defaultValue_one: 'Monitor {{count}} author from this page? Their other wanted books, including ones on other pages, are then searched automatically, but only while automatic grabbing is on and only for books that are wanted and monitored. A monitored author also joins the daily profile refresh. Authors that are not on this page are not changed.',
        defaultValue: 'Monitor {{count}} authors from this page? Their other wanted books, including ones on other pages, are then searched automatically, but only while automatic grabbing is on and only for books that are wanted and monitored. Monitored authors also joins the daily profile refresh. Authors that are not on this page are not changed.',
      }),
      confirmLabel: t('wanted.monitorAuthorsConfirmLabel', 'Monitor'),
    })) return
    setBulkBusy(true)
    try {
      const outcomes = await Promise.allSettled(ids.map(id => api.updateAuthor(id, { monitored: true })))
      const done = outcomes.filter(o => o.status === 'fulfilled').length
      // A 404 means the author is gone or this user may not write it (the
      // server returns the same 404 for both; the flag is computed for every
      // author, the write is checked per owner), so the wording covers both.
      const denied = outcomes.filter(o => o.status === 'rejected' && o.reason instanceof ApiError && o.reason.status === 404).length
      const failed = outcomes.length - done - denied
      if (done < outcomes.length) {
        showToast(t('wanted.monitorAuthorsPartial', {
          done, total: outcomes.length, denied, failed,
          defaultValue: 'Monitored {{done}} of {{total}} authors. {{denied}} not found or not yours to change, {{failed}} failed.',
        }))
      }
      load()
    } finally {
      setBulkBusy(false)
    }
  }

  const searchPage = async () => {
    if (pageItems.length === 0) return
    if (!await confirm({
      title: t('common.confirmTitle'),
      body: t('wanted.searchPageConfirm', {
        count: pageItems.length,
        defaultValue_one: 'Search indexers for the {{count}} book on this page?',
        defaultValue: 'Search indexers for the {{count}} books on this page?',
      }),
      confirmLabel: t('common.search'),
    })) return
    setBulkBusy(true)
    try {
      const res = await api.bulkActionWanted(pageItemIds, 'search')
      const refusal = searchRefusalMessage(res, t)
      if (refusal) {
        showToast(refusal)
        return
      }
      load()
    } catch (err) {
      alert(err instanceof Error ? err.message : 'Bulk action failed')
    } finally {
      setBulkBusy(false)
    }
  }

  return (
    <div className={selectedIds.size > 0 ? 'pb-16' : ''}>
      {confirmDialog}
      {toast && (
        <div role={toast.success ? 'status' : 'alert'} className={`fixed bottom-safe-6 right-safe-6 z-50 px-4 py-2.5 rounded-lg shadow-lg text-sm font-medium animate-fade-in ${toast.success ? primaryFill : 'bg-danger-fill text-on-fill'}`}>
          {toast.message}
        </div>
      )}
      {isAdmin && (
        <input
          ref={epubPicker}
          type="file"
          accept=".epub,application/epub+zip"
          aria-label={t('wanted.uploadEpub')}
          hidden
          onChange={event => {
            const book = epubTarget.current
            if (book) void uploadEpub(book, event.currentTarget.files)
            event.currentTarget.value = ''
            epubTarget.current = null
          }}
        />
      )}

      {/* Page header: title and the one page-level action. Searching every
          row's indexers one Search button at a time does not scale to a
          backlog of thousands; this searches the rows on screen, which the
          filters below decide. */}
      <div className="flex flex-wrap items-center gap-3 mb-3">
        <h2 className="text-xl font-semibold text-slate-800 dark:text-zinc-200">{t('wanted.title')}</h2>
        {pageItems.length > 0 && (
          <button
            type="button"
            onClick={searchPage}
            disabled={bulkBusy}
            className={`ml-auto ${btn.primary} ${btnSize.md}`}
            title={t('wanted.searchPageHint', 'Search indexers for every book on this page. Narrow the list with the filters first.')}
          >
            {/* The scope is in the label, not only the tooltip: this searches the
                books on screen, not every wanted book. */}
            {t('wanted.searchPage', { count: pageItems.length, defaultValue: 'Search this page ({{count}})' })}
          </button>
        )}
      </div>

      <FilterBar
        search={{ value: search, onChange: setSearch, placeholder: t('wanted.searchPlaceholder') }}
        sort={{
          value: sort,
          onChange: next => updateList({ sort: next, page: null }),
          label: t('books.sortLabel'),
          options: [
            { value: 'title-az' as const, label: t('books.sortTitleAZ') },
            { value: 'title-za' as const, label: t('books.sortTitleZA') },
            { value: 'date-new' as const, label: t('books.sortNewest') },
            { value: 'date-old' as const, label: t('books.sortOldest') },
            { value: 'author-az' as const, label: t('books.sortAuthorAZ') },
            { value: 'author-za' as const, label: t('books.sortAuthorZA') },
          ],
        }}
        filters={{
          activeCount: [mediaFilter, upcomingFilter, noAudioFilter, showExcluded ? '1' : ''].filter(Boolean).length,
          content: (
            <>
              <FilterGroup
                label={t('books.typeLabel')}
                value={mediaFilter}
                onChange={next => updateList({ media: next, page: null })}
                options={[
                  { value: '' as const, label: t('common.all') },
                  { value: 'ebook' as const, label: `📖 ${t('common.ebook')}`, ariaLabel: t('common.ebook') },
                  { value: 'audiobook' as const, label: `🎧 ${t('common.audiobook')}`, ariaLabel: t('common.audiobook') },
                  { value: 'both' as const, label: `📖🎧 ${t('common.both')}`, ariaLabel: t('common.both') },
                ]}
              />
              <FilterGroup
                label={t('wanted.upcomingLabel')}
                value={upcomingFilter}
                onChange={next => updateList({ upcoming: next, page: null })}
                options={[
                  { value: '' as const, label: t('common.all') },
                  { value: 'only' as const, label: t('wanted.upcomingOnly') },
                  { value: 'hide' as const, label: t('wanted.upcomingHide') },
                ]}
              />
              <FilterGroup
                label={t('wanted.noAudiobookEditionLabel')}
                value={noAudioFilter}
                onChange={next => updateList({ noAudio: next, page: null })}
                options={[
                  { value: '' as const, label: t('common.all') },
                  { value: 'only' as const, label: t('wanted.noAudiobookEditionOnly') },
                  { value: 'hide' as const, label: t('wanted.noAudiobookEditionHide') },
                ]}
              />
              {/* Excluded books are hidden by default. Showing them widens the
                  list, so it lives with the filters as a facet with an
                  explicit "Hidden" default rather than as a loose checkbox. */}
              <FilterGroup
                label={t('wanted.excludedLabel', 'Excluded books')}
                value={showExcluded ? 'show' : ''}
                onChange={next => setShowExcluded(next === 'show')}
                options={[
                  { value: '' as const, label: t('wanted.excludedHidden', 'Hidden') },
                  { value: 'show' as const, label: t('wanted.showExcluded') },
                ]}
              />
            </>
          ),
        }}
        chips={[
          ...(mediaFilter ? [{ key: 'media', label: t(`common.${mediaFilter}`), onClear: () => updateList({ media: null, page: null }) }] : []),
          ...(upcomingFilter ? [{ key: 'upcoming', label: upcomingFilter === 'only' ? t('wanted.upcomingOnly') : t('wanted.upcomingHide'), onClear: () => updateList({ upcoming: null, page: null }) }] : []),
          ...(noAudioFilter ? [{ key: 'noAudio', label: noAudioFilter === 'only' ? t('wanted.noAudiobookEditionOnly') : t('wanted.noAudiobookEditionHide'), onClear: () => updateList({ noAudio: null, page: null }) }] : []),
          ...(showExcluded ? [{ key: 'excluded', label: t('wanted.showExcluded'), onClear: () => setShowExcluded(false) }] : []),
        ]}
        summary={loading ? '' : t('books.countLabel', { count: total, defaultValue: '{{count}} books' })}
      />

      {!loading && unmonitoredRows.length > 0 && (
        <Alert
          tier="warning"
          testId="wanted-unmonitored-banner"
          className="mb-3"
          title={t('wanted.unmonitoredAuthorsTitle', {
            count: unmonitoredRows.length,
            defaultValue_one: '{{count}} book on this page is for an unmonitored author',
            defaultValue: '{{count}} books on this page are for unmonitored authors',
          })}
          actions={
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 pointer-coarse:gap-y-3">
              <Link
                to="/authors"
                data-testid="wanted-view-unmonitored-authors"
                onClick={() => {
                  try { localStorage.setItem('bindery.filter.authors.monitored', 'unmonitored') } catch { /* ignore */ }
                }}
                className="touch-target text-xs underline hover:no-underline"
              >
                {t('wanted.viewUnmonitoredAuthors', 'View unmonitored authors')}
              </Link>
              <button
                type="button"
                data-testid="wanted-monitor-authors"
                onClick={monitorAuthors}
                disabled={bulkBusy}
                className={`touch-target ${btn.secondary} ${btnSize.sm}`}
              >
                {t('wanted.monitorAuthors', {
                  count: unmonitoredAuthorIds.length,
                  defaultValue_one: 'Monitor {{count}} author on this page',
                  defaultValue: 'Monitor {{count}} authors on this page',
                })}
              </button>
            </div>
          }
        >
          <div className="text-xs">
            {t('wanted.unmonitoredAuthorsBody', 'Bindery never searches for a book on its own while its author is not monitored. You can still search each one by hand.')}
          </div>
        </Alert>
      )}

      {loading ? (
        <SkeletonRows />
      ) : total === 0 && !searchQuery && !mediaFilter && !upcomingFilter && !noAudioFilter ? (
        <EmptyState title={t('wanted.empty')}>
          <ImportHints />
        </EmptyState>
      ) : total === 0 ? (
        <EmptyState variant="no-match" title={t('wanted.noMatch')} />
      ) : (
        <div className="border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 overflow-hidden">
          {/* Column-header row with select-all checkbox */}
          <div className={`${ROW_GRID} px-3 py-2 border-b border-slate-200 dark:border-zinc-800 bg-slate-200/60 dark:bg-zinc-800/60 text-[11px] font-medium uppercase tracking-wide text-fg-muted`}>
            <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><Checkbox
              checked={allPageSelected}
              indeterminate={somePageSelected}
              onChange={select => (select ? selectAllOnPage() : clearSelection())}
              label={t('common.selectAllPage')}
            /></label>
            <span aria-hidden />
            <span>{t('wanted.colTitleAuthor')}</span>
            <span className="hidden sm:block">{t('wanted.colFormat')}</span>
            <span className="hidden sm:block text-right">{t('wanted.colActions')}</span>
          </div>

          {pageItems.map((book, i) => {
            const isSelected = selectedIds.has(book.id)
            const year = calendarYear(book.releaseDate)
            const authorName = book.author?.authorName
            return (
              <div key={book.id} className={i < pageItems.length - 1 ? 'border-b border-slate-200 dark:border-zinc-800' : ''}>
                <div className={`${ROW_GRID} px-3 py-1.5 transition-colors ${
                  isSelected
                    ? 'bg-row-selected'
                    : 'hover:bg-slate-200/50 dark:hover:bg-zinc-800/50'
                }`}>
                  {/* selection */}
                  <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><Checkbox
                    checked={isSelected}
                    onChange={() => toggleSelect(book.id)}
                    label={t('wanted.selectBook', { title: book.title })}
                  /></label>

                  {/* uniform cover slot */}
                  <CoverImage loading="lazy" decoding="async" src={book.imageUrl} alt="" className="w-8 h-11 object-cover rounded bg-slate-200 dark:bg-zinc-800"
                    fallback={<CoverPlaceholder id={book.id} title={book.title} size="xs" className="w-8 h-11 rounded" />}
                  />

                  {/* title + author · year */}
                  <div className="min-w-0">
                    <Link
                      to={`/book/${book.id}`}
                      // hopDepth: 1 — first hop into a book detail page from
                      // this list, not a further Previous/Next chain hop.
                      state={{ ids: pageItemIds, index: i, hopDepth: 1 }}
                      className="block [overflow-wrap:anywhere] sm:truncate text-sm font-medium text-slate-800 dark:text-zinc-200 hover:text-accent-text transition-colors"
                    >
                      {book.title}
                    </Link>
                    {isAdmin && !book.ebookFilePath && book.mediaType !== 'audiobook' && (
                      <button
                        type="button"
                        disabled={uploadingId !== null}
                        title={t('wanted.uploadEpubHint')}
                        aria-label={t('wanted.uploadEpubForBook', { title: book.title })}
                        className="touch-target rounded-sm text-xs text-fg-muted underline underline-offset-2 hover:text-accent-text disabled:opacity-50"
                        onClick={() => {
                          epubTarget.current = book
                          epubPicker.current?.click()
                        }}
                        onDragOver={event => event.preventDefault()}
                        onDrop={event => {
                          event.preventDefault()
                          void uploadEpub(book, event.dataTransfer.files)
                        }}
                      >
                        {uploadingId === book.id ? t('wanted.uploadingEpub') : t('wanted.uploadEpub')}
                      </button>
                    )}
                    {/* The padding, undone by the negative margin, leaves the
                        author link's focus ring room inside the truncate box,
                        which would otherwise clip it (#3237). */}
                    <div className="truncate p-1 -m-1 text-xs text-fg-muted">
                      {authorName ? (
                        <Link
                          to={`/author/${book.authorId}`}
                          className="hover:text-accent-text transition-colors rounded-sm"
                        >
                          {authorName}
                        </Link>
                      ) : (
                        <span>{t('wanted.authorUnknown')}</span>
                      )}
                      {year != null && <span> · {year}</span>}
                    </div>
                    {book.searchHeldUntil && (
                      <div className="truncate text-[10px] text-info" data-testid="wanted-upcoming">
                        {t('wanted.upcomingNote', { date: formatCalendarDate(book.searchHeldUntil) ?? '' })}
                      </div>
                    )}
                    {book.authorUnmonitored && (
                      <div className="truncate text-[10px] text-warning" data-testid="wanted-author-unmonitored">
                        <span aria-hidden="true">⚠ </span>
                        {t('wanted.authorNotMonitored', 'Author not monitored')}
                      </div>
                    )}
                    {book.noAudiobookEdition && (
                      <div className="truncate text-[10px] text-fg-muted" data-testid="wanted-no-audiobook-edition">
                        {t('wanted.noAudiobookEditionNote')}
                      </div>
                    )}
                  </div>

                  <div className={ROW_CONTROLS} data-testid="wanted-row-controls">
                    {/* format control: compact select, still changes the value */}
                    <div className="min-w-28 flex-1 sm:min-w-0 sm:flex-none">
                      <select
                        value={book.mediaType || 'ebook'}
                        onChange={e => changeMediaType(book, e.target.value as 'ebook' | 'audiobook' | 'both')}
                        className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded text-[11px] px-1.5 py-0.5 pointer-coarse:min-h-11"
                        aria-label={t('wanted.changeFormat', { title: book.title })}
                        title={t('wanted.changeFormat', { title: book.title })}
                      >
                        <option value="ebook">{t('books.mediaEbook')}</option>
                        <option value="audiobook">{t('books.mediaAudiobook')}</option>
                        <option value="both">{t('books.mediaBoth')}</option>
                      </select>
                      {book.mediaType === 'both' && (
                        <div className="mt-0.5 text-[10px] text-fg-muted truncate">
                          {book.ebookFilePath ? t('wanted.ebookDone') : t('wanted.ebookNeeded')}
                          {' · '}
                          {book.audiobookFilePath ? t('wanted.audiobookDone') : t('wanted.audiobookNeeded')}
                        </div>
                      )}
                    </div>

                    {/* actions */}
                    <div className="flex items-center justify-end gap-1.5">
                      {book.excluded && (
                        <span className="px-1.5 py-0.5 rounded text-[10px] font-medium bg-warning-marker/20 text-warning-strong">
                          {t('wanted.excluded')}
                        </span>
                      )}
                      <button
                        type="button"
                        onClick={() => unmonitor(book)}
                        disabled={unmonitoringId === book.id}
                        className={`touch-target ${btn.ghost} px-2 py-1 text-xs`}
                        title={t('wanted.unmonitorHint')}
                      >
                        {unmonitoringId === book.id ? '…' : t('common.unmonitor')}
                      </button>
                      <button
                        type="button"
                        onClick={() => searchBook(book)}
                        // Not while the page-level search runs: the same book
                        // would be sent twice.
                        disabled={searchingId === book.id || bulkBusy}
                        className={`touch-target ${btn.secondary} px-2 py-1 text-xs`}
                      >
                        {searchingId === book.id ? t('wanted.searching') : t('common.search')}
                      </button>
                    </div>
                  </div>
                </div>

                {showResults === book.id && results.length === 0 && sourcesPhase !== 'pending' && (
                  <div className="px-3 pb-2 text-xs text-fg-muted">
                    {filtered.length > 0
                      ? t('bookDetail.noResultsFiltered', { count: filteredTotal ?? filtered.length })
                      : t('wanted.noIndexerResults')}
                  </div>
                )}

                {showResults === book.id && results.length > 0 && (
                  <div className="px-3 pb-2 space-y-1">
                    {visibleResults(results).map(r => (
                      <div key={r.guid} className="flex items-center justify-between p-2 bg-slate-200/50 dark:bg-zinc-800/50 rounded text-xs">
                        <div className="min-w-0 mr-3">
                          <span className="flex items-center gap-1.5 min-w-0">
                            {isSoulseek(r) && <SoulseekBadge />}
                            <PackLabel marker={r.pack} />
                            <ReleaseNarration narrators={r.narrators} editionType={r.editionType} />
                            <span className="truncate block">{r.title}</span>
                          </span>
                          <span className="text-fg-muted truncate block">
                            {r.indexerName} &middot; {formatBytes(r.size)}{!isSoulseek(r) && <> &middot; {t('search.grabs', { n: r.grabs, defaultValue: '{{n}} grabs' })}</>}
                            <ReleaseSwarm seeders={r.seeders} peers={r.peers} />
                            {isSoulseek(r) && <SoulseekDetail r={r} />}
                            {safeHref(r.infoUrl) && (
                              <>
                                {' '}&middot;{' '}
                                <a
                                  href={safeHref(r.infoUrl)}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  className="text-info hover:underline"
                                >
                                  ↗ {t('search.indexerLink', 'indexer')}
                                </a>
                              </>
                            )}
                            {r.language && (
                              <span className="ml-1.5 inline-block px-1 py-0 rounded bg-slate-300 dark:bg-zinc-700 text-[9px] font-medium uppercase tracking-wide">{r.language}</span>
                            )}
                          </span>
                        </div>
                        <button
                          type="button"
                          onClick={() => grab(r, book)}
                          disabled={grabbingGuid === r.guid || grabbedGuid === r.guid}
                          className={`touch-target px-2 py-2 rounded text-[10px] font-medium flex-shrink-0 touch-manipulation transition-colors disabled:cursor-default ${
                            grabbedGuid === r.guid
                              ? 'bg-success-fill text-on-fill'
                              : grabbingGuid === r.guid
                              ? 'bg-success-fill-hover text-white/80'
                              : `${primaryFill}`
                          }`}
                        >
                          {grabbedGuid === r.guid ? t('wanted.grabbed') : grabbingGuid === r.guid ? t('wanted.grabbing') : t('wanted.grab')}
                        </button>
                      </div>
                    ))}
                  </div>
                )}

                {(showResults === book.id || searchingId === book.id) && (
                  // Mounted when the search starts, before any text, so a
                  // screen reader announces the pending line when it appears.
                  <div className="px-3">
                    <SourcesStatus phase={showResults === book.id ? sourcesPhase : 'idle'} />
                  </div>
                )}

                {showResults === book.id && filtered.length > 0 && (
                  <div className="px-3 pb-2">
                    <FilteredResultsSection
                      filtered={filtered}
                      total={filteredTotal}
                      bookMediaType={book.mediaType}
                      grabbing={grabbingGuid}
                      onGrab={r => grab(r, book)}
                    />
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}

      <Pagination {...paginationProps} />

      <BulkActionBar
        count={selectedIds.size}
        onClear={clearSelection}
        busy={bulkBusy}
        actions={[
          { label: t('common.search'), onClick: () => runBulk('search') },
          { label: t('common.unmonitor'), onClick: () => runBulk('unmonitor') },
          {
            label: t('common.blocklist'),
            // Blocklisting marks each book skipped and unmonitored, so it
            // leaves Wanted and is never searched again: the confirmation
            // names how many.
            onClick: async () => {
              if (!await confirm({
                title: t('common.confirmTitle'),
                body: t('wanted.blocklistSelectedConfirm', {
                  count: selectedIds.size,
                  defaultValue_one: 'Blocklist {{count}} book? It is marked skipped, leaves Wanted and is not searched again.',
                  defaultValue: 'Blocklist {{count}} books? They are marked skipped, leave Wanted and are not searched again.',
                }),
                confirmLabel: t('common.blocklist'),
              })) return
              await runBulk('blocklist')
            },
            variant: 'danger',
          },
        ]}
      />
    </div>
  )
}
