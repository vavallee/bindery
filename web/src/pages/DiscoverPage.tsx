import { useEffect, useState, useCallback, useMemo } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, Recommendation } from '../api/client'
import RecommendationRow from '../components/RecommendationRow'
import { loadFailure, type LoadFailure } from '../util/loadFailure'
import LoadError from '../components/LoadError'
import { primaryFill } from '../components/buttons'

const ROW_ORDER: Array<{ type: string; labelKey: string }> = [
  { type: 'series', labelKey: 'discover.rows.series' },
  { type: 'author_new', labelKey: 'discover.rows.author_new' },
  { type: 'genre_similar', labelKey: 'discover.rows.genre_similar' },
  { type: 'serendipity', labelKey: 'discover.rows.serendipity' },
  { type: 'genre_popular', labelKey: 'discover.rows.genre_popular' },
  { type: 'list_cross', labelKey: 'discover.rows.list_cross' },
]

export default function DiscoverPage() {
  const { t } = useTranslation()
  const [recs, setRecs] = useState<Recommendation[]>([])
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<LoadFailure | null>(null)
  const [refreshing, setRefreshing] = useState(false)
  const [enabled, setEnabled] = useState<boolean | null>(null)
  const [toast, setToast] = useState<string | null>(null)

  const load = useCallback(async () => {
    setLoadError(null)
    try {
      const data = await api.listRecommendations({ limit: 100 })
      setRecs(data)
    } catch (err) {
      setRecs([])
      setLoadError(loadFailure(err, String(err)))
    } finally {
      setLoading(false)
    }
  }, [])

  const checkEnabled = useCallback(async () => {
    try {
      const settings = await api.listSettings()
      const setting = settings.find(s => s.key === 'recommendations.enabled')
      setEnabled(setting?.value === 'true')
    } catch {
      setEnabled(true) // assume enabled if settings check fails
    }
  }, [])

  useEffect(() => {
    load()
    checkEnabled()
  }, [load, checkEnabled])

  useEffect(() => {
    document.title = `${t('nav.discover', 'Discover')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  // Auto-dismiss the toast 2.5s after it appears. Lives in an effect with
  // cleanup so the timer is cleared if the page unmounts (or the toast is
  // replaced) before it fires.
  useEffect(() => {
    if (!toast) return
    const t = setTimeout(() => setToast(null), 2500)
    return () => clearTimeout(t)
  }, [toast])

  const showToast = (msg: string) => {
    setToast(msg)
  }

  const grouped = useMemo(() => {
    const map: Record<string, Recommendation[]> = {}
    for (const rec of recs) {
      if (!map[rec.recType]) map[rec.recType] = []
      map[rec.recType].push(rec)
    }
    return map
  }, [recs])

  const handleDismiss = async (id: number) => {
    setRecs(prev => prev.filter(r => r.id !== id))
    try {
      await api.dismissRecommendation(id)
    } catch {
      // optimistic — already removed from UI
    }
  }

  const handleAdd = async (id: number) => {
    setRecs(prev => prev.filter(r => r.id !== id))
    showToast(t('discover.addedToWanted'))
    try {
      await api.addRecommendation(id)
    } catch {
      // optimistic — already removed from UI
    }
  }

  const handleExcludeAuthor = async (authorName: string) => {
    setRecs(prev => prev.filter(r => r.authorName !== authorName))
    try {
      await api.addAuthorExclusion(authorName)
    } catch {
      // optimistic — already removed from UI
    }
  }

  const handleRefresh = async () => {
    setRefreshing(true)
    try {
      await api.refreshRecommendations()
      // Wait for background regeneration then re-fetch
      setTimeout(() => {
        load().finally(() => setRefreshing(false))
      }, 2000)
    } catch {
      setRefreshing(false)
    }
  }

  // Detect cold start: have series/author_new but no genre_similar/genre_popular
  const hasSeries = (grouped['series']?.length ?? 0) > 0
  const hasAuthorNew = (grouped['author_new']?.length ?? 0) > 0
  const hasGenreSimilar = (grouped['genre_similar']?.length ?? 0) > 0
  const hasGenrePopular = (grouped['genre_popular']?.length ?? 0) > 0
  const isColdStart = (hasSeries || hasAuthorNew) && !hasGenreSimilar && !hasGenrePopular

  const hasAnyRecs = recs.length > 0

  return (
    <div>
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3 mb-6">
        <div className="min-w-0">
          <h2 className="text-2xl font-bold">{t('discover.title')}</h2>
          <p className="text-sm text-fg-muted">{t('discover.subtitle')}</p>
        </div>
        {/* Refresh regenerates recommendations, which is meaningless while the
            feature is off: the request would succeed and still produce nothing.
            Hide it in that one state rather than disable it, so there is a
            single obvious next step (the Settings link below). It stays for
            every other state, including the "not enough data yet" empty one,
            where a refresh can genuinely change the result. */}
        {enabled !== false && (
          <button
            onClick={handleRefresh}
            disabled={refreshing}
            className="shrink-0 px-4 py-2 bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700 rounded-lg text-sm font-medium disabled:opacity-50 transition-colors"
          >
            {refreshing ? t('discover.refreshing') : t('discover.refresh')}
          </button>
        )}
      </div>

      {/* Toast */}
      {toast && (
        <div className="fixed bottom-safe-6 right-safe-6 z-50 px-4 py-2.5 bg-success-fill text-on-fill rounded-lg shadow-lg text-sm font-medium animate-fade-in">
          {toast}
        </div>
      )}

      {loading ? (
        <div className="text-fg-muted">{t('common.loading')}</div>
      ) : loadError ? (
        <LoadError title={t('loadError.discover', 'Could not load recommendations')} error={loadError.message} retryable={loadError.retryable} onRetry={() => { setLoading(true); void load() }} />
      ) : !hasAnyRecs && enabled === false ? (
        /* Disabled state */
        <div className="text-center py-20">
          <svg className="w-16 h-16 mx-auto mb-4 text-slate-300 dark:text-zinc-700" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={1.5} d="M9.663 17h4.673M12 3v1m6.364 1.636l-.707.707M21 12h-1M4 12H3m3.343-5.657l-.707-.707m2.828 9.9a5.002 5.002 0 017.072 0" />
          </svg>
          <p className="text-fg-muted mb-4">{t('discover.empty.disabled')}</p>
          {/* The toggle lives on the Metadata tab, not General, which is where
              everyone looked first. Deep link straight to it: ?tab=… is the
              established way to open a Settings tab (SetupBanner, AuthorSyncNotice).
              There is no in-tab anchor or highlight pattern in Settings today,
              so the tab is as precise as this can get. */}
          <Link
            to="/settings?tab=metadata"
            className={`inline-block px-4 py-2 ${primaryFill} rounded-lg text-sm font-medium transition-colors`}
          >
            {t('discover.empty.goToSettings')}
          </Link>
        </div>
      ) : !hasAnyRecs ? (
        /* Empty state — not enough data */
        <div className="text-center py-20">
          <svg className="w-16 h-16 mx-auto mb-4 text-slate-300 dark:text-zinc-700" fill="none" stroke="currentColor" viewBox="0 0 24 24">
            <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={1.5} d="M12 6.253v13m0-13C10.832 5.477 9.246 5 7.5 5S4.168 5.477 3 6.253v13C4.168 18.477 5.754 18 7.5 18s3.332.477 4.5 1.253m0-13C13.168 5.477 14.754 5 16.5 5c1.747 0 3.332.477 4.5 1.253v13C19.832 18.477 18.247 18 16.5 18c-1.746 0-3.332.477-4.5 1.253" />
          </svg>
          <p className="text-fg-muted">{t('discover.empty.noRecs')}</p>
        </div>
      ) : (
        <>
          {/* Cold start note */}
          {isColdStart && (
            <div className="mb-6 px-4 py-3 bg-slate-100 dark:bg-zinc-900 border border-slate-200 dark:border-zinc-800 rounded-lg">
              <p className="text-sm text-fg-muted">{t('discover.empty.coldStart')}</p>
            </div>
          )}

          {/* Recommendation rows */}
          {ROW_ORDER.map(row => (
            <RecommendationRow
              key={row.type}
              title={t(row.labelKey)}
              recommendations={grouped[row.type] ?? []}
              onDismiss={handleDismiss}
              onAdd={handleAdd}
              onExcludeAuthor={handleExcludeAuthor}
            />
          ))}
        </>
      )}
    </div>
  )
}
