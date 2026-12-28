import type { TFunction } from 'i18next'
import type { Author, Book } from '../api/client'

// An author can be monitored with no monitored books (monitor mode None):
// Bindery still refreshes the author and watches for new releases. Say so in
// the label rather than leave the switch looking like a contradiction (#4742).
// An author with no books at all keeps the plain label.
export function monitoredLabelFor(t: TFunction, author: Author, books: Book[]): string {
  return author.monitored && books.length > 0 && !books.some(b => b.monitored)
    ? t('authorDetail.monitoredNoBooks', 'Monitored (no books selected)')
    : t('authors.monitored')
}
