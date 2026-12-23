import { useEffect, useState, useRef } from 'react'
import { Link, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, isNoDownloadClientError, isNoEligibleClientError, SearchResult } from '../api/client'
import { formatBytes } from '../util/format'
import { useConfirmDialog } from '../components/useConfirmDialog'
import { grabErrorText, grabWithForceConfirm } from '../util/forceGrab'
import { primaryFill } from '../components/buttons'
import Alert from '../components/Alert'
import { useIsAdmin } from '../auth/AuthContext'
import ReleaseSwarm from '../components/ReleaseSwarm'
import { SoulseekBadge, SoulseekDetail, isSoulseek } from '../components/SoulseekRelease'
import { errorText } from '../util/errorText'
import { appendSourceResults } from '../util/appendSourceResults'
import SourcesStatus, { SourcesPhase } from '../components/SourcesStatus'

export default function SearchPage() {
  const { t } = useTranslation()
  const { confirm, confirmDialog } = useConfirmDialog()
  // The header search's "Search indexers for …" row lands here with ?q=.
  const [searchParams, setSearchParams] = useSearchParams()
  const initialQuery = searchParams.get('q') ?? ''
  const [query, setQuery] = useState(initialQuery)
  const [results, setResults] = useState<SearchResult[] | null>(null)
  const [searching, setSearching] = useState(false)
  const [grabbing, setGrabbing] = useState<string | null>(null)
  const [grabbed, setGrabbed] = useState<Set<string>>(new Set())
  const [error, setError] = useState<string | null>(null)
  // When a grab fails because no download client of the needed protocol is
  // enabled (#959 backend error), we swap the raw error for a contextual nudge
  // linking to the client settings — shown regardless of whether the library is
  // empty, which the first-run guidance (#960) didn't cover (#968).
  const [needsClient, setNeedsClient] = useState(false)
  // Same idea, for a grab that failed because every enabled client of the
  // right protocol has opted out of this release's media type (book/audiobook
  // eligibility checkboxes) rather than none being enabled at all.
  const [needsEligibleClient, setNeedsEligibleClient] = useState<'ebook' | 'audiobook' | null>(null)
  // How many indexers are enabled, for the line under the search box. Admins
  // only: the list is admin only on the server, as for SetupBanner. null until
  // it is known and after a failed read, which show nothing rather than a
  // wrong count.
  const isAdmin = useIsAdmin()
  const [enabledIndexers, setEnabledIndexers] = useState<number | null>(null)
  useEffect(() => {
    if (!isAdmin) return
    let cancelled = false
    api.listIndexers()
      .then(list => { if (!cancelled) setEnabledIndexers(list.filter(i => i.enabled).length) })
      .catch(() => { if (!cancelled) setEnabledIndexers(null) })
    return () => { cancelled = true }
  }, [isAdmin])
  const inputRef = useRef<HTMLInputElement>(null)
  const lastRun = useRef('')
  // Two quick header searches: only the latest one's answer is shown, even
  // when the earlier, slower one comes back last.
  const searchSeq = useRef(0)
  const searchAbort = useRef<AbortController | null>(null)
  useEffect(() => () => searchAbort.current?.abort(), [])
  const [sourcesPhase, setSourcesPhase] = useState<SourcesPhase>('idle')

  useEffect(() => {
    document.title = `${t('search.pageTitle', 'Search')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  const search = async (raw: string = query) => {
    const q = raw.trim()
    if (!q) return
    // The URL follows the query, so a reload or Back keeps it, and the effect
    // below knows this one already ran.
    lastRun.current = q
    if (searchParams.get('q') !== q) setSearchParams({ q }, { replace: true })
    setSearching(true)
    setError(null)
    setNeedsClient(false)
    setNeedsEligibleClient(null)
    setResults(null)
    setSourcesPhase('idle')
    const seq = ++searchSeq.current
    // A newer search, or leaving the page, aborts this one, which also cancels
    // the server's pending Soulseek search (#4604).
    searchAbort.current?.abort()
    const ctl = new AbortController()
    searchAbort.current = ctl
    try {
      const first = await api.searchIndexersPhase(q, 'defer', ctl.signal)
      if (seq !== searchSeq.current) return
      setResults(first.results ?? [])
      setSearching(false)
      if (!first.sourcesPending) return
      setSourcesPhase('pending')
      try {
        const more = await api.searchIndexersPhase(q, 'only', ctl.signal)
        if (seq !== searchSeq.current) return
        setResults(prev => appendSourceResults(prev, more.results ?? []))
        setSourcesPhase('idle')
      } catch {
        if (seq === searchSeq.current) setSourcesPhase('error')
      }
    } catch (e) {
      if (seq === searchSeq.current) {
        setError(errorText(e, t('search.searchFailed', 'Search failed')))
        setSearching(false)
      }
    }
  }

  // Arriving from the header with a query runs it, so the row reads as
  // "search for this" rather than "go to a page and type it again". That
  // includes a header search for a new query made while already on /search:
  // the page stays mounted and only ?q= changes, so the effect keys on the
  // query, not on mount. lastRun stops a search typed here from running
  // twice; it also means a header search for the query already shown does
  // not run again (the URL does not change), and Search on the page does.
  useEffect(() => {
    const q = initialQuery.trim()
    if (!q || q === lastRun.current) return
    setQuery(initialQuery)
    void search(initialQuery)
    // search is recreated each render; the query is the only trigger.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [initialQuery])

  const grab = async (r: SearchResult) => {
    setGrabbing(r.guid)
    setError(null)
    setNeedsClient(false)
    setNeedsEligibleClient(null)
    try {
      const dl = await grabWithForceConfirm({
        guid: r.guid,
        title: r.title,
        nzbUrl: r.nzbUrl,
        size: r.size,
        indexerId: r.indexerId ?? undefined,
        protocol: r.protocol,
        mediaType: r.mediaType,
      }, confirm, t)
      if (!dl) return
      setGrabbed(prev => new Set(prev).add(r.guid))
    } catch (e) {
      if (isNoEligibleClientError(e)) {
        setNeedsEligibleClient(r.mediaType === 'audiobook' ? 'audiobook' : 'ebook')
      } else if (isNoDownloadClientError(e)) {
        setNeedsClient(true)
      } else {
        setError(grabErrorText(e, t))
      }
    } finally {
      setGrabbing(null)
    }
  }

  return (
    <div className="max-w-4xl mx-auto sm:px-6 lg:px-8 py-8">
      {confirmDialog}
      <h2 className="text-xl font-bold mb-6">{t('search.heading')}</h2>

      <div className="mb-6">
      <form
        onSubmit={e => { e.preventDefault(); search() }}
        className="flex gap-2"
      >
        <input
          enterKeyHint="search"
          ref={inputRef}
          value={query}
          onChange={e => setQuery(e.target.value)}
          placeholder={t('search.placeholder')}
          // min-w-0 matters: a flex item's automatic minimum size is its
          // min-content width, and an input's is its default 20-character
          // size, which pushed this row past a phone viewport.
          className="flex-1 min-w-0 bg-slate-100 dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
          autoFocus
        />
        <button
          type="submit"
          disabled={searching || !query.trim()}
          className={`touch-target shrink-0 whitespace-nowrap px-4 py-2 ${primaryFill} disabled:opacity-50 rounded text-sm font-medium`}
        >
          {searching ? t('search.searching') : t('search.submit')}
        </button>
      </form>

      {isAdmin && enabledIndexers !== null && (enabledIndexers > 0 ? (
        <p className="mt-2 text-xs text-fg-muted">{t('search.indexersEnabled', { count: enabledIndexers })}</p>
      ) : (
        <Alert
          tier="warning"
          className="mt-3"
          actions={
            <Link
              to="/settings?tab=indexers"
              className={`touch-target inline-block px-3 py-1.5 ${primaryFill} rounded-md text-sm font-medium transition-colors`}
            >
              {t('search.noIndexers.action')}
            </Link>
          }
        >
          {t('search.noIndexers.body')}
        </Alert>
      ))}
      </div>

      {error && (
        <div className="mb-4 px-3 py-2 bg-danger-subtle text-danger-strong rounded text-sm">
          {error}
        </div>
      )}

      {needsClient && (
        <div className="mb-4 px-4 py-3 bg-warning-subtle text-warning-strong border border-warning-border rounded-lg text-sm">
          <p className="mb-2">{t('search.noClient.body')}</p>
          <Link
            to="/settings?tab=clients"
            className={`touch-target inline-block px-3 py-1.5 ${primaryFill} rounded-md text-sm font-medium transition-colors`}
          >
            {t('search.noClient.action')}
          </Link>
        </div>
      )}

      {needsEligibleClient && (
        <div className="mb-4 px-4 py-3 bg-warning-subtle text-warning-strong border border-warning-border rounded-lg text-sm">
          <p className="mb-2">{t(needsEligibleClient === 'audiobook' ? 'search.noEligibleClient.bodyAudiobooks' : 'search.noEligibleClient.bodyBooks')}</p>
          <Link
            to="/settings?tab=clients"
            className={`touch-target inline-block px-3 py-1.5 ${primaryFill} rounded-md text-sm font-medium transition-colors`}
          >
            {t('search.noEligibleClient.action')}
          </Link>
        </div>
      )}

      {results !== null && results.length === 0 && sourcesPhase !== 'pending' && (
        <div className="text-center py-10 text-sm text-fg-muted border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          {t('search.noResults')}
        </div>
      )}

      {results !== null && results.length > 0 && (
        <div>
          <p className="text-xs text-fg-muted mb-2">{t('search.resultCount', { count: results.length })}</p>
          <div className="space-y-1">
            {results.map(r => (
              <div
                key={r.guid}
                className="flex items-center justify-between p-2 border border-slate-200 dark:border-zinc-800 rounded bg-slate-100 dark:bg-zinc-900 text-xs"
              >
                <div className="min-w-0 mr-3">
                  <span className="flex items-center gap-1.5 min-w-0">
                    {isSoulseek(r) && <SoulseekBadge />}
                    <span className="truncate block text-slate-800 dark:text-zinc-200">{r.title}</span>
                  </span>
                  <span className="text-fg-muted truncate block">
                    {r.indexerName}{r.size ? ` · ${formatBytes(r.size)}` : ''}{r.grabs ? ` · ${r.grabs} grabs` : ''}
                    <ReleaseSwarm seeders={r.seeders} peers={r.peers} />
                    {isSoulseek(r) && <SoulseekDetail r={r} />}
                    {r.language && <span className="ml-2 uppercase">{r.language}</span>}
                  </span>
                </div>
                {grabbed.has(r.guid) ? (
                  <span className="px-3 py-2 text-success text-[11px] font-medium flex-shrink-0">
                    {t('search.grabbed')}
                  </span>
                ) : (
                  <button
                    onClick={() => grab(r)}
                    disabled={grabbing !== null}
                    className={`touch-target px-3 py-2 ${primaryFill} disabled:opacity-50 rounded text-[11px] font-medium flex-shrink-0`}
                  >
                    {grabbing === r.guid ? t('search.grabbing') : t('search.grab')}
                  </button>
                )}
              </div>
            ))}
          </div>
        </div>
      )}

      <SourcesStatus phase={sourcesPhase} />
    </div>
  )
}
