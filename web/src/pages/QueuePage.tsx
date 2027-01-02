import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useSearchParams } from 'react-router'
import { useConfirmDialog } from '../components/useConfirmDialog'
import { api, ApiError, Book, PendingRelease, QueueItem } from '../api/client'
import BookAuthorLink from '../components/BookAuthorLink'
import ImportHints from '../components/ImportHints'
import Pagination from '../components/Pagination'
import TapToReveal from '../components/TapToReveal'
import { usePagination } from '../components/usePagination'
import { usePolling } from '../components/usePolling'
import { summarizeError, ERROR_SUMMARY_LEN } from './queueError'
import { btn, btnSize, primaryFill } from '../components/buttons'
import { formatBytes } from '../util/format'
import { downloadStatusBadge, inQueueView, isFailed, isMatchable, isResendable, isRetryable, parseQueueView, QUEUE_VIEWS, type QueueView } from '../components/downloadStatus'
import { ModalPanel } from '../components/useModal'
import { errorText } from '../util/errorText'
import { notifyFailedQueueChanged } from '../components/useFailedQueueCount'
import BulkActionBar from '../components/BulkActionBar'
import FilterBar from '../components/FilterBar'
import EmptyState from '../components/EmptyState'
import { loadFailure, type LoadFailure } from '../util/loadFailure'
import LoadError from '../components/LoadError'
import Checkbox from '../components/Checkbox'
import { SoulseekQueueLine } from '../components/SoulseekRelease'
import { useIsAdmin } from '../auth/AuthContext'

export default function QueuePage() {
  const { t } = useTranslation()
  const { confirm, confirmDialog } = useConfirmDialog()
  // The library scan is one library wide walk, not a per row call, and its
  // status is admin only on the server. The button follows that (#3993).
  const isAdmin = useIsAdmin()
  const [queue, setQueue] = useState<QueueItem[]>([])
  // The queue envelope's partial flag and the clients behind it (#2376). The
  // API has always sent these; the page threw them away, so an unreachable
  // download client rendered as a short (often empty) queue that reads as data
  // loss. Kept in state beside the items they qualify.
  const [partial, setPartial] = useState(false)
  const [staleClients, setStaleClients] = useState<string[]>([])
  const [pending, setPending] = useState<PendingRelease[]>([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<LoadFailure | null>(null)
  const [grabbingPending, setGrabbingPending] = useState<number | null>(null)
  const [retryingImportIds, setRetryingImportIds] = useState<Set<number>>(() => new Set())
  const [retryImportErrors, setRetryImportErrors] = useState<Record<number, string>>({})
  const [scanErrors, setScanErrors] = useState<Record<number, string>>({})
  const [matchMessages, setMatchMessages] = useState<Record<number, string>>({})
  const [deleteTarget, setDeleteTarget] = useState<QueueItem | null>(null)
  const [deleteFiles, setDeleteFiles] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [deleteError, setDeleteError] = useState<string | null>(null)
  // Bulk selection over arbitrary queue items (#1250-flood recovery). Selection
  // is by id so it survives pagination — select-all covers the ENTIRE queue, not
  // just the visible page. unmonitor defaults on so undoing a mass import
  // actually stops the scheduler re-grabbing; delete-files defaults off.
  const [selectedIds, setSelectedIds] = useState<Set<number>>(() => new Set())
  // Which rows the list shows. The queue mixes downloads in flight with
  // failures that need a hand; "29 failed" above a list with no visible
  // active section left it unclear whether the queue was only failures.
  // The view lives in the URL (?view=failed), so a reload or a shared link
  // lands on the same list. An unknown value reads as All and is dropped from
  // the URL rather than left there.
  const [searchParams, setSearchParams] = useSearchParams()
  const viewParam = searchParams.get('view')
  const statusView = parseQueueView(viewParam)
  useEffect(() => {
    if (viewParam !== null && statusView === '') {
      setSearchParams(prev => {
        const p = new URLSearchParams(prev)
        p.delete('view')
        return p
      }, { replace: true })
    }
  }, [viewParam, statusView, setSearchParams])
  const [bulkResult, setBulkResult] = useState<string | null>(null)

  // Guard against stale responses and set-state-after-unmount: `mounted` is
  // checked before every setState and flipped on unmount, so a poll that
  // resolves after a newer tick or after unmount is ignored. Mirrors
  // AuthorsPage's poll guard.
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  // `background` is the 5 s poll: it keeps what is on screen when it fails, so one
  // dropped poll does not swap "Queue is empty" for an error. Only the first
  // load and Retry report a failure.
  const load = useCallback((background = false) => {
    Promise.all([
      api.listQueue(),
      api.listPending(),
    ]).then(([q, p]) => {
      if (!mounted.current) return
      setQueue(q.items ?? [])
      notifyFailedQueueChanged((q.items ?? []).filter(it => isFailed(it.status)).length)
      setPartial(!!q.partial)
      setStaleClients((q.staleClients ?? []).map(c => c.name).filter((n): n is string => !!n))
      setPending(p)
      setLoadError(null)
    }).catch(err => {
      console.error(err)
      if (mounted.current && !background) setLoadError(loadFailure(err, String(err)))
    }).finally(() => { if (mounted.current) setLoading(false) })
  }, [])

  useEffect(() => { load() }, [load])

  // Poll while the tab is visible. usePolling pauses on document.hidden, so a
  // queue left open in a background window stops asking (#2360).
  usePolling(() => load(true), 5000)

  useEffect(() => {
    document.title = `${t('nav.queue', 'Queue')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  // Paginate the queue client-side so a large queue (hundreds/thousands of
  // items) doesn't render every row at once and blow up the DOM.
  const shownQueue = statusView === '' ? queue : queue.filter(q => inQueueView(q.status, statusView))
  const { pageItems: queuePage, paginationProps: queuePaginationProps, reset: resetQueuePage } = usePagination(shownQueue, 50, 'queue')

  // Changing the view clears the selection. Rows selected under All and then
  // hidden by Failed must not ride along into Remove selected: the dialog
  // would name rows the list no longer shows, and remove them. It also goes
  // back to the first page: page 5 of All clamped to the last page of Failed.
  const setStatusView = (next: QueueView) => {
    setSelectedIds(new Set())
    resetQueuePage()
    setSearchParams(prev => {
      const p = new URLSearchParams(prev)
      if (next) p.set('view', next)
      else p.delete('view')
      return p
    }, { replace: true })
  }

  // Select-all reflects every row the status view shows, not just the visible
  // page — the point is clearing a flood that spans many pages. Indeterminate
  // when only some are selected, mirroring BooksPage.
  // Every bulk action works on the selected rows the view still shows. The
  // view change clears the selection, but a poll can also move a selected
  // row out of the view (a download fails while Active is shown).
  const selectedShown = shownQueue.filter(q => selectedIds.has(q.id))
  const allSelected = shownQueue.length > 0 && selectedShown.length === shownQueue.length
  const someSelected = selectedShown.length > 0 && !allSelected

  const toggleSelect = (id: number) => {
    setSelectedIds(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }
  const selectAll = () => setSelectedIds(new Set(shownQueue.map(q => q.id)))
  const clearSelection = () => setSelectedIds(new Set())

  // Open the remove dialog. The file-deletion choice always starts unchecked
  // so the default action keeps downloaded data (and torrent seeds) on disk.
  const openDeleteDialog = (item: QueueItem) => {
    setDeleteTarget(item)
    setDeleteFiles(false)
  }

  const closeDeleteDialog = () => {
    if (deleting) return
    setDeleteTarget(null)
    setDeleteFiles(false)
    setDeleteError(null)
  }

  const confirmDelete = async () => {
    if (!deleteTarget) return
    setDeleting(true)
    setDeleteError(null)
    try {
      await api.deleteFromQueue(deleteTarget.id, deleteFiles)
      setDeleteTarget(null)
      setDeleteFiles(false)
      load()
    } catch (e) {
      setDeleteError(errorText(e, t('queue.removeFailed', 'Remove failed')))
    } finally {
      setDeleting(false)
    }
  }

  const handleDismissPending = async (id: number) => {
    await api.dismissPending(id).catch(console.error)
    load()
  }

  const handleGrabPending = async (id: number) => {
    setGrabbingPending(id)
    try {
      await api.grabPending(id)
      load()
    } catch (e) {
      console.error(e)
    } finally {
      setGrabbingPending(null)
    }
  }

  const clearRetryImportError = (id: number) => {
    setRetryImportErrors(prev => {
      const next = { ...prev }
      delete next[id]
      return next
    })
  }

  const handleRetryImport = async (id: number) => {
    setRetryingImportIds(prev => new Set(prev).add(id))
    clearRetryImportError(id)
    try {
      await api.retryImport(id)
      load()
    } catch (e) {
      setRetryImportErrors(prev => ({
        ...prev,
        [id]: errorText(e, t('queue.retryFailed', 'Retry failed')),
      }))
    } finally {
      setRetryingImportIds(prev => {
        const next = new Set(prev)
        next.delete(id)
        return next
      })
    }
  }

  // handleRetryDownload re-sends this row's own release (#2295). It shares the
  // per-row busy set and error slot with the import retry: a row has at most one
  // of the two buttons, so they cannot be in flight together.
  const handleRetryDownload = async (id: number) => {
    setRetryingImportIds(prev => new Set(prev).add(id))
    clearRetryImportError(id)
    try {
      await api.retryDownload(id)
      load()
    } catch (e) {
      setRetryImportErrors(prev => ({
        ...prev,
        [id]: errorText(e, t('queue.retryFailed', 'Retry failed')),
      }))
    } finally {
      setRetryingImportIds(prev => {
        const next = new Set(prev)
        next.delete(id)
        return next
      })
    }
  }

  // handleScanLibrary is the next step for a handed off row (#3993): the
  // external import tool files the book on its own schedule, and the library
  // scan is what picks the result up and settles the row. It is the same call
  // the Settings scan button makes; there is no narrower endpoint. Busy state
  // and the success note share the per-row slots the other row actions use.
  const handleScanLibrary = async (id: number) => {
    setRetryingImportIds(prev => new Set(prev).add(id))
    setScanErrors(prev => { const n = { ...prev }; delete n[id]; return n })
    setMatchMessages(prev => { const n = { ...prev }; delete n[id]; return n })
    try {
      const res = await api.triggerLibraryScan()
      const message = res?.queued
        ? t('queue.scanQueued', 'A scan is already running. Another one starts as soon as it finishes, so the file is picked up either way.')
        : t('queue.scanStarted', 'Library scan started. It picks up the file the external tool placed in your library and the book then shows as owned. This row stays under Handed off until you remove it.')
      setMatchMessages(prev => ({ ...prev, [id]: message }))
      load()
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        // ErrScanAlreadyRunning: not a failure, so no raw server text.
        setMatchMessages(prev => ({
          ...prev,
          [id]: t('queue.scanRunning', 'A scan is already running. Try again once it has finished.'),
        }))
      } else {
        setScanErrors(prev => ({
          ...prev,
          [id]: errorText(e, t('queue.scanFailedFallback', 'Scan failed')),
        }))
      }
    } finally {
      setRetryingImportIds(prev => {
        const next = new Set(prev)
        next.delete(id)
        return next
      })
    }
  }

  // handleMatch attaches an unmatched download to the picked book and imports its
  // files against it (#1589), then surfaces the outcome inline so the user gets
  // feedback rather than a silent no-op.
  const handleMatch = async (id: number, bookId: number) => {
    setRetryingImportIds(prev => new Set(prev).add(id))
    clearRetryImportError(id)
    setMatchMessages(prev => { const n = { ...prev }; delete n[id]; return n })
    try {
      const res = await api.matchDownload(id, bookId)
      const message = res.imported
        ? t('queue.matchImporting', 'Matched — importing now; the status will update shortly.')
        : res.retryQueued
          ? t('queue.matchQueued', 'Matched — the import will run on the next download-client check.')
          : t('queue.matchNoFiles', 'Matched to the book, but the downloaded files could not be located to import automatically. Re-import them with Manual file import, or re-download.')
      setMatchMessages(prev => ({ ...prev, [id]: message }))
      load()
    } catch (e) {
      setRetryImportErrors(prev => ({
        ...prev,
        [id]: errorText(e, t('queue.matchFailed', 'Match failed')),
      }))
    } finally {
      setRetryingImportIds(prev => {
        const next = new Set(prev)
        next.delete(id)
        return next
      })
    }
  }


  // Labels, chip colours and the failed/retryable/matchable predicates all come
  // from one table keyed by every state internal/models/download_state.go
  // defines, so they cannot drift apart (#2342).
  const failedItems = queue.filter(q => isFailed(q.status))
  // One chip per real state group, with its count (#3992). The five new ones
  // are hidden while empty, unless one is selected (a shared link or a poll
  // that emptied it), so the bar never grows rows of zeros. All, Active and
  // Failed always show, as they did.
  const viewCount = (v: QueueView) => queue.filter(q => inQueueView(q.status, v)).length
  const viewLabels: Record<QueueView, [string, string]> = {
    '': ['queue.viewAll', 'All ({{count}})'],
    active: ['queue.viewActive', 'Active ({{count}})'],
    downloading: ['queue.viewDownloading', 'Downloading ({{count}})'],
    importing: ['queue.viewImporting', 'Importing ({{count}})'],
    held: ['queue.viewHeld', 'Held ({{count}})'],
    external: ['queue.viewExternal', 'Handed off ({{count}})'],
    attention: ['queue.viewAttention', 'Needs attention ({{count}})'],
    failed: ['queue.viewFailed', 'Failed ({{count}})'],
  }
  const alwaysShown: QueueView[] = ['', 'active', 'failed']
  const viewOptions = QUEUE_VIEWS
    .filter(v => alwaysShown.includes(v) || v === statusView || viewCount(v) > 0)
    .map(v => ({ value: v, label: t(viewLabels[v][0], { count: viewCount(v), defaultValue: viewLabels[v][1] }) }))
  // The selected rows a retry can actually do something with. Remove selected
  // works on anything; a retry only applies to a failed row, so the button is
  // offered only when the selection holds one (#2295).
  const retryableSelection = selectedShown.filter(q => isRetryable(q.status) || isResendable(q.status))

  // Bulk actions over failed/blocked items, done client-side over the existing
  // per-item endpoints (no new API). Retry covers every state the retry-import
  // endpoint accepts, which is importFailed AND importBlocked. The button used
  // to act on importFailed alone while the count beside it included all three
  // failed states (#2336). A plain 'failed' grab produced no file, so there is
  // nothing to re-import and it stays out.
  const [bulkBusy, setBulkBusy] = useState(false)
  const clearAllFailed = async () => {
    if (failedItems.length === 0) return
    if (!await confirm({
      title: t('common.confirmTitle'),
      body: t('queue.clearAllConfirm', { count: failedItems.length, defaultValue: 'Remove {{count}} failed item(s) from the queue?' }),
      confirmLabel: t('common.remove'),
    })) return
    setBulkBusy(true)
    try {
      await Promise.all(failedItems.map(it => api.deleteFromQueue(it.id, false).catch(() => {})))
      load()
    } finally {
      setBulkBusy(false)
    }
  }
  // retryMany is the one path for every multi-row retry (#2295). It posts the
  // whole selection once: the page used to fire one api.retryImport per row from
  // the browser, so the number of concurrent requests grew with the queue.
  //
  // The server decides per row which retry applies, because only it knows the
  // row's current state. A resend sends the SAME release to the download client
  // again; it never searches for a different one, which is what keeps a fifty
  // row retry predictable. The confirm is asked only when a resend is in the
  // batch, so a pure import retry stays one click.
  const retryMany = async (items: QueueItem[]) => {
    if (items.length === 0) return
    const resends = items.filter(it => isResendable(it.status)).length
    if (resends > 0 && !await confirm({
      title: t('common.confirmTitle'),
      body: t('queue.retryConfirm', {
        count: items.length,
        resends,
        defaultValue: 'Retry {{count}} item(s)? {{resends}} of them will send the same release to your download client again. Use Search on the book to look for a different release.',
      }),
      confirmLabel: t('queue.retryConfirmLabel', 'Retry'),
    })) return
    setBulkBusy(true)
    setBulkResult(null)
    try {
      const { results } = await api.bulkRetryQueue(items.map(it => it.id))
      const entries = Object.values(results ?? {})
      const failed = entries.filter(r => !r.ok).length
      const ok = entries.length - failed
      if (failed > 0) {
        setBulkResult(t('queue.retryResult', { ok, failed, defaultValue: '{{ok}} retried, {{failed}} failed' }))
      }
      load()
    } catch (e) {
      console.error(e)
      setBulkResult(errorText(e, t('queue.bulkRetryFailed', 'Bulk retry failed')))
    } finally {
      setBulkBusy(false)
    }
  }

  // Every failed row, both stages: an import failure re-arms its import, a
  // failed download has its release re-sent. The button used to cover the import
  // stage alone while the count beside it included the download stage too.
  const retryAllFailed = () => retryMany(queue.filter(q => isRetryable(q.status) || isResendable(q.status)))
  const retrySelected = () => retryMany(retryableSelection)

  // Remove the arbitrarily-selected items in one call. unmonitorBooks (default
  // on) also stops monitoring each linked book so the scheduler doesn't
  // immediately re-grab them — the recovery path for an accidental mass import.
  const removeSelected = async () => {
    const ids = selectedShown.map(q => q.id)
    if (ids.length === 0) return
    // The two options ride the confirmation instead of sitting in the
    // toolbar: they only mean anything for Remove, and the dialog is where the
    // count is named. Unmonitoring defaults on (undo a mass import); deleting
    // files defaults off so downloaded data and torrent seeds stay on disk.
    let options = { deleteFiles: false, unmonitorBooks: true }
    if (!await confirm({
      title: t('common.confirmTitle'),
      body: (
        <>
          <p>{t('queue.removeSelectedConfirm', { count: ids.length, defaultValue: 'Remove {{count}} item(s) from the queue?' })}</p>
          <QueueRemoveOptions initial={options} onChange={next => { options = next }} />
        </>
      ),
      confirmLabel: t('common.remove'),
    })) return
    setBulkBusy(true)
    setBulkResult(null)
    try {
      const { results } = await api.bulkDeleteQueue(ids, options)
      const entries = Object.values(results ?? {})
      const failed = entries.filter(r => !r.ok).length
      const ok = entries.length - failed
      if (failed > 0) {
        setBulkResult(t('queue.bulkResult', { ok, failed, defaultValue: '{{ok}} removed, {{failed}} failed' }))
      }
      clearSelection()
      load()
    } catch (e) {
      console.error(e)
      setBulkResult(errorText(e, t('queue.bulkRemoveFailed', 'Bulk remove failed')))
    } finally {
      setBulkBusy(false)
    }
  }

  const formatRelativeTime = (timestamp: string): string => {
    const now = Date.now()
    const then = new Date(timestamp).getTime()
    const diffMs = now - then
    const diffSec = Math.floor(diffMs / 1000)
    const diffMin = Math.floor(diffSec / 60)
    const diffHr = Math.floor(diffMin / 60)
    const diffDay = Math.floor(diffHr / 24)

    if (diffSec < 60) return t('queue.age.seconds', { n: diffSec, defaultValue: '{{n}}s ago' })
    if (diffMin < 60) return t('queue.age.minutes', { n: diffMin, defaultValue: '{{n}}m ago' })
    if (diffHr < 24) return t('queue.age.hours', { n: diffHr, defaultValue: '{{n}}h ago' })
    return t('queue.age.days', { n: diffDay, defaultValue: '{{n}}d ago' })
  }

  const getContextualTimestamp = (item: QueueItem): { label: string; absolute: string } | null => {
    if (item.importedAt) {
      return { label: formatRelativeTime(item.importedAt), absolute: new Date(item.importedAt).toUTCString() }
    }
    if (item.completedAt) {
      return { label: formatRelativeTime(item.completedAt), absolute: new Date(item.completedAt).toUTCString() }
    }
    if (item.grabbedAt) {
      return { label: formatRelativeTime(item.grabbedAt), absolute: new Date(item.grabbedAt).toUTCString() }
    }
    if (item.addedAt) {
      return { label: formatRelativeTime(item.addedAt), absolute: new Date(item.addedAt).toUTCString() }
    }
    return null
  }

  return (
    <div className={selectedShown.length > 0 ? 'pb-16' : ''}>
      {confirmDialog}
      <h2 className="text-2xl font-bold mb-6">{t('queue.title')}</h2>

      {/* The API answers with a partial flag when a download client missed its
          poll deadline, and the rows behind that client are then missing from
          the list. Said plainly and above the table, because the worst case is
          an empty list that looks exactly like an empty queue (#2376). */}
      {!loading && partial && (
        <div
          role="status"
          className="mb-4 px-3 py-2 text-xs text-warning-strong bg-warning-subtle border border-warning-border rounded-lg"
        >
          {staleClients.length > 0
            ? t('queue.partialWarning', {
                clients: staleClients.join(', '),
                defaultValue: 'Could not reach {{clients}}. This list may be incomplete, so a download missing from it is not necessarily gone.',
              })
            : t('queue.partialWarningUnnamed', 'A download client did not answer. This list may be incomplete, so a download missing from it is not necessarily gone.')}
        </div>
      )}

      {loading ? (
        <div className="text-fg-muted">{t('common.loading')}</div>
      ) : loadError && queue.length === 0 && pending.length === 0 ? (
        <LoadError title={t('loadError.queue', 'Could not load the queue')} error={loadError.message} retryable={loadError.retryable} onRetry={() => { setLoading(true); load() }} />
      ) : queue.length === 0 && pending.length === 0 ? (
        <div className="text-center py-16 text-fg-muted">
          <p>{t('queue.empty')}</p>
          <ImportHints />
        </div>
      ) : (
        <div className="space-y-6">
          {queue.length > 0 && (
            <div className="space-y-2 pointer-coarse:space-y-4">
              {failedItems.length > 0 && (
                <div className="flex items-center justify-between gap-2 px-1">
                  <span className="text-xs text-fg-muted">
                    {t('queue.failedCount', { count: failedItems.length, defaultValue: '{{count}} failed' })}
                  </span>
                  <div className="flex gap-2">
                    {queue.some(q => isRetryable(q.status) || isResendable(q.status)) && (
                      <button
                        onClick={retryAllFailed}
                        disabled={bulkBusy}
                        className="touch-target px-2.5 py-1 text-xs rounded bg-info-fill hover:bg-info-fill-hover disabled:opacity-50 text-on-fill font-medium"
                      >
                        {t('queue.retryAllFailed', 'Retry all failed')}
                      </button>
                    )}
                    <button
                      onClick={clearAllFailed}
                      disabled={bulkBusy}
                      className="touch-target px-2.5 py-1 text-xs rounded border border-danger-border text-danger hover:bg-danger-subtle disabled:opacity-50 font-medium"
                    >
                      {t('queue.clearAllFailed', 'Clear all failed')}
                    </button>
                  </div>
                </div>
              )}
              <div className="flex flex-wrap items-center justify-between gap-2 px-1">
                <label className="touch-target flex items-center gap-2 text-xs text-fg-muted cursor-pointer select-none">
                  <Checkbox
                    checked={allSelected}
                    indeterminate={someSelected}
                    onChange={select => (select ? selectAll() : clearSelection())}
                    label={t('queue.selectAll', 'Select all')}
                  />
                  {t('queue.selectAll', 'Select all')}
                </label>
                <FilterBar
                  status={{
                    value: statusView,
                    onChange: setStatusView,
                    label: t('queue.statusView', 'Show'),
                    options: viewOptions,
                  }}
                />
              </div>
              {bulkResult && (
                <div className="px-3 py-2 text-xs text-slate-700 dark:text-zinc-300 bg-warning-subtle border border-warning-border rounded-lg">
                  {bulkResult}
                </div>
              )}
              {shownQueue.length === 0 && (
                <EmptyState
                  variant="no-match"
                  title={statusView === 'failed'
                    ? t('queue.viewFailedEmpty', 'No failed downloads')
                    : statusView === 'attention'
                      ? t('queue.viewAttentionEmpty', 'Nothing needs attention')
                      : statusView === '' || statusView === 'active'
                        ? t('queue.viewActiveEmpty', 'No downloads in progress')
                        : t('queue.viewStateEmpty', 'No downloads in this state')}
                  action={
                    <button type="button" onClick={() => setStatusView('')} className={`${btn.secondary} ${btnSize.md}`}>
                      {t('queue.viewShowAll', 'Show all')}
                    </button>
                  }
                />
              )}
              {queuePage.map(item => (
                <div key={item.id} className={`flex flex-wrap sm:flex-nowrap items-center justify-between p-3 border rounded-lg bg-slate-100 dark:bg-zinc-900 ${selectedIds.has(item.id) ? 'border-accent-ring' : 'border-slate-200 dark:border-zinc-800'}`}>
                  <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><Checkbox
                    checked={selectedIds.has(item.id)}
                    onChange={() => toggleSelect(item.id)}
                    label={t('queue.selectItem', { title: item.title, defaultValue: 'Select {{title}}' })}
                    className="mr-3 shrink-0"
                  /></label>
                  <div className="min-w-0 flex-1">
                    <h3 className="font-medium text-sm [overflow-wrap:anywhere] sm:truncate">{item.title}</h3>
                    <BookAuthorLink book={item.book} />
                    {/* The time toggle in this row is 16px tall with a 44px
                        hit area on touch. The margin keeps that hit area off
                        the author link above and the hints below. */}
                    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 mt-1 text-xs pointer-coarse:my-3.5 pointer-coarse:gap-y-5">
                      <DownloadStatusChip status={item.status} />
                      <span className="text-fg-muted">{formatBytes(item.size)}</span>
                      {item.percentage && (
                        <span className="text-progress">{item.percentage}%</span>
                      )}
                      {item.timeLeft && (
                        <span className="text-fg-muted">{t('queue.remaining', { time: item.timeLeft })}</span>
                      )}
                      {item.protocol && (
                        <span className="text-fg-muted">{item.protocol}</span>
                      )}
                      {(() => {
                        const ts = getContextualTimestamp(item)
                        return ts ? (
                          <TapToReveal
                            label={ts.label}
                            detail={ts.absolute}
                            className="touch-target text-fg-muted"
                          />
                        ) : null
                      })()}
                    </div>
                    {item.soulseek && <SoulseekQueueLine s={item.soulseek} />}
                    <DownloadStatusHint status={item.status} />
                    {/* Retry import clears error_message, so a re-armed row would
                        otherwise show an "Import Failed" pill with no explanation
                        until the next scanner check writes a new one. */}
                    {item.status === 'importFailed' && !item.errorMessage && (
                      <div className="mt-1 text-xs text-fg-muted bg-slate-200/60 dark:bg-zinc-800/60 rounded px-2 py-1">
                        {t('queue.importRequeued', 'Queued for another import attempt — the scanner picks it up on its next check.')}
                      </div>
                    )}
                    {item.status === 'importBlocked' && !item.errorMessage && (
                      <div className="mt-1 text-xs text-fg-muted bg-slate-200/60 dark:bg-zinc-800/60 rounded px-2 py-1">
                        {t('queue.importBlockedHint', 'Import blocked — manual intervention required (check library path permissions)')}
                      </div>
                    )}
                    {item.errorMessage && (
                      <div className="mt-1 text-xs text-fg-muted bg-slate-200/60 dark:bg-zinc-800/60 rounded px-2 py-1 break-words">
                        <span className="font-medium">
                          {item.status === 'importFailed'
                            ? t('queue.errorPrefix.importFailed', 'Import failed:') + ' '
                            : item.status === 'importBlocked'
                            ? t('queue.errorPrefix.importBlocked', 'Import blocked:') + ' '
                            : t('queue.errorPrefix.error', 'Error:') + ' '}
                        </span>
                        {summarizeError(item.errorMessage)}
                        {item.errorMessage.length > ERROR_SUMMARY_LEN && (
                          <details className="mt-1">
                            <summary className="cursor-pointer text-fg-muted hover:text-slate-900 dark:hover:text-white pointer-coarse:py-3.5">
                              {t('queue.errorDetails', 'Show full error')}
                            </summary>
                            <pre className="mt-1 max-h-48 overflow-auto whitespace-pre-wrap text-[10px] text-fg-muted">
                              {item.errorMessage.slice(0, 4000)}
                            </pre>
                          </details>
                        )}
                      </div>
                    )}
                    {isMatchable(item.status) && !item.book && (
                      <div className="mt-1 text-xs text-fg-muted bg-slate-200/70 dark:bg-zinc-800/70 rounded px-2 py-1 break-words">
                        {t('queue.retryImportHint')}
                      </div>
                    )}
                    {/* Persistent match indicator: an import-failed download that
                        already has a book was matched — survives reload so the
                        user isn't left wondering whether the match took (#1589). */}
                    {isMatchable(item.status) && item.book && (
                      <div className="mt-1 text-xs text-success-strong bg-success-marker/10 rounded px-2 py-1 break-words">
                        {t('queue.matchedTo', { title: item.book.title, defaultValue: `Matched to ${item.book.title} — use Retry import to import it.` })}
                      </div>
                    )}
                    {retryImportErrors[item.id] && (
                      <div className="mt-1 text-xs text-danger-strong bg-danger-marker/10 rounded px-2 py-1 break-words">
                        {t('queue.retryImportError', { error: retryImportErrors[item.id] })}
                      </div>
                    )}
                    {scanErrors[item.id] && (
                      <div role="alert" className="mt-1 text-xs text-danger-strong bg-danger-marker/10 rounded px-2 py-1 break-words">
                        {t('queue.scanError', { error: scanErrors[item.id], defaultValue: 'Scan failed: {{error}}' })}
                      </div>
                    )}
                    {matchMessages[item.id] && (
                      <div role="status" className="mt-1 text-xs text-success-strong bg-success-marker/10 rounded px-2 py-1 break-words">
                        {matchMessages[item.id]}
                      </div>
                    )}
                    {item.percentage && (
                      <div className="mt-2 h-1 bg-slate-200 dark:bg-zinc-800 rounded-full overflow-hidden">
                        <div
                          className="h-full bg-progress-marker transition-all"
                          style={{ width: `${item.percentage}%` }}
                        />
                      </div>
                    )}
                  </div>
                  {/* Below sm the actions take a full line under the content:
                      beside it the open Match picker squeezed the error text
                      to one character per line on a 320px phone and pushed
                      Search off screen. min-w-0 here and on the picker: as
                      flex items both took the search input's intrinsic width
                      (418px at the 16px touch font) as their minimum, which
                      made a 320px page 526px wide. */}
                  <div data-testid="queue-row-actions" className="basis-full min-w-0 mt-2 flex flex-wrap justify-end items-center gap-2 sm:basis-auto sm:mt-0 sm:ml-4 sm:flex-nowrap sm:flex-shrink-0">
                    {isMatchable(item.status) && (
                      <MatchBookControl
                        disabled={retryingImportIds.has(item.id)}
                        alreadyMatched={!!item.book}
                        onMatch={bookId => handleMatch(item.id, bookId)}
                      />
                    )}
                    {isMatchable(item.status) && (
                      <button
                        // A matched item re-imports its recorded files against the
                        // assigned book (works with no download client); an
                        // unmatched item resets the client retry counter (#1589).
                        onClick={() => item.book ? handleMatch(item.id, item.book.id) : handleRetryImport(item.id)}
                        disabled={retryingImportIds.has(item.id)}
                        title={t('queue.retryImportHint')}
                        className="touch-target px-3 py-2 text-xs bg-info-fill hover:bg-info-fill-hover text-on-fill disabled:opacity-50 rounded font-medium touch-manipulation"
                      >
                        {retryingImportIds.has(item.id) ? t('queue.retryingImport') : t('queue.retryImport')}
                      </button>
                    )}
                    {isResendable(item.status) && (
                      <button
                        onClick={() => handleRetryDownload(item.id)}
                        disabled={retryingImportIds.has(item.id)}
                        title={t('queue.retryDownloadHint')}
                        className="touch-target px-3 py-2 text-xs bg-info-fill hover:bg-info-fill-hover text-on-fill disabled:opacity-50 rounded font-medium touch-manipulation"
                      >
                        {retryingImportIds.has(item.id) ? t('queue.retryingDownload') : t('queue.retryDownload')}
                      </button>
                    )}
                    {item.status === 'importExternal' && isAdmin && (
                      <button
                        type="button"
                        onClick={() => handleScanLibrary(item.id)}
                        disabled={retryingImportIds.has(item.id)}
                        aria-label={t('queue.scanLibraryFor', { title: item.title, defaultValue: 'Scan library for {{title}}' })}
                        title={t('queue.scanLibraryHint', 'Runs a library scan so the file the external tool placed is picked up.')}
                        className="touch-target px-3 py-2 text-xs bg-info-fill hover:bg-info-fill-hover text-on-fill disabled:opacity-50 rounded font-medium touch-manipulation"
                      >
                        {retryingImportIds.has(item.id) ? t('queue.scanningLibrary', 'Scanning…') : t('queue.scanLibrary', 'Scan library')}
                      </button>
                    )}
                    <button
                      onClick={() => openDeleteDialog(item)}
                      className={`${btn.danger} ${btnSize.lg} touch-manipulation`}
                    >
                      {t('queue.remove')}
                    </button>
                  </div>
                </div>
              ))}
              <Pagination {...queuePaginationProps} />
            </div>
          )}

          {pending.length > 0 && (
            <div>
              <h3 className="text-sm font-semibold text-fg-muted mb-2 flex items-center gap-2">
                <span className="w-2 h-2 rounded-full bg-warning-marker inline-block" />
                {t('queue.pendingHeading', { n: pending.length, defaultValue: 'Pending Releases ({{n}})' })}
              </h3>
              <div className="space-y-2">
                {pending.map(item => (
                  <div key={item.id} className="flex items-center justify-between p-4 border border-warning-border rounded-lg bg-warning-subtle">
                    <div className="min-w-0 flex-1">
                      <h3 className="font-medium text-sm [overflow-wrap:anywhere] sm:truncate">{item.title}</h3>
                      <BookAuthorLink book={item.book} />
                      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 mt-1 text-xs">
                        <span className="text-warning">{item.reason}</span>
                        {item.size > 0 && (
                          <span className="text-fg-muted">{formatBytes(item.size)}</span>
                        )}
                        {item.quality && (
                          <span className="text-fg-muted">{item.quality}</span>
                        )}
                        <span className="text-fg-muted">{item.protocol}</span>
                      </div>
                    </div>
                    <div className="ml-4 flex items-center gap-2 flex-shrink-0">
                      <button
                        onClick={() => handleGrabPending(item.id)}
                        disabled={grabbingPending !== null}
                        className={`touch-target px-3 py-1.5 text-xs ${primaryFill} disabled:opacity-50 rounded font-medium`}
                      >
                        {grabbingPending === item.id ? t('queue.pendingGrabbing', 'Grabbing…') : t('queue.pendingGrab', 'Grab Now')}
                      </button>
                      <button
                        onClick={() => handleDismissPending(item.id)}
                        className="touch-target px-3 py-1.5 text-xs text-fg-muted hover:text-danger rounded"
                      >
                        {t('common.dismiss', 'Dismiss')}
                      </button>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          )}
        </div>
      )}

      {deleteTarget && (
        <div
          className="modal-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
          onClick={closeDeleteDialog}
        >
          <ModalPanel
            onClose={closeDeleteDialog}
            canClose={!deleting}
            labelledBy="queue-remove-title"
            className="w-full max-w-md rounded-lg border border-slate-200 dark:border-zinc-800 bg-white dark:bg-zinc-900 p-5 shadow-xl modal-max-h overflow-y-auto"
            onClick={e => e.stopPropagation()}
          >
            <h3 id="queue-remove-title" className="text-lg font-semibold mb-2">{t('queue.removeTitle')}</h3>
            <p className="text-sm text-fg-muted break-words">
              {t('queue.removeBody', { title: deleteTarget.title })}
            </p>
            <label className="mt-4 flex items-start gap-2 cursor-pointer pointer-coarse:py-3">
              <input
                type="checkbox"
                checked={deleteFiles}
                onChange={e => setDeleteFiles(e.target.checked)}
                className="mt-0.5"
              />
              <span className="text-sm">
                <span className="font-medium">{t('queue.removeDeleteFiles')}</span>
                <span className="block text-xs text-fg-muted">
                  {t('queue.removeDeleteFilesHint')}
                </span>
              </span>
            </label>
            {deleteError && (
              <p role="alert" className="mt-3 px-3 py-2 bg-danger-subtle border border-danger-border rounded text-sm text-danger-strong break-words">
                {deleteError}
              </p>
            )}
            <div className="mt-5 flex justify-end gap-2">
              <button
                onClick={closeDeleteDialog}
                disabled={deleting}
                className="touch-target px-3 py-2 text-xs rounded font-medium bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700 disabled:opacity-50"
              >
                {t('queue.removeCancel')}
              </button>
              <button
                onClick={confirmDelete}
                disabled={deleting}
                className="touch-target px-3 py-2 text-xs rounded font-medium bg-danger-fill hover:bg-danger-fill-hover text-on-fill disabled:opacity-50"
              >
                {t('queue.removeConfirm')}
              </button>
            </div>
          </ModalPanel>
        </div>
      )}
      <BulkActionBar
        count={selectedShown.length}
        onClear={clearSelection}
        busy={bulkBusy}
        actions={[
          // A retry only applies to a failed row, so it is offered only when
          // the selection holds one (#2295).
          ...(retryableSelection.length > 0 ? [{ label: t('queue.retrySelected', 'Retry selected'), onClick: () => void retrySelected() }] : []),
          { label: t('queue.removeSelected', 'Remove selected'), onClick: () => void removeSelected(), variant: 'danger' as const },
        ]}
      />
    </div>
  )
}

// DownloadStatusChip renders the status pill from the shared download-state
// table, so the queue can never show a raw enum for a state the backend knows
// about (#2339). The tooltip carries the explanation for the two non-terminal
// hand-off states.
function DownloadStatusChip({ status }: { status: string }) {
  const { t } = useTranslation()
  const badge = downloadStatusBadge(status, t)
  return (
    <span
      title={badge.description}
      className={`inline-block px-2 py-0.5 rounded text-[10px] font-medium ${badge.chip}`}
    >
      {badge.label}
    </span>
  )
}

// DownloadStatusHint is the secondary line under a row for states whose name
// does not explain itself: importExternal ("waiting for the external importer")
// and importHeld ("held until the paired format arrives"). Both sit in the
// queue indefinitely by design, so the row has to say why.
function DownloadStatusHint({ status }: { status: string }) {
  const { t } = useTranslation()
  const { description } = downloadStatusBadge(status, t)
  if (!description) return null
  return (
    <div className="mt-1 text-xs text-fg-muted bg-slate-200/60 dark:bg-zinc-800/60 rounded px-2 py-1">
      {description}
    </div>
  )
}

// MatchBookControl lets the user attach an unmatched (importFailed) download to
// an existing library book, then retry the import against it (#1589). Search is
// against books already in the library — the download's files exist on disk, we
// only need to tell Bindery which book they belong to. Exported for tests.
export function MatchBookControl({ disabled, onMatch, alreadyMatched = false }: { disabled: boolean; onMatch: (bookId: number) => void; alreadyMatched?: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [results, setResults] = useState<Book[]>([])
  const [searching, setSearching] = useState(false)

  const search = async () => {
    if (!query.trim()) return
    setSearching(true)
    try {
      const books = await api.listAllBooks({ search: query.trim() })
      setResults(books ?? [])
    } catch {
      setResults([])
    } finally {
      setSearching(false)
    }
  }

  if (!open) {
    return (
      <button
        onClick={() => setOpen(true)}
        disabled={disabled}
        title={t('queue.matchBookHint', 'Attach this download to an existing book and import it')}
        className="touch-target px-3 py-2 text-xs bg-slate-200 dark:bg-zinc-700 hover:bg-slate-300 dark:hover:bg-zinc-600 disabled:opacity-50 rounded font-medium touch-manipulation"
      >
        {alreadyMatched ? t('queue.matchBookChange', 'Match to a different book') : t('queue.matchBook', 'Match to book')}
      </button>
    )
  }

  return (
    <div className="w-full min-w-0 sm:w-64 p-2 bg-slate-50 dark:bg-zinc-950 border border-slate-200 dark:border-zinc-800 rounded space-y-1">
      <div className="flex gap-1">
        <input
          enterKeyHint="search"
          autoFocus
          className="flex-1 min-w-0 px-2 py-1 text-xs rounded border border-slate-300 dark:border-zinc-700 bg-white dark:bg-zinc-900"
          placeholder={t('queue.matchBookPlaceholder', 'Search your library')}
          value={query}
          onChange={e => setQuery(e.target.value)}
          onKeyDown={e => { if (e.key === 'Enter') search() }}
          aria-label={t('queue.matchBookSearch', 'Search for a book')}
        />
        <button
          onClick={search}
          disabled={searching || !query.trim()}
          className="touch-target px-2 py-1 text-xs bg-slate-200 dark:bg-zinc-700 hover:bg-slate-300 dark:hover:bg-zinc-600 disabled:opacity-50 rounded"
        >
          {searching ? t('queue.matchBookSearching', 'Searching…') : t('queue.matchBookSearchBtn', 'Search')}
        </button>
      </div>
      {results.length > 0 && (
        <div className="max-h-40 overflow-auto">
          {results.map(b => (
            <button
              key={b.id}
              onClick={() => { setOpen(false); onMatch(b.id) }}
              className="block w-full text-left text-xs px-1 py-0.5 rounded text-accent-text hover:bg-slate-200 dark:hover:bg-zinc-800"
            >
              {b.title}{b.author ? ` (${b.author.authorName})` : ''}
            </button>
          ))}
        </div>
      )}
      <button onClick={() => setOpen(false)} className="touch-target text-[10px] text-fg-muted hover:underline">
        {t('queue.matchBookCancel', 'Cancel')}
      </button>
    </div>
  )
}

// The Remove selected options, inside its confirmation. The dialog renders
// this once and does not re-render it from outside, so the boxes keep their
// own state and report every change through onChange; the caller reads the
// last report after the dialog closes.
type RemoveOptions = { deleteFiles: boolean; unmonitorBooks: boolean }
function QueueRemoveOptions({ initial, onChange }: { initial: RemoveOptions; onChange: (next: RemoveOptions) => void }) {
  const { t } = useTranslation()
  const [unmonitor, setUnmonitor] = useState(initial.unmonitorBooks)
  const [deleteFiles, setDeleteFiles] = useState(initial.deleteFiles)
  return (
    <div className="mt-3 space-y-2 text-sm">
      <label className="flex items-center gap-2 cursor-pointer select-none pointer-coarse:py-3">
        <input
          type="checkbox"
          checked={unmonitor}
          onChange={e => { setUnmonitor(e.target.checked); onChange({ deleteFiles, unmonitorBooks: e.target.checked }) }}
          className="rounded border-slate-400 dark:border-zinc-600"
        />
        {t('queue.alsoUnmonitor', 'Also stop monitoring these books')}
      </label>
      <label className="flex items-center gap-2 cursor-pointer select-none pointer-coarse:py-3">
        <input
          type="checkbox"
          checked={deleteFiles}
          onChange={e => { setDeleteFiles(e.target.checked); onChange({ deleteFiles: e.target.checked, unmonitorBooks: unmonitor }) }}
          className="rounded border-slate-400 dark:border-zinc-600"
        />
        {t('queue.deleteFilesLabel', 'Delete downloaded files')}
      </label>
    </div>
  )
}
