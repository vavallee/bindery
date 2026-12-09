import { useState } from 'react'
import { useNavigate } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, Book, HistoryEvent } from '../../api/client'
import { FileRow } from './fileRows'

interface Options {
  book: Book | null
  setBook: (book: Book) => void
  events: HistoryEvent[]
  setEvents: (events: HistoryEvent[]) => void
  setError: (error: string | null) => void
}

// Deleting and deregistering files, and deleting the book.
export function useBookFileActions({ book, setBook, events, setEvents, setError }: Options) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const [deletingFile, setDeletingFile] = useState(false)
  const [deregistering, setDeregistering] = useState(false)
  const [deletingBook, setDeletingBook] = useState(false)
  // The pending disk deletion. `format` undefined means every file on the
  // book; `paths` is exactly what the dialog shows, so the confirmation and
  // the request can never disagree.
  const [deleteTarget, setDeleteTarget] = useState<
    { format?: 'ebook' | 'audiobook'; paths: string[]; singlePath?: string } | null
  >(null)
  // The pending DB-only deregistration (#1692).
  const [deregisterTarget, setDeregisterTarget] = useState<FileRow | null>(null)

  // deleteFile runs the confirmed deletion described by `deleteTarget`.
  //
  // The query params are built from the target so the request can never be
  // wider than what the dialog listed. A format-less DELETE enumerates every
  // book_files row for the book, which is only correct for the explicit
  // "delete all files" action.
  const deleteFile = async () => {
    if (!book || !deleteTarget) return
    setDeletingFile(true)
    setError(null)
    try {
      const params = deleteTarget.singlePath
        ? `?path=${encodeURIComponent(deleteTarget.singlePath)}&delete=true`
        : deleteTarget.format ? `?format=${deleteTarget.format}` : ''
      const updated = await api.deleteBookFile(book.id, params)
      setBook(updated)
      setDeleteTarget(null)
      const h = await api.listHistory({ bookId: book.id }).then(p => p.items).catch(() => events)
      setEvents(h)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('bookDetail.deleteFailed'))
    } finally {
      setDeletingFile(false)
    }
  }

  // deregisterFile drops one book_files row and touches nothing on disk
  // (#1692) — the tool for a stale path left behind when a file moved.
  const deregisterFile = async () => {
    if (!book || !deregisterTarget) return
    setDeregistering(true)
    setError(null)
    try {
      const updated = await api.deleteBookFile(book.id, `?path=${encodeURIComponent(deregisterTarget.path)}`)
      setBook(updated)
      setDeregisterTarget(null)
      const h = await api.listHistory({ bookId: book.id }).then(p => p.items).catch(() => events)
      setEvents(h)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('bookDetail.deleteFailed'))
    } finally {
      setDeregistering(false)
    }
  }

  const deleteBook = async () => {
    if (!book) return
    const hasFiles = !!(book.filePath || book.ebookFilePath || book.audiobookFilePath || (book.bookFiles && book.bookFiles.length > 0))
    setDeletingBook(true)
    setError(null)
    try {
      await api.deleteBook(book.id, hasFiles)
      navigate(`/author/${book.authorId}`)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('bookDetail.deleteFailed'))
      setDeletingBook(false)
    }
  }

  return {
    deletingFile,
    deregistering,
    deletingBook,
    deleteTarget,
    setDeleteTarget,
    deregisterTarget,
    setDeregisterTarget,
    deleteFile,
    deregisterFile,
    deleteBook,
  }
}
