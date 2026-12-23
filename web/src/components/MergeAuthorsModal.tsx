import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useConfirmDialog } from './useConfirmDialog'
import { api, Author } from '../api/client'
import { useModal } from './useModal'
import { primaryFill } from './buttons'
import { errorText } from '../util/errorText'

interface Props {
  authors: Author[]
  initialTargetId?: number
  onClose: () => void
  onMerged: () => void
}

// MergeAuthorsModal collapses two author rows into one canonical row. The
// user picks a source (the duplicate that goes away) and a target (the
// canonical row that keeps its OL id and receives source's books).
//
// We block submit until both are chosen and different, and we show the
// target's book count so the user sees the "post-merge" total before
// committing.
export default function MergeAuthorsModal({ authors, initialTargetId, onClose, onMerged }: Props) {
  const fid = useId()
  const { t } = useTranslation()
  const { confirm, confirmDialog } = useConfirmDialog()
  const [targetId, setTargetId] = useState<number | ''>(initialTargetId ?? '')
  const [sourceId, setSourceId] = useState<number | ''>('')
  const [sourceBookCount, setSourceBookCount] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [skipped, setSkipped] = useState<string[] | null>(null)

  // Preview: fetch source's book count so the user sees how many books will
  // be reparented. Cheap — the author list already has statistics on each
  // row but that is computed from books, not always populated, so we do a
  // real /book?authorId lookup for accuracy.
  useEffect(() => {
    if (!sourceId) { setSourceBookCount(null); return }
    let cancelled = false
    api.listBooks({ authorId: Number(sourceId) })
      .then(page => { if (!cancelled) setSourceBookCount(page.total) })
      .catch(() => { if (!cancelled) setSourceBookCount(null) })
    return () => { cancelled = true }
  }, [sourceId])

  // The catalogue's own order, by last name (sortName), so the picker lists
  // authors as the page it was opened from does (#2805).
  const sorted = useMemo(
    () => [...authors].sort((a, b) =>
      (a.sortName || a.authorName).localeCompare(b.sortName || b.authorName) ||
      a.authorName.localeCompare(b.authorName)),
    [authors],
  )
  const target = useMemo(() => authors.find(a => a.id === targetId), [authors, targetId])
  const source = useMemo(() => authors.find(a => a.id === sourceId), [authors, sourceId])

  const canSubmit = targetId !== '' && sourceId !== '' && targetId !== sourceId && !busy

  const submit = async () => {
    if (!canSubmit || !source || !target) return
    if (!await confirm({
      title: t('mergeAuthorsModal.title'),
      body: t('mergeAuthorsModal.confirmBody', {
        source: source.authorName,
        target: target.authorName,
        count: sourceBookCount ?? 0,
      }),
      confirmLabel: t('mergeAuthorsModal.mergeButton'),
      acknowledgeLabel: t('mergeAuthorsModal.confirmAcknowledge'),
    })) return
    setBusy(true)
    setError(null)
    try {
      const result = await api.mergeAuthors(Number(targetId), Number(sourceId))
      onMerged()
      // The server serialises an empty list as null. Names it lists could not
      // be recorded as aliases because another author holds them (#3565); keep
      // the dialog open so that is read, rather than closing on a silent loss.
      const left = result?.AliasesSkipped ?? []
      if (left.length > 0) {
        setSkipped(left)
      } else {
        onClose()
      }
    } catch (e) {
      setError(errorText(e, t('mergeAuthorsModal.failed', 'Merge failed')))
    } finally {
      setBusy(false)
    }
  }

  const { titleId, panelProps } = useModal({ onClose, canClose: !busy })

  return (
    <div className="modal-overlay fixed inset-0 bg-black/60 flex items-center justify-center p-4 z-50" onClick={onClose}>
      {confirmDialog}
      <div
        {...panelProps}
        className="bg-slate-100 dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded-lg w-full max-w-lg shadow-2xl modal-max-h overflow-y-auto"
        onClick={e => e.stopPropagation()}
      >
        <div className="p-4 border-b border-slate-200 dark:border-zinc-800">
          <h3 id={titleId} className="text-lg font-semibold">{t('mergeAuthorsModal.title')}</h3>
          <p className="text-xs text-fg-muted mt-1">
            {t('mergeAuthorsModal.description')}
          </p>
        </div>

        {skipped ? (
          <>
            <div className="p-4 space-y-3">
              <div role="status" className="text-sm text-slate-800 dark:text-zinc-200 space-y-2">
                <p>{t('mergeAuthorsModal.mergedWithSkipped')}</p>
                <ul className="list-disc pl-5 font-mono text-xs">
                  {skipped.map(name => <li key={name}>{name}</li>)}
                </ul>
                <p className="text-xs text-fg-muted">{t('mergeAuthorsModal.skippedHint')}</p>
              </div>
            </div>
            <div className="p-4 border-t border-slate-200 dark:border-zinc-800 flex justify-end">
              <button onClick={onClose} className={`px-4 py-2 ${primaryFill} rounded text-sm font-medium`}>
                {t('mergeAuthorsModal.done')}
              </button>
            </div>
          </>
        ) : (
        <>
        <div className="p-4 space-y-3">
          <div>
            <label htmlFor={`${fid}-remove`} className="block text-xs text-fg-muted mb-1">{t('mergeAuthorsModal.removeLabel')}</label>
            <select
              id={`${fid}-remove`}
              value={sourceId}
              onChange={e => setSourceId(e.target.value ? Number(e.target.value) : '')}
              className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
            >
              <option value="">—</option>
              {sorted.filter(a => a.id !== targetId).map(a => (
                <option key={a.id} value={a.id}>{a.authorName}</option>
              ))}
            </select>
          </div>

          <div>
            <label htmlFor={`${fid}-keep`} className="block text-xs text-fg-muted mb-1">{t('mergeAuthorsModal.keepLabel')}</label>
            <select
              id={`${fid}-keep`}
              value={targetId}
              onChange={e => setTargetId(e.target.value ? Number(e.target.value) : '')}
              className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
            >
              <option value="">—</option>
              {sorted.filter(a => a.id !== sourceId).map(a => (
                <option key={a.id} value={a.id}>{a.authorName}</option>
              ))}
            </select>
          </div>

          {source && target && (
            <div className="text-xs text-slate-700 dark:text-zinc-400 bg-slate-200/50 dark:bg-zinc-800/50 rounded-md p-3 space-y-1">
              <div>
                <span className="font-medium">{source.authorName}</span> → <span className="font-medium">{target.authorName}</span>
              </div>
              <div>{sourceBookCount === null ? t('mergeAuthorsModal.counting', 'Counting books…') : `${sourceBookCount} ${t('mergeAuthorsModal.willMove', 'book(s) will move to the target.')}`}</div>
              <div className="text-fg-muted">
                {t('mergeAuthorsModal.aliasPreserved', 'Alias preserved:')} <span className="font-mono">{source.authorName}</span>
                {source.foreignAuthorId ? ` (${source.foreignAuthorId})` : ''}
              </div>
            </div>
          )}

          {error && (
            <div className="text-xs text-danger-strong bg-danger-subtle border border-danger-border rounded px-3 py-2">
              {error}
            </div>
          )}
        </div>

        <div className="p-4 border-t border-slate-200 dark:border-zinc-800 flex justify-end gap-2">
          <button
            onClick={onClose}
            className="px-4 py-2 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white"
          >
            {t('mergeAuthorsModal.cancel')}
          </button>
          <button
            onClick={submit}
            disabled={!canSubmit}
            className={`px-4 py-2 ${primaryFill} disabled:opacity-50 disabled:cursor-not-allowed rounded text-sm font-medium`}
          >
            {busy ? t('mergeAuthorsModal.merging') : t('mergeAuthorsModal.mergeButton')}
          </button>
        </div>
        </>
        )}
      </div>
    </div>
  )
}
