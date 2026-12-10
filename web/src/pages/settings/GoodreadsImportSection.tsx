import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, ApiError, GoodreadsCommitResult, GoodreadsPreviewStatus, GoodreadsResolvedRow } from '../../api/client'
import { primaryFill } from '../../components/buttons'

const POLL_MS = 2000

// The three Goodreads "Exclusive Shelf" values. to-read is the default and
// the only one ticked on first render.
const SHELVES = ['to-read', 'currently-reading', 'read'] as const
type Shelf = (typeof SHELVES)[number]

const SHELF_LABEL_KEY: Record<Shelf, string> = {
  'to-read': 'settings.import.goodreadsShelfToRead',
  'currently-reading': 'settings.import.goodreadsShelfCurrentlyReading',
  read: 'settings.import.goodreadsShelfRead',
}

// csvCell quotes a value for CSV output when it contains a comma, quote, or
// newline — matching RFC 4180 so the re-uploadable file round-trips cleanly.
function csvCell(value: string): string {
  if (/[",\n]/.test(value)) {
    return `"${value.replace(/"/g, '""')}"`
  }
  return value
}

// buildUnresolvedCSV produces a Goodreads-shaped CSV of just the rows that
// could not be matched, so the user can fix an ISBN or title and re-import.
function buildUnresolvedCSV(rows: GoodreadsResolvedRow[]): string {
  const header = ['Title', 'Author', 'ISBN', 'ISBN13', 'Exclusive Shelf', 'Reason']
  const lines = [header.join(',')]
  for (const r of rows) {
    lines.push(
      [
        csvCell(r.row.title),
        csvCell(r.row.author),
        csvCell(r.row.isbn ?? ''),
        csvCell(r.row.isbn13 ?? ''),
        csvCell(r.row.exclusiveShelf),
        csvCell(r.reason ?? ''),
      ].join(','),
    )
  }
  return lines.join('\n')
}

export default function GoodreadsImportSection() {
  const { t } = useTranslation()
  const [shelves, setShelves] = useState<Set<Shelf>>(new Set(['to-read']))
  const [uploading, setUploading] = useState(false)
  const [committing, setCommitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [status, setStatus] = useState<GoodreadsPreviewStatus | null>(null)
  const [commitResult, setCommitResult] = useState<GoodreadsCommitResult | null>(null)
  // How a run ended badly, as an i18n key, so apply need not depend on t.
  const [runError, setRunError] = useState<string | null>(null)
  // Bumped by every action, so a poll answer that was asked for before it is
  // dropped instead of overwriting what the action did.
  const generation = useRef(0)
  const wasRunning = useRef(false)

  const preview = status?.status === 'completed' ? status.preview ?? null : null
  const running = status?.status === 'running'
  const otherRunning = status?.otherRunning === true

  const apply = useCallback((next: GoodreadsPreviewStatus | null) => {
    // A run that vanishes without this page cancelling it.
    if (wasRunning.current && next?.status === 'idle') setRunError('settings.import.goodreadsPreviewLost')
    else if (next?.status === 'failed') setRunError('settings.import.goodreadsPreviewFailed')
    else if (next?.status !== 'idle') setRunError(null)
    wasRunning.current = next?.status === 'running'
    setStatus(next)
  }, [])

  // A failed poll is tried again on the next tick.
  const load = useCallback(async () => {
    const asked = generation.current
    try {
      const next = await api.goodreadsPreviewStatus()
      if (asked === generation.current) apply(next)
    } catch {
      /* try again on the next poll */
    }
  }, [apply])

  // Picks up a run or a finished preview after a reload.
  useEffect(() => { void load() }, [load])

  useEffect(() => {
    if (!running && !otherRunning) return
    const id = setInterval(() => void load(), POLL_MS)
    return () => clearInterval(id)
  }, [running, otherRunning, load])

  // Forgets what is on screen and any poll still in flight.
  const reset = () => {
    generation.current++
    setRunError(null)
    apply(null)
  }

  const unresolvedRows = useMemo(
    () => (preview ? preview.rows.filter(r => r.outcome === 'unresolved') : []),
    [preview],
  )

  const toggleShelf = (shelf: Shelf) => {
    setShelves(prev => {
      const next = new Set(prev)
      if (next.has(shelf)) {
        next.delete(shelf)
      } else {
        next.add(shelf)
      }
      // Never allow an empty filter — fall back to to-read.
      if (next.size === 0) {
        next.add('to-read')
      }
      return next
    })
  }

  const upload = async (file: File) => {
    setUploading(true)
    reset()
    setError(null)
    setCommitResult(null)
    try {
      const fd = new FormData()
      fd.append('file', file)
      fd.append('shelves', Array.from(shelves).join(','))
      const started = await api.goodreadsPreview(fd)
      generation.current++
      apply(started)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('settings.import.goodreadsUploadFailed'))
      // A 409 means a run is going, perhaps this user's from another tab.
      void load()
    } finally {
      setUploading(false)
    }
  }

  const commit = async () => {
    if (!preview) return
    setCommitting(true)
    setError(null)
    try {
      const result = await api.goodreadsCommit(preview.token)
      setCommitResult(result)
      reset()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('common.actionFailed'))
      // The preview expired, or the server restarted.
      if (e instanceof ApiError && e.status === 404) reset()
    } finally {
      setCommitting(false)
    }
  }

  // Stops the running preview, or discards the finished one.
  const cancel = async (other = false) => {
    setError(null)
    try {
      await api.goodreadsPreviewCancel(other)
      // Reset after any cancel of our own: the run may have finished meanwhile,
      // so the server discarded the preview and a poll would take it for lost.
      if (other) await load()
      else reset()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('common.actionFailed'))
    }
  }

  const downloadUnresolved = () => {
    if (unresolvedRows.length === 0) return
    const blob = new Blob([buildUnresolvedCSV(unresolvedRows)], { type: 'text/csv' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = 'goodreads-unmatched.csv'
    a.click()
    URL.revokeObjectURL(url)
  }

  return (
    <section>
      <h3 className="text-base font-semibold mb-2 text-slate-800 dark:text-zinc-200">
        {t('settings.import.goodreadsHeading')}
      </h3>
      <p className="text-xs text-fg-muted mb-3">
        {t('settings.import.goodreadsDescription')}
      </p>

      <div className="mb-3">
        <span className="block text-xs text-fg-muted mb-1">
          {t('settings.import.goodreadsShelfLabel')}
        </span>
        <div className="flex flex-col gap-1">
          {SHELVES.map(shelf => (
            <label key={shelf} className="inline-flex items-center gap-2 text-sm text-slate-700 dark:text-zinc-300">
              <input
                type="checkbox"
                className="rounded border-slate-300 dark:border-zinc-700"
                checked={shelves.has(shelf)}
                disabled={uploading || running || committing}
                onChange={() => toggleShelf(shelf)}
              />
              {t(SHELF_LABEL_KEY[shelf])}
            </label>
          ))}
        </div>
        <p className="text-xs text-fg-muted mt-1">
          {t('settings.import.goodreadsShelfHint')}
        </p>
      </div>

      <label className={`inline-flex items-center gap-2 px-3 py-2 ${primaryFill} rounded text-sm font-medium cursor-pointer`}>
        {uploading || running ? t('settings.import.goodreadsResolving') : t('settings.import.goodreadsUpload')}
        <input
          type="file"
          accept=".csv,text/csv"
          className="hidden"
          disabled={uploading || running || committing}
          onChange={e => {
            const f = e.target.files?.[0]
            if (f) upload(f)
            e.currentTarget.value = ''
          }}
        />
      </label>

      {error && <p className="mt-2 text-xs text-danger">{error}</p>}
      {runError && <p className="mt-2 text-xs text-danger">{t(runError)}</p>}

      {running && status && (
        <div className="mt-3 space-y-2">
          <div className="flex flex-wrap items-center gap-3 text-xs">
            <span role="status">
              {t('settings.import.goodreadsProgress', { done: status.done, total: status.total })}
            </span>
            <progress value={status.done} max={status.total || 1} aria-label={t('settings.import.goodreadsResolving')} />
            <button
              type="button"
              onClick={() => void cancel()}
              className="px-2 py-1 rounded bg-slate-300 dark:bg-zinc-700 hover:bg-slate-400 dark:hover:bg-zinc-600 font-medium"
            >
              {t('common.cancel')}
            </button>
          </div>
          <p className="text-xs text-fg-muted">{t('settings.import.goodreadsBackgroundHint')}</p>
        </div>
      )}

      {otherRunning && (
        <div className="mt-3 flex flex-wrap items-center gap-3 px-3 py-2 rounded text-xs bg-warning-subtle border border-warning-border text-warning-strong">
          <span className="flex-1">{t('settings.import.goodreadsOtherRunning')}</span>
          <button
            type="button"
            onClick={() => void cancel(true)}
            className="px-2 py-1 rounded bg-slate-300 dark:bg-zinc-700 text-slate-800 dark:text-zinc-200 font-medium"
          >
            {t('settings.import.goodreadsCancelOther')}
          </button>
        </div>
      )}

      {preview && (
        <div className="mt-4 p-3 border border-slate-200 dark:border-zinc-800 rounded bg-slate-100 dark:bg-zinc-900 space-y-3">
          <div className="text-sm font-medium text-slate-800 dark:text-zinc-200">
            {t('settings.import.goodreadsPreviewHeading')}
          </div>
          <div className="text-xs text-fg-muted">
            {t('settings.import.goodreadsPreviewSummary', {
              total: preview.totalRows,
              resolved: preview.resolved,
              skippedExisting: preview.skippedExisting,
              skippedShelf: preview.skippedShelf,
              unresolved: preview.unresolved,
            })}
          </div>

          {unresolvedRows.length > 0 && (
            <details className="text-xs">
              <summary className="cursor-pointer text-warning">
                {t('settings.import.goodreadsShowUnresolved', { count: unresolvedRows.length })}
              </summary>
              <ul className="mt-2 space-y-0.5 font-mono">
                {unresolvedRows.map(r => (
                  <li key={r.row.rowNumber}>
                    <span className="text-slate-800 dark:text-zinc-200">{r.row.title}</span>
                    {' — '}
                    <span className="text-fg-muted">{r.reason}</span>
                  </li>
                ))}
              </ul>
              <button
                onClick={downloadUnresolved}
                className="mt-2 px-2 py-1 rounded bg-slate-200 dark:bg-zinc-800 text-slate-700 dark:text-zinc-300 hover:bg-slate-300 dark:hover:bg-zinc-700"
              >
                {t('settings.import.goodreadsDownloadFailed')}
              </button>
              <p className="mt-1 text-fg-muted">
                {t('settings.import.goodreadsDownloadHint')}
              </p>
            </details>
          )}

          {preview.resolved === 0 && (
            <p className="text-xs text-fg-muted">
              {t('settings.import.goodreadsNoResolved')}
            </p>
          )}
          <div className="flex gap-2">
            {preview.resolved > 0 && (
              <button
                onClick={commit}
                disabled={committing}
                className={`px-3 py-2 ${primaryFill} rounded text-xs font-medium disabled:opacity-50`}
              >
                {committing
                  ? t('settings.import.goodreadsCommitting')
                  : t('settings.import.goodreadsCommit', { count: preview.resolved })}
              </button>
            )}
            <button
              onClick={() => void cancel()}
              disabled={committing}
              className="px-3 py-2 bg-slate-300 dark:bg-zinc-700 hover:bg-slate-400 dark:hover:bg-zinc-600 rounded text-xs font-medium disabled:opacity-50"
            >
              {t('settings.import.goodreadsCancel')}
            </button>
          </div>
        </div>
      )}

      {commitResult && (
        <div className="mt-4 p-3 border border-success-border rounded bg-success-subtle space-y-1">
          <div className="text-sm text-success">
            {t('settings.import.goodreadsCommitResult', {
              added: commitResult.added,
              skipped: commitResult.skipped,
              failed: commitResult.failed,
            })}
          </div>
          {commitResult.failures && Object.keys(commitResult.failures).length > 0 && (
            <ul className="text-xs space-y-0.5 font-mono">
              {Object.entries(commitResult.failures).map(([title, reason]) => (
                <li key={title}>
                  <span className="text-slate-800 dark:text-zinc-200">{title}</span>
                  {': '}
                  <span className="text-fg-muted">{reason}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </section>
  )
}
