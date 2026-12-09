import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, Book, BookSeriesExclusion, Series } from '../../api/client'

export interface BookSeries {
  id: number
  title: string
  position: string
  primary: boolean
}

// Series membership of the loaded book, and the admin actions on it.
export function useBookSeries(book: Book | null, setError: (error: string | null) => void) {
  const { t } = useTranslation()
  // Series membership for the meta row. series_books has been populated since
  // v0.7.0 but this page never surfaced it. Carries the series id and the
  // primary flag as of #2525, because a book in two series needs to say which
  // one names its files and to leave the one it does not belong in.
  const [series, setSeries] = useState<BookSeries[]>([])
  const [seriesBusy, setSeriesBusy] = useState(false)
  const [removeSeries, setRemoveSeries] = useState<{ id: number; title: string } | null>(null)
  const [seriesNonce, setSeriesNonce] = useState(0)
  // Series the user took this book out of (#2554). Refreshes leave it out
  // of these; Restore puts it back where it was.
  const [keptOut, setKeptOut] = useState<BookSeriesExclusion[]>([])

  // Series membership. There is no book→series endpoint, so this reuses the
  // author's series list and picks out this book's entries — deliberately not a
  // new API. It runs after the book has loaded (it needs authorId), never
  // blocks the page, and fails silently: no series data simply means no series
  // row, which is the same as a book that genuinely isn't in one.
  useEffect(() => {
    const authorId = book?.authorId
    const id = book?.id
    if (!authorId || !id) return
    let cancelled = false
    api.listAuthorSeries(authorId)
      .then((list: Series[]) => {
        if (cancelled) return
        const mine: BookSeries[] = []
        for (const s of list) {
          for (const entry of s.books ?? []) {
            if (entry.bookId === id) {
              mine.push({
                id: s.id,
                title: s.title,
                position: entry.positionInSeries,
                primary: entry.primarySeries === true,
              })
            }
          }
        }
        setSeries(mine)
      })
      .catch(() => { /* no series row */ })
    api.getBookSeriesExclusions(id)
      .then(list => { if (!cancelled) setKeptOut(list) })
      .catch(() => { /* nothing to show */ })
    return () => { cancelled = true }
  }, [book?.authorId, book?.id, seriesNonce])

  // Puts the book back in a series it was taken out of, at the position it
  // had, as its primary series only when it has none. Linking by hand clears
  // the exclusion on the server.
  const restoreSeries = async (e: BookSeriesExclusion) => {
    if (!book) return
    setSeriesBusy(true)
    setError(null)
    try {
      await api.linkBookToSeries(e.seriesId, { bookId: book.id, positionInSeries: e.position, primarySeries: !series.some(s => s.primary) })
      setSeriesNonce(n => n + 1)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('bookDetail.series.restoreFailed'))
    } finally {
      setSeriesBusy(false)
    }
  }

  // #2525: the renamer reads one series per book. When a book sits in both its
  // real series and an umbrella "Universe" one, these are how the user says
  // which, and how they leave the one that should never have been linked.
  const makePrimarySeries = async (seriesId: number) => {
    if (!book) return
    setSeriesBusy(true)
    setError(null)
    try {
      await api.setPrimarySeriesForBook(seriesId, book.id)
      setSeriesNonce(n => n + 1)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('bookDetail.series.setPrimaryFailed'))
    } finally {
      setSeriesBusy(false)
    }
  }

  const confirmRemoveSeries = async () => {
    if (!book || !removeSeries) return
    setSeriesBusy(true)
    setError(null)
    try {
      await api.removeBookFromSeries(removeSeries.id, book.id)
      setRemoveSeries(null)
      setSeriesNonce(n => n + 1)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('bookDetail.series.removeFailed'))
    } finally {
      setSeriesBusy(false)
    }
  }

  return {
    series,
    seriesBusy,
    removeSeries,
    setRemoveSeries,
    keptOut,
    reloadSeries: () => setSeriesNonce(n => n + 1),
    restoreSeries,
    makePrimarySeries,
    confirmRemoveSeries,
  }
}
