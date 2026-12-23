import { useEffect, useId, useRef, useState, type KeyboardEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { api, type AdoptionBookRef, type AdoptionItem, type AdoptTarget, type Book, type Series } from '../../api/client'
import { btn, btnSize } from '../../components/buttons'
import BookPicker from '../../components/import/BookPicker'
import CatalogueAdder from '../../components/import/CatalogueAdder'
import { bookStatusBadge } from '../../components/bookStatus'
import { adoptionHint, scorePercent, unitDisplayName } from './adoptionHint'
import { isWeakCandidate, preselectable } from './adoptionMatch'

interface Props {
  item: AdoptionItem
  onAdopt: (target: AdoptTarget, preview: AdoptionBookRef | null) => void | Promise<void>
  onCancel: () => void
  // Opens the file list, for the row's Show files action.
  showFiles?: boolean
}

function refFromBook(b: Book): AdoptionBookRef {
  return {
    id: b.id, title: b.title, authorId: b.authorId, authorName: b.author?.authorName ?? '',
    imageUrl: b.imageUrl, status: b.status, mediaType: b.mediaType ?? '', monitored: b.monitored,
  }
}

// StatusPill shows a suggested book's status, so a book that already has its
// files or was skipped is visible as such before it is picked (#2879).
export function StatusPill({ status, monitored }: { status: string; monitored: boolean }) {
  const { t } = useTranslation()
  const badge = bookStatusBadge(status, monitored, t)
  return (
    <span title={badge.description} className={`shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium ${badge.colorClass}`}>
      {badge.label}
    </span>
  )
}

// foldSeriesTitle compares series names loosely for the preselection only:
// case, punctuation and spacing differences do not count.
function foldSeriesTitle(title: string): string {
  return title.normalize('NFKD').toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '')
}

// AdoptionEditor opens in place under its row, never as a dialog: the
// suggestions as radio rows with their scores, a search of the library,
// prefilled and focused, and a collapsed metadata search that asks a provider
// only when submitted. Esc closes it and focus goes back to the row.
export default function AdoptionEditor({ item, onAdopt, onCancel, showFiles = false }: Props) {
  const { t } = useTranslation()
  const headingId = useId()
  const searchRef = useRef<HTMLInputElement>(null)
  // A folder author's look alike is listed but never chosen for the reader
  // when the files name someone else (#2942).
  // A low-confidence suggestion is never chosen for the reader either.
  const initial = preselectable(item)
  const [chosen, setChosen] = useState<AdoptionBookRef | null>(initial && !isWeakCandidate(initial) ? initial.book : null)
  const [searched, setSearched] = useState<AdoptionBookRef | null>(null)
  const [applySeriesHint, setApplySeriesHint] = useState(false)
  const [seriesTarget, setSeriesTarget] = useState('new')
  const [series, setSeries] = useState<Series[] | null>(null)
  const name = unitDisplayName(item)

  useEffect(() => { searchRef.current?.focus({ preventScroll: showFiles }) }, [showFiles])
  useEffect(() => {
    if (!applySeriesHint || series !== null) return
    let cancelled = false
    api.listSeries().then(items => {
      if (cancelled) return
      setSeries(items)
      // Default to the one existing series whose name matches the hint, so
      // adopting book after book of a series does not mint a new manual
      // series each time. The server never matches by name; this is only a
      // preselection the reviewer can change.
      const hint = item.seriesHint ? foldSeriesTitle(item.seriesHint.title) : ''
      const matches = hint ? items.filter(s => foldSeriesTitle(s.title) === hint) : []
      if (matches.length === 1) setSeriesTarget(current => (current === 'new' ? String(matches[0].id) : current))
    }).catch(() => { if (!cancelled) setSeries([]) })
    return () => { cancelled = true }
  }, [applySeriesHint, series, item.seriesHint])
  const withSeriesHint = <T extends AdoptTarget>(target: T): T => {
    if (!applySeriesHint) return target
    return {
      ...target,
      applySeriesHint: true,
      ...(seriesTarget !== 'new' ? { seriesId: Number(seriesTarget) } : {}),
    }
  }

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      e.stopPropagation()
      onCancel()
    }
  }
  const pickSearched = (b: Book) => {
    const ref = refFromBook(b)
    setSearched(ref)
    setChosen(ref)
  }
  const conflict = item.authorConflict
  const options: { book: AdoptionBookRef; score?: number; folderAuthorOnly?: boolean }[] = [
    ...item.candidates,
    ...(searched && !item.candidates.some(c => c.book.id === searched.id) ? [{ book: searched }] : []),
  ]
  const more = item.fileCount - item.members.length

  // A suggestion from the library search has no score and is always likely.
  const unlikely = options.filter(o => o.score !== undefined && isWeakCandidate({ book: o.book, score: o.score }))
  const likely = options.filter(o => !unlikely.includes(o))
  const renderOption = (o: (typeof options)[number]) => {
    const pct = o.score === undefined ? null : scorePercent(o.score)
    return (
      <label key={o.book.id} className="flex cursor-pointer items-center gap-3 px-3 py-2 hover:bg-slate-100 dark:hover:bg-zinc-800/60 pointer-coarse:py-3">
        <input
          type="radio"
          name={`adopt-${item.id}`}
          checked={chosen?.id === o.book.id}
          onChange={() => setChosen(o.book)}
        />
        <span className="min-w-0 flex-1 truncate text-sm text-slate-800 dark:text-zinc-200">
          {o.book.title}
          {o.book.authorName && <span className="text-xs text-fg-muted"> · {o.book.authorName}</span>}
        </span>
        {o.folderAuthorOnly && (
          <span className="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium bg-warning-chip text-warning-strong">
            {t('adoption.editor.folderAuthorOnly', 'Folder author only')}
          </span>
        )}
        <StatusPill status={o.book.status} monitored={o.book.monitored} />
        {pct !== null ? (
          <span className="flex items-center gap-2" aria-label={t('adoption.editor.score', { percent: pct, defaultValue: '{{percent}}% title match' })}>
            <span aria-hidden="true" className="hidden sm:block h-1.5 w-24 overflow-hidden rounded-full bg-slate-200 dark:bg-zinc-800">
              <span className={`block h-full rounded-full ${pct >= 80 && !o.folderAuthorOnly ? 'bg-success-marker' : 'bg-warning-marker'}`} style={{ width: `${pct}%` }} />
            </span>
            <span className="w-9 text-right text-xs tabular-nums text-fg-muted">{pct}%</span>
          </span>
        ) : (
          <span className="text-xs text-fg-muted">{t('adoption.editor.fromSearch', 'From search')}</span>
        )}
      </label>
    )
  }

  return (
    <div role="region" aria-labelledby={headingId} onKeyDown={onKeyDown} className="space-y-4">
      <h4 id={headingId} className="text-sm font-semibold text-slate-800 dark:text-zinc-200">
        {t('adoption.editor.heading', { name, defaultValue: 'Which book is {{name}}?' })}
      </h4>
      {conflict && (
        <p role="note" aria-label={t('adoption.editor.conflictLabel', 'Author conflict')} className="-mt-2 text-xs text-warning-strong">
          {t('adoption.editor.conflict', {
            files: conflict.files, folder: conflict.folder,
            defaultValue: 'The files say {{files}}, but the folder says {{folder}}. A book by {{folder}} is only a look alike, so none is chosen for you.',
          })}
        </p>
      )}
      <p className="-mt-2 text-xs text-fg-muted">{adoptionHint(item, t).sentence}</p>

      {options.length > 0 && (
        <fieldset>
          <legend className="mb-1 text-[11px] font-semibold uppercase tracking-wide text-fg-muted">
            {t('adoption.editor.suggestions', 'Suggestions')}
          </legend>
          {likely.length > 0 && (
            <div className="divide-y divide-slate-200 dark:divide-zinc-800 rounded border border-slate-200 dark:border-zinc-800">
              {likely.map(renderOption)}
            </div>
          )}
          {/* Suggestions too far from the title to offer, still listed so a
              right one the scorer undervalued can be picked. Never hidden. */}
          {unlikely.length > 0 && (
            <details className="mt-2" open={likely.length === 0 && unlikely.some(o => o.book.id === chosen?.id)}>
              <summary className="cursor-pointer select-none text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white pointer-coarse:py-3.5">
                {t('adoption.editor.lowConfidence', { count: unlikely.length, defaultValue: 'Low-confidence suggestions ({{count}})' })}
              </summary>
              <div className="mt-1 divide-y divide-slate-200 dark:divide-zinc-800 rounded border border-dashed border-slate-300 dark:border-zinc-700">
                {unlikely.map(renderOption)}
              </div>
            </details>
          )}
        </fieldset>
      )}
      {chosen?.status === 'imported' && (
        <p role="note" className="-mt-2 text-xs text-warning-strong">
          {t('adoption.editor.alreadyImported', 'This book already has its files. Adopting adds these alongside them, and nothing is replaced or deleted.')}
        </p>
      )}
      {item.seriesHint && (
        <div className="rounded border border-slate-200 p-3 text-sm dark:border-zinc-800">
          <label className="flex cursor-pointer items-start gap-2 pointer-coarse:py-3">
            <input type="checkbox" checked={applySeriesHint} onChange={e => setApplySeriesHint(e.target.checked)} />
            <span>
              {t('adoption.editor.applySeriesHint', { series: item.seriesHint.title, position: item.seriesHint.position, defaultValue: 'Add this book to a series from the path hint ({{series}} #{{position}}).' })}
              <span className="mt-0.5 block text-xs text-fg-muted">{t('adoption.editor.applySeriesHintNote', 'This is optional. Undo removes only the membership created here.')}</span>
            </span>
          </label>
          {applySeriesHint && (
            <label className="mt-2 block text-xs text-fg-muted">
              {t('adoption.editor.seriesTarget', 'Series')}
              <select value={seriesTarget} onChange={e => setSeriesTarget(e.target.value)} className="mt-1 block w-full rounded border border-slate-300 bg-transparent px-2 py-1 text-sm dark:border-zinc-700 pointer-coarse:min-h-11">
                <option value="new">{t('adoption.editor.newSeriesFromHint', { series: item.seriesHint.title, defaultValue: 'Create “{{series}}”' })}</option>
                {series?.map(s => <option key={s.id} value={s.id}>{s.title}</option>)}
              </select>
            </label>
          )}
        </div>
      )}

      <div className="grid gap-3 md:grid-cols-2">
        <div className="space-y-2">
          <p className="text-[11px] font-semibold uppercase tracking-wide text-fg-muted">{t('adoption.editor.searchLibrary', 'Search your library')}</p>
          <BookPicker ref={searchRef} initialTerm={item.parsedTitle} onPick={pickSearched} selectedId={searched?.id ?? null} />
          <CatalogueAdder
            initialQuery={[item.parsedTitle, item.parsedAuthor].filter(Boolean).join(' ')}
            hint={t('adoption.editor.metadataHint', 'Adds the book to your library unmonitored, as the format of these files, and adopts them. Nothing is downloaded.')}
            actionLabel={t('adoption.editor.addAndAdopt', 'Add and adopt')}
            busyLabel={t('adoption.editor.adding', 'Adding…')}
            onChoose={async b => {
            await onAdopt(withSeriesHint({
                foreignBookId: b.foreignBookId,
                foreignAuthorId: b.author?.foreignAuthorId ?? '',
                authorName: b.author?.authorName ?? '',
            }), null)
            }}
          />
        </div>
        <div className="space-y-3">
          {item.members.length > 1 && (
            <details className="text-xs" open={showFiles}>
              <summary className="cursor-pointer text-fg-muted pointer-coarse:py-3.5">
                {t('adoption.editor.files', { count: item.fileCount, defaultValue: '{{count}} files' })}
              </summary>
              <ul className="mt-1 max-h-40 overflow-y-auto font-mono text-[11px] text-fg-muted">
                {item.members.map(m => <li key={m} className="truncate">{m}</li>)}
                {more > 0 && <li>{t('adoption.editor.moreFiles', { count: more, defaultValue: 'and {{count}} more' })}</li>}
              </ul>
            </details>
          )}
          <p className="text-[11px] text-fg-muted">
            {t('adoption.editor.inPlace', 'Files stay where they are. Picking a book already in your library leaves its owner and monitoring as they are.')}
          </p>
        </div>
      </div>

      <div className="flex items-center justify-end gap-2 border-t border-slate-200 dark:border-zinc-800 pt-3">
        <button type="button" onClick={onCancel} className={`${btn.ghost} ${btnSize.md}`}>
          {t('common.cancel', 'Cancel')}
        </button>
        <button
          type="button"
          disabled={!chosen}
        onClick={() => chosen && onAdopt(withSeriesHint({ bookId: chosen.id }), chosen)}
          className={`${btn.primary} ${btnSize.md}`}
        >
          {chosen
            ? t('adoption.editor.adoptAs', { title: chosen.title, defaultValue: 'Adopt as {{title}}' })
            : t('adoption.editor.pickFirst', 'Pick a book')}
        </button>
      </div>
    </div>
  )
}
