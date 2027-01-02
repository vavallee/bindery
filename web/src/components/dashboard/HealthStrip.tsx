import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, type HealthCheck, type SystemHealth } from '../../api/client'
import Alert from '../Alert'

// The admin health list at the top of the Dashboard. Following Sonarr's
// Health list and Home Assistant's Repairs: only what needs attention is
// shown, each with what to do and where, and otherwise one quiet line. The
// severity is carried by an icon and a word as well as the Alert tier, never
// by colour alone. Metric charts stay in Grafana; this reads
// GET /system/health, not /metrics.
//
// The parent renders this for admins only, so a non admin never asks.

function CheckIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 20 20" fill="currentColor" className="h-4 w-4 shrink-0">
      <path fillRule="evenodd" d="M16.7 5.3a1 1 0 0 1 0 1.4l-8 8a1 1 0 0 1-1.4 0l-4-4a1 1 0 1 1 1.4-1.4L8 12.6l7.3-7.3a1 1 0 0 1 1.4 0Z" clipRule="evenodd" />
    </svg>
  )
}

function WarningIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 20 20" fill="currentColor" className="h-4 w-4 shrink-0">
      <path fillRule="evenodd" d="M8.3 2.9a2 2 0 0 1 3.4 0l6.5 11.3A2 2 0 0 1 16.5 17h-13a2 2 0 0 1-1.7-2.8L8.3 2.9ZM10 7a1 1 0 0 0-1 1v3a1 1 0 1 0 2 0V8a1 1 0 0 0-1-1Zm0 8a1 1 0 1 0 0-2 1 1 0 0 0 0 2Z" clipRule="evenodd" />
    </svg>
  )
}

function ErrorIcon() {
  return (
    <svg aria-hidden="true" viewBox="0 0 20 20" fill="currentColor" className="h-4 w-4 shrink-0">
      <path fillRule="evenodd" d="M10 18a8 8 0 1 0 0-16 8 8 0 0 0 0 16ZM7.7 6.3a1 1 0 0 0-1.4 1.4L8.6 10l-2.3 2.3a1 1 0 1 0 1.4 1.4l2.3-2.3 2.3 2.3a1 1 0 0 0 1.4-1.4L11.4 10l2.3-2.3a1 1 0 0 0-1.4-1.4L10 8.6 7.7 6.3Z" clipRule="evenodd" />
    </svg>
  )
}

function formatWhen(iso: string | undefined, locale: string): string | undefined {
  if (!iso) return iso
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  try {
    return new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' }).format(d)
  } catch {
    return iso
  }
}

// `onSettled` fires once the list has loaded or failed. The Dashboard holds the
// content under this strip until then: the strip's height is not known before
// the answer, and inserting it above content already on screen pushed that
// content down by a whole alert list (#4814).
export default function HealthStrip({ onSettled }: { onSettled?: () => void }) {
  const { t, i18n } = useTranslation()
  const [health, setHealth] = useState<SystemHealth | null>(null)
  const [failed, setFailed] = useState(false)

  useEffect(() => {
    let live = true
    api.systemHealth()
      .then(h => { if (live) setHealth(h) })
      .catch(() => { if (live) setFailed(true) })
      .finally(() => { if (live) onSettled?.() })
    return () => { live = false }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  if (failed) {
    return <p className="text-sm text-fg-muted mb-4" data-testid="health-load-failed">{t('dashboard.health.loadFailed')}</p>
  }
  if (!health) {
    // One line tall, the height of the common "all passing" answer.
    return (
      <div role="status" className="mb-4" data-testid="health-loading">
        <span className="sr-only">{t('dashboard.health.loading', 'Checking health')}</span>
        <div aria-hidden="true" className="h-5 w-48 rounded bg-slate-200 dark:bg-zinc-800 motion-safe:animate-pulse" />
      </div>
    )
  }

  const locale = i18n.language || 'en'
  const text = (c: HealthCheck, part: 'message' | 'fix') => {
    const params: Record<string, string | number | undefined> = { ...c.params }
    params.until = formatWhen(c.params?.until, locale)
    params.lastSuccess = formatWhen(c.params?.lastSuccess, locale)
    if (c.params?.count !== undefined) params.count = Number(c.params.count)
    return t(`dashboard.health.checks.${c.code}.${part}`, {
      ...params,
      defaultValue: part === 'message' ? c.message : c.fix,
    })
  }

  if (health.checks.length === 0) {
    return (
      <p className="flex items-center gap-2 text-sm text-fg-muted mb-4" data-testid="health-passing">
        <span className="text-success-strong"><CheckIcon /></span>
        {health.total === 0 ? t('dashboard.health.noChecks') : t('dashboard.health.allPassing', { count: health.total })}
      </p>
    )
  }

  return (
    <section className="mb-6" aria-labelledby="dash-health">
      <div className="flex items-baseline justify-between gap-3 flex-wrap mb-2">
        <h3 id="dash-health" className="text-base font-semibold">
          {t('dashboard.health.title')}: {t('dashboard.health.summary', { count: health.checks.length })}
        </h3>
        <span className="text-sm text-fg-muted">
          {t('dashboard.health.passingOf', { passing: health.passing, total: health.total })}
        </span>
      </div>
      <ul className="space-y-2">
        {health.checks.map((c, i) => (
          <li key={`${c.code}-${i}`}>
            <Alert
              tier={c.severity === 'error' ? 'error' : 'warning'}
              // A list on page load, not a live event: no assertive alert.
              role="group"
              testId="health-check"
              title={
                <span className="flex items-start gap-2">
                  {c.severity === 'error' ? <ErrorIcon /> : <WarningIcon />}
                  <span>
                    <span className="font-semibold">{t(`dashboard.health.severity.${c.severity}`)}:</span>{' '}
                    {text(c, 'message')}
                  </span>
                </span>
              }
              actions={
                c.link ? (
                  <Link to={c.link} aria-label={`${t('dashboard.health.open')}: ${text(c, 'message')}`} className="text-sm underline hover:no-underline">
                    {t('dashboard.health.open')}
                  </Link>
                ) : undefined
              }
            >
              <p className="mt-1 text-sm">
                <span className="font-medium">{t('dashboard.health.fix')}</span> {text(c, 'fix')}
              </p>
            </Alert>
          </li>
        ))}
      </ul>
    </section>
  )
}
