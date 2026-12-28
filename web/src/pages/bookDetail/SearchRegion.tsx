import { Ref } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { SearchDebug, SearchResult } from '../../api/client'
import SearchDebugPanel from '../../components/SearchDebugPanel'
import SourcesStatus, { SourcesPhase } from '../../components/SourcesStatus'
import { FilteredResultsSection, SearchResultsSection } from './SearchResults'

interface Props {
  regionRef: Ref<HTMLDivElement>
  results: SearchResult[] | null
  filtered: SearchResult[]
  filteredTotal?: number
  searchDebug: SearchDebug | null
  sourcesPhase?: SourcesPhase
  hasIndexers: boolean | null
  grabbing: string | null
  grabError: string | null
  bookMediaType?: string
  /** The server says no download client is enabled (#4760). */
  noDownloadClient?: boolean
  onGrab: (r: SearchResult) => void
}

// One region so a finished search can scroll it into view (#1636).
// scroll-mt clears the sticky header.
export default function SearchRegion({ regionRef, results, filtered, filteredTotal, searchDebug, sourcesPhase = 'idle', hasIndexers, grabbing, grabError, bookMediaType, noDownloadClient, onGrab }: Props) {
  const { t } = useTranslation()
  return (
    <div ref={regionRef} data-testid="search-results-region" className="scroll-mt-20">
      {results !== null && results.length === 0 && sourcesPhase !== 'pending' && (
        <div className="mt-6 text-center py-6 text-sm text-fg-muted border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          {hasIndexers === false ? (
            <>
              {t('bookDetail.noIndexers')}{' '}
              <Link to="/settings" className="underline">{t('nav.settings')}</Link>.
            </>
          ) : filtered.length > 0 ? (
            t('bookDetail.noResultsFiltered', { count: filteredTotal ?? filtered.length })
          ) : (
            t('bookDetail.noResults')
          )}
        </div>
      )}

      {searchDebug && (
        <div className="mt-6">
          <SearchDebugPanel
            debug={searchDebug}
            resultCount={results?.length ?? 0}
            defaultOpen={results !== null && results.length === 0}
          />
        </div>
      )}

      {grabError && (
        <div role="alert" className="mt-6 px-3 py-2 bg-danger-subtle border border-danger-border rounded text-sm text-danger-strong">
          {grabError}
        </div>
      )}

      {results !== null && results.length > 0 && (
        <div className="mt-6">
          {noDownloadClient && (
            <p role="status" className="mb-2 text-sm text-fg-muted">
              {t('search.noClientResults', 'Nothing here can be grabbed until a download client is added.')}{' '}
              <Link to="/settings?tab=clients" className="touch-target underline">{t('search.addClientToDownload', 'Add a download client to download results')}</Link>
            </p>
          )}
          <SearchResultsSection
            results={results}
            bookMediaType={bookMediaType}
            grabbing={grabbing}
            onGrab={onGrab}
          />
        </div>
      )}

      <SourcesStatus phase={sourcesPhase} />

      {filtered.length > 0 && (
        <div className="mt-2">
          <FilteredResultsSection
            filtered={filtered}
            total={filteredTotal}
            bookMediaType={bookMediaType}
            grabbing={grabbing}
            onGrab={onGrab}
          />
        </div>
      )}
    </div>
  )
}
