import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, Book, HistoryEvent, SearchResult, SearchDebug } from '../../api/client'
import { useConfirmDialog } from '../../components/useConfirmDialog'
import { confirmPackGrab, grabErrorText, grabWithForceConfirm } from '../../util/forceGrab'
import { searchRefusalMessage } from '../../util/autoGrabRefusal'
import { beginSearch, runTwoPhaseSearch } from '../../util/twoPhaseSearch'
import type { SourcesPhase } from '../../components/SourcesStatus'

interface Options {
  book: Book | null
  isAdmin: boolean
  setBook: (book: Book) => void
  setEvents: (events: HistoryEvent[]) => void
  setError: (error: string | null) => void
  forceConfirm: ReturnType<typeof useConfirmDialog>['confirm']
}

// The interactive search, the automatic search and grabbing a release.
export function useBookSearch({ book, isAdmin, setBook, setEvents, setError, forceConfirm }: Options) {
  const { t } = useTranslation()
  const [searching, setSearching] = useState(false)
  const [autoSearching, setAutoSearching] = useState(false)
  const [autoSearchNotice, setAutoSearchNotice] = useState<string | null>(null)
  // The automatic search's outcome, shown beside its button. The banner below
  // the header card sat under the fold on a phone, so the click looked dead.
  const [autoSearchStatus, setAutoSearchStatus] = useState<{ ok: boolean; text: string } | null>(null)
  const [results, setResults] = useState<SearchResult[] | null>(null)
  // Releases the relevance and language filters dropped (#2334).
  const [filtered, setFiltered] = useState<SearchResult[]>([])
  const [filteredTotal, setFilteredTotal] = useState<number | undefined>(undefined)
  const [searchDebug, setSearchDebug] = useState<SearchDebug | null>(null)
  // The Soulseek phase of the interactive search (#4604): the indexer results
  // show first, and this says whether slskd is still being asked.
  const [sourcesPhase, setSourcesPhase] = useState<SourcesPhase>('idle')
  // The search in flight. A new search, or leaving the page, aborts it, which
  // also cancels the server's pending Soulseek search, and a late answer from
  // an aborted search is dropped by the checks in runSearch.
  const searchAbort = useRef<AbortController | null>(null)
  useEffect(() => () => searchAbort.current?.abort(), [])
  // #1636: the results of an interactive search render below the metadata
  // sections, often well below the fold, and a sweep can take 10 to 18
  // seconds. revealResults is set when a search finishes so the effect below
  // can scroll the results region into view once React has rendered it.
  const searchResultsRef = useRef<HTMLDivElement>(null)
  const [revealResults, setRevealResults] = useState(false)
  // Set when the reader scrolls on their own while the search runs. They
  // went somewhere on purpose, so the finished search must not pull them
  // back. Input events rather than 'scroll', because clearing the previous
  // results shortens the page and the browser's own scroll clamp fires
  // 'scroll' with no reader involved.
  const userScrolledDuringSearch = useRef(false)
  const [hasIndexers, setHasIndexers] = useState<boolean | null>(null)
  const [grabbing, setGrabbing] = useState<string | null>(null)
  // A failed grab is said next to the results it came from, not in the page
  // banner above the fold.
  const [grabError, setGrabError] = useState<string | null>(null)

  const runSearch = async () => {
    if (!book) return
    const slot = beginSearch(searchAbort)
    setSourcesPhase('idle')
    setSearching(true)
    setResults(null)
    setFiltered([])
    setFilteredTotal(undefined)
    setSearchDebug(null)
    setError(null)
    // A leftover "automatic search started" banner over a fresh list of
    // releases reads as if the automatic run produced the list (#2668).
    setAutoSearchNotice(null)
    setAutoSearchStatus(null)
    // GET /indexer is admin only, so a user role account never asks, and a
    // failed list only loses the "no indexers" hint, never the results.
    const seen: { indexers: Awaited<ReturnType<typeof api.listIndexers>> | null } = { indexers: null }
    await runTwoPhaseSearch({
      slot,
      fetchPhase: async (sources, signal) => {
        if (sources === 'only') return api.searchBook(book.id, { sources, signal })
        const [r, list] = await Promise.all([
          api.searchBook(book.id, { sources, signal }),
          isAdmin ? api.listIndexers().catch(() => null) : Promise.resolve(null),
        ])
        seen.indexers = list
        return r
      },
      onView: (view, stage) => {
        setResults(view.results)
        setFiltered(view.filtered)
        setFilteredTotal(view.filteredTotal)
        setSearchDebug(view.debug)
        if (stage === 2) return
        setHasIndexers(seen.indexers === null ? null : seen.indexers.length > 0)
        setRevealResults(true)
        setSearching(false)
      },
      onPhase: setSourcesPhase,
      onFailure: e => {
        setError(e instanceof Error ? e.message : t('bookDetail.searchFailed'))
        setSearching(false)
      },
    })
  }

  useEffect(() => {
    if (!searching) return
    userScrolledDuringSearch.current = false
    const scrollKeys = new Set(['ArrowDown', 'ArrowUp', 'PageDown', 'PageUp', 'Home', 'End', ' '])
    const onScrollIntent = () => { userScrolledDuringSearch.current = true }
    const onKey = (e: KeyboardEvent) => { if (scrollKeys.has(e.key)) onScrollIntent() }
    window.addEventListener('wheel', onScrollIntent, { passive: true })
    window.addEventListener('touchmove', onScrollIntent, { passive: true })
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('wheel', onScrollIntent)
      window.removeEventListener('touchmove', onScrollIntent)
      window.removeEventListener('keydown', onKey)
    }
  }, [searching])

  useEffect(() => {
    if (!revealResults) return
    setRevealResults(false)
    if (userScrolledDuringSearch.current) return
    const el = searchResultsRef.current
    // jsdom and some older engines have no scrollIntoView.
    if (!el || typeof el.scrollIntoView !== 'function') return
    // Fully on screen: scrolling would only move the page for nothing. A top
    // edge just above the fold is not enough, since the message under it is
    // still hidden. 'nearest' moves only as far as needed, and 'auto' jumps
    // (no smooth scroll CSS is set), so the answer is in view the moment it
    // lands. 'instant' would throw in some older browsers.
    const { top, bottom } = el.getBoundingClientRect()
    if (top >= 0 && bottom <= window.innerHeight) return
    el.scrollIntoView({ block: 'nearest', behavior: 'auto' })
  }, [revealResults])

  // #2668 (ThatDeltaGuy): the automatic counterpart of runSearch above. That
  // one is POST /book/{id}/search, which returns releases and grabs nothing,
  // so the book page had no way to start the search that picks and grabs by
  // itself. This posts the book's single id to the bulk endpoint, which is the
  // only API entry point into scheduler.SearchAndGrabBook and already carries
  // the ownership check and the auto-grab refusal (see api/bulk.ts).
  const finishedRunMessage = async (runId: string): Promise<string | null> => {
    // Up to 3 looks about 300 ms apart, stopping at the first finished state.
    let run: Awaited<ReturnType<typeof api.getSearchRun>> | null = null
    for (let i = 0; i < 3; i++) {
      if (i > 0) await new Promise(r => setTimeout(r, 300))
      run = await api.getSearchRun(runId).catch(() => null)
      if (!run || run.state === 'finished') break
    }
    if (!run || run.state !== 'finished') return null
    // Every format the book needs already has a download on its way, for
    // example one handed to an external importer that no scan has matched
    // yet, so nothing was searched (#4257). Such a row does not clear by
    // itself, so name both ways out instead of saying "started".
    if (run.outcome === 'download in flight') return t('bookDetail.autoSearchInFlight')
    // The indexers answered, but nothing they returned could go to an enabled
    // client: the protocol has no client (usenet releases with only a torrent
    // client), or no client of that protocol is eligible for this format
    // (#4656). These are the scheduler's OutcomeNoClientFor* strings.
    if (run.outcome === 'no download client for protocol') return t('bookDetail.autoSearchNoClientForProtocol')
    if (run.outcome === 'no eligible download client for media type') return t('bookDetail.autoSearchNoClientForFormat')
    // 'no results' is the outcome of a run that asked its indexers and got
    // nothing, which is also what no enabled indexer looks like. Skips
    // (unmonitored, auto-grab off, not searched) and failures keep "started".
    if (run.outcome !== 'no results') return null
    try {
      const list = await api.listIndexers()
      if (list.some(i => i.enabled)) return null
      return t(list.length === 0 ? 'bookDetail.autoSearchNoIndexers' : 'bookDetail.autoSearchAllIndexersDisabled')
    } catch {
      // A 403 for a non admin, or any other failure: say nothing new.
      return null
    }
  }

  const runAutoSearch = async () => {
    if (!book) return
    setAutoSearching(true)
    setAutoSearchNotice(null)
    setAutoSearchStatus(null)
    setError(null)
    try {
      const res = await api.searchBookAutomatic(book.id)
      // Automatic grabbing being off, or no download client being enabled
      // (#4656), is not a failure of this book's search, it is a setting to
      // change, so it gets its own wording. The generic bulk message tells
      // the reader to open a single book and search there, which is exactly
      // where this button lives, so the single book wording is used
      // (#2669 copy, #2668 button). The interactive Search stays available.
      const refusal = searchRefusalMessage(res, t, true)
      if (refusal) {
        setAutoSearchStatus({ ok: false, text: refusal })
        return
      }
      const item = res.results[String(book.id)]
      if (item && !item.ok) {
        throw new Error(item.error || t('bookDetail.autoSearchFailed'))
      }
      // The search runs after the response, so "started" is only true if an
      // indexer exists to ask. Look at the run a few times (it may still be
      // queued), and only when it finished having found nothing check the
      // real enabled count: the run's own indexer count includes disabled
      // ones. Any failure here keeps the "started" wording.
      if (item?.runId) {
        const msg = await finishedRunMessage(item.runId)
        if (msg) {
          setAutoSearchStatus({ ok: false, text: msg })
          return
        }
      }
      setAutoSearchStatus({ ok: true, text: t('bookDetail.autoSearchStarted') })
    } catch (e) {
      setAutoSearchStatus({ ok: false, text: e instanceof Error ? e.message : t('bookDetail.autoSearchFailed') })
    } finally {
      setAutoSearching(false)
    }
  }

  const grab = async (r: SearchResult) => {
    if (!book) return
    // The search this list came from. If the user starts another while the
    // grab runs, the grab must not cancel it or clear its list.
    const searchAtGrab = searchAbort.current
    if (r.pack && !await confirmPackGrab(r, forceConfirm, t)) return
    setGrabbing(r.guid)
    setGrabError(null)
    try {
      const dl = await grabWithForceConfirm({
        guid: r.guid,
        title: r.title,
        nzbUrl: r.nzbUrl,
        size: r.size,
        bookId: book.id,
        indexerId: r.indexerId ?? undefined,
        protocol: r.protocol,
        // The result's own media type, not the book's (#2933). A dual-format
        // book is 'both', which matches no client category, so an audiobook
        // grabbed from the Audiobooks group of a combined search landed in the
        // ebook category. The groups above are built from r.mediaType, so
        // this is the format the user picked; single-format searches leave it
        // unset and the book's own type is the answer.
        mediaType: r.mediaType || book.mediaType,
      }, forceConfirm, t)
      if (!dl) return
      // Refresh book + history
      const [b, h] = await Promise.all([
        api.getBook(book.id),
        api.listHistory({ bookId: book.id }),
      ])
      setBook(b)
      setEvents(h.items)
      if (searchAbort.current === searchAtGrab) {
        setResults(null)
        setFiltered([])
        setFilteredTotal(undefined)
        // The list is gone, so a Soulseek answer still on its way has nothing
        // to be added to: cancel it and drop the status line.
        searchAbort.current?.abort()
        searchAbort.current = null
        setSourcesPhase('idle')
      }
    } catch (e) {
      setGrabError(grabErrorText(e, t))
    } finally {
      setGrabbing(null)
    }
  }

  return {
    searching,
    autoSearching,
    autoSearchNotice,
    setAutoSearchNotice,
    autoSearchStatus,
    results,
    filtered,
    filteredTotal,
    searchDebug,
    sourcesPhase,
    searchResultsRef,
    hasIndexers,
    grabbing,
    grabError,
    runSearch,
    runAutoSearch,
    grab,
  }
}
