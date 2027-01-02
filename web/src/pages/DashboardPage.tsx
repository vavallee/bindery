import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, type CollectionStats } from '../api/client'
import EmptyState from '../components/EmptyState'
import { SkeletonCards, SkeletonRows } from '../components/Skeleton'
import CoverImage from '../components/CoverImage'
import CoverPlaceholder from '../components/CoverPlaceholder'
import StatTile from '../components/stats/StatTile'
import ProgressBar from '../components/stats/ProgressBar'
import BarChart from '../components/stats/BarChart'
import YearRecap from '../components/dashboard/YearRecap'
import { btn, btnSize } from '../components/buttons'
import HealthStrip from '../components/dashboard/HealthStrip'
import { useIsAdmin } from '../auth/AuthContext'

// The collection at a glance. Bindery has no reader, so this is
// about completeness, not reading: what the library holds, what it is still
// looking for, and which series are close to done. It reads general to
// specific, every value is printed as text, and each tile links to the list
// whose total it shows.

const HEALTH_WAIT_MS = 3000
const CARD = 'p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900'
const SECTION_TITLE = 'text-base font-semibold mb-3'

function monthLabel(month: string, locale: string, withYear: boolean): string {
  const [y, m] = month.split('-').map(Number)
  if (!y || !m) return month
  const opts: Intl.DateTimeFormatOptions = withYear
    ? { month: 'short', year: 'numeric', timeZone: 'UTC' }
    : { month: 'short', timeZone: 'UTC' }
  try {
    return new Intl.DateTimeFormat(locale, opts).format(new Date(Date.UTC(y, m - 1, 1)))
  } catch {
    return month
  }
}

export default function DashboardPage() {
  const { t, i18n } = useTranslation()
  // The health list is admin only server side; a non admin never asks.
  const isAdmin = useIsAdmin()
  const [stats, setStats] = useState<CollectionStats | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)
  // The health strip's height is unknown until it answers, so nothing is drawn
  // under it before then (#4814). A non admin has no strip to wait for.
  const [healthSettled, setHealthSettled] = useState(false)
  const healthPending = isAdmin && !healthSettled

  // A health request that never answers must not hold the page at its title.
  // After this long the rest draws anyway and the strip lands when it can.
  useEffect(() => {
    if (!healthPending) return
    const timer = setTimeout(() => setHealthSettled(true), HEALTH_WAIT_MS)
    return () => clearTimeout(timer)
  }, [healthPending])

  useEffect(() => {
    document.title = `${t('dashboard.title')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  useEffect(() => {
    let live = true
    setError(null)
    api.collectionStats()
      .then(s => { if (live) setStats(s) })
      .catch(err => { if (live) setError(err instanceof Error ? err.message : String(err)) })
    return () => { live = false }
  }, [attempt])

  // The header carries the health list, so it sits above the stat tiles and
  // stays on screen whatever state the collection figures are in: a broken
  // indexer matters most on the empty install that cannot fill.
  const header = (
    <>
      <div className="flex items-center justify-between gap-3 flex-wrap mb-6">
        <h2 className="text-2xl font-bold">{t('dashboard.title')}</h2>
      </div>
      {isAdmin && <HealthStrip onSettled={() => setHealthSettled(true)} />}
    </>
  )

  // Same children shape as every branch below, so the strip is not remounted.
  if (healthPending) return <div>{header}{null}</div>

  if (error) {
    return (
      <div>
        {header}
        <EmptyState
          title={t('dashboard.loadFailed')}
          hint={error}
          action={<button type="button" onClick={() => { setStats(null); setAttempt(n => n + 1) }} className={`${btn.secondary} ${btnSize.md}`}>{t('common.retry')}</button>}
        />
      </div>
    )
  }

  if (!stats) {
    return (
      <div>
        {header}
        <div className="space-y-6">
          <SkeletonRows rows={2} label={t('dashboard.loading')} />
          <SkeletonCards cards={6} label={t('dashboard.loading')} />
        </div>
      </div>
    )
  }

  const { totals, formats, growth, series, authors, recent } = stats
  if (totals.booksInLibrary === 0 && totals.authors === 0) {
    return (
      <div>
        {header}
        <EmptyState
          title={t('dashboard.emptyTitle')}
          hint={t('dashboard.emptyHint')}
          action={<Link to="/" className={`${btn.primary} ${btnSize.md}`}>{t('dashboard.addAuthor')}</Link>}
        />
      </div>
    )
  }

  const formatTotal = formats.ebook + formats.audiobook + formats.both
  // Fixed category colours (index.css --format-*), not the accent: with the
  // blue preset the accent used to equal the "both" blue.
  const formatParts = [
    { key: 'ebook', value: formats.ebook, label: t('dashboard.formats.ebook'), cls: 'bg-format-ebook' },
    { key: 'audiobook', value: formats.audiobook, label: t('dashboard.formats.audiobook'), cls: 'bg-format-audiobook' },
    { key: 'both', value: formats.both, label: t('dashboard.formats.both'), cls: 'bg-format-both' },
  ]
  const growthTotal = growth.reduce((n, m) => n + m.count, 0)
  const locale = i18n.language || 'en'
  const bars = growth.map(m => ({
    key: m.month,
    value: m.count,
    title: t('dashboard.growth.barTitle', { month: monthLabel(m.month, locale, true), count: m.count }),
  }))

  return (
    <div>
      {header}

      {/* 1. Headline figures, each a link to the list it counts. */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-4 mb-6">
        <StatTile label={t('dashboard.tiles.inLibrary')} value={totals.booksInLibrary} to="/books?status=imported" />
        <StatTile label={t('dashboard.tiles.wanted')} value={totals.wanted} to="/wanted" />
        <StatTile
          label={t('dashboard.tiles.seriesComplete')}
          value={series.complete}
          detail={t('dashboard.tiles.seriesTracked', { count: totals.seriesTracked })}
          to="/series?filter=complete"
        />
        <StatTile
          label={t('dashboard.tiles.authors')}
          value={totals.authors}
          detail={t('dashboard.tiles.monitoredAuthors', { count: totals.monitoredAuthors })}
          to="/"
        />
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 mb-6">
        {/* 2. Format split. The bar is a picture of the numbers below it. */}
        <section className={CARD} aria-labelledby="dash-formats">
          <h3 id="dash-formats" className={SECTION_TITLE}>{t('dashboard.formats.title')}</h3>
          {formatTotal === 0 ? (
            <p className="text-sm text-fg-muted">{t('dashboard.formats.none')}</p>
          ) : (
            <>
              <div className="flex h-3 w-full gap-0.5 rounded-full overflow-hidden" aria-hidden="true" data-testid="format-bar">
                {formatParts.filter(p => p.value > 0).map(p => (
                  <div key={p.key} className={p.cls} style={{ width: `${(p.value / formatTotal) * 100}%` }} title={`${p.label}: ${p.value}`} />
                ))}
              </div>
              <ul className="mt-3 space-y-1 text-sm">
                {formatParts.map(p => (
                  <li key={p.key} className="flex items-center gap-2">
                    <span className={`inline-block w-3 h-3 rounded-sm ${p.cls}`} aria-hidden="true" />
                    <span className="flex-1">{p.label}</span>
                    <span className="tabular-nums font-medium">{p.value.toLocaleString()}</span>
                    <span className="tabular-nums text-fg-muted w-12 text-right">{Math.round((p.value / formatTotal) * 100)}%</span>
                  </li>
                ))}
              </ul>
            </>
          )}
        </section>

        {/* 3. Acquisitions per month. */}
        <section className={CARD} aria-labelledby="dash-growth">
          <div className="flex items-baseline justify-between gap-3 flex-wrap mb-3">
            <h3 id="dash-growth" className="text-base font-semibold">{t('dashboard.growth.title')}</h3>
            <span className="text-sm text-fg-muted">{t('dashboard.growth.total', { count: growthTotal })}</span>
          </div>
          <p className="text-xs text-fg-muted mb-3">{t('dashboard.growth.hint')}</p>
          <BarChart data={bars} />
          {growth.length > 0 && (
            <div className="flex justify-between text-xs text-fg-muted mt-1" aria-hidden="true">
              <span>{monthLabel(growth[0].month, locale, true)}</span>
              <span>{monthLabel(growth[growth.length - 1].month, locale, true)}</span>
            </div>
          )}
          <table className="sr-only">
            <caption>{t('dashboard.growth.title')}</caption>
            <thead>
              <tr>
                <th scope="col">{t('dashboard.growth.tableMonth')}</th>
                <th scope="col">{t('dashboard.growth.tableCount')}</th>
              </tr>
            </thead>
            <tbody>
              {growth.map(m => (
                <tr key={m.month}>
                  <td>{monthLabel(m.month, locale, true)}</td>
                  <td>{m.count}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 mb-6">
        {/* 4. Series closest to complete. */}
        <section className={CARD} aria-labelledby="dash-series">
          <h3 id="dash-series" className={SECTION_TITLE}>{t('dashboard.series.title')}</h3>
          {series.nearlyComplete.length === 0 ? (
            <p className="text-sm text-fg-muted">{t('dashboard.series.none')}</p>
          ) : (
            <ul className="space-y-3">
              {series.nearlyComplete.map(s => (
                <li key={s.id}>
                  <Link to="/series" state={{ seriesId: s.id }} className="block group">
                    <div className="flex items-baseline justify-between gap-3 text-sm">
                      <span className="font-medium truncate group-hover:underline" title={s.title}>{s.title}</span>
                      <span className="flex-shrink-0 text-fg-muted tabular-nums">
                        {t('dashboard.series.progress', { owned: s.owned, total: s.total })}
                        {' · '}
                        <span className="text-warning-strong">{t('dashboard.series.missing', { count: s.missing })}</span>
                      </span>
                    </div>
                    <ProgressBar
                      className="mt-1.5"
                      value={s.owned}
                      max={s.total}
                      label={t('dashboard.series.progressLabel', { title: s.title, owned: s.owned, total: s.total })}
                    />
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </section>

        {/* 5. Authors the library holds most of. */}
        <section className={CARD} aria-labelledby="dash-authors">
          <h3 id="dash-authors" className={SECTION_TITLE}>{t('dashboard.authors.title')}</h3>
          {authors.length === 0 ? (
            <p className="text-sm text-fg-muted">{t('dashboard.authors.none')}</p>
          ) : (
            <ol className="space-y-2">
              {authors.map(a => (
                <li key={a.id}>
                  <Link to={`/author/${a.id}`} className="flex items-center gap-3 text-sm group">
                    <CoverImage
                      loading="lazy"
                      decoding="async"
                      src={a.imageUrl}
                      alt=""
                      className="w-8 h-8 rounded-full object-cover flex-shrink-0"
                      fallback={<CoverPlaceholder id={a.id} title={a.name} show="initials" size="sm" className="w-8 h-8 rounded-full flex-shrink-0" />}
                    />
                    <span className="flex-1 truncate font-medium group-hover:underline">{a.name}</span>
                    <span className="flex-shrink-0 tabular-nums text-fg-muted">{t('dashboard.authors.owned', { owned: a.owned, total: a.total })}</span>
                  </Link>
                </li>
              ))}
            </ol>
          )}
        </section>
      </div>

      {/* 6. Recently added. */}
      <section aria-labelledby="dash-recent">
        <div className="flex items-baseline justify-between gap-3 flex-wrap mb-3">
          <h3 id="dash-recent" className="text-base font-semibold">{t('dashboard.recent.title')}</h3>
          <Link to="/books?status=imported" className="text-sm text-accent-text hover:underline inline-block touch-target">{t('dashboard.viewAll')}</Link>
        </div>
        {recent.length === 0 ? (
          <p className="text-sm text-fg-muted">{t('dashboard.recent.none')}</p>
        ) : (
          <ul className="grid grid-cols-3 sm:grid-cols-4 md:grid-cols-6 gap-4">
            {recent.map(b => (
              <li key={b.id}>
                <Link to={`/book/${b.id}`} className="block group">
                  <div className="aspect-[2/3] rounded-md overflow-hidden bg-slate-200 dark:bg-zinc-800">
                    <CoverImage
                      loading="lazy"
                      decoding="async"
                      src={b.imageUrl}
                      alt={b.title}
                      className="w-full h-full object-cover"
                      fallback={<CoverPlaceholder id={b.id} title={b.title} show="initials" className="w-full h-full" />}
                    />
                  </div>
                  <p className="text-xs font-medium truncate mt-1 group-hover:underline" title={b.title}>{b.title}</p>
                  {b.authorName && <p className="text-[10px] text-fg-muted truncate">{b.authorName}</p>}
                </Link>
              </li>
            ))}
          </ul>
        )}
      </section>

      {/* 7. The year in collecting, with a share image made in the browser. */}
      <YearRecap />
    </div>
  )
}
