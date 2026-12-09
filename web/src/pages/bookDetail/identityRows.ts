import { Book } from '../../api/client'
import { metadataSourceLink, providerFromBookForeignId } from '../../util/metadataSource'

export interface IdentityRow {
  provider: string
  foreignId: string
  primary: boolean
  link: ReturnType<typeof metadataSourceLink>
}

// The provider identity of this book (#1707), primary row first.
//
// books.metadata_provider names the record the page is showing; the identity
// map from #1705 adds every other provider that has been resolved to the same
// book. metadata_provider can be empty on rows created before the column
// existed, so the prefix of the foreign id is the fallback, matching
// models.BookProviderFromForeignID.
export function bookIdentityRows(book: Book): IdentityRow[] {
  const primaryId = (book.foreignBookId || '').trim()
  const rows: IdentityRow[] = []
  const seen = new Set<string>()
  if (primaryId) {
    rows.push({
      provider: (book.metadataProvider || '').trim() || providerFromBookForeignId(primaryId),
      foreignId: primaryId,
      primary: true,
      link: metadataSourceLink(primaryId, 'book'),
    })
    seen.add(primaryId)
  }
  for (const identifier of book.identifiers ?? []) {
    const id = (identifier.foreignBookId || '').trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    rows.push({
      provider: (identifier.provider || '').trim() || providerFromBookForeignId(id),
      foreignId: id,
      primary: false,
      link: metadataSourceLink(id, 'book'),
    })
  }
  return rows
}
