import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { LibraryRequest, ManagedUser, RequestStatus } from '../../api/client'
import ApproveRequestForm from './ApproveRequestForm'
import ApproveRemovalForm from './ApproveRemovalForm'
import { mediaTypeLabel, REQUESTS_CHANGED_EVENT, requestStatusClass, requestStatusLabel, requestSubject } from './requestLabels'
import { primaryFill } from '../../components/buttons'
import { loadFailure, type LoadFailure } from '../../util/loadFailure'
import LoadError from '../../components/LoadError'
import { displayLanguageName } from '../../util/language'
import { userLabel } from '../../util/userNames'

type Filter = RequestStatus | 'all'
const FILTERS: Filter[] = ['pending', 'approved', 'declined', 'all']
const PAGE_SIZE = 50

// The admin's request queue. Approve opens the choices inline under the row;
// decline takes an optional reason the requester sees. Every decision tells
// the nav badge to recount.
export default function RequestsPage() {
  const { t, i18n } = useTranslation()
  const [filter, setFilter] = useState<Filter>('pending')
  const [items, setItems] = useState<LibraryRequest[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  // A failed load of the list, kept apart from `error` (a failed decision) so it
  // gets a heading and Retry instead of a bare line.
  const [loadError, setLoadError] = useState<LoadFailure | null>(null)
  const [approving, setApproving] = useState<number | null>(null)
  const [declining, setDeclining] = useState<number | null>(null)
  const [reason, setReason] = useState('')
  // What the last approval told the approver, e.g. that the book was already
  // in the library. Shown above the list because the row has just left it.
  const [notice, setNotice] = useState<string | null>(null)

  // The queue carries only the requester's username, which for an OIDC account
  // can be a bare subject ID (#4400). Without the user list the username stands.
  const [users, setUsers] = useState<ManagedUser[]>([])
  useEffect(() => {
    api.listUsers().then(setUsers).catch(() => setUsers([]))
  }, [])
  const requester = (username: string) => {
    const u = users.find(x => x.username === username)
    return u ? userLabel(u) : username
  }

  const load = useCallback(async (offset: number) => {
    setLoading(true)
    setError(null)
    setLoadError(null)
    try {
      const page = await api.listRequestQueue({ status: filter, limit: PAGE_SIZE, offset })
      setItems(prev => (offset === 0 ? page.items : [...prev, ...page.items]))
      setTotal(page.total)
    } catch (err: unknown) {
      setLoadError(loadFailure(err, t('requests.admin.loadFailed')))
    } finally {
      setLoading(false)
    }
  }, [filter, t])

  useEffect(() => { void load(0) }, [load])

  useEffect(() => {
    document.title = `${t('requests.admin.title', 'Requests')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  const decided = (updated: LibraryRequest) => {
    setApproving(null)
    setDeclining(null)
    setReason('')
    setNotice(updated.notice ?? null)
    if (filter === 'pending') {
      setItems(prev => prev.filter(x => x.id !== updated.id))
      setTotal(n => Math.max(0, n - 1))
    } else {
      setItems(prev => prev.map(x => (x.id === updated.id ? updated : x)))
    }
    window.dispatchEvent(new Event(REQUESTS_CHANGED_EVENT))
  }

  const decline = async (r: LibraryRequest) => {
    setError(null)
    try {
      decided(await api.declineRequest(r.id, reason.trim()))
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : t('requests.admin.declineFailed'))
    }
  }

  return (
    <div className="space-y-6">
      <h2 className="text-2xl font-bold">{t('requests.admin.title')}</h2>

      <div role="tablist" aria-label={t('requests.admin.filterLabel')} className="flex gap-1 flex-wrap">
        {FILTERS.map(f => (
          <button
            key={f}
            type="button"
            role="tab"
            aria-selected={filter === f}
            onClick={() => setFilter(f)}
            className={`touch-target px-3 py-1.5 rounded-md text-sm ${filter === f ? 'bg-slate-200 dark:bg-zinc-800 font-medium' : 'text-fg-muted hover:bg-slate-200/50 dark:hover:bg-zinc-800/50'}`}
          >
            {t(`requests.admin.filter.${f}`)}
          </button>
        ))}
      </div>

      {error && <p role="alert" className="text-sm text-danger">{error}</p>}
      {notice && <p role="status" className="text-sm text-success-strong">{notice}</p>}
      {/* Centered, with a hint line, so this reads like the Queue, Discover and
          Import empty states instead of a stray left aligned sentence. */}
      {loadError && <LoadError title={t('loadError.requests', 'Could not load requests')} error={loadError.message} retryable={loadError.retryable} onRetry={() => void load(0)} />}
      {!loading && !error && !loadError && items.length === 0 && (
        <div className="text-center py-16 text-fg-muted">
          <p>{filter === 'pending' ? t('requests.admin.emptyPending') : t('requests.admin.empty')}</p>
          <p className="mt-1 text-sm">
            {filter === 'pending' ? t('requests.admin.emptyPendingHint') : t('requests.admin.emptyHint')}
          </p>
        </div>
      )}

      {items.length > 0 && (
        <ul className="divide-y divide-slate-200 dark:divide-zinc-800 border border-slate-200 dark:border-zinc-800 rounded-lg" aria-label={t('requests.admin.title')}>
          {items.map(r => (
            <li key={r.id} className="p-4">
              <div className="flex items-start justify-between gap-4 flex-wrap">
                <div className="min-w-0">
                  <div className="font-medium [overflow-wrap:anywhere]">{r.title}</div>
                  <div className="text-xs text-fg-muted mt-0.5">
                    {requestSubject(t, r)}
                    {r.kind !== 'book_removal' && <>{' · '}{mediaTypeLabel(t, r.mediaType)}</>}
                    {r.language && <>{' · '}{displayLanguageName(r.language, i18n?.resolvedLanguage)}</>}
                    {' · '}
                    {t('requests.admin.requestedBy', { username: requester(r.username ?? ''), date: new Date(r.createdAt).toLocaleDateString() })}
                    {r.createdVia === 'api_key' && <>{' · '}{t('requests.admin.createdByAPIKey')}</>}
                    {r.createdVia === 'admin' && <>{' · '}{t('requests.admin.createdByAdmin', { username: r.createdBy || t('requests.admin.deletedAdmin') })}</>}
                  </div>
                  {r.status === 'declined' && r.declineReason && (
                    <p className="text-xs mt-1">{t('requests.mine.reason', { reason: r.declineReason })}</p>
                  )}
                  {r.status === 'pending' && (r.otherRequesters?.length ?? 0) > 0 && (
                    <p className="text-xs mt-1 text-warning-strong">
                      {t('requests.admin.otherRequesters', { usernames: (r.otherRequesters ?? []).map(requester).join(', ') })}
                    </p>
                  )}
                </div>
                <div className="flex items-center gap-2 flex-shrink-0">
                  {r.kind === 'book_removal' && (
                    <span className="px-2 py-0.5 rounded-full text-xs font-medium bg-danger-subtle text-danger-strong">{t('requests.admin.removalBadge')}</span>
                  )}
                  {r.status === 'pending' && r.alreadyInLibrary && (
                    <span className="px-2 py-0.5 rounded-full text-xs font-medium bg-success-subtle text-success-strong">{t('requests.admin.alreadyInLibrary')}</span>
                  )}
                  <span className={`px-2 py-0.5 rounded-full text-xs font-medium ${requestStatusClass(r)}`}>{requestStatusLabel(t, r)}</span>
                  {r.status === 'pending' && approving !== r.id && declining !== r.id && (
                    <>
                      <button type="button" onClick={() => { setApproving(r.id); setDeclining(null) }} aria-label={t('requests.admin.approveLabel', { title: r.title })} className={`touch-target px-3 py-1 ${primaryFill} rounded text-xs font-medium`}>
                        {t('requests.admin.approve')}
                      </button>
                      <button type="button" onClick={() => { setDeclining(r.id); setApproving(null); setReason('') }} aria-label={t('requests.admin.declineLabel', { title: r.title })} className="touch-target px-3 py-1 rounded text-xs font-medium border border-slate-300 dark:border-zinc-700">
                        {t('requests.admin.decline')}
                      </button>
                    </>
                  )}
                </div>
              </div>

              {approving === r.id && r.kind === 'book_removal' && (
                <ApproveRemovalForm request={r} onApproved={decided} onCancel={() => setApproving(null)} />
              )}
              {approving === r.id && r.kind !== 'book_removal' && (
                <ApproveRequestForm request={r} onApproved={decided} onCancel={() => setApproving(null)} />
              )}

              {declining === r.id && (
                <form
                  aria-label={t('requests.admin.declineFormLabel', { title: r.title })}
                  onSubmit={e => { e.preventDefault(); void decline(r) }}
                  className="mt-3 flex gap-2 flex-wrap items-end"
                >
                  <label className="flex-1 min-w-[12rem] text-xs text-fg-muted">
                    {t('requests.admin.reason')}
                    <input
                      type="text"
                      value={reason}
                      maxLength={500}
                      onChange={e => setReason(e.target.value)}
                      className="mt-1 block w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-2 py-1.5 text-sm text-slate-900 dark:text-zinc-100"
                    />
                  </label>
                  <button type="button" onClick={() => setDeclining(null)} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
                  <button type="submit" className="touch-target px-3 py-1.5 rounded text-sm font-medium bg-danger-fill hover:bg-danger-fill-hover text-on-fill">{t('requests.admin.confirmDecline')}</button>
                </form>
              )}
            </li>
          ))}
        </ul>
      )}

      {loading && <p className="text-sm text-fg-muted">{t('common.loading')}</p>}
      {!loading && items.length < total && (
        <button type="button" onClick={() => void load(items.length)} className="px-4 py-2 text-sm rounded-md border border-slate-300 dark:border-zinc-700">
          {t('requests.loadMore')}
        </button>
      )}
    </div>
  )
}
