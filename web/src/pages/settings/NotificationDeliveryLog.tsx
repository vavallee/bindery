import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, NotificationDelivery } from '../../api/client'
import Checkbox from '../../components/Checkbox'
import { errorText } from '../../util/errorText'

// The same labels the trigger chips use, by the event type on the wire.
const EVENT_LABEL_KEYS: Record<string, string> = {
  grabbed: 'settings.notifications.trigger.grab',
  bookImported: 'settings.notifications.trigger.import',
  downloadFailed: 'settings.notifications.trigger.failure',
  upgrade: 'settings.notifications.trigger.upgrade',
  health: 'settings.notifications.trigger.health',
  bookAnnounced: 'settings.notifications.onBookAnnouncedToggle',
  requestCreated: 'settings.notifications.requestToggle',
}

// A pending row that has already failed is waiting for a retry.
function statusOf(d: NotificationDelivery): 'delivered' | 'failed' | 'retrying' | 'queued' {
  if (d.state !== 'pending') return d.state
  return d.attempts > 0 ? 'retrying' : 'queued'
}

const STATUS_CLASS = {
  delivered: 'bg-success-subtle text-success-strong',
  failed: 'bg-danger-subtle text-danger-strong',
  retrying: 'bg-warning-subtle text-warning-strong',
  queued: 'bg-slate-200 dark:bg-zinc-800 text-fg-muted',
}

// The webhook delivery log (#4059), newest first. targetsKey changes when a
// target is added, removed or switched, which changes what the log holds.
export default function NotificationDeliveryLog({ targetsKey = '' }: { targetsKey?: string }) {
  const { t } = useTranslation()
  // null until the first answer for the current filter.
  const [rows, setRows] = useState<NotificationDelivery[] | null>(null)
  const [problemsOnly, setProblemsOnly] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const latest = useRef(0)

  const load = useCallback(async () => {
    const seq = ++latest.current
    try {
      const data = await api.listNotificationDeliveries(problemsOnly)
      if (seq !== latest.current) return // an older answer arriving late
      setRows(data)
      setError(null)
    } catch (err: unknown) {
      if (seq === latest.current) setError(errorText(err, ''))
    }
  }, [problemsOnly])

  useEffect(() => { void load() }, [load, targetsKey])

  const reason = (d: NotificationDelivery) =>
    d.errorCode === 'http_status'
      ? t('settings.notifications.log.reason.http_status', { status: d.statusCode })
      : t(`settings.notifications.log.reason.${d.errorCode}`)

  return (
    <section className="mt-8" aria-labelledby="notification-delivery-log">
      <div className="flex flex-wrap gap-3 justify-between items-center mb-2">
        <h3 id="notification-delivery-log" className="text-lg font-semibold">{t('settings.notifications.log.heading')}</h3>
        <div className="flex items-center gap-3 text-xs text-fg-muted">
          <label className="flex items-center gap-1.5 pointer-coarse:py-3">
            <Checkbox checked={problemsOnly} onChange={v => { setRows(null); setProblemsOnly(v) }} label={t('settings.notifications.log.problemsOnly')} />
            {t('settings.notifications.log.problemsOnly')}
          </label>
          <button type="button" onClick={() => void load()} className="hover:text-slate-900 dark:hover:text-white">
            {t('settings.notifications.log.refresh')}
          </button>
        </div>
      </div>
      <p className="text-xs text-fg-muted mb-3">{t('settings.notifications.log.help')}</p>
      {error !== null ? (
        <div role="alert" className="px-3 py-1.5 rounded text-xs bg-danger-subtle text-danger-strong">
          {t('settings.notifications.log.loadFailed', { error: error || t('common.unknownError') })}
        </div>
      ) : rows === null ? (
        <p className="text-fg-muted text-sm">{t('common.loading')}</p>
      ) : rows.length === 0 ? (
        <p className="text-fg-muted text-sm">
          {t(problemsOnly ? 'settings.notifications.log.noProblems' : 'settings.notifications.log.empty')}
        </p>
      ) : (
        <ul className="divide-y divide-slate-200 dark:divide-zinc-800 border border-slate-200 dark:border-zinc-800 rounded-lg">
          {rows.map(d => {
            const status = statusOf(d)
            return (
              <li key={d.id} className="p-3 text-xs flex flex-wrap items-start justify-between gap-2">
                <div className="min-w-0">
                  <p className="text-sm break-words">
                    <span className="font-medium">{EVENT_LABEL_KEYS[d.eventType] ? t(EVENT_LABEL_KEYS[d.eventType]) : d.eventType}</span>
                    {d.subject && <>{': '}{d.subject}</>}
                  </p>
                  <p className="text-fg-muted mt-0.5">
                    {d.notificationName}
                    {d.createdAt && <> · {new Date(d.createdAt).toLocaleString()}</>}
                  </p>
                  {d.errorCode && (
                    <p className="text-fg-muted mt-0.5">
                      {reason(d)}
                      {d.attempts > 0 && <> · {t('settings.notifications.log.attempts', { count: d.attempts })}</>}
                      {d.nextAttemptAt && <> · {t('settings.notifications.log.nextAttempt', { time: new Date(d.nextAttemptAt).toLocaleString() })}</>}
                    </p>
                  )}
                </div>
                <span className={`px-1.5 py-0.5 rounded flex-shrink-0 ${STATUS_CLASS[status]}`}>
                  {t(`settings.notifications.log.status.${status}`)}
                </span>
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
