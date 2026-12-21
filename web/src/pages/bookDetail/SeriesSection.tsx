import { useTranslation } from 'react-i18next'
import { BookSeriesExclusion } from '../../api/client'
import Section from '../../components/Section'
import { btn, btnSize, dangerLink } from '../../components/buttons'
import { BookSeries } from './useBookSeries'

interface Props {
  series: BookSeries[]
  restorable: BookSeriesExclusion[]
  isAdmin: boolean
  seriesBusy: boolean
  onMakePrimary: (seriesId: number) => void
  onRemove: (series: { id: number; title: string }) => void
  onRestore: (exclusion: BookSeriesExclusion) => void
}

// Series membership (#2525).
export default function SeriesSection({ series, restorable, isAdmin, seriesBusy, onMakePrimary, onRemove, onRestore }: Props) {
  const { t } = useTranslation()
  return (
    <Section title={t('bookDetail.series.heading')}>
      {series.length > 1 && (<>
      <p className="text-xs text-fg-muted">{t('bookDetail.series.explainer')}</p>
      <ul className="mt-3 space-y-2">
        {series.map(s => (
          <li key={s.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
            <span className="text-slate-700 dark:text-zinc-300">
              {s.position
                ? t('bookDetail.seriesPosition', {
                    series: s.title,
                    position: s.position,
                    defaultValue: '{{series}} #{{position}}',
                  })
                : s.title}
            </span>
            {s.primary ? (
              <span className="text-xs text-fg-muted">{t('bookDetail.series.namesFiles')}</span>
            ) : isAdmin && (
              <button
                type="button"
                className={`${btn.ghost} ${btnSize.sm}`}
                disabled={seriesBusy}
                onClick={() => onMakePrimary(s.id)}
              >
                {t('bookDetail.series.useForNaming')}
              </button>
            )}
            {isAdmin && (
              <button
                type="button"
                className={`touch-target ${dangerLink} text-xs disabled:opacity-50`}
                disabled={seriesBusy}
                onClick={() => onRemove({ id: s.id, title: s.title })}
              >
                {t('bookDetail.series.remove')}
              </button>
            )}
          </li>
        ))}
      </ul>
      </>)}
      {restorable.length > 0 && (
        <div className={series.length > 1 ? 'mt-4' : ''}>
          <p className="text-xs text-fg-muted">{t('bookDetail.series.keptOutExplainer')}</p>
          <ul className="mt-2 space-y-2" aria-label={t('bookDetail.series.keptOutHeading')}>
            {restorable.map(e => (
              <li key={e.seriesForeignId} className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm">
                <span className="text-fg-muted line-through decoration-slate-400">
                  {e.position
                    ? t('bookDetail.seriesPosition', { series: e.seriesTitle, position: e.position, defaultValue: '{{series}} #{{position}}' })
                    : e.seriesTitle}
                </span>
                <button type="button" className={`touch-target ${btn.ghost} ${btnSize.sm}`} disabled={seriesBusy} onClick={() => onRestore(e)}>
                  {t('bookDetail.series.restore')}
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Section>
  )
}
