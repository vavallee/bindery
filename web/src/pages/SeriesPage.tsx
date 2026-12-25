import { useEffect, useState } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, MediaType, Series, SeriesHardcoverDiff, SeriesHardcoverDiffBook, SeriesHardcoverLink, SeriesHardcoverSearchResult, SystemStatus } from '../api/client'
import { hardcoverSeriesUrl } from '../util/metadataSource'
import { calendarYear } from '../util/calendarDate'
import { foldedIncludes } from '../util/foldForSearch'
import AddSeriesBookModal from '../components/AddSeriesBookModal'
import HardcoverSeriesLinkModal from '../components/HardcoverSeriesLinkModal'
import SeriesNameModal from '../components/SeriesNameModal'
import HardcoverSeriesAddSearch from '../components/HardcoverSeriesAddSearch'
import MergeSeriesModal from '../components/MergeSeriesModal'
import SeriesDuplicates from '../components/SeriesDuplicates'
import { btn, btnSize, primaryFill } from '../components/buttons'
import { useIsAdmin } from '../auth/AuthContext'
import Switch from '../components/Switch'
import { useConfirmDialog } from '../components/useConfirmDialog'
import CoverImage from '../components/CoverImage'
import CoverPlaceholder from '../components/CoverPlaceholder'
import { SkeletonRows } from '../components/Skeleton'
import EmptyState from '../components/EmptyState'

// Series page filters (#2871). Each is computed from the series list the page
// already loaded; none of them marks, monitors, searches or fills anything.
const SERIES_FILTERS = ['all', 'missing', 'complete', 'unlinked', 'shortlisted'] as const
type SeriesFilter = typeof SERIES_FILTERS[number]

function parseSeriesFilter(raw: string | null): SeriesFilter {
  return SERIES_FILTERS.find(f => f === raw) ?? 'all'
}

// Which missing books the Missing filter counts (#2871), kept in `?missing=`.
// 'all' is every gap, as before. 'released' counts only books dated on or
// before today; 'upcoming' counts the rest. A book with no release date counts
// as upcoming, not released: the case the issue names is an unpublished volume
// known only by a working title, which has no date yet. The two scopes split
// the local gaps between them, but a series' count is not a sum: it is the
// larger of its local gaps and its Hardcover missing books, and the unopened
// Hardcover estimate has no dates, so it sits in neither scope. A linked series
// whose only gaps come from that estimate shows under All and under neither
// Released nor Upcoming until its card is opened.
const MISSING_SCOPES = ['all', 'released', 'upcoming'] as const
type MissingScope = typeof MISSING_SCOPES[number]

function parseMissingScope(raw: string | null): MissingScope {
  return MISSING_SCOPES.find(m => m === raw) ?? 'all'
}

// releaseDate is a UTC timestamp; its date part is compared as text against
// today's UTC date, the same comparison AuthorDetailPage's published filter
// uses, so the two pages agree on what is out. "Today" is the UTC date, not
// the viewer's: away from UTC a book dated today or tomorrow can change scope
// up to a day before or after the viewer's own midnight.
function inMissingScope(releaseDate: string | undefined, scope: MissingScope, today: string): boolean {
  if (scope === 'all') return true
  const released = !!releaseDate && releaseDate.slice(0, 10) <= today
  return scope === 'released' ? released : !released
}

// Book count filter (#3317), kept in `?size=`. Computed from series.books.length
// alone, so a one book series can be told from a longer one without a fetch.
const SERIES_SIZES = ['any', 'single', 'multi'] as const
type SeriesSize = typeof SERIES_SIZES[number]

function parseSeriesSize(raw: string | null): SeriesSize {
  return SERIES_SIZES.find(z => z === raw) ?? 'any'
}

// How many of a series' split edition parts (#3048) are still monitored, which
// is what the unmonitor action would change.
function monitoredSplitParts(series: Series): number {
  const parts = new Set(series.splitEditionPartBookIds ?? [])
  return (series.books ?? []).filter(b => parts.has(b.bookId) && b.book?.monitored).length
}

// The counts behind a series card's "N missing" badge, and the only place they
// are computed, so the Missing and Complete filters cannot disagree with the
// badge the user is looking at. With enhanced Hardcover on, the badge can count
// catalogue books that are not in the library: the exact figure from the diff
// once the card has been opened, otherwise the estimate from the linked
// series' book count. Both come from data already on the page; the filters
// never fetch a diff per series to decide.
//
// scopedMissingCount is the same figure narrowed to a missing scope. Local gaps
// carry their own release date. Hardcover books not in the library have a date
// only in the diff, so a scoped count uses the diff once the card has been
// opened; the unopened estimate is a bare number with no dates behind it and
// is left out of both scoped counts rather than guessed into one of them.
// gapCount, hardcoverMissingCount and displayMissingCount never narrow: Fill
// acts on every gap whatever the scope.
function seriesMissingCounts(series: Series, enhancedHardcoverApi: boolean, diff?: SeriesHardcoverDiff, scope: MissingScope = 'all', today: string = todayUTC()) {
  const books = series.books ?? []
  // Excluded books are not a gap: counting them showed a "missing" pill
  // that Fill could not act on (#2324). Nor is a split edition part of a book
  // already in the series, which Fill skips (#3048).
  const splitParts = new Set(series.splitEditionPartBookIds ?? [])
  const gaps = books.filter(b => b.book && !(b.inLibrary ?? (b.book.status === 'imported')) && !b.book.excluded && !splitParts.has(b.bookId))
  const gapCount = gaps.length
  // A dual format book (mediaType both) with a file in the library whose status
  // is not imported yet: one format on disk. It is owned, so it is not a gap, and
  // the series still counts as complete (one definition of owned, #4217), but
  // Fill still treats it as a target (the server tests status, not files) and
  // would queue the missing format, so the card keeps Fill and says so while
  // one of these remains. A single format book that is wanted again with a file
  // is not labelled: it has no second format to fetch.
  const partialCount = books.filter(b => b.book && b.inLibrary === true && b.book.mediaType === 'both' && b.book.status !== 'imported' && !b.book.excluded && !splitParts.has(b.bookId)).length
  const hardcoverMissingEstimate = enhancedHardcoverApi ? Math.max(0, (series.hardcoverLink?.hardcoverBookCount ?? 0) - books.length) : 0
  const hardcoverMissingCount = enhancedHardcoverApi ? (diff?.missingCount ?? hardcoverMissingEstimate) : 0
  const displayMissingCount = Math.max(gapCount, hardcoverMissingCount)
  let scopedMissingCount = displayMissingCount
  if (scope !== 'all') {
    const scopedGaps = gaps.filter(b => inMissingScope(b.book?.releaseDate, scope, today)).length
    const scopedHardcover = enhancedHardcoverApi && diff
      ? diff.missing.filter(m => inMissingScope(m.releaseDate, scope, today)).length
      : 0
    scopedMissingCount = Math.max(scopedGaps, scopedHardcover)
  }
  return { gapCount, partialCount, hardcoverMissingCount, displayMissingCount, scopedMissingCount }
}

function todayUTC(): string {
  return new Date().toISOString().slice(0, 10)
}

export default function SeriesPage() {
  const { t } = useTranslation()
  // Every series change is admin only (#468); other users browse.
  const isAdmin = useIsAdmin()
  const { confirm, confirmDialog } = useConfirmDialog()
  const location = useLocation()
  const [seriesList, setSeriesList] = useState<Series[]>([])
  const [search, setSearch] = useState('')
  // The filter lives in the query string so reload and back keep it.
  const [searchParams, setSearchParams] = useSearchParams()
  const [loading, setLoading] = useState(true)
  const [expanded, setExpanded] = useState<number | null>(null)
  const [filling, setFilling] = useState<number | null>(null)
  const [applyingGenres, setApplyingGenres] = useState<number | null>(null)
  const [fillResult, setFillResult] = useState<Record<number, string>>({})
  // Format to target when adding missing Hardcover books, keyed by series id.
  // Defaults to ebook to preserve the previous add behaviour.
  const [fillMediaType, setFillMediaType] = useState<Record<number, MediaType>>({})
  const [linking, setLinking] = useState<number | null>(null)
  const [linkResult, setLinkResult] = useState<Record<number, string>>({})
  const [linkModalSeries, setLinkModalSeries] = useState<Series | null>(null)
  const [linkModalResults, setLinkModalResults] = useState<SeriesHardcoverSearchResult[]>([])
  const [diffs, setDiffs] = useState<Record<number, SeriesHardcoverDiff>>({})
  const [diffLoading, setDiffLoading] = useState<Record<number, boolean>>({})
  const [diffErrors, setDiffErrors] = useState<Record<number, string>>({})
  const [systemStatus, setSystemStatus] = useState<SystemStatus | null>(null)
  const [showAddSeries, setShowAddSeries] = useState(false)
  const [editingSeries, setEditingSeries] = useState<Series | null>(null)
  const [mergeTarget, setMergeTarget] = useState<Series | null>(null)
  const [bookModalSeries, setBookModalSeries] = useState<Series | null>(null)
  const enhancedHardcoverApi = systemStatus?.enhancedHardcoverApi ?? false

  // Keyed on the id alone, not the state object: opening a modal pushes an
  // entry with new state (useModal), which must not refetch the list or
  // re-expand the series the page was first opened on.
  const navSeriesId = (location.state as { seriesId?: number } | null)?.seriesId
  // A failed load is said as one, with a retry. Rendered as the empty state it
  // read "No series found" plus a hint that blamed the metadata provider.
  const [loadError, setLoadError] = useState<string | null>(null)
  const [loadAttempt, setLoadAttempt] = useState(0)
  useEffect(() => {
    setLoadError(null)
    // Both arrive before the list renders: the status decides the Hardcover
    // counts, the Unlinked filter and the link buttons, so a list shown first
    // would jump when it lands. A failed status does not block the list; it
    // renders as if enhanced Hardcover were off.
    Promise.all([api.listSeries(), api.status().catch(err => { console.error(err); return null })])
      .then(([list, status]) => {
        setSeriesList(list)
        if (status) setSystemStatus(status)
        if (navSeriesId) {
          setExpanded(navSeriesId)
        }
      })
      .catch(err => setLoadError(err instanceof Error ? err.message : String(err)))
      .finally(() => setLoading(false))
  }, [navSeriesId, loadAttempt])

  // Arriving with a series to open (the author page's series headings, the
  // header search) lands on its card: the list holds every series, so the
  // opened one can sit far below the top (#3457). Once, when the list is in.
  useEffect(() => {
    if (loading || !navSeriesId) return
    document.getElementById(`series-${navSeriesId}`)?.scrollIntoView?.({ block: 'start' })
  }, [loading, navSeriesId])

  useEffect(() => {
    document.title = `${t('series.title')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  const refreshSeriesList = async () => {
    const list = await api.listSeries()
    setSeriesList(list)
    return list
  }

  const handleCreateSeries = async (title: string) => {
    const series = await api.createSeries({ title })
    await refreshSeriesList()
    setExpanded(series.id)
    setShowAddSeries(false)
  }

  // A series picked from a Hardcover search arrives already linked: open it and
  // load its diff so the missing books can be added one by one. Nothing is
  // added automatically (#1706).
  // A title search or filter that hides the series just created or opened
  // would make the add look like it did nothing, so both are cleared first.
  const revealSeries = () => {
    setSearch('')
    const params = new URLSearchParams(searchParams)
    params.delete('filter')
    params.delete('size')
    params.delete('missing')
    setSearchParams(params, { replace: true })
  }

  const handleCreatedFromHardcover = async (series: Series) => {
    await refreshSeriesList()
    revealSeries()
    setExpanded(series.id)
    setShowAddSeries(false)
    void loadHardcoverDiff(series, true)
  }

  // The picked Hardcover series is already in the library: open that one.
  const handleHardcoverAlreadyAdded = async (seriesId: number) => {
    const list = await refreshSeriesList()
    revealSeries()
    setExpanded(seriesId)
    setShowAddSeries(false)
    setLinkResult(prev => ({ ...prev, [seriesId]: t('series.addFromHardcover.alreadyAdded') }))
    const existing = list.find(s => s.id === seriesId)
    if (existing) void loadHardcoverDiff(existing)
  }

  const handleRenameSeries = async (title: string) => {
    if (!editingSeries) return
    const updated = await api.updateSeries(editingSeries.id, { title })
    setSeriesList(prev => prev.map(series => series.id === updated.id ? { ...series, ...updated } : series))
    setEditingSeries(null)
  }

  // Genre override (#1446, #1709): prompt for a comma-separated list, then set
  // + lock it on every book in the series so metadata refresh keeps it. The
  // list is also stored on the series and applied to books added later.
  //
  // The prompt is seeded with the current override so it reads as an edit
  // rather than a blank slate, and submitting an empty box clears the override
  // instead of silently doing nothing — without that there is no way to undo a
  // "Set genre" from the UI.
  const applySeriesGenres = async (series: Series) => {
    const current = series.genreOverride ?? []
    const input = prompt(
      t('series.genre.prompt', { title: series.title }),
      current.join(', '),
    )
    if (input === null) return
    const genres = input.split(',').map(g => g.trim()).filter(Boolean)
    setApplyingGenres(series.id)
    try {
      if (genres.length === 0) {
        if (!series.genreOverrideSet) return
        await api.clearSeriesGenres(series.id)
        setSeriesList(prev => prev.map(s =>
          s.id === series.id ? { ...s, genreOverride: undefined, genreOverrideSet: false } : s))
        setLinkResult(prev => ({ ...prev, [series.id]: t('series.genre.removed') }))
        return
      }
      const { updated } = await api.applySeriesGenres(series.id, genres)
      setSeriesList(prev => prev.map(s =>
        s.id === series.id ? { ...s, genreOverride: genres, genreOverrideSet: true } : s))
      setLinkResult(prev => ({ ...prev, [series.id]: t('series.genre.applied', { count: updated }) }))
    } catch (err) {
      alert(err instanceof Error ? err.message : t('series.genre.failed'))
    } finally {
      setApplyingGenres(null)
    }
  }

  const deleteSeries = async (series: Series) => {
    if (!await confirm({
      title: t('series.deleteTitle'),
      body: t('series.deleteConfirm', { title: series.title }),
      confirmLabel: t('common.delete'),
    })) return
    await api.deleteSeries(series.id)
    setSeriesList(prev => prev.filter(item => item.id !== series.id))
    setDiffs(prev => {
      const next = { ...prev }
      delete next[series.id]
      return next
    })
    if (expanded === series.id) {
      setExpanded(null)
    }
  }

  const handleBookLinked = (updated: Series) => {
    setSeriesList(prev => prev.map(series => series.id === updated.id ? updated : series))
    setExpanded(updated.id)
    if (enhancedHardcoverApi && updated.hardcoverLink) {
      void loadHardcoverDiff(updated, true)
    }
  }

  const loadHardcoverDiff = async (series: Series, force = false) => {
    if (!enhancedHardcoverApi) return
    if (!series.hardcoverLink) return
    if (!force && (diffs[series.id] || diffLoading[series.id])) return
    setDiffLoading(prev => ({ ...prev, [series.id]: true }))
    setDiffErrors(prev => {
      const next = { ...prev }
      delete next[series.id]
      return next
    })
    try {
      const diff = await api.getSeriesHardcoverDiff(series.id)
      setDiffs(prev => ({ ...prev, [series.id]: diff }))
    } catch (err) {
      setDiffErrors(prev => ({ ...prev, [series.id]: err instanceof Error ? err.message : t('series.hardcover.diffFailed') }))
    } finally {
      setDiffLoading(prev => ({ ...prev, [series.id]: false }))
    }
  }

  const toggleExpanded = (series: Series) => {
    const opening = expanded !== series.id
    setExpanded(opening ? series.id : null)
    if (opening) {
      void loadHardcoverDiff(series)
    }
  }

  const toggleMonitor = async (series: Series) => {
    const next = !series.monitored
    await api.monitorSeries(series.id, next)
    setSeriesList(prev => prev.map(s => s.id === series.id ? { ...s, monitored: next } : s))
  }

  // What a monitored series adds (#2523). Saved at once, and the cached state
  // follows so the select does not snap back.
  const changeMonitorMode = async (series: Series, mode: 'upcoming' | 'all') => {
    await api.monitorSeries(series.id, true, mode)
    setSeriesList(prev => prev.map(s => s.id === series.id
      ? { ...s, monitoring: { lastCreated: 0, ...s.monitoring, mode, lastCheckAt: s.monitoring?.lastCheckAt } }
      : s))
  }

  // One line on how the last scheduled check went, or why there has not been
  // one: never checked yet, no Hardcover link, a failure.
  const checkStatusText = (series: Series): string => {
    const m = series.monitoring
    if (!m || !m.lastCheckAt) return t('series.monitoring.neverChecked')
    const when = new Date(m.lastCheckAt).toLocaleString()
    if (m.lastStatus && m.lastStatus !== 'ok') {
      return t(`series.monitoring.status.${m.lastStatus}`, { when, defaultValue: m.lastMessage || t('series.monitoring.status.failed', { when }) })
    }
    return t('series.monitoring.checked', { when, count: m.lastCreated })
  }

  const fillGaps = async (series: Series, book?: SeriesHardcoverDiffBook, mediaType?: MediaType) => {
    setFilling(series.id)
    try {
      const r = book
        ? await api.fillSeries(series.id, {
            foreignBookId: book.foreignBookId,
            providerId: book.providerId,
            position: book.position,
            ...(mediaType ? { mediaType } : {}),
          })
        : await api.fillSeriesAll(series.id, mediaType)
      // Say what the fill left out and why, or a profile that filtered every
      // missing book reads as a fill that did nothing (#2208, #3048).
      const parts = [r.queued === 0 ? t('series.fill.nothing') : t('series.fill.queued', { count: r.queued })]
      if (r.skippedByProfile) parts.push(t('series.fill.skippedByProfile', { count: r.skippedByProfile }))
      if (r.skippedSplitParts) parts.push(t('series.fill.skippedSplitParts', { count: r.skippedSplitParts }))
      setFillResult(prev => ({ ...prev, [series.id]: parts.join(', ') }))
      const list = await refreshSeriesList()
      const updated = list.find(s => s.id === series.id)
      if (enhancedHardcoverApi && updated?.hardcoverLink) {
        await loadHardcoverDiff(updated, true)
      }
    } catch {
      setFillResult(prev => ({ ...prev, [series.id]: t('series.fill.failed') }))
    } finally {
      setFilling(null)
    }
  }

  // One click cleanup for the split edition parts a fill created before the
  // series diff learned to recognise them (#3048). Unmonitors, never deletes.
  const unmonitorSplitParts = async (series: Series) => {
    if (!await confirm({
      title: t('common.confirmTitle'),
      body: t('series.splitParts.confirm'),
      confirmLabel: t('series.splitParts.unmonitor', { count: monitoredSplitParts(series) }),
    })) return
    setFilling(series.id)
    try {
      const r = await api.unmonitorSeriesSplitParts(series.id)
      setFillResult(prev => ({ ...prev, [series.id]: t('series.splitParts.done', { count: r.unmonitored }) }))
      await refreshSeriesList()
    } catch {
      setFillResult(prev => ({ ...prev, [series.id]: t('series.splitParts.failed') }))
    } finally {
      setFilling(null)
    }
  }

  const openHardcoverLink = async (series: Series) => {
    if (!enhancedHardcoverApi) return
    setLinkResult(prev => {
      const next = { ...prev }
      delete next[series.id]
      return next
    })
    if (series.hardcoverLink) {
      setLinkModalResults([])
      setLinkModalSeries(series)
      return
    }

    setLinking(series.id)
    try {
      const response = await api.autoLinkSeriesHardcover(series.id)
      const modalSeries = response.link ? { ...series, hardcoverLink: response.link } : series
      setLinkModalResults(response.candidates ?? [])
      setLinkModalSeries(modalSeries)
      if (response.link) {
        const link = response.link
        setSeriesList(prev => prev.map(s => s.id === series.id ? { ...s, hardcoverLink: link } : s))
        await loadHardcoverDiff(modalSeries, true)
      } else if (response.reason) {
        const reason = response.reason
        setLinkResult(prev => ({ ...prev, [series.id]: reason }))
      }
    } catch (err) {
      setLinkResult(prev => ({ ...prev, [series.id]: err instanceof Error ? err.message : t('series.hardcover.searchFailed') }))
    } finally {
      setLinking(null)
    }
  }

  const handleHardcoverLinked = (seriesId: number, link?: SeriesHardcoverLink) => {
    setSeriesList(prev => prev.map(series => series.id === seriesId ? { ...series, hardcoverLink: link } : series))
    if (!link) {
      setDiffs(prev => {
        const next = { ...prev }
        delete next[seriesId]
        return next
      })
      return
    }
    const series = seriesList.find(item => item.id === seriesId)
    if (enhancedHardcoverApi && series) {
      void loadHardcoverDiff({ ...series, hardcoverLink: link }, true)
    }
  }

  // Unlinked only means something when Hardcover linking is on; otherwise
  // the page shows no link controls, so a stale ?filter=unlinked shows all.
  const requestedFilter = parseSeriesFilter(searchParams.get('filter'))
  const filter: SeriesFilter = requestedFilter === 'unlinked' && !enhancedHardcoverApi ? 'all' : requestedFilter
  const availableFilters = SERIES_FILTERS.filter(f => f !== 'unlinked' || enhancedHardcoverApi)

  const selectFilter = (next: SeriesFilter) => {
    const params = new URLSearchParams(searchParams)
    if (next === 'all') params.delete('filter')
    else params.set('filter', next)
    // Every filter change starts at the All missing scope, so a scope left in
    // the URL cannot switch itself on when Missing books is picked.
    params.delete('missing')
    setSearchParams(params, { replace: true })
    // Opening a card can move it between Missing and Complete (its exact
    // Hardcover diff replaces the estimate), so the open card stays listed
    // until the user picks another filter; then the list starts clean.
    setExpanded(null)
  }

  // Only read while the Missing filter is on, where its control shows; a
  // stray ?missing= under another filter changes nothing.
  const missingScope: MissingScope = filter === 'missing' ? parseMissingScope(searchParams.get('missing')) : 'all'
  // A ?missing= that does nothing (unknown value, 'all', or under another
  // filter) is dropped from the URL rather than left to resurface later.
  const rawMissing = searchParams.get('missing')
  const strayMissing = rawMissing !== null && (requestedFilter !== 'missing' || missingScope === 'all')
  useEffect(() => {
    if (!strayMissing) return
    const params = new URLSearchParams(searchParams)
    params.delete('missing')
    setSearchParams(params, { replace: true })
  }, [strayMissing, searchParams, setSearchParams])
  const selectMissingScope = (next: MissingScope) => {
    const params = new URLSearchParams(searchParams)
    if (next === 'all') params.delete('missing')
    else params.set('missing', next)
    setSearchParams(params, { replace: true })
    setExpanded(null)
  }
  const today = todayUTC()

  const size = parseSeriesSize(searchParams.get('size'))
  const selectSize = (next: SeriesSize) => {
    const params = new URLSearchParams(searchParams)
    if (next === 'any') params.delete('size')
    else params.set('size', next)
    setSearchParams(params, { replace: true })
    setExpanded(null)
  }

  const matchesSize = (series: Series) => {
    const count = series.books?.length ?? 0
    if (size === 'single') return count === 1
    if (size === 'multi') return count >= 2
    return true
  }
  const narrowed = filter !== 'all' || size !== 'any'

  const matchesFilter = (series: Series) => {
    switch (filter) {
      case 'missing':
        return seriesMissingCounts(series, enhancedHardcoverApi, diffs[series.id], missingScope, today).scopedMissingCount > 0
      case 'complete':
        // A series with no books is not complete, it is empty.
        return (series.books?.length ?? 0) > 0 &&
          seriesMissingCounts(series, enhancedHardcoverApi, diffs[series.id]).displayMissingCount === 0
      case 'unlinked':
        return !series.hardcoverLink
      case 'shortlisted':
        return series.monitored
      default:
        return true
    }
  }

  const filteredSeries = seriesList.filter(series =>
    foldedIncludes(series.title, search) && (series.id === expanded || (matchesFilter(series) && matchesSize(series))))

  return (
    <div>
      {confirmDialog}
      <div className="flex items-center justify-between gap-3 flex-wrap mb-6">
        <h2 className="text-2xl font-bold">{t('series.title')}</h2>
        <div className="flex items-center gap-3">
          <span className="text-sm text-fg-muted">
            {!narrowed ? t('series.count', { count: seriesList.length }) : t('series.countFiltered', { shown: filteredSeries.length, total: seriesList.length })}
          </span>
          {isAdmin && (
            <button
              onClick={() => setShowAddSeries(true)}
              className={`px-4 py-2 ${primaryFill} rounded-md text-sm font-medium transition-colors`}
            >
              {t('series.addSeries')}
            </button>
          )}
        </div>
      </div>

      <div className="flex flex-col sm:flex-row gap-3 mb-4">
        <input
          enterKeyHint="search"
          type="search"
          value={search}
          onChange={e => setSearch(e.target.value)}
          aria-label={t('series.searchPlaceholder')}
          placeholder={t('series.searchPlaceholder')}
          className="flex-1 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
        />
        <div role="group" aria-label={t('series.filterLabel')} className="flex gap-1 pointer-coarse:gap-y-5 flex-wrap items-center">
          {availableFilters.map(f => (
            <button
              key={f}
              type="button"
              aria-pressed={filter === f}
              onClick={() => selectFilter(f)}
              title={f === 'missing' && enhancedHardcoverApi ? t('series.filterMissingHint') : undefined}
              className={`touch-target px-3 py-1 rounded-md text-xs font-medium transition-colors ${filter === f ? 'bg-slate-300 dark:bg-zinc-700 text-slate-900 dark:text-white' : 'text-fg-muted hover:text-slate-900 dark:hover:text-white'}`}
            >
              {t(`series.filter.${f}`)}
            </button>
          ))}
        </div>
        {filter === 'missing' && (
          <div role="group" aria-label={t('series.missingScopeLabel')} className="flex gap-1 pointer-coarse:gap-y-5 flex-wrap items-center">
            {MISSING_SCOPES.map(m => (
              <button
                key={m}
                type="button"
                aria-pressed={missingScope === m}
                onClick={() => selectMissingScope(m)}
                title={m === 'all' ? undefined : t(enhancedHardcoverApi ? 'series.missingScopeHintHardcover' : 'series.missingScopeHint')}
                className={`touch-target px-3 py-1 rounded-md text-xs font-medium transition-colors ${missingScope === m ? 'bg-slate-300 dark:bg-zinc-700 text-slate-900 dark:text-white' : 'text-fg-muted hover:text-slate-900 dark:hover:text-white'}`}
              >
                {t(`series.missingScope.${m}`)}
              </button>
            ))}
          </div>
        )}
        <div role="group" aria-label={t('series.sizeLabel')} className="flex gap-1 pointer-coarse:gap-y-5 flex-wrap items-center">
          {SERIES_SIZES.map(z => (
            <button
              key={z}
              type="button"
              aria-pressed={size === z}
              onClick={() => selectSize(z)}
              className={`touch-target px-3 py-1 rounded-md text-xs font-medium transition-colors ${size === z ? 'bg-slate-300 dark:bg-zinc-700 text-slate-900 dark:text-white' : 'text-fg-muted hover:text-slate-900 dark:hover:text-white'}`}
            >
              {t(`series.size.${z}`)}
            </button>
          ))}
        </div>
      </div>

      {/* Series that exist twice under one title (#2173). Admin only, as the
          merge is; shown once the list is in so its count does not jump. */}
      {isAdmin && !loading && !loadError && (
        <SeriesDuplicates series={seriesList} onMerged={refreshSeriesList} />
      )}

      {loading ? (
        <SkeletonRows rows={4} />
      ) : loadError ? (
        <EmptyState
          title={t('series.loadFailed', 'Could not load series')}
          hint={loadError}
          action={<button type="button" onClick={() => { setLoading(true); setLoadAttempt(n => n + 1) }} className={`${btn.secondary} ${btnSize.md}`}>{t('common.retry', 'Retry')}</button>}
        />
      ) : seriesList.length === 0 ? (
        <EmptyState title={t('series.emptyTitle')} hint={t('series.emptyHint')} />
      ) : filteredSeries.length === 0 ? (
        <div className="text-center py-16 text-fg-muted" role="status">
          <p>
            {!narrowed
              ? t('series.noMatch', { query: search })
              : search.trim()
                ? t('series.noMatchFiltered', { query: search })
                : t('series.noFilterMatch')}
          </p>
        </div>
      ) : (
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4 items-start">
          {/* items-start (#1682): CSS Grid defaults to align-items:stretch, so
              expanding one series card stretched every other card in the same
              row to match, making it hard to tell which one was actually open. */}
          {filteredSeries.map(series => {
            const books = series.books ?? []
            const bookCount = books.length
            const diff = diffs[series.id]
            // The badge follows the missing scope while it narrows the list,
            // so a card listed under "Released" says how many released books
            // it lacks, not a total that includes the ones it was listed for
            // leaving out.
            const { gapCount, partialCount, hardcoverMissingCount, scopedMissingCount: displayMissingCount } = seriesMissingCounts(series, enhancedHardcoverApi, diff, missingScope, today)
            const fillNeeded = gapCount > 0 || partialCount > 0 || hardcoverMissingCount > 0
            const splitPartIds = new Set(series.splitEditionPartBookIds ?? [])
            const splitPartsToUnmonitor = monitoredSplitParts(series)
            const isOpen = expanded === series.id
            const sortedBooks = [...books].sort((a, b) => {
              const posA = parseFloat(a.positionInSeries) || 0
              const posB = parseFloat(b.positionInSeries) || 0
              return posA - posB
            })

            return (
              <div key={series.id} id={`series-${series.id}`} className="scroll-mt-20 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 overflow-hidden">
                <div
                  className="p-4 cursor-pointer hover:bg-slate-200/50 dark:hover:bg-zinc-800/50 transition-colors"
                  onClick={() => toggleExpanded(series)}
                >
                  {/* Below sm the name gets its own line and the badges wrap
                      under it: beside them it was cut to about nine
                      characters on a phone. */}
                  <div className="flex flex-wrap sm:flex-nowrap items-start justify-between gap-x-3 gap-y-1">
                    <div className="min-w-0">
                      <h3 className="font-semibold [overflow-wrap:anywhere] sm:truncate">{series.title}</h3>
                      {series.description && (
                        <p className="text-xs text-fg-muted mt-1 line-clamp-2">{series.description}</p>
                      )}
                    </div>
                    <div className="flex-shrink-0 flex items-center gap-2">
                      {displayMissingCount > 0 && (
                        <span className="text-xs text-warning-strong bg-warning-marker/10 px-2 py-0.5 rounded-full">
                          {missingScope === 'all'
                            ? t('series.missingBadge', { count: displayMissingCount })
                            : t(`series.missingBadgeScope.${missingScope}`, { count: displayMissingCount })}
                        </span>
                      )}
                      {partialCount > 0 && (
                        <span
                          className="text-xs text-warning-strong bg-warning-marker/10 px-2 py-0.5 rounded-full"
                          title={t('series.partialHint')}
                        >
                          {t('series.partialBadge', { count: partialCount })}
                        </span>
                      )}
                      <span className="text-xs text-fg-muted bg-slate-200 dark:bg-zinc-800 px-2 py-0.5 rounded-full">
                        {t('series.bookCount', { count: bookCount })}
                      </span>
                      <span className="text-fg-muted text-xs">{isOpen ? '▲' : '▼'}</span>
                    </div>
                  </div>
                </div>

                {/* Actions row */}
                {isAdmin && (
                <div className="px-4 pb-3 flex items-center gap-3 pointer-coarse:gap-y-5 flex-wrap" onClick={e => e.stopPropagation()}>
                  {/* This flag is a shortlist marker, not a schedule. Nothing
                      reads series.monitored except this page: no job checks a
                      monitored series for new books, and Fill gaps ignores it.
                      Labelling it "Monitor series" promised recurring attention
                      the code never gave, which is what #2523 was filed about.
                      The control stays, the wording no longer overstates it. */}
                  {/* Fixed text and name, as on the Monitored switches (#4659):
                      the name starts with the visible word and adds the series
                      title, and aria-checked carries on or off. */}
                  <Switch
                    checked={series.monitored}
                    onChange={() => toggleMonitor(series)}
                    label={t('series.shortlist.onFor', 'Shortlisted, {{name}}', { name: series.title })}
                    title={t('series.shortlist.hint')}
                    className="touch-target"
                  >
                    {t('series.shortlist.on')}
                  </Switch>
                  {series.monitored && (
                    <>
                      <select
                        value={series.monitoring?.mode ?? 'upcoming'}
                        onChange={e => void changeMonitorMode(series, e.target.value as 'upcoming' | 'all')}
                        aria-label={t('series.monitoring.modeLabel')}
                        title={t('series.monitoring.modeHint')}
                        className="touch-target bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded text-xs px-1.5 py-1"
                      >
                        <option value="upcoming">{t('series.monitoring.modeUpcoming')}</option>
                        <option value="all">{t('series.monitoring.modeAll')}</option>
                      </select>
                      <span className="text-xs text-fg-muted" data-testid="series-check-status">{checkStatusText(series)}</span>
                    </>
                  )}
                  {enhancedHardcoverApi && (
                    <button
                      onClick={() => openHardcoverLink(series)}
                      disabled={linking === series.id}
                      className={`touch-target text-xs px-2.5 py-1 rounded font-medium border disabled:opacity-50 ${
                        series.hardcoverLink
                          ? 'border-info-marker/40 bg-info-marker/10 text-info-strong'
                          : 'border-warning-marker/40 bg-warning-marker/10 text-warning-strong'
                      }`}
                      title={series.hardcoverLink ? t('series.hardcover.linkedTo', { title: series.hardcoverLink.hardcoverTitle }) : t('series.hardcover.searchTitle')}
                    >
                      {linking === series.id
                        ? t('series.hardcover.searching')
                        : series.hardcoverLink
                          ? (series.hardcoverLink.linkedBy === 'auto' ? t('series.hardcover.autoLink') : t('series.hardcover.manualLink'))
                          : t('series.hardcover.search')}
                    </button>
                  )}
                  <button
                    onClick={() => setEditingSeries(series)}
                    className="touch-target text-xs px-2.5 py-1 rounded font-medium bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700"
                  >
                    {t('series.rename')}
                  </button>
                  <button
                    onClick={() => setMergeTarget(series)}
                    className="touch-target text-xs px-2.5 py-1 rounded font-medium bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700"
                    title={t('series.merge.buttonHint')}
                  >
                    {t('series.merge.button')}
                  </button>
                  {isOpen && (
                    <button
                      onClick={() => setBookModalSeries(series)}
                      className="touch-target text-xs px-2.5 py-1 rounded font-medium bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700"
                    >
                      {t('series.addBook')}
                    </button>
                  )}
                  {isOpen && (
                    <button
                      onClick={() => applySeriesGenres(series)}
                      disabled={applyingGenres === series.id}
                      className="touch-target text-xs px-2.5 py-1 rounded font-medium bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700 disabled:opacity-50"
                      title={series.genreOverrideSet
                        ? (series.genreOverride?.length
                          ? t('series.genre.activeHint', { genres: series.genreOverride.join(', ') })
                          : t('series.genre.activeHintEmpty'))
                        : t('series.genre.setHint')}
                    >
                      {applyingGenres === series.id
                        ? '…'
                        : series.genreOverrideSet ? t('series.genre.active') : t('series.genre.set')}
                    </button>
                  )}
                  <button
                    onClick={() => deleteSeries(series)}
                    className={`touch-target ${btn.danger} ${btnSize.sm}`}
                  >
                    {t('common.delete')}
                  </button>
                  {fillNeeded && (
                    <button
                      onClick={() => fillGaps(series)}
                      disabled={filling === series.id}
                      className={`touch-target ml-auto text-xs px-2.5 py-1 ${primaryFill} disabled:opacity-50 rounded font-medium`}
                    >
                      {filling === series.id ? t('series.fill.queuing') : t('series.fill.button')}
                    </button>
                  )}
                  {splitPartsToUnmonitor > 0 && (
                    <button
                      onClick={() => unmonitorSplitParts(series)}
                      disabled={filling === series.id}
                      className="touch-target text-xs px-2.5 py-1 rounded font-medium bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700 disabled:opacity-50"
                      title={t('series.splitParts.unmonitorHint')}
                    >
                      {t('series.splitParts.unmonitor', { count: splitPartsToUnmonitor })}
                    </button>
                  )}
                  {fillResult[series.id] && (
                    <span className="ml-auto text-xs text-accent-text">{fillResult[series.id]}</span>
                  )}
                  {!fillResult[series.id] && linkResult[series.id] && (
                    <span className="ml-auto text-xs text-fg-muted">{linkResult[series.id]}</span>
                  )}
                </div>
                )}

                {isOpen && bookCount > 0 && (
                  <div className="border-t border-slate-200 dark:border-zinc-800 divide-y divide-slate-200/50 dark:divide-zinc-800/50">
                    {sortedBooks.map(entry => (
                      <Link
                        key={entry.bookId}
                        to={`/book/${entry.bookId}`}
                        className="flex items-center gap-3 px-4 py-3 bg-slate-100/80 dark:bg-zinc-900/80 hover:bg-slate-200/50 dark:hover:bg-zinc-800/50 transition-colors"
                      >
                        <span className="text-xs text-fg-muted w-10 flex-shrink-0 font-mono">
                          #{entry.positionInSeries || '?'}
                        </span>
                        <CoverImage loading="lazy" decoding="async"
                          src={entry.book?.imageUrl}
                          alt={entry.book?.title}
                          className="w-8 h-10 object-cover rounded flex-shrink-0"
                          fallback={<CoverPlaceholder id={entry.bookId} title={entry.book?.title ?? ''} size="xs" className="w-8 h-10 rounded flex-shrink-0" />}
                        />
                        <div className="min-w-0">
                          <p className="text-sm font-medium truncate">
                            {entry.book?.title ?? t('series.bookFallback', { id: entry.bookId })}
                          </p>
                          {entry.book?.releaseDate && (
                            <p className="text-xs text-fg-muted">
                              {calendarYear(entry.book.releaseDate)}
                            </p>
                          )}
                        </div>
                        <span className="ml-auto flex items-center gap-1 flex-shrink-0">
                          {entry.book?.status && (
                            <span
                              title={entry.inLibrary && entry.book.mediaType === 'both' && entry.book.status !== 'imported' ? t('series.partialHint') : undefined}
                              className={`text-xs px-2 py-0.5 rounded ${
                              entry.book.status === 'imported'
                                ? 'bg-success-marker/20 text-success-strong'
                                : entry.book.status === 'wanted'
                                ? 'bg-warning-marker/20 text-warning-strong'
                                : 'bg-slate-300 dark:bg-zinc-700 text-fg-muted dark:text-zinc-300'
                            }`}>
                              {t(`bookStatus.${entry.book.status}`, { defaultValue: entry.book.status })}
                            </span>
                          )}
                          {entry.book?.excluded && (
                            <span className="text-xs px-2 py-0.5 rounded bg-warning-marker/20 text-warning-strong">
                              {t('series.excluded')}
                            </span>
                          )}
                          {splitPartIds.has(entry.bookId) && (
                            <span
                              className="text-xs px-2 py-0.5 rounded bg-slate-300 dark:bg-zinc-700 text-fg-muted dark:text-zinc-300"
                              title={t('series.splitParts.badgeHint')}
                            >
                              {t('series.splitParts.badge')}
                            </span>
                          )}
                        </span>
                      </Link>
                    ))}
                  </div>
                )}

                {isOpen && bookCount === 0 && (
                  <div className="border-t border-slate-200 dark:border-zinc-800 px-4 py-3 text-sm text-fg-muted">
                    {t('series.noBooks')}
                  </div>
                )}

                {isOpen && enhancedHardcoverApi && series.hardcoverLink && (
                  <div className="border-t border-slate-200 dark:border-zinc-800 bg-slate-100/80 dark:bg-zinc-900/80">
                    <div className="px-4 py-3 flex items-center justify-between gap-3">
                      <div className="min-w-0">
                        <p className="text-sm font-medium truncate">{t('series.hardcover.heading', { title: series.hardcoverLink.hardcoverTitle })}</p>
                        <p className="text-xs text-fg-muted">
                          {diff ? t('series.hardcover.diffSummary', { present: diff.presentCount, missing: diff.missingCount }) : t('series.hardcover.checking')}
                        </p>
                        {/* Way back to the record this series is linked to
                            (#1708). Absent until the slug is known, because
                            hardcover.app does not route series on the numeric
                            id Bindery stores. */}
                        {hardcoverSeriesUrl(series.hardcoverLink.hardcoverSlug) && (
                          <a
                            href={hardcoverSeriesUrl(series.hardcoverLink.hardcoverSlug)!}
                            target="_blank"
                            rel="noopener noreferrer"
                            onClick={e => e.stopPropagation()}
                            className="text-xs text-info hover:underline mt-0.5 inline-block"
                          >
                            {t('common.viewOnSource', { source: 'Hardcover' })}
                          </a>
                        )}
                      </div>
                      {isAdmin && (diff?.missingCount ?? 0) > 0 && (
                        <div className="flex items-center gap-2 flex-shrink-0">
                          <select
                            aria-label={t('series.hardcover.formatLabel')}
                            value={fillMediaType[series.id] ?? 'ebook'}
                            onChange={e => setFillMediaType(prev => ({ ...prev, [series.id]: e.target.value as MediaType }))}
                            disabled={filling === series.id}
                            className="text-xs bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 disabled:opacity-50 pointer-coarse:min-h-11"
                            title={t('series.hardcover.formatTitle')}
                          >
                            <option value="ebook">📖 {t('common.ebook')}</option>
                            <option value="audiobook">🎧 {t('common.audiobook')}</option>
                            <option value="both">📖🎧 {t('common.both')}</option>
                          </select>
                          <button
                            onClick={() => fillGaps(series, undefined, fillMediaType[series.id] ?? 'ebook')}
                            disabled={filling === series.id}
                            className={`touch-target text-xs px-2.5 py-1 ${primaryFill} disabled:opacity-50 rounded font-medium`}
                          >
                            {filling === series.id ? t('series.fill.queuing') : t('series.hardcover.addAll')}
                          </button>
                        </div>
                      )}
                    </div>
                    {diffLoading[series.id] && (
                      <div className="px-4 pb-3 text-sm text-fg-muted">{t('series.hardcover.loadingBooks')}</div>
                    )}
                    {diffErrors[series.id] && (
                      <div className="px-4 pb-3 text-sm text-danger">{diffErrors[series.id]}</div>
                    )}
                    {diff && diff.missing.length > 0 && (
                      <div className="px-4 pb-4 space-y-2">
                        {diff.missing.slice(0, 8).map(book => {
                          const rowClass = 'flex items-center gap-3 p-3 rounded-md bg-slate-200/50 dark:bg-zinc-800/50'
                          const rowInner = (
                            <>
                              <span className="text-xs text-fg-muted w-10 flex-shrink-0 font-mono">
                                #{book.position || '?'}
                              </span>
                              <CoverImage loading="lazy" decoding="async" src={book.imageUrl} alt={book.title} className="w-8 h-10 object-cover rounded flex-shrink-0"
                                fallback={<CoverPlaceholder id={book.localBookId ?? `hc-${book.foreignBookId}`} title={book.title} size="xs" className="w-8 h-10 rounded flex-shrink-0" />}
                              />
                              <div className="min-w-0">
                                <p className="text-sm font-medium truncate">{book.title}</p>
                                {book.authorName && <p className="text-xs text-fg-muted truncate">{book.authorName}</p>}
                              </div>
                            </>
                          )
                          // When the missing catalog book maps to an existing library book,
                          // link the row to that book page instead of showing the "add" button.
                          if (book.localBookId != null) {
                            return (
                              <Link
                                key={`${book.foreignBookId}-${book.position}`}
                                to={`/book/${book.localBookId}`}
                                className={`${rowClass} hover:bg-slate-300/50 dark:hover:bg-zinc-700/50 transition-colors`}
                              >
                                {rowInner}
                              </Link>
                            )
                          }
                          return (
                            <div key={`${book.foreignBookId}-${book.position}`} className={rowClass}>
                              {rowInner}
                              {isAdmin && <button
                                onClick={() => fillGaps(series, book, fillMediaType[series.id] ?? 'ebook')}
                                disabled={filling === series.id}
                                className={`touch-target ml-auto text-xs px-2.5 py-1 ${primaryFill} disabled:opacity-50 rounded font-medium flex-shrink-0`}
                                title={t('series.hardcover.addTitle')}
                              >
                                {filling === series.id ? '…' : t('series.hardcover.add')}
                              </button>}
                            </div>
                          )
                        })}
                        {diff.missing.length > 8 && (
                          <p className="text-xs text-fg-muted px-1">{t('series.hardcover.moreMissing', { count: diff.missing.length - 8 })}</p>
                        )}
                      </div>
                    )}
                    {/* #2524: a split edition (e.g. "Part 1"/"Part 2") of a book
                        already present is not a missing volume, so it is never
                        counted or offered an add button — just linked to the
                        whole work that covers it. Collapsed by default since
                        this is the exception, not the thing a user came to
                        check. */}
                    {diff && diff.covered.length > 0 && (
                      <details className="px-4 pb-4">
                        <summary className="cursor-pointer select-none text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white pointer-coarse:py-3.5">
                          {t('series.hardcover.coveredSection', { count: diff.covered.length })}
                        </summary>
                        <div className="mt-2 space-y-2">
                          {diff.covered.map(book => (
                            <Link
                              key={`${book.foreignBookId}-${book.position}`}
                              to={`/book/${book.localBookId}`}
                              className="flex items-center gap-3 p-3 rounded-md bg-slate-200/50 dark:bg-zinc-800/50 hover:bg-slate-300/50 dark:hover:bg-zinc-700/50 transition-colors"
                            >
                              <span className="text-xs text-fg-muted w-10 flex-shrink-0 font-mono">
                                #{book.position || '?'}
                              </span>
                              <div className="min-w-0">
                                <p className="text-sm font-medium truncate">{book.title}</p>
                                <p className="text-xs text-fg-muted truncate">
                                  {t('series.hardcover.coveredSubtitle', { title: book.localTitle })}
                                </p>
                              </div>
                            </Link>
                          ))}
                        </div>
                      </details>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
      {showAddSeries && (
        <SeriesNameModal
          title={t('series.addSeries')}
          submitLabel={t('series.addSeries')}
          onClose={() => setShowAddSeries(false)}
          onSubmit={handleCreateSeries}
          beforeName={enhancedHardcoverApi ? (
            <HardcoverSeriesAddSearch
              onCreated={handleCreatedFromHardcover}
              onExisting={handleHardcoverAlreadyAdded}
            />
          ) : undefined}
        />
      )}
      {editingSeries && (
        <SeriesNameModal
          title={t('series.renameSeries')}
          initialName={editingSeries.title}
          submitLabel={t('common.save')}
          onClose={() => setEditingSeries(null)}
          onSubmit={handleRenameSeries}
        />
      )}
      {mergeTarget && (
        <MergeSeriesModal
          target={mergeTarget}
          series={seriesList}
          onClose={() => setMergeTarget(null)}
          onMerged={() => { void refreshSeriesList() }}
        />
      )}
      {bookModalSeries && (
        <AddSeriesBookModal
          series={bookModalSeries}
          onClose={() => setBookModalSeries(null)}
          onLinked={handleBookLinked}
        />
      )}
      {enhancedHardcoverApi && linkModalSeries && (
        <HardcoverSeriesLinkModal
          series={linkModalSeries}
          initialResults={linkModalResults}
          onClose={() => setLinkModalSeries(null)}
          onLinked={handleHardcoverLinked}
        />
      )}
    </div>
  )
}
