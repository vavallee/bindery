import { useEffect, useId, useRef, useState } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, type YearCollection } from '../../api/client'
import CoverImage from '../CoverImage'
import CoverPlaceholder from '../CoverPlaceholder'
import { btn, btnSize } from '../buttons'
import { loadRecapCovers, readRecapTheme, renderRecap, type RecapLabels } from './recapCanvas'

// "My year in collecting": what the library acquired in one calendar year,
// with a share image drawn in the browser. Bindery has no reading data, so
// this recaps collecting, not reading. Nothing is uploaded or published: the
// image is made on this device and saved by the user, and the card says so.

const REVOKE_DELAY_MS = 1000

const CARD ='p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900'

// defaultRecapYear is the year a recap is most likely wanted for: the
// current one, or the one just ended while it is still January.
export function defaultRecapYear(now: Date = new Date()): number {
  return now.getMonth() === 0 ? now.getFullYear() - 1 : now.getFullYear()
}

function monthNames(locale: string): string[] {
  return Array.from({ length: 12 }, (_, i) => {
    try {
      return new Intl.DateTimeFormat(locale, { month: 'short', timeZone: 'UTC' }).format(new Date(Date.UTC(2000, i, 1)))
    } catch {
      return String(i + 1)
    }
  })
}

export default function YearRecap() {
  const { t, i18n } = useTranslation()
  const selectId = useId()
  const now = new Date()
  const currentYear = now.getFullYear()
  const [year, setYear] = useState(() => defaultRecapYear(now))
  const [data, setData] = useState<YearCollection | null>(null)
  const [firstYear, setFirstYear] = useState(0)
  const [error, setError] = useState(false)
  const [creating, setCreating] = useState(false)
  const [preview, setPreview] = useState<string | null>(null)
  const [imageError, setImageError] = useState(false)
  // The image made for the year on show, with that year, so a download is
  // always named after the pixels it saves.
  const imageRef = useRef<{ canvas: HTMLCanvasElement; year: number } | null>(null)
  const cardRef = useRef<HTMLElement | null>(null)
  // generation moves on every year change and on unmount. createImage
  // checks it after each await, so an image still being made for a year
  // that is no longer on show (or a card that is gone) is dropped.
  const generation = useRef(0)

  useEffect(() => () => { generation.current++ }, [])

  useEffect(() => {
    let live = true
    generation.current++
    setData(null)
    setError(false)
    setPreview(null)
    setImageError(false)
    setCreating(false)
    imageRef.current = null
    api.collectionYear(year)
      .then(res => {
        if (!live) return
        if (!res.year) { setError(true); return }
        setData(res.year)
        setFirstYear(res.year.firstYear)
      })
      .catch(() => { if (live) setError(true) })
    return () => { live = false }
  }, [year])

  // From the first year with an acquisition to this one, newest first. The
  // selected year is always offered, even before the first answer arrives.
  const oldest = Math.min(firstYear > 0 ? firstYear : year, year)
  const years: number[] = []
  for (let y = currentYear; y >= oldest; y--) years.push(y)
  if (!years.includes(year)) years.unshift(year)

  const createImage = async () => {
    if (!data) return
    const run = generation.current
    const current = () => generation.current === run
    setCreating(true)
    setImageError(false)
    try {
      const covers = await loadRecapCovers(data.covers.map(c => c.imageUrl))
      if (!current()) return
      const labels: RecapLabels = {
        headline: t('dashboard.year.headline', { year: data.year }),
        acquired: t('dashboard.year.acquired', { count: data.acquired }),
        ebooks: t('dashboard.year.ebooks', { count: data.byFormat.ebook }),
        audiobooks: t('dashboard.year.audiobooks', { count: data.byFormat.audiobook }),
        seriesCompleted: t('dashboard.year.seriesCompleted', { count: data.seriesCompleted.count }),
        topAuthors: t('dashboard.year.topAuthors'),
        months: monthNames(i18n.language || 'en'),
        footer: 'Bindery',
      }
      const canvas = renderRecap({ year: data, labels, theme: readRecapTheme(cardRef.current), covers })
      if (!canvas) throw new Error('no canvas')
      imageRef.current = { canvas, year: data.year }
      setPreview(canvas.toDataURL('image/png'))
    } catch {
      if (current()) setImageError(true)
    } finally {
      if (current()) setCreating(false)
    }
  }

  const download = () => {
    const image = imageRef.current
    if (!image) return
    const name = `bindery-${image.year}.png`
    image.canvas.toBlob(blob => {
      if (!blob) { setImageError(true); return }
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = name
      a.click()
      // Revoking straight after click() cancels the download in some
      // browsers; the link only has to live until the save has started.
      setTimeout(() => URL.revokeObjectURL(url), REVOKE_DELAY_MS)
    }, 'image/png')
  }

  const figures = data ? [
    { key: 'acquired', value: data.acquired, label: t('dashboard.year.acquired', { count: data.acquired }) },
    { key: 'ebooks', value: data.byFormat.ebook, label: t('dashboard.year.ebooks', { count: data.byFormat.ebook }) },
    { key: 'audiobooks', value: data.byFormat.audiobook, label: t('dashboard.year.audiobooks', { count: data.byFormat.audiobook }) },
    { key: 'series', value: data.seriesCompleted.count, label: t('dashboard.year.seriesCompleted', { count: data.seriesCompleted.count }) },
  ] : []
  const moreSeries = data ? data.seriesCompleted.count - data.seriesCompleted.series.length : 0

  return (
    <section ref={cardRef} className={`${CARD} mt-6`} aria-labelledby="dash-year" data-testid="year-recap">
      <div className="flex items-center justify-between gap-3 flex-wrap mb-3">
        <h3 id="dash-year" className="text-base font-semibold">{t('dashboard.year.title')}</h3>
        <div className="flex items-center gap-2 text-sm">
          <label htmlFor={selectId} className="text-fg-muted">{t('dashboard.year.yearLabel')}</label>
          <select
            id={selectId}
            value={year}
            onChange={e => setYear(Number(e.target.value))}
            className="rounded-md border border-slate-300 dark:border-zinc-700 bg-white dark:bg-zinc-950 px-2 py-1"
          >
            {years.map(y => <option key={y} value={y}>{y}</option>)}
          </select>
        </div>
      </div>

      {error ? (
        <p className="text-sm text-fg-muted">{t('dashboard.year.loadFailed')}</p>
      ) : !data ? (
        <p className="text-sm text-fg-muted" role="status">{t('dashboard.year.loading')}</p>
      ) : data.acquired === 0 ? (
        <p className="text-sm text-fg-muted">{t('dashboard.year.empty', { year: data.year })}</p>
      ) : (
        <>
          <dl className="grid grid-cols-2 sm:grid-cols-4 gap-4 mb-4">
            {figures.map(f => (
              <div key={f.key} className="flex flex-col-reverse">
                <dt className="text-sm text-fg-muted">{f.label}</dt>
                <dd className="text-3xl font-bold tabular-nums">{f.value.toLocaleString()}</dd>
              </div>
            ))}
          </dl>
          <p className="text-xs text-fg-muted mb-4">{t('dashboard.year.formatsHint')}</p>

          <div className="grid grid-cols-1 md:grid-cols-2 gap-4 mb-4 text-sm">
            <div>
              <h4 className="font-semibold mb-2">{t('dashboard.year.topAuthors')}</h4>
              <ol className="space-y-1">
                {data.topAuthors.map(a => (
                  <li key={a.id} className="flex items-baseline gap-2">
                    <Link to={`/author/${a.id}`} className="flex-1 truncate hover:underline">{a.name}</Link>
                    <span className="tabular-nums text-fg-muted">{t('dashboard.year.authorCount', { count: a.count })}</span>
                  </li>
                ))}
              </ol>
            </div>
            <div>
              <h4 className="font-semibold mb-2">{t('dashboard.year.completedTitle')}</h4>
              {data.seriesCompleted.series.length === 0 ? (
                <p className="text-fg-muted">{t('dashboard.year.completedNone')}</p>
              ) : (
                <ul className="space-y-1">
                  {data.seriesCompleted.series.map(s => (
                    <li key={s.id} className="truncate">
                      <Link to="/series" state={{ seriesId: s.id }} className="hover:underline">{s.title}</Link>
                    </li>
                  ))}
                  {moreSeries > 0 && <li className="text-fg-muted">{t('dashboard.year.completedMore', { count: moreSeries })}</li>}
                </ul>
              )}
            </div>
          </div>

          {data.covers.length > 0 && (
            <ul className="grid grid-cols-6 sm:grid-cols-12 gap-1.5 mb-4" aria-label={t('dashboard.year.coversLabel', { year: data.year })}>
              {data.covers.slice(0, 12).map(c => (
                <li key={c.id} className="aspect-[2/3] rounded-sm overflow-hidden bg-slate-200 dark:bg-zinc-800">
                  <CoverImage
                    loading="lazy"
                    decoding="async"
                    src={c.imageUrl}
                    alt={c.title}
                    className="w-full h-full object-cover"
                    fallback={<CoverPlaceholder id={c.id} title={c.title} show="initials" size="sm" className="w-full h-full" />}
                  />
                </li>
              ))}
            </ul>
          )}

          <div className="flex items-center gap-3 flex-wrap">
            <button type="button" className={`${btn.primary} ${btnSize.md}`} onClick={createImage} disabled={creating}>
              {creating ? t('dashboard.year.creating') : t('dashboard.year.create')}
            </button>
            {preview && (
              <button type="button" className={`${btn.secondary} ${btnSize.md}`} onClick={download}>
                {t('dashboard.year.download')}
              </button>
            )}
            <p className="text-xs text-fg-muted">{t('dashboard.year.privacy')}</p>
          </div>
          {imageError && <p className="text-sm text-danger mt-2" role="alert">{t('dashboard.year.imageFailed')}</p>}
          {preview && (
            <img
              src={preview}
              alt={t('dashboard.year.previewAlt', { year: data.year, acquired: data.acquired.toLocaleString() })}
              className="mt-4 w-full max-w-sm rounded-md border border-slate-200 dark:border-zinc-800"
            />
          )}
        </>
      )}
    </section>
  )
}
