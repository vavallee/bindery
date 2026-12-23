import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { RequesterLibraryBook } from '../../api/client'
import { mediaTypeLabel } from './requestLabels'
import CoverImage from '../../components/CoverImage'
import { primaryFill } from '../../components/buttons'

const PAGE_SIZE = 60

// The library as a requester sees it: read only, from the projection
// endpoint, with no links into book pages and no downloads. Anything missing
// is one click away from a request.
export default function RequesterLibraryPage() {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [search, setSearch] = useState('')
  const [items, setItems] = useState<RequesterLibraryBook[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  // The book whose removal is being confirmed, and what the last one led to.
  const [confirming, setConfirming] = useState<number | null>(null)
  const [sending, setSending] = useState(false)
  const [notice, setNotice] = useState<string | null>(null)

  // Asks for the book to be removed. The server decides whether that waits for
  // an admin or happens at once; the page only reports which it was.
  const askToRemove = async (b: RequesterLibraryBook) => {
    setSending(true)
    setError(null)
    setNotice(null)
    try {
      const made = await api.requestRemoval(b.id)
      if (made.status === 'approved') {
        setItems(prev => prev.filter(x => x.id !== b.id))
        setTotal(n => Math.max(0, n - 1))
        setNotice(t('requests.library.removed', { title: b.title }))
      } else {
        setNotice(t('requests.library.removalSent', { title: b.title }))
      }
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : t('requests.library.removalFailed'))
    } finally {
      setSending(false)
      setConfirming(null)
    }
  }

  const load = useCallback(async (offset: number, term: string) => {
    setLoading(true)
    setError(null)
    try {
      const page = await api.requesterLibrary({ search: term, limit: PAGE_SIZE, offset })
      setItems(prev => (offset === 0 ? page.items : [...prev, ...page.items]))
      setTotal(page.total)
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : t('requests.library.loadFailed'))
    } finally {
      setLoading(false)
    }
  }, [t])

  useEffect(() => { void load(0, search) }, [load, search])

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-4 flex-wrap">
        <h2 className="text-2xl font-bold">{t('requests.library.title')}</h2>
        <Link to="/request" className={`px-4 py-2 ${primaryFill} rounded-md text-sm font-medium`}>
          {t('requests.library.requestSomething')}
        </Link>
      </div>

      <form
        role="search"
        onSubmit={e => { e.preventDefault(); setSearch(query.trim()) }}
        className="flex gap-2 max-w-md"
      >
        <input
          enterKeyHint="search"
          type="search"
          value={query}
          onChange={e => setQuery(e.target.value)}
          aria-label={t('requests.library.searchLabel')}
          placeholder={t('requests.library.searchPlaceholder')}
          className="flex-1 min-w-0 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm"
        />
        <button type="submit" className="px-4 py-2 rounded-md text-sm border border-slate-300 dark:border-zinc-700">{t('common.search')}</button>
      </form>

      {error && <p role="alert" className="text-sm text-danger">{error}</p>}
      {notice && <p role="status" className="text-sm text-success-strong">{notice}</p>}
      {!loading && !error && items.length === 0 && (
        <p className="text-sm text-fg-muted">{search ? t('requests.library.noMatches') : t('requests.library.empty')}</p>
      )}

      <ul className="grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6 gap-4" aria-label={t('requests.library.title')}>
        {items.map(b => (
          <li key={b.id} className="min-w-0">
            <CoverImage src={b.coverUrl} alt="" loading="lazy" decoding="async" className="w-full aspect-[2/3] object-cover rounded-md bg-slate-200 dark:bg-zinc-800"
              fallback={
                <div aria-hidden="true" className="w-full aspect-[2/3] rounded-md bg-slate-200 dark:bg-zinc-800" />
              }
            />
            <div className="mt-2 text-sm font-medium leading-snug [overflow-wrap:anywhere]">{b.title}</div>
            <div className="text-xs text-fg-muted [overflow-wrap:anywhere]">{b.authorName}</div>
            {b.series && (
              <div className="text-xs text-fg-muted [overflow-wrap:anywhere]">
                {b.seriesPosition ? t('requests.library.seriesWithPosition', { series: b.series, position: b.seriesPosition }) : b.series}
              </div>
            )}
            <div className="text-xs mt-1">
              {b.formats.length > 0
                ? b.formats.map(f => mediaTypeLabel(t, f)).join(', ')
                : t('requests.library.notYetAvailable')}
            </div>
            {confirming === b.id ? (
              <div className="mt-1 flex gap-2 text-xs">
                <button type="button" disabled={sending} onClick={() => void askToRemove(b)} aria-label={t('requests.library.confirmRemovalLabel', { title: b.title })} className="font-medium text-danger disabled:opacity-50">
                  {t('requests.library.confirmRemoval')}
                </button>
                <button type="button" disabled={sending} onClick={() => setConfirming(null)} className="text-fg-muted">{t('common.cancel')}</button>
              </div>
            ) : (
              <button type="button" onClick={() => setConfirming(b.id)} aria-label={t('requests.library.askRemovalLabel', { title: b.title })} className="touch-target mt-1 text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white">
                {t('requests.library.askRemoval')}
              </button>
            )}
          </li>
        ))}
      </ul>

      {loading && <p className="text-sm text-fg-muted">{t('common.loading')}</p>}
      {!loading && items.length < total && (
        <button type="button" onClick={() => void load(items.length, search)} className="px-4 py-2 text-sm rounded-md border border-slate-300 dark:border-zinc-700">
          {t('requests.loadMore')}
        </button>
      )}
    </div>
  )
}
