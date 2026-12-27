import { forwardRef, useId, useState, type KeyboardEvent } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import type { AdoptionItem } from '../../api/client'
import { btn, btnSize } from '../../components/buttons'
import MediaBadge from '../../components/MediaBadge'
import MoreMenu, { type MoreMenuItem } from '../../components/MoreMenu'
import { formatBytes } from '../../util/format'
import { adoptionHint, unitDisplayName } from './adoptionHint'
import { StatusPill } from './AdoptionEditor'
import { alreadySettled, inOtherFormatRoot, isWeakCandidate, matchStrength, preselectable, shortHint } from './adoptionMatch'
import type { Outcome } from './adoptionReducer'
import { rowCls, cellCls, actionCellCls } from './adoptionStyles'

interface Props {
  item: AdoptionItem
  outcome: Outcome | undefined
  error: string | undefined
  note: 'keptBook' | undefined
  expanded: boolean
  focusable: boolean
  inGroup: boolean
  editorId: string
  onFocusRow: () => void
  onKeyDown: (e: KeyboardEvent<HTMLTableRowElement>) => void
  onOpen: (showFiles: boolean) => void
  onConfirm: () => void
  onIgnore: () => void
  onUndo: () => void
  onAddAuthor: (name: string) => void
}

// AdoptionRow is one book: what it is, one line on why it is here, and a fixed
// action cell holding the single most likely action plus a More menu. Only a
// strong suggestion (adoptionMatch) earns a one click Confirm; a possible one
// is a quiet link that opens the editor with it preselected. A decision turns
// the middle cell into a quiet line and the action into Undo, until the next
// fetch.
const AdoptionRow = forwardRef<HTMLTableRowElement, Props>(function AdoptionRow(
  { item, outcome, error, note, expanded, focusable, inGroup, editorId, onFocusRow, onKeyDown, onOpen, onConfirm, onIgnore, onUndo, onAddAuthor }, ref,
) {
  const { t } = useTranslation()
  const name = unitDisplayName(item)
  // With an author conflict a folder author's look alike is not offered here;
  // the row says which authors disagree instead (#2942).
  const candidate = preselectable(item)
  // A suggestion below WEAK_MATCH_SCORE is not offered on the row.
  const weak = isWeakCandidate(candidate)
  const top = weak ? undefined : candidate
  const strength = matchStrength(item, top)
  const full = adoptionHint(item, t)
  // Same tone as the group row's "Author not in your library yet" (#4665).
  const missingAuthor = item.reason === 'author_not_in_library' && !item.authorConflict && !!(item.parsedAuthor || item.authorFolder)
  const tooltip = [full.sentence, full.tooltip].filter(Boolean).join('\n')
  // The hint line is one short phrase; the full explanation used to live only
  // in a hover tooltip, which touch screens never show. Tapping the phrase
  // reveals it inline.
  const [hintOpen, setHintOpen] = useState(false)
  const hintId = useId()
  const size = formatBytes(item.sizeBytes)
  const pending = item.state === 'pending' && !outcome
  const authorFirst = pending && !inGroup && !top && item.reason === 'author_not_in_library' && item.parsedAuthor !== ''
  // A file too small to be a book cannot be adopted (the server refuses it),
  // so its one action is Ignore (#2944).
  const tooSmall = pending && item.reason === 'too_small'
  // Which folder a row sits in matters when it is the other format's: an
  // ebook under the audiobooks root is not an ordinary ebook row (#2944).
  const rootLabel = inOtherFormatRoot(item)
    ? item.rootFormat === 'audiobook'
      ? t('adoption.row.inAudiobookRoot', 'In your audiobooks folder')
      : t('adoption.row.inEbookRoot', 'In your ebooks folder')
    : ''

  const outcomeLine = (() => {
    switch (outcome?.kind) {
      case undefined: return null
      case 'adopting': return t('adoption.outcome.adopting', { title: outcome.preview?.title ?? name, defaultValue: 'Adopting as {{title}}…' })
      case 'adopted': {
        const book = outcome.item.book
        const base = t('adoption.outcome.adopted', { title: book?.title ?? name, author: book?.authorName ?? '', defaultValue: 'Adopted as {{title}} by {{author}}.' })
        if (outcome.item.bookCreated) return `${base} ${t('adoption.outcome.created', 'Added to your library, unmonitored.')}`
        // The server says when the book already had a file of this format.
        return outcome.item.message ? `${base} ${t('adoption.outcome.addedAlongside', 'Added alongside the file it already had.')}` : base
      }
      case 'ignoring':
      case 'ignored': return t('adoption.outcome.ignored', 'Ignored. Later scans keep it out of this list.')
      case 'undoing': return t('adoption.outcome.undoing', 'Undoing…')
      case 'restored': return t('adoption.outcome.restored', 'Back in Needs a decision.')
    }
  })()
  const canUndo = outcome?.kind === 'adopted' || outcome?.kind === 'ignored'

  const menu: MoreMenuItem[] = []
  if (pending) {
    if (strength === 'strong' || authorFirst) menu.push({ label: t('adoption.choose', 'Choose book'), onSelect: () => onOpen(false) })
    if (item.fileCount > 1) menu.push({ label: t('adoption.showFiles', 'Show files'), onSelect: () => onOpen(true) })
    if (!tooSmall) menu.push({ label: t('adoption.ignore', 'Ignore'), onSelect: onIgnore })
  }

  // A menu holding only Ignore is one action behind two clicks; it is a
  // button instead.
  const onlyIgnore = menu.length === 1 && menu[0].onSelect === onIgnore
  let primary: React.ReactNode
  if (canUndo) {
    primary = <button type="button" onClick={onUndo} aria-keyshortcuts="u" className={`${btn.secondary} ${btnSize.smDense}`}>{t('adoption.undo', 'Undo')}</button>
  } else if (outcome) {
    primary = null
  } else if (item.state === 'ignored' || item.state === 'adopted') {
    primary = (
      <button type="button" onClick={onUndo} aria-keyshortcuts="u" className={`${btn.secondary} ${btnSize.smDense}`}>
        {item.state === 'ignored' ? t('adoption.unignore', 'Unignore') : t('adoption.undo', 'Undo')}
      </button>
    )
  } else if (tooSmall) {
    primary = <button type="button" onClick={onIgnore} aria-keyshortcuts="i" className={`${btn.secondary} ${btnSize.smDense}`}>{t('adoption.ignore', 'Ignore')}</button>
  } else if (strength === 'strong') {
    primary = <button type="button" onClick={onConfirm} className={`${btn.primary} ${btnSize.smDense}`}>{t('adoption.confirm', 'Confirm')}</button>
  } else if (authorFirst) {
    primary = <button type="button" onClick={() => onAddAuthor(item.parsedAuthor)} className={`${btn.primary} ${btnSize.smDense}`}>{t('adoption.addAuthor', 'Add author')}</button>
  } else {
    primary = (
      <button type="button" onClick={() => onOpen(false)} aria-expanded={expanded} aria-controls={editorId} className={`${btn.secondary} ${btnSize.smDense}`}>
        {t('adoption.choose', 'Choose book')}
      </button>
    )
  }

  return (
    <tr ref={ref} tabIndex={focusable ? 0 : -1} aria-label={name} onKeyDown={onKeyDown}
      onFocus={e => { if (e.target === e.currentTarget) onFocusRow() }}
      className={rowCls(expanded, inGroup)}
    >
      <td className={`${cellCls} md:w-[42%] ${inGroup ? 'md:pl-9' : ''}`}>
        <div className="flex min-w-0 items-center gap-2">
          <span className="truncate font-medium text-slate-800 dark:text-zinc-200">{name}</span>
          <MediaBadge type={item.format} />
          {rootLabel && (
            <span className="shrink-0 rounded bg-warning-chip px-1.5 py-0.5 text-[10px] font-medium text-warning-strong" title={item.rootPath}>
              {rootLabel}
            </span>
          )}
        </div>
        <p className="mt-0.5 break-all text-xs text-fg-muted md:truncate" title={`${item.rootPath}/${item.relPath}`}>
          <span className="tabular-nums">
            {t('adoption.row.files', { count: item.fileCount, defaultValue: '{{count}} files' })}{size ? ` · ${size}` : ''}
          </span>
          <span className="font-mono"> · {item.relPath}</span>
        </p>
        {item.seriesHint && (
          <p className="mt-0.5 truncate text-xs text-fg-muted">
            {t('adoption.row.seriesHint', { series: item.seriesHint.title, position: item.seriesHint.position, defaultValue: 'Series hint: {{series}} #{{position}}' })}
          </p>
        )}
      </td>
      <td className={`${cellCls} md:w-[36%]`}>
        {outcomeLine ? (
          <p role="status" className="truncate text-xs text-success" title={outcomeLine}>{outcomeLine}</p>
        ) : item.state === 'adopted' && item.book ? (
          <p className="truncate text-xs text-fg-muted">
            {t('adoption.row.adoptedAs', 'Adopted as')}{' '}
            <Link to={`/book/${item.book.id}`} className="font-medium text-slate-800 dark:text-zinc-200 hover:text-accent-text">{item.book.title}</Link>
          </p>
        ) : top ? (
          <p className="flex min-w-0 items-center gap-2 text-xs" title={tooltip}>
            <span className={`shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium ${strength === 'strong' ? 'bg-success-chip text-success-strong' : 'bg-slate-200 text-slate-700 dark:bg-zinc-800 dark:text-zinc-300'}`}>
              {strength === 'strong' ? t('adoption.match.strong', 'Strong match') : t('adoption.match.possible', 'Possible match')}
            </span>
            {strength === 'strong' ? (
              <span className="truncate text-slate-700 dark:text-zinc-300">{top.book.title}</span>
            ) : (
              <button type="button" onClick={() => onOpen(false)} className="truncate text-slate-700 dark:text-zinc-300 underline decoration-dotted underline-offset-2 hover:text-accent-text">
                {top.book.title}
              </button>
            )}
            {alreadySettled(top.book.status) && <StatusPill status={top.book.status} monitored={top.book.monitored} />}
          </p>
        ) : weak ? (
          <p className="flex min-w-0 items-center gap-2 text-xs text-fg-muted">
            <span className="shrink-0 rounded border border-dashed border-slate-300 dark:border-zinc-700 px-1.5 py-0.5 text-[10px] font-medium">
              {t('adoption.match.none', 'No good match')}
            </span>
            <button type="button" onClick={() => onOpen(false)} className="truncate underline decoration-dotted underline-offset-2 hover:text-slate-700 dark:hover:text-zinc-300">
              {t('adoption.match.weakCount', { count: item.candidates.length, defaultValue: 'See {{count}} suggestions' })}
            </button>
          </p>
        ) : inGroup ? (
          // The group row above already says why; repeating it per book is noise.
          <span className="sr-only">{shortHint(item, t)}</span>
        ) : (
          <div className="text-xs text-fg-muted">
            <button
              type="button"
              onClick={() => setHintOpen(v => !v)}
              aria-expanded={hintOpen}
              aria-controls={hintId}
              title={tooltip}
              className={`max-w-full truncate text-left underline decoration-dotted underline-offset-2 ${missingAuthor ? 'text-warning' : 'hover:text-slate-700 dark:hover:text-zinc-300'}`}
            >
              {shortHint(item, t)}
            </button>
            <p id={hintId} hidden={!hintOpen} className="mt-0.5 whitespace-pre-line break-words">{tooltip}</p>
          </div>
        )}
        {note === 'keptBook' && (
          <p role="status" className="mt-0.5 truncate text-xs text-fg-muted" title={t('adoption.outcome.keptBook', 'Files removed. The book stayed because it is now in use.')}>
            {t('adoption.outcome.keptBook', 'Files removed. The book stayed because it is now in use.')}
          </p>
        )}
        {error && <p role="alert" className="mt-0.5 break-words text-xs text-danger">{error}</p>}
      </td>
      <td className={actionCellCls}>
        <div className="flex items-center gap-1.5 md:justify-end">
          {primary}
          {onlyIgnore ? (
            <button type="button" onClick={onIgnore} aria-keyshortcuts="i" className={`${btn.ghost} ${btnSize.smDense}`}>
              {t('adoption.ignore', 'Ignore')}
            </button>
          ) : menu.length > 0 && (
            <MoreMenu items={menu} label={t('adoption.more', 'More')} ariaLabel={t('adoption.moreFor', { name, defaultValue: 'More actions for {{name}}' })}
              buttonClassName={`${btn.ghost} ${btnSize.smDense}`} />
          )}
        </div>
      </td>
    </tr>
  )
})

export default AdoptionRow
