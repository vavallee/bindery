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
  // The providers an author can be moved to, as the server reports them.
  onProviders?: (providers: string[]) => void
}

/**
 * Progress and review list of a bulk "change metadata provider" run (#4231).
 * Nothing the server was unsure of has been changed: each of those authors
 * waits here until the person picks its record.
 */
export default function BulkRelinkPanel({ runKey, onChanged, onProviders }: Props) {
  const { t } = useTranslation()
  const [status, setStatus] = useState<BulkRelinkStatus | null>(null)
  const [linking, setLinking] = useState<number | null>(null)
  const [errors, setErrors] = useState<Record<number, string>>({})

  const load = useCallback(() => api.bulkRelinkStatus().then(setStatus).catch(() => { /* try again on the next poll */ }), [])

  const providers = status?.providers?.join(',') ?? ''
  useEffect(() => {
    onProviders?.(providers ? providers.split(',') : [])
  // onProviders is a state setter; only a changed list matters.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [providers])

  useEffect(() => { setErrors({}); void load() }, [load, runKey])

  const running = status?.status === 'running'
  const otherRunning = status?.otherRunning === true
  useEffect(() => {
    if (!running && !otherRunning) return
    const id = setInterval(() => void load(), 2000)
    return () => clearInterval(id)
  }, [running, otherRunning, load])

  const linkedCount = status?.linked.length ?? 0
  useEffect(() => {
    if (!running && linkedCount > 0) onChanged()
  // Only when the run ends or links more, not when the page's loader changes.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [running, linkedCount])

  const cancel = (other: boolean) =>
    api.cancelBulkRelink(other).then(load).catch(err => alert(err instanceof Error ? err.message : String(err)))

  const otherNotice = otherRunning && (
    <div className="mb-4 flex flex-wrap items-center gap-3 px-3 py-2 rounded-md text-sm bg-warning-subtle border border-warning-border text-warning-strong">
      <span className="flex-1">{t('bulkRelink.otherRunning')}</span>
      <button type="button" onClick={() => void cancel(true)} className={`${btn.secondary} ${btnSize.sm}`}>
        {t('bulkRelink.cancelOther')}
      </button>
    </div>
  )

  if (!status || status.status === 'idle') return otherNotice || null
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

  const verifyLink = (foreignId: string) => {
    const source = metadataSourceLink(foreignId, 'author')
    return source && (
      <a href={source.url} target="_blank" rel="noreferrer" className="underline">{t('authorMetadataLink.verify', { source: source.label })}</a>
    )
  }

  return (
    <>
    {otherNotice}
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
        <button type="button" onClick={() => void cancel(false)} className={`${btn.secondary} ${btnSize.sm}`}>
          {running ? t('common.cancel') : t('common.dismiss')}
        </button>
      </div>

      {linkedCount > 0 && (
        <details className="px-3 pb-2">
          <summary className="cursor-pointer pointer-coarse:py-3.5">{t('bulkRelink.linkedTitle', { count: linkedCount })}</summary>
          <ul className="mt-1 space-y-1">
            {status.linked.map(item => (
              <li key={item.authorId}>
                <Link to={`/author/${item.authorId}`} className="underline">{item.authorName}</Link> {item.foreignAuthorId}{' '}
                {verifyLink(item.foreignAuthorId)}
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
                {item.candidates.map(candidate => (
                    <li key={candidate.foreignAuthorId} className="flex flex-wrap items-center gap-2">
                      <span>{candidate.authorName}</span>
                      <span className="text-slate-600 dark:text-zinc-400">
                        {[candidate.disambiguation, candidate.bookCount ? t('authorMetadataLink.books', { count: candidate.bookCount }) : '', candidate.foreignAuthorId].filter(Boolean).join(' · ')}
                      </span>
                      {verifyLink(candidate.foreignAuthorId)}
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
                ))}
              </ul>
              {item.moreCandidates && <p className="mt-1 text-slate-600 dark:text-zinc-400">{t('bulkRelink.moreCandidates')}</p>}
              {errors[item.authorId] && <p role="alert" className="mt-1 text-danger-strong">{errors[item.authorId]}</p>}
            </li>
          ))}
        </ul>
      )}
    </section>
    </>
  )
}
