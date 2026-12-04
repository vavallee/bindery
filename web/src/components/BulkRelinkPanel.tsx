import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Link } from 'react-router'
import { api, BulkRelinkReview, BulkRelinkStatus } from '../api/client'
import { metadataSourceLink, providerDisplayName } from '../util/metadataSource'
import { btn, btnSize } from './buttons'

interface Props {
  // Changes each time the page starts a run, so the panel reads it.
  runKey: number
  // An author's metadata changed: the list behind the panel is stale.
  onChanged: () => void
}

/**
 * Progress and review list of a bulk "change metadata provider" run (#4231).
 * Nothing the server was unsure of has been changed: each of those authors
 * waits here until the person picks its record.
 */
export default function BulkRelinkPanel({ runKey, onChanged }: Props) {
  const { t } = useTranslation()
  const [status, setStatus] = useState<BulkRelinkStatus | null>(null)
  const [linking, setLinking] = useState<number | null>(null)
  const [errors, setErrors] = useState<Record<number, string>>({})

  const load = useCallback(() => api.bulkRelinkStatus().then(setStatus).catch(() => { /* try again on the next poll */ }), [])

  useEffect(() => { setErrors({}); void load() }, [load, runKey])

  const running = status?.status === 'running'
  useEffect(() => {
    if (!running) return
    const id = setInterval(() => void load(), 2000)
    return () => clearInterval(id)
  }, [running, load])

  const linkedCount = status?.linked.length ?? 0
  useEffect(() => {
    if (!running && linkedCount > 0) onChanged()
  // Only when the run ends or links more, not when the page's loader changes.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [running, linkedCount])

  if (!status || status.status === 'idle') return null
  const provider = providerDisplayName(status.provider)

  const link = async (item: BulkRelinkReview, candidate: BulkRelinkReview['candidates'][number]) => {
    setLinking(item.authorId)
    setErrors(prev => ({ ...prev, [item.authorId]: '' }))
    try {
      await api.relinkAuthorUpstream(item.authorId, { foreignAuthorId: candidate.foreignAuthorId, authorName: candidate.authorName })
      await load()
      onChanged()
    } catch (err) {
      setErrors(prev => ({ ...prev, [item.authorId]: err instanceof Error ? err.message : t('authorMetadataLink.linkFailed') }))
    } finally {
      setLinking(null)
    }
  }

  const dismiss = () => api.cancelBulkRelink().then(load).catch(err => alert(err instanceof Error ? err.message : String(err)))

  return (
    <section aria-label={t('bulkRelink.title', { provider })} className="mb-4 rounded-md border border-slate-300 dark:border-zinc-700 bg-slate-100 dark:bg-zinc-900 text-sm">
      <div className="flex flex-wrap items-center gap-3 px-3 py-2">
        <div className="flex-1 min-w-0">
          <h3 className="font-semibold">{t('bulkRelink.title', { provider })}</h3>
          <p role="status">
            {t(`bulkRelink.status.${status.status}`, { done: status.done, total: status.total })}{' '}
            {t('bulkRelink.counts', { linked: linkedCount, review: status.review.length, skipped: status.skipped, failed: status.failed })}
          </p>
          {status.stopReason && <p className="text-danger-strong">{t(`bulkRelink.stop.${status.stopReason}`)}</p>}
        </div>
        <button type="button" onClick={dismiss} className={`${btn.secondary} ${btnSize.sm}`}>
          {running ? t('common.cancel') : t('common.dismiss')}
        </button>
      </div>

      {linkedCount > 0 && (
        <details className="px-3 pb-2">
          <summary className="cursor-pointer">{t('bulkRelink.linkedTitle', { count: linkedCount })}</summary>
          <ul className="mt-1 space-y-1">
            {status.linked.map(item => (
              <li key={item.authorId}>
                <Link to={`/author/${item.authorId}`} className="underline">{item.authorName}</Link> {item.foreignAuthorId}
              </li>
            ))}
          </ul>
        </details>
      )}

      {status.review.length > 0 && (
        <ul className="max-h-96 overflow-y-auto border-t border-slate-300 dark:border-zinc-700 divide-y divide-slate-200 dark:divide-zinc-800">
          {status.review.map(item => (
            <li key={item.authorId} className="px-3 py-2">
              <Link to={`/author/${item.authorId}`} className="font-medium underline">{item.authorName}</Link>
              <span className="ml-2 text-slate-600 dark:text-zinc-400">{t(`bulkRelink.reason.${item.reason}`)}</span>
              {item.canonicalAuthorId && (
                <Link to={`/author/${item.canonicalAuthorId}`} className="ml-2 underline">{t('authorMetadataLink.openExisting')}</Link>
              )}
              <ul className="mt-1 space-y-1">
                {item.candidates.map(candidate => {
                  const source = metadataSourceLink(candidate.foreignAuthorId, 'author')
                  return (
                    <li key={candidate.foreignAuthorId} className="flex flex-wrap items-center gap-2">
                      <span>{candidate.authorName}</span>
                      <span className="text-slate-500 dark:text-zinc-500">
                        {[candidate.disambiguation, candidate.bookCount ? t('authorMetadataLink.books', { count: candidate.bookCount }) : '', candidate.foreignAuthorId].filter(Boolean).join(' · ')}
                      </span>
                      {source && (
                        <a href={source.url} target="_blank" rel="noreferrer" className="underline">{t('authorMetadataLink.verify', { source: source.label })}</a>
                      )}
                      {item.reason !== 'conflict' && !running && (
                        <button
                          type="button"
                          disabled={linking !== null}
                          onClick={() => void link(item, candidate)}
                          aria-label={t('bulkRelink.linkLabel', { name: item.authorName, id: candidate.foreignAuthorId })}
                          className={`${btn.primary} ${btnSize.sm}`}
                        >
                          {t('authorMetadataLink.link')}
                        </button>
                      )}
                    </li>
                  )
                })}
              </ul>
              {errors[item.authorId] && <p role="alert" className="mt-1 text-danger-strong">{errors[item.authorId]}</p>}
            </li>
          ))}
        </ul>
      )}
    </section>
  )
}
