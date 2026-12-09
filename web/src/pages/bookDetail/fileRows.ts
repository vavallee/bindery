import { Book, MediaType } from '../../api/client'

/** Final path segment, for labelling row-level controls. */
export function baseName(path: string): string {
  const parts = path.replace(/[/\\]+$/, '').split(/[/\\]/)
  return parts[parts.length - 1] || path
}

/** One on-disk file, labelled by its own format rather than the book's. */
export type FileRow = {
  format: 'ebook' | 'audiobook'
  path: string
  sizeBytes?: number
  /** Backed by a book_files row, so `?path=` deregister will resolve it. */
  tracked: boolean
  /**
   * The bare legacy file_path row: no book_files entry, no per-format legacy
   * column, so the format above is only the media-type proxy. The server
   * resolves format-scoped requests against this row by stat-ing the path's
   * shape, which can contradict the proxy (a book declared 'audiobook' whose
   * file_path is an epub), so this row's Download and Delete go format-less —
   * safe, because this row only exists when it is the book's ONLY file.
   */
  legacyUntyped?: boolean
}

// fileRows lists every file registered against the book, each labelled by its
// OWN book_files.format.
//
// This page used to render the file section through book.mediaType, which
// records acquisition intent, not inventory. A book declaring 'audiobook'
// while also holding an epub showed an Audiobook badge next to the epub's
// path, gave the audiobook row no surface at all, and — because a
// non-dual-format book sent no ?format= — offered a Delete button that
// removed BOTH formats while displaying one path.
//
// The fallback covers rows that predate the book_files migration (028) and
// were never re-imported. The legacy single file_path carries no format, so
// its shape has to be inferred; the server stats it (a directory is an
// audiobook bundle, see legacyPathForFormat in internal/api/files.go), which
// the browser cannot do, so the book's media type is the best proxy here.
// Those rows are not `tracked`: deregister resolves paths against book_files
// and 404s for anything absent.
export function fileRows(book: Book): FileRow[] {
  if (book.bookFiles && book.bookFiles.length > 0) {
    return book.bookFiles.map(f => ({
      format: f.format,
      path: f.path,
      sizeBytes: f.sizeBytes,
      tracked: true,
    }))
  }

  const rows: FileRow[] = []
  if (book.ebookFilePath) rows.push({ format: 'ebook', path: book.ebookFilePath, tracked: false })
  if (book.audiobookFilePath) rows.push({ format: 'audiobook', path: book.audiobookFilePath, tracked: false })
  if (rows.length === 0 && book.filePath) {
    rows.push({
      format: book.mediaType === 'audiobook' ? 'audiobook' : 'ebook',
      path: book.filePath,
      tracked: false,
      legacyUntyped: true,
    })
  }
  return rows
}

// groupRowsByFormat buckets the rows into the format groups the delete and
// download endpoints actually operate on. Both take ?format=, which covers
// EVERY row of that format (plus, for delete, the same-stem sibling sweep),
// so the group — not the row — is the honest unit for those two actions.
// Ebook first, matching the server's format-less resolution order.
//
// A format the book wants but holds no file for is included as an EMPTY group
// (only while some other file exists — a book with nothing on disk keeps the
// plain "no file" line). The old format switcher marked missing formats with
// "Not downloaded"; dropping the switcher without this lost the only per-format
// answer to "which one am I still waiting on".
export function groupRowsByFormat(
  rows: FileRow[],
  mediaType: MediaType,
): { format: 'ebook' | 'audiobook'; rows: FileRow[] }[] {
  const formats: ('ebook' | 'audiobook')[] = ['ebook', 'audiobook']
  const wanted = (f: string) => mediaType === f || mediaType === 'both'
  return formats
    .map(format => ({ format, rows: rows.filter(r => r.format === format) }))
    .filter(g => g.rows.length > 0 || (rows.length > 0 && wanted(g.format)))
}
