import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, isNotFoundError, Book, HistoryEvent } from '../../api/client'
import { usePolling } from '../../components/usePolling'

// The book, its history and the page-level error: loading, document title and
// the in-flight import poll.
export function useBookRecord(bookId: number) {
  const { t } = useTranslation()
  const [book, setBook] = useState<Book | null>(null)
  const [events, setEvents] = useState<HistoryEvent[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [asinDraft, setAsinDraft] = useState('')
  const [reloadKey, setReloadKey] = useState(0)
  // Reload the book and its history so the reject button reflects server state.
  const refreshAfterReject = async (bookId: number) => {
    const [b, h] = await Promise.all([
      api.getBook(bookId),
      api.listHistory({ bookId }).then(p => p.items).catch(() => events),
    ]).catch(() => [book, events] as const)
    if (b) setBook(b)
    setEvents(h)
  }

  useEffect(() => {
    if (book?.title) {
      document.title = `${book.title} · Bindery`
      return () => { document.title = 'Bindery' }
    }
  }, [book?.title])

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    setError(null)
    Promise.all([
      api.getBook(bookId).then(b => { if (!cancelled) { setBook(b); setAsinDraft(b.asin || '') } }),
      api.listHistory({ bookId }).then(({ items }) => setEvents(items)).catch(() => {}),
    ])
      .catch(err => {
        if (cancelled) return
        if (isNotFoundError(err)) setBook(null)
        else setError(err instanceof Error ? err.message : t('bookDetail.loadFailed'))
      })
      .finally(() => { if (!cancelled) setLoading(false) })
    return () => { cancelled = true }
  }, [bookId, t, reloadKey])

  // Live refresh while an import is in flight (#2423). It arms on the
  // server's importInFlight flag: a download for this book that is still on
  // its way into the library. The first version (#1161) armed on book statuses
  // nothing ever wrote, so it never ran. Each tick reloads the book, and the
  // reload that comes back with the flag cleared disarms the poll and pulls the
  // history once more so the import shows up there too. The ASIN draft is left
  // alone, since the user may be typing in it.
  usePolling(() => {
    api.getBook(bookId)
      .then(b => {
        setBook(b)
        if (!b.importInFlight) {
          api.listHistory({ bookId }).then(({ items }) => setEvents(items)).catch(() => {})
        }
      })
      .catch(() => {})
  }, 5000, Boolean(book?.importInFlight))

  return { book, setBook, events, setEvents, loading, error, setError, asinDraft, setAsinDraft, refreshAfterReject, reload: () => setReloadKey(k => k + 1) }
}
