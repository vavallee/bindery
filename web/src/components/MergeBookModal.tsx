import { useEffect, useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, ApiError } from '../api/client'
import type { Book, BookMergeMoved, BookMergeRefusal, BookMergeResult } from '../api/client'
import { languageName } from '../util/language'
import Alert from './Alert'
import { btn, btnSize } from './buttons'
import MediaBadge from './MediaBadge'
import { useModal } from './useModal'

interface Props {
  /** The book that goes away. */
  book: Book
  onClose: () => void
  /** Called once after a real merge succeeded, with the id of the book that stays. */
  onMerged: (winnerId: number, result: BookMergeResult) => void
}

type DryRun =
  | { state: 'loading' }
  | { state: 'error'; message: string }
  | { state: 'ready'; result: BookMergeResult }

// A refusal code the dialog explains in its own words. Any other code a newer
// server adds falls back to the server's message.
const KNOWN_REFUSALS = new Set([
  'same_book',
  'not_found',
  'excluded',
  'different_author',
  'different_owner',
  'both_have_files',
  'file_tracked_elsewhere',
  'different_language',
])

const MOVED_GROUPS: Record<string, 'editions' | 'files' | 'history' | 'series'> = {
  'editions.book_id': 'editions',
  'book_files.book_id': 'files',
  'history.book_id': 'history',
  'series_books.book_id': 'series',
}

function hasFiles(b: Book): boolean {
  return !!(b.filePath || b.ebookFilePath || b.audiobookFilePath || (b.bookFiles && b.bookFiles.length > 0))
}

function releaseYear(b: Book): string {
  const m = /^(\d{4})/.exec(b.releaseDate ?? '')
  return m ? m[1] : ''
}

// The text shown for a failed call. A 403 gets its own sentence, a server
// fault gets a generic one so nothing internal reaches the screen, and any
// other 4xx shows the message the server wrote for the user.
function failureText(err: unknown, t: (key: string) => string, fallbackKey: string): string {
  if (err instanceof ApiError) {
    if (err.status === 403) return t('mergeBook.forbidden')
    if (err.status < 500 && err.message) return err.message
  }
  return t(fallbackKey)
}

// groupMoved folds the server's per table counts into the four a person
// recognises and one total for everything else (blocklist, downloads and so on).
function groupMoved(moved: BookMergeMoved[] | undefined) {
  const out = { editions: 0, files: 0, history: 0, series: 0, other: 0 }
  for (const m of moved ?? []) {
    if (m.rows <= 0) continue
    const group = MOVED_GROUPS[m.table]
    if (group) out[group] += m.rows
    else out.other += m.rows
  }
  return out
}

// MergeBookModal folds one book (the loser) into another book by the same
// author (the winner) by hand (#1358). Choosing a winner runs a dry run, which
// changes nothing and shows what would move and every reason the server would
// refuse. The real merge needs a ticked acknowledgement because it cannot be
// undone, and a second tick when the two books are in different languages.
export default function MergeBookModal({ book, onClose, onMerged }: Props) {
  const { t } = useTranslation()
  const fid = useId()
  const [candidates, setCandidates] = useState<Book[] | null>(null)
  const [loadError, setLoadError] = useState('')
  const [query, setQuery] = useState('')
  const [pickedId, setPickedId] = useState<number | null>(null)
  const [winner, setWinner] = useState<Book | null>(null)
  const [dry, setDry] = useState<DryRun>({ state: 'loading' })
  const [confirmLanguage, setConfirmLanguage] = useState(false)
  // The counts for a merge that goes ahead only come back from a dry run that
  // is not refused, so once the language is confirmed it is asked again.
  const [confirmedCounts, setConfirmedCounts] = useState<{ status: 'pending' | 'failed' | 'ready'; moved?: BookMergeMoved[] } | null>(null)
  const [countsAttempt, setCountsAttempt] = useState(0)
  const [acknowledged, setAcknowledged] = useState(false)
  const [merging, setMerging] = useState(false)
  const [error, setError] = useState('')

  const { titleId, panelProps } = useModal({ onClose, canClose: !merging })

  // Only this author's books are offered. The server refuses a cross author
  // merge anyway, but the list never shows one to pick.
  useEffect(() => {
    let cancelled = false
    api.listAllBooks({ authorId: book.authorId })
      .then(items => {
        if (cancelled) return
        setCandidates(items.filter(b => b.authorId === book.authorId && b.id !== book.id && !b.excluded))
      })
      .catch(err => { if (!cancelled) setLoadError(failureText(err, t, 'mergeBook.loadFailed')) })
    return () => { cancelled = true }
  }, [book.authorId, book.id, t])

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    const list = candidates ?? []
    return q ? list.filter(b => b.title.toLowerCase().includes(q)) : list
  }, [candidates, query])

  // The dry run for the chosen winner.
  useEffect(() => {
    if (!winner) return
    let cancelled = false
    api.mergeBook(book.id, { winnerId: winner.id, dryRun: true })
      .then(result => { if (!cancelled) setDry({ state: 'ready', result }) })
      .catch(err => { if (!cancelled) setDry({ state: 'error', message: failureText(err, t, 'mergeBook.checkFailed') }) })
    return () => { cancelled = true }
  }, [book.id, winner, t])

  const unconfirmedRefusals = dry.state === 'ready' ? dry.result.plan.refusals ?? [] : []
  const languageOnly = unconfirmedRefusals.length > 0 && unconfirmedRefusals.every(r => r.confirmable)
  useEffect(() => {
    if (!winner || !confirmLanguage || !languageOnly) { setConfirmedCounts(null); return }
    let cancelled = false
    setConfirmedCounts({ status: 'pending' })
    api.mergeBook(book.id, { winnerId: winner.id, confirmLanguage: true, dryRun: true })
      .then(result => {
        if (cancelled) return
        // The answer is checked for refusals of its own: if the state changed
        // since the first dry run and another reason now stands, that plan
        // replaces the old one and blocks the merge.
        if ((result.plan.refusals ?? []).some(r => !r.confirmable)) {
          setConfirmedCounts(null)
          setDry({ state: 'ready', result })
          return
        }
        setConfirmedCounts({ status: 'ready', moved: result.plan.moved })
      })
      .catch(err => {
        if (cancelled) return
        setConfirmedCounts({ status: 'failed' })
        setError(failureText(err, t, 'mergeBook.checkFailed'))
      })
    return () => { cancelled = true }
  }, [book.id, winner, confirmLanguage, languageOnly, countsAttempt, t])

  const choose = () => {
    const picked = candidates?.find(b => b.id === pickedId)
    if (!picked) return
    setDry({ state: 'loading' })
    setConfirmLanguage(false)
    setAcknowledged(false)
    setConfirmedCounts(null)
    setError('')
    setWinner(picked)
  }

  const back = () => {
    setWinner(null)
    setError('')
  }

  const refusals: BookMergeRefusal[] = dry.state === 'ready' ? dry.result.plan.refusals ?? [] : []
  const blocking = refusals.filter(r => !r.confirmable)
  const needsLanguage = refusals.some(r => r.confirmable)
  // No counts exist while a refusal stands: the server stops before it
  // computes them, so an absent list then means unknown, not nothing.
  const countsKnown = dry.state === 'ready' && blocking.length === 0 && (!needsLanguage || (confirmLanguage && confirmedCounts?.status === 'ready'))
  const canMerge =
    winner !== null && dry.state === 'ready' && blocking.length === 0 &&
    (!needsLanguage || confirmLanguage) && countsKnown && acknowledged && !merging

  const merge = async () => {
    if (!winner || !canMerge) return
    setMerging(true)
    setError('')
    try {
      const result = await api.mergeBook(book.id, { winnerId: winner.id, confirmLanguage })
      onMerged(winner.id, result)
    } catch (err) {
      const plan = err instanceof ApiError && err.status === 409
        ? (err.body as { plan?: BookMergeResult['plan'] }).plan
        : undefined
      if (plan) {
        // The server refused the real merge: show its reasons, and ask for
        // the acknowledgement again against them.
        setDry({ state: 'ready', result: { merged: false, undoable: false, note: '', plan } })
        setAcknowledged(false)
        setConfirmLanguage(false)
        setError(t('mergeBook.refusedNow'))
      } else {
        setError(failureText(err, t, 'mergeBook.mergeFailed'))
      }
      setMerging(false)
    }
  }

  const refusalText = (r: BookMergeRefusal) => {
    if (!KNOWN_REFUSALS.has(r.code)) {
      return { what: r.message, todo: t('mergeBook.refusal.unknown.todo') }
    }
    return {
      what: t(`mergeBook.refusal.${r.code}.what`, {
        winnerLanguage: languageName(winner?.language) || t('mergeBook.languageUnknown'),
        loserLanguage: languageName(book.language) || t('mergeBook.languageUnknown'),
      }),
      todo: t(`mergeBook.refusal.${r.code}.todo`),
    }
  }

  const countsList = needsLanguage ? confirmedCounts?.moved : dry.state === 'ready' ? dry.result.plan.moved : undefined
  const moved = countsKnown ? groupMoved(countsList) : null
  const movedLines = moved
    ? [
        moved.editions > 0 && t('mergeBook.moved.editions', { count: moved.editions }),
        moved.files > 0 && t('mergeBook.moved.files', { count: moved.files }),
        moved.history > 0 && t('mergeBook.moved.history', { count: moved.history }),
        moved.series > 0 && t('mergeBook.moved.series', { count: moved.series }),
        moved.other > 0 && t('mergeBook.moved.other', { count: moved.other }),
      ].filter((line): line is string => !!line)
    : []

  return (
    <div className="modal-overlay fixed inset-0 bg-black/60 flex items-center justify-center p-4 z-50" onClick={() => { if (!merging) onClose() }}>
      <div
        {...panelProps}
        data-testid="merge-book-dialog"
        className="bg-slate-100 dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded-lg w-full max-w-xl shadow-2xl modal-max-h flex flex-col"
        onClick={e => e.stopPropagation()}
      >
        <div className="p-4 border-b border-slate-200 dark:border-zinc-800">
          <h3 id={titleId} className="text-lg font-semibold text-slate-800 dark:text-zinc-200">{t('mergeBook.title')}</h3>
          <p className="text-xs text-fg-muted mt-1">{t('mergeBook.intro', { title: book.title })}</p>
        </div>

        {!winner ? (
          <>
            <div className="p-4 flex-1 overflow-y-auto space-y-3">
              {loadError ? (
                <Alert tier="error">{loadError}</Alert>
              ) : candidates === null ? (
                <p role="status" className="text-sm text-fg-muted">{t('common.loading')}</p>
              ) : candidates.length === 0 ? (
                <p className="text-sm text-fg-muted">{t('mergeBook.noOtherBooks')}</p>
              ) : (
                <>
                  <div>
                    <label htmlFor={`${fid}-q`} className="block text-xs text-fg-muted mb-1">
                      {t('mergeBook.searchLabel', { author: book.author?.authorName ?? '' })}
                    </label>
                    <input
                      id={`${fid}-q`}
                      type="search"
                      value={query}
                      onChange={e => setQuery(e.target.value)}
                      placeholder={t('mergeBook.searchPlaceholder')}
                      className="w-full rounded-md border border-slate-300 dark:border-zinc-700 bg-white dark:bg-zinc-800 px-3 py-2 text-sm focus-visible:outline-2 focus-visible:outline-accent-ring"
                    />
                  </div>
                  <fieldset className="min-w-0">
                    <legend className="text-xs text-fg-muted mb-1">{t('mergeBook.listLabel')}</legend>
                    {shown.length === 0 ? (
                      <p className="text-sm text-fg-muted">{t('mergeBook.noMatch')}</p>
                    ) : (
                      <ul className="space-y-1 max-h-64 overflow-y-auto">
                        {shown.map(b => (
                          <li key={b.id}>
                            <label className="touch-target flex items-start gap-2 rounded-md border border-slate-300 dark:border-zinc-700 px-3 py-2 text-sm cursor-pointer has-[:checked]:border-accent-ring has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-accent-ring">
                              <input
                                type="radio"
                                name={`${fid}-winner`}
                                checked={pickedId === b.id}
                                onChange={() => setPickedId(b.id)}
                                className="mt-1"
                              />
                              <span className="min-w-0 flex-1">
                                <span className="block font-medium [overflow-wrap:anywhere]">{b.title}</span>
                                <span className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-fg-muted">
                                  {releaseYear(b) && <span>{releaseYear(b)}</span>}
                                  <MediaBadge type={b.mediaType} />
                                  <span>{hasFiles(b) ? t('mergeBook.hasFiles') : t('mergeBook.noFiles')}</span>
                                  <span>{b.monitored ? t('mergeBook.monitored') : t('mergeBook.unmonitored')}</span>
                                </span>
                              </span>
                            </label>
                          </li>
                        ))}
                      </ul>
                    )}
                  </fieldset>
                </>
              )}
            </div>
            <div className="p-4 border-t border-slate-200 dark:border-zinc-800 flex justify-end gap-2">
              <button type="button" onClick={onClose} className={`${btn.secondary} ${btnSize.md}`}>
                {t('common.cancel')}
              </button>
              <button
                type="button"
                onClick={choose}
                disabled={pickedId === null}
                className={`${btn.primary} ${btnSize.md} disabled:opacity-50`}
              >
                {t('mergeBook.choose')}
              </button>
            </div>
          </>
        ) : (
          <>
            <div className="p-4 flex-1 overflow-y-auto space-y-4">
              {dry.state === 'loading' && (
                <p role="status" className="text-sm text-fg-muted">{t('mergeBook.checking')}</p>
              )}
              {dry.state === 'error' && <Alert tier="error">{dry.message}</Alert>}

              {dry.state === 'ready' && (
                <>
                  <p className="text-sm text-slate-800 dark:text-zinc-200">
                    {t('mergeBook.direction', { loser: book.title, winner: winner.title })}
                  </p>

                  {blocking.length > 0 && (
                    <Alert tier="error" title={t('mergeBook.refused')}>
                      <ul className="space-y-2">
                        {blocking.map(r => {
                          const text = refusalText(r)
                          return (
                            <li key={r.code} data-refusal={r.code}>
                              <span className="block font-medium">{text.what}</span>
                              <span className="block">{text.todo}</span>
                            </li>
                          )
                        })}
                      </ul>
                    </Alert>
                  )}

                  {needsLanguage && (
                    <div className="space-y-2" data-refusal="different_language">
                      <Alert tier="warning" title={t('mergeBook.languageTitle')}>
                        {refusalText(refusals.find(r => r.confirmable)!).what}
                      </Alert>
                      <label className="touch-target flex items-start gap-2 text-sm text-slate-700 dark:text-zinc-300 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={confirmLanguage}
                          onChange={e => setConfirmLanguage(e.target.checked)}
                          disabled={merging}
                          className="mt-0.5 rounded border-slate-300 dark:border-zinc-700"
                        />
                        <span>{t('mergeBook.languageConfirm')}</span>
                      </label>
                    </div>
                  )}

                  {blocking.length === 0 && <div>
                    <h4 className="text-sm font-medium text-slate-800 dark:text-zinc-200">{t('mergeBook.movesHeading')}</h4>
                    {!countsKnown ? (
                      <p className="mt-1 text-sm text-fg-muted">
                        {needsLanguage && confirmLanguage
                          ? confirmedCounts?.status === 'failed' ? t('mergeBook.countsFailed') : t('common.loading')
                          : t('mergeBook.movesAfterLanguage')}
                        {needsLanguage && confirmLanguage && confirmedCounts?.status === 'failed' && (
                          <button
                            type="button"
                            onClick={() => { setError(''); setCountsAttempt(n => n + 1) }}
                            className="touch-target ml-2 underline hover:no-underline"
                          >
                            {t('mergeBook.retry')}
                          </button>
                        )}
                      </p>
                    ) : movedLines.length > 0 ? (
                      <ul className="mt-1 list-disc pl-5 text-sm text-fg-muted" data-testid="merge-book-moved">
                        {movedLines.map(line => <li key={line}>{line}</li>)}
                      </ul>
                    ) : (
                      <p className="mt-1 text-sm text-fg-muted">{t('mergeBook.movesNothing')}</p>
                    )}
                  </div>}

                  <Alert tier="warning" title={t('mergeBook.irreversibleTitle')} role="note">
                    <p>
                      {t('mergeBook.irreversibleLead', { loser: book.title, winner: winner.title })}
                    </p>
                    <ul className="mt-2 list-disc pl-5 space-y-1">
                      <li>{t('mergeBook.keeps', { winner: winner.title })}</li>
                      <li>{t('mergeBook.dropsIds', { loser: book.title })}</li>
                      <li>{t('mergeBook.noUndo')}</li>
                    </ul>
                  </Alert>

                  <label className="touch-target flex items-start gap-2 text-sm text-slate-700 dark:text-zinc-300 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={acknowledged}
                      onChange={e => setAcknowledged(e.target.checked)}
                      disabled={merging || blocking.length > 0}
                      className="mt-0.5 rounded border-slate-300 dark:border-zinc-700"
                    />
                    <span>{t('mergeBook.acknowledge', { loser: book.title })}</span>
                  </label>
                </>
              )}

              {error && <Alert tier="error">{error}</Alert>}
            </div>
            <div className="p-4 border-t border-slate-200 dark:border-zinc-800 flex justify-end gap-2">
              <button type="button" onClick={back} disabled={merging} className={`${btn.secondary} ${btnSize.md} disabled:opacity-50`}>
                {t('mergeBook.back')}
              </button>
              <button type="button" onClick={onClose} disabled={merging} className={`${btn.secondary} ${btnSize.md} disabled:opacity-50`}>
                {t('common.cancel')}
              </button>
              <button
                type="button"
                onClick={merge}
                disabled={!canMerge}
                className={`touch-target px-3 py-1.5 text-sm font-medium rounded bg-danger-fill hover:bg-danger-fill-hover text-on-fill disabled:opacity-50`}
              >
                {merging ? t('mergeBook.merging') : t('mergeBook.confirm')}
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  )
}
