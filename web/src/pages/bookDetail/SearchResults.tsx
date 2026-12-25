import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { SearchResult } from '../../api/client'
import MediaBadge from '../../components/MediaBadge'
import { primaryFill } from '../../components/buttons'
import PackLabel from '../../components/PackLabel'
import ReleaseNarration from '../../components/ReleaseNarration'
import ReleaseSwarm from '../../components/ReleaseSwarm'
import { SoulseekBadge, SoulseekDetail, isSoulseek } from '../../components/SoulseekRelease'
import { formatBytes } from '../../util/format'
import { safeHref } from '../../util/safeHref'

const resultRowCls = (approved?: boolean) =>
  `flex items-center justify-between p-2 border rounded text-xs ${
    approved === false
      ? 'bg-slate-50 dark:bg-zinc-950 border-slate-200 dark:border-zinc-800 opacity-60'
      : 'bg-slate-100 dark:bg-zinc-900 border-slate-200 dark:border-zinc-800'
  }`

// ReleaseRow is one release with its Grab button. The main results and the
// filtered section (#2334) both render it, so a filtered release is grabbed
// by exactly the same path as any other.
function ReleaseRow({
  r,
  fmt,
  grabbing,
  onGrab,
}: {
  r: SearchResult
  fmt?: 'ebook' | 'audiobook'
  grabbing: string | null
  onGrab: (r: SearchResult) => void
}) {
  const { t } = useTranslation()
  const soulseek = isSoulseek(r)
  return (
    <div className={resultRowCls(r.approved)}>
      <div className="min-w-0 mr-3">
        <div className="flex items-center gap-1.5 flex-wrap mb-0.5">
          {fmt && <MediaBadge type={fmt} />}
          {soulseek && <SoulseekBadge />}
          <PackLabel marker={r.pack} />
          <ReleaseNarration narrators={r.narrators} editionType={r.editionType} />
          <span className="truncate text-slate-800 dark:text-zinc-200">{r.title}</span>
        </div>
        <span className="text-fg-muted truncate block">
          {r.indexerName} · {formatBytes(r.size)}{!soulseek && <> · {t('search.grabs', { n: r.grabs, defaultValue: '{{n}} grabs' })}</>}
          <ReleaseSwarm seeders={r.seeders} peers={r.peers} />
          {soulseek && <SoulseekDetail r={r} />}
          {safeHref(r.infoUrl) && (
            <>
              {' · '}
              <a
                href={safeHref(r.infoUrl)}
                target="_blank"
                rel="noopener noreferrer"
                onClick={e => e.stopPropagation()}
                className="text-info hover:underline"
              >
                ↗ {t('search.indexerLink', 'indexer')}
              </a>
            </>
          )}
          {r.rejection && <span className="ml-2 text-warning">· {r.rejection}</span>}
        </span>
      </div>
      <button
        onClick={() => onGrab(r)}
        disabled={grabbing !== null}
        className={`touch-target px-3 py-2 ${primaryFill} disabled:opacity-50 rounded text-[11px] font-medium flex-shrink-0`}
      >
        {grabbing === r.guid ? t('search.grabbing', 'Grabbing…') : t('search.grab', 'Grab')}
      </button>
    </div>
  )
}

// A result list shows up to 20 indexer rows and up to 20 Soulseek rows. One
// cut of the whole list hid every Soulseek row behind a book with 20 or more
// indexer hits, because the Soulseek phase appends its rows after the indexer
// rows (#4655). The Wanted page panel cuts the same way at 10 (#4654). Each
// source over the limit gets a toggle that names it and how many rows it
// hides. The toggle stays mounted (Show fewer once open), so keyboard focus
// stays on it instead of dropping to the page.
const LIST_ROWS = 20

function SourceToggle({ source, hidden, open, onToggle }: {
  source: 'indexer' | 'soulseek'
  hidden: number
  open: boolean
  onToggle: () => void
}) {
  const { t } = useTranslation()
  if (hidden <= 0) return null
  const label = source === 'indexer'
    ? (open ? t('bookDetail.results.showFewerIndexer') : t('bookDetail.results.showMoreIndexer', { count: hidden }))
    : (open ? t('bookDetail.results.showFewerSoulseek') : t('bookDetail.results.showMoreSoulseek', { count: hidden }))
  return (
    <button
      type="button"
      onClick={onToggle}
      aria-expanded={open}
      className="touch-target mt-2 mr-4 text-xs font-medium text-info hover:underline"
    >
      {label}
    </button>
  )
}

function ResultList({ results, renderRow }: { results: SearchResult[]; renderRow: (r: SearchResult) => ReactNode }) {
  const [allIndexer, setAllIndexer] = useState(false)
  const [allSoulseek, setAllSoulseek] = useState(false)
  const indexer = results.filter(r => !isSoulseek(r))
  const soulseek = results.filter(isSoulseek)
  const rows = [
    ...(allIndexer ? indexer : indexer.slice(0, LIST_ROWS)),
    ...(allSoulseek ? soulseek : soulseek.slice(0, LIST_ROWS)),
  ]
  return (
    <>
      <div className="space-y-1">{rows.map(renderRow)}</div>
      <SourceToggle source="indexer" hidden={indexer.length - LIST_ROWS} open={allIndexer} onToggle={() => setAllIndexer(o => !o)} />
      <SourceToggle source="soulseek" hidden={soulseek.length - LIST_ROWS} open={allSoulseek} onToggle={() => setAllSoulseek(o => !o)} />
    </>
  )
}

export function SearchResultsSection({
  results,
  bookMediaType,
  grabbing,
  onGrab,
}: {
  results: SearchResult[]
  bookMediaType?: string
  grabbing: string | null
  onGrab: (r: SearchResult) => void
}) {
  const { t } = useTranslation()
  const renderRow = (r: SearchResult, fmt?: 'ebook' | 'audiobook') => (
    <ReleaseRow key={r.guid} r={r} fmt={fmt} grabbing={grabbing} onGrab={onGrab} />
  )

  if (bookMediaType === 'both') {
    const ebooks = results.filter(r => r.mediaType === 'ebook')
    const audiobooks = results.filter(r => r.mediaType === 'audiobook')
    return (
      <>
        {ebooks.length > 0 && (
          <section className="mb-4">
            <h3 className="text-sm font-semibold mb-2 text-slate-800 dark:text-zinc-200">{t('bookDetail.results.ebooks', { n: ebooks.length, defaultValue: 'Ebooks ({{n}})' })}</h3>
            <ResultList results={ebooks} renderRow={r => renderRow(r, 'ebook')} />
          </section>
        )}
        {audiobooks.length > 0 && (
          <section className="mb-4">
            <h3 className="text-sm font-semibold mb-2 text-slate-800 dark:text-zinc-200">{t('bookDetail.results.audiobooks', { n: audiobooks.length, defaultValue: 'Audiobooks ({{n}})' })}</h3>
            <ResultList results={audiobooks} renderRow={r => renderRow(r, 'audiobook')} />
          </section>
        )}
      </>
    )
  }

  return (
    <section className="mb-6">
      <h3 className="text-sm font-semibold mb-2 text-slate-800 dark:text-zinc-200">{t('bookDetail.results.all', { n: results.length, defaultValue: 'Results ({{n}})' })}</h3>
      <ResultList results={results} renderRow={r => renderRow(r)} />
    </section>
  )
}

// FilteredResultsSection lists the releases Bindery's relevance and language
// filters removed (#2334), collapsed by default, each with the reason and the
// same Grab button as any other release. Hidden when there are none. The filters
// are right far more often than wrong, so the default view stays as it was;
// this is the way out when one of them is wrong about a release you can see.
export function FilteredResultsSection({
  filtered,
  total,
  bookMediaType,
  grabbing,
  onGrab,
}: {
  filtered: SearchResult[]
  total?: number
  bookMediaType?: string
  grabbing: string | null
  onGrab: (r: SearchResult) => void
}) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  if (filtered.length === 0) return null
  return (
    <section className="mb-6" data-testid="filtered-results">
      <button
        type="button"
        onClick={() => setOpen(o => !o)}
        aria-expanded={open}
        className="text-sm font-semibold text-slate-800 dark:text-zinc-200 hover:underline"
      >
        <span aria-hidden className="inline-block w-4">{open ? '▾' : '▸'}</span>
        {t('bookDetail.filteredHeading', { count: total ?? filtered.length })}
      </button>
      {open && (
        <div className="mt-2">
          <p className="text-xs text-fg-muted mb-2">
            {t('bookDetail.filteredHint')}
            {total !== undefined && total > filtered.length && (
              <> {t('bookDetail.filteredCapped', { shown: filtered.length, total })}</>
            )}
          </p>
          <div className="space-y-1">
            {filtered.map(r => (
              <ReleaseRow
                key={r.guid}
                r={r}
                fmt={bookMediaType === 'both' && (r.mediaType === 'ebook' || r.mediaType === 'audiobook') ? r.mediaType : undefined}
                grabbing={grabbing}
                onGrab={onGrab}
              />
            ))}
          </div>
        </div>
      )}
    </section>
  )
}
