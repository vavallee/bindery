import { useTranslation } from 'react-i18next'
import Section from '../../components/Section'
import ClipboardManualFallback from '../../components/ClipboardManualFallback'
import { providerDisplayName } from '../../util/metadataSource'
import { IdentityRow } from './identityRows'
import { actionBtnCls } from './styles'
import { useCopyField } from './useCopyField'

interface Props {
  identityRows: IdentityRow[]
  bnfRetrieved: string | null | undefined
  idCopy: ReturnType<typeof useCopyField>
  onRebind: () => void
}

// Metadata source (#1707). With OpenLibrary, Hardcover, Google Books and DNB
// all in play, the page never said which record it was showing, so there was no
// way to tell whether a book needed rebinding. The identifier is the point: it
// is selectable and copyable, and the link out only appears for providers whose
// public URL can be built from the stored id.
export default function MetadataSourceSection({ identityRows, bnfRetrieved, idCopy, onRebind }: Props) {
  const { t } = useTranslation()
  return (
    <Section title={t('bookDetail.metadataSource.heading', 'Metadata source')}>
      <ul className="space-y-2" data-testid="metadata-source-list">
        {identityRows.map(row => (
          <li key={`${row.provider}-${row.foreignId}`} className="flex flex-wrap items-center gap-2">
            <span className="text-sm font-medium min-w-32">
              {row.provider === 'manual'
                ? t('bookDetail.metadataSource.manual', 'Added by hand')
                : providerDisplayName(row.provider) || t('bookDetail.metadataSource.unknownProvider', 'Unknown provider')}
            </span>
            {row.primary && (
              <span className="text-xs px-1.5 py-0.5 rounded-full border border-success-marker/40 text-success">
                {t('bookDetail.metadataSource.current', 'Current')}
              </span>
            )}
            <code className="font-mono text-xs text-fg-muted select-all break-all">
              {row.foreignId}
            </code>
            <button
              type="button"
              onClick={() => idCopy.copy(row.foreignId)}
              className="shrink-0 text-fg-muted hover:text-slate-700 dark:hover:text-zinc-200 text-xs border border-slate-300 dark:border-zinc-700 rounded px-1.5 py-0.5"
              aria-label={t('bookDetail.metadataSource.copyId', { id: row.foreignId, defaultValue: 'Copy {{id}}' })}
            >
              <span aria-hidden>⧉</span>{' '}
              {idCopy.status === 'copied' && idCopy.copied === row.foreignId
                ? t('bookDetail.copied')
                : t('bookDetail.copy')}
            </button>
            {row.link && (
              <a
                href={row.link.url}
                target="_blank"
                rel="noopener noreferrer"
                className="text-xs text-accent-text hover:underline"
              >
                {t('common.viewOnSource', { source: row.link.label, defaultValue: 'View on {{source}} ↗' })}
              </a>
            )}
            {/* BnF's Licence Ouverte asks for the source and the date
                wherever its data is shown (#3144). */}
            {row.primary && row.provider === 'bnf' && bnfRetrieved && (
              <span className="text-xs text-fg-muted basis-full" data-testid="bnf-source-credit">
                {t('common.bnfSourceCredit', { date: bnfRetrieved, defaultValue: 'Data from the BnF, Licence Ouverte / Open Licence 2.0, retrieved {{date}}' })}
              </span>
            )}
          </li>
        ))}
      </ul>
      {idCopy.status === 'manual' && (
        <div className="mt-2">
          <ClipboardManualFallback text={idCopy.manualText} />
        </div>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-3">
        <button type="button" onClick={onRebind} className={actionBtnCls}>
          {t('bookDetail.rebind')}
        </button>
        <p className="text-xs text-fg-muted">
          {t('bookDetail.metadataSource.hint', 'Re-bind this book if the record above is the wrong one.')}
        </p>
      </div>
    </Section>
  )
}
