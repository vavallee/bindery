import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { BatchImportResult, Book, ScanItem } from '../../api/client'
import { btn, btnSize } from '../../components/buttons'
import BookPicker from '../../components/import/BookPicker'
import CatalogueAdder from '../../components/import/CatalogueAdder'
import { groupHeading, resolved, type RowState } from './folderImport'

function bookLabel(b: Book): string {
  return b.author?.authorName ? `${b.title} · ${b.author.authorName}` : b.title
}

interface ImportRowProps {
  item: ScanItem
  row: RowState | undefined
  result: BatchImportResult | undefined
  importing: boolean
  onPick: (b: Book) => void
  // siblingCount is how many other tracks in this row's folder do not yet
  // point at this row's book; onApplyToSiblings points them at it (#2935).
  siblingCount?: number
  onApplyToSiblings?: () => void
  onToggle: () => void
  // onClear removes a "Match all" proposal from the row (#4200).
  onClear: () => void
  onFormat: (f: string) => void
  onImport: () => void
}

export default function FolderImportRow({ item, row, result, importing, onPick, siblingCount = 0, onApplyToSiblings, onToggle, onClear, onFormat, onImport }: ImportRowProps) {
  const { t } = useTranslation()
  const [overriding, setOverriding] = useState(false)
  const chosen = row?.chosen ?? null
  const proposal = row?.proposal ?? null
  const matched = resolved(row)
  const accepted = result?.accepted

  const badgeCls: Record<ScanItem['match'], string> = {
    confident: 'bg-success-chip text-success',
    ambiguous: 'bg-warning-chip text-warning-strong',
    none: 'bg-slate-200 dark:bg-zinc-800 text-fg-muted',
  }

  return (
    <div className="rounded-lg border border-slate-200 dark:border-zinc-800 bg-white dark:bg-zinc-900 p-3">
      <div className="flex items-start gap-3">
        <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input
          type="checkbox"
          className="mt-1"
          checked={Boolean(row?.selected)}
          disabled={!matched || Boolean(accepted)}
          onChange={onToggle}
          aria-label={t('manualImport.selectUnit', { name: item.name, defaultValue: `Select ${item.name}` })}
        /></label>
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium text-sm truncate">{item.name}</span>
            <span className={`text-[10px] px-1.5 py-0.5 rounded ${badgeCls[item.match]}`}>
              {t(`manualImport.group.${item.match}`, groupHeading(item.match))}
            </span>
            <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-200 dark:bg-zinc-800 text-fg-muted">
              {item.detectedFormat}
            </span>
            {item.alreadyImported && (
              <span className="text-[10px] px-1.5 py-0.5 rounded bg-info-chip text-info-strong">
                {item.handedOff
                  ? t('manualImport.handedOff', 'already handed off to your import tool')
                  : t('manualImport.alreadyImported', 'already imported')}
              </span>
            )}
          </div>
          {/* Full source path so the user can tell which file each row refers to;
              the basename alone is ambiguous across folders (#1435). */}
          <div className="text-xs font-mono text-fg-muted break-all sm:truncate" title={item.path}>{item.path}</div>
          <div className="text-xs text-fg-muted truncate">
            {t('manualImport.parsed', { title: item.parsedTitle || '?', author: item.parsedAuthor || '?', defaultValue: `parsed: ${item.parsedTitle || '?'} / ${item.parsedAuthor || '?'}` })}
          </div>

          {/* Resolution area */}
          <div className="mt-2 space-y-2">
            {matched && !overriding && (
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="text-accent-text">→ {chosen ? bookLabel(chosen) : `${proposal?.title} · ${proposal?.authorName}`}</span>
                {proposal && (
                  <span className={proposal.confident ? 'text-fg-muted' : 'text-warning-strong'}>
                    {proposal.source === 'asin'
                      ? proposal.confident
                        ? t('manualImport.proposalAsin', 'Proposed from the ASIN')
                        : t('manualImport.proposalAsinDiffers', 'The ASIN names a different title or author; check it')
                      : t('manualImport.proposalScore', { percent: Math.round(proposal.score * 100), defaultValue: 'Proposed, {{percent}}% match' })}
                    {!chosen && ` · ${t('manualImport.proposalNew', 'new book')}`}
                  </span>
                )}
                {!accepted && proposal && (
                  <button type="button" onClick={onClear} className="text-fg-muted hover:underline">
                    {t('manualImport.clear', 'Clear')}
                  </button>
                )}
                {!accepted && (
                  <button
                    type="button"
                    onClick={() => setOverriding(true)}
                    className="text-fg-muted hover:underline"
                  >
                    {t('manualImport.change', 'Change')}
                  </button>
                )}
                {!accepted && siblingCount > 0 && onApplyToSiblings && (
                  <button
                    type="button"
                    onClick={onApplyToSiblings}
                    className="text-accent-text hover:underline"
                  >
                    {t('manualImport.applyToTracks', { count: siblingCount, defaultValue: `Use this book for the other ${siblingCount} tracks in this folder` })}
                  </button>
                )}
              </div>
            )}

            {/* Ambiguous candidate picker */}
            {item.match === 'ambiguous' && (!chosen || proposal) && item.candidates && item.candidates.length > 0 && (
              <fieldset className="space-y-1">
                <legend className="text-xs text-fg-muted">{t('manualImport.pickCandidate', 'Pick the correct book')}</legend>
                {item.candidates.map(c => (
                  <label key={c.id} className="flex items-center gap-2 text-xs cursor-pointer pointer-coarse:py-3">
                    <input
                      type="radio"
                      name={`cand-${item.path}`}
                      onChange={() => onPick(c)}
                    />
                    <span>{bookLabel(c)}</span>
                  </label>
                ))}
              </fieldset>
            )}

            {/* None / override: search the existing catalogue, or add the book
                from provider metadata when the library has nothing to bind to.
                A row with an ASIN keeps both beside its candidates: the one
                offered for the ASIN may be wrong (#4200). */}
            {(((item.match === 'none' || item.asin) && !matched) || overriding) && (
              <>
                <BookPicker
                  onPick={b => { onPick(b); setOverriding(false) }}
                  onCancel={overriding ? () => setOverriding(false) : undefined}
                />
                {/* searchOnAdd is deliberately false: the file is already on
                    disk, so an indexer search would grab a second copy. */}
                <CatalogueAdder
                  asin={item.asin}
                  initialQuery={[item.parsedTitle, item.parsedAuthor].filter(Boolean).join(' ')}
                  onChoose={async b => {
                    const created = await api.addBook({
                      foreignBookId: b.foreignBookId,
                      // May be empty (a Google Books or DNB result carries a
                      // name but no author id); the backend resolves it by name.
                      foreignAuthorId: b.author?.foreignAuthorId ?? '',
                      authorName: b.author?.authorName ?? '',
                      searchOnAdd: false,
                    })
                    onPick(created)
                    setOverriding(false)
                  }}
                />
              </>
            )}
          </div>
        </div>

        <div className="flex flex-col items-end gap-2 flex-shrink-0">
          <select
            value={row?.format ?? ''}
            onChange={e => onFormat(e.target.value)}
            disabled={Boolean(accepted)}
            aria-label={t('manualImport.formatLabel', 'Format')}
            className="text-xs px-2 py-1 rounded border border-slate-300 dark:border-zinc-700 bg-white dark:bg-zinc-950 pointer-coarse:min-h-11"
          >
            <option value="">{t('manualImport.formatAuto', 'Auto')}</option>
            <option value="ebook">{t('manualImport.formatEbook', 'Ebook')}</option>
            <option value="audiobook">{t('manualImport.formatAudiobook', 'Audiobook')}</option>
          </select>
          <button
            type="button"
            onClick={onImport}
            disabled={!matched || !row?.selected || importing || Boolean(accepted)}
            className={`${btn.secondary} ${btnSize.sm}`}
          >
            {importing ? t('manualImport.importing', 'Importing…') : t('manualImport.import', 'Import')}
          </button>
        </div>
      </div>

      {result && (
        <p className={`mt-2 text-xs ${accepted ? 'text-success' : 'text-danger'}`}>
          {accepted
            ? t('manualImport.queued', 'Queued — importing in the background; watch the Queue for progress.')
            : t('manualImport.failed', { error: result.error || 'failed', defaultValue: `Failed: ${result.error || 'failed'}` })}
        </p>
      )}
    </div>
  )
}
