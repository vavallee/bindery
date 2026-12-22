import { FormEvent, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, Author, Book, Series } from '../api/client'
import { foldedIncludes } from '../util/foldForSearch'
import { useModal } from './useModal'
import CoverImage from './CoverImage'
import { primaryFill } from './buttons'
import { errorText } from '../util/errorText'

interface Props {
  series: Series
  onClose: () => void
  onLinked: (series: Series) => void
}

export default function AddSeriesBookModal({ series, onClose, onLinked }: Props) {
  const { t } = useTranslation()
  const [books, setBooks] = useState<Book[]>([])
  const [authors, setAuthors] = useState<Author[]>([])
  const [loading, setLoading] = useState(true)
  const [query, setQuery] = useState('')
  const [bookId, setBookId] = useState('')
  const [position, setPosition] = useState('')
  const [primarySeries, setPrimarySeries] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    let active = true
    // The picker lets the user attach any book/author to the series, so it
    // needs the full lists rather than one paginated page (#1010).
    Promise.all([api.listAllBooks(), api.listAllAuthors()])
      .then(([bookList, authorList]) => {
        if (!active) return
        setBooks(bookList)
        setAuthors(authorList)
      })
      .catch(err => {
        if (active) setError(errorText(err, t('series.addBookModal.loadFailed', 'Failed to load books')))
      })
      .finally(() => {
        if (active) setLoading(false)
      })
    return () => { active = false }
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  const linkedBookIds = useMemo(() => new Set((series.books ?? []).map(entry => entry.bookId)), [series.books])

  const authorNames = useMemo(() => {
    const names = new Map<number, string>()
    for (const author of authors) names.set(author.id, author.authorName)
    return names
  }, [authors])

  const availableBooks = useMemo(() => {
    const q = query.trim()
    return books.filter(book => {
      if (linkedBookIds.has(book.id)) return false
      if (!q) return true
      const authorName = book.author?.authorName || authorNames.get(book.authorId) || ''
      // Folded, so an accented title is reachable from an unaccented query and
      // this picker agrees with the search box that led the user here (#1660).
      return foldedIncludes(book.title, q) || foldedIncludes(authorName, q)
    })
  }, [authorNames, books, linkedBookIds, query])

  const selectedBook = books.find(book => String(book.id) === bookId)

  const submit = async (event: FormEvent) => {
    event.preventDefault()
    if (!selectedBook) {
      setError(t('series.addBookModal.selectBook', 'Select a book'))
      return
    }
    // A position is optional, as on the server: unnumbered series and
    // omnibus volumes have none.
    const trimmedPosition = position.trim()
    setSaving(true)
    setError(null)
    try {
      const updated = await api.linkBookToSeries(series.id, {
        bookId: selectedBook.id,
        positionInSeries: trimmedPosition,
        primarySeries,
      })
      onLinked(updated)
      onClose()
    } catch (err) {
      setError(errorText(err, t('series.addBookModal.addFailed', 'Failed to add book')))
    } finally {
      setSaving(false)
    }
  }

  // Named by the heading and the series title under it.
  const titleId = 'add-series-book-title'
  const { panelProps } = useModal({ onClose, canClose: !saving, labelledBy: `${titleId} ${titleId}-series` })

  return (
    <div className="modal-overlay fixed inset-0 bg-black/60 flex items-center justify-center p-4 z-50" onClick={onClose}>
      <div
        {...panelProps}
        className="bg-slate-100 dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded-lg w-full max-w-lg shadow-2xl modal-max-h flex flex-col"
        onClick={e => e.stopPropagation()}
      >
        {/* The form is the panel's one child, a flex column filling it, so
            the body scrolls between the header and footer as before. It
            needs a real box, not display: contents: the short viewport rule
            on modal-max-h (#3052) targets the panel's direct children. The
            dialog role sits on the div, since a form may not take it. */}
        <form onSubmit={submit} className="flex flex-col flex-1 min-h-0">
          <div className="p-4 border-b border-slate-200 dark:border-zinc-800">
            <h3 id={titleId} className="text-lg font-semibold">{t('series.addBookModal.title', 'Add Book to Series')}</h3>
            <p id={`${titleId}-series`} className="text-xs text-fg-muted mt-0.5 truncate">{series.title}</p>
          </div>

          <div className="p-4 flex-1 overflow-y-auto space-y-4">
            <input
              enterKeyHint="search"
              type="search"
              value={query}
              onChange={e => setQuery(e.target.value)}
              placeholder={t('series.addBookModal.searchPlaceholder', 'Search library books…')}
              className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm"
              autoFocus
            />

            <div className="space-y-2 max-h-64 overflow-y-auto">
              {loading ? (
                <p className="text-sm text-fg-muted text-center py-4">{t('series.addBookModal.loading', 'Loading…')}</p>
              ) : availableBooks.length === 0 ? (
                <p className="text-sm text-fg-muted text-center py-4">{t('series.addBookModal.noMatch', 'No matching books found.')}</p>
              ) : (
                availableBooks.map(book => {
                  const authorName = book.author?.authorName || authorNames.get(book.authorId) || ''
                  const selected = String(book.id) === bookId
                  return (
                    <label
                      key={book.id}
                      className={`flex items-center gap-3 p-3 rounded-md cursor-pointer ${
                        selected
                          ? 'bg-row-selected ring-1 ring-accent-ring'
                          : 'bg-slate-200/50 dark:bg-zinc-800/50 hover:bg-slate-200 dark:hover:bg-zinc-800'
                      } pointer-coarse:py-3`}
                    >
                      <input
                        type="radio"
                        name="series-book"
                        value={book.id}
                        checked={selected}
                        onChange={e => setBookId(e.target.value)}
                      />
                      <CoverImage loading="lazy" decoding="async" src={book.imageUrl} alt="" className="w-8 h-10 object-cover rounded flex-shrink-0"
                        fallback={
                          <div className="w-8 h-10 bg-slate-300 dark:bg-zinc-700 rounded flex-shrink-0" />
                        }
                      />
                      <span className="min-w-0">
                        <span className="block text-sm font-medium truncate">{book.title}</span>
                        {authorName && <span className="block text-xs text-fg-muted truncate">{authorName}</span>}
                      </span>
                    </label>
                  )
                })
              )}
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <label className="block text-sm">
                <span className="block font-medium text-slate-700 dark:text-zinc-300 mb-1">{t('series.addBookModal.position', 'Position (optional)')}</span>
                <input
                  type="text"
                  value={position}
                  onChange={e => setPosition(e.target.value)}
                  className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm"
                />
              </label>
              <label className="flex items-center gap-2 text-sm mt-6 pointer-coarse:mt-3 pointer-coarse:py-3">
                <input
                  type="checkbox"
                  checked={primarySeries}
                  onChange={e => setPrimarySeries(e.target.checked)}
                />
                {t('series.addBookModal.primarySeries', 'Primary series')}
              </label>
            </div>

            {error && <p className="text-sm text-danger">{error}</p>}
          </div>

          <div className="p-4 border-t border-slate-200 dark:border-zinc-800 flex justify-end gap-2">
            <button
              type="button"
              onClick={onClose}
              className="px-4 py-2 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white"
            >
              {t('common.cancel', 'Cancel')}
            </button>
            <button
              type="submit"
              disabled={saving || !bookId}
              className={`px-4 py-2 ${primaryFill} disabled:opacity-50 rounded-md text-sm font-medium`}
            >
              {saving ? t('series.addBookModal.adding', 'Adding…') : t('series.addBookModal.add', 'Add')}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}
