import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, Book } from '../../api/client'

interface Options {
  book: Book | null
  setBook: (book: Book) => void
  setAsinDraft: (asin: string) => void
  setError: (error: string | null) => void
}

// Changes to the book's own record: fields, cover, enrichment and exclusion.
export function useBookEdits({ book, setBook, setAsinDraft, setError }: Options) {
  const { t } = useTranslation()
  const [saving, setSaving] = useState(false)
  const [enriching, setEnriching] = useState(false)
  const [togglingExclude, setTogglingExclude] = useState(false)

  // Sets the cover from an image the user picks (#3017). It replaces the
  // current cover, and refresh only fills an empty one, so it stays.
  const [uploadingCover, setUploadingCover] = useState(false)
  const uploadCover = async (file: File | undefined) => {
    if (!book || !file) return
    setUploadingCover(true)
    setError(null)
    try {
      setBook(await api.uploadBookCover(book.id, file))
    } catch (e) {
      setError(e instanceof Error ? e.message : t('bookDetail.cover.uploadFailed', 'Could not upload the cover'))
    } finally {
      setUploadingCover(false)
    }
  }

  const saveField = async (patch: Partial<Book>) => {
    if (!book) return
    setSaving(true)
    setError(null)
    try {
      const updated = await api.updateBook(book.id, patch)
      setBook(updated)
      if (patch.asin !== undefined) setAsinDraft(updated.asin || '')
    } catch (e) {
      setError(e instanceof Error ? e.message : t('bookDetail.saveFailed'))
    } finally {
      setSaving(false)
    }
  }

  const enrich = async () => {
    if (!book || !book.asin) return
    setEnriching(true)
    setError(null)
    try {
      const updated = await api.enrichAudiobook(book.id)
      setBook(updated)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('bookDetail.enrichFailed'))
    } finally {
      setEnriching(false)
    }
  }

  const toggleExclude = async () => {
    if (!book) return
    setTogglingExclude(true)
    try {
      const updated = await api.toggleExcluded(book.id)
      setBook(updated)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('bookDetail.excludeFailed'))
    } finally {
      setTogglingExclude(false)
    }
  }

  return { saving, enriching, togglingExclude, uploadingCover, uploadCover, saveField, enrich, toggleExclude }
}
