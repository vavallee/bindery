// Build a link to the upstream metadata source for an author or book, à la
// the *arr stacks' TMDB/IMDB links (#1296). The provider is implied by the
// foreign-ID prefix, matching the backend convention in
// internal/metadata/aggregator_providers.go and models.AuthorProviderFromForeignID.
//
// We only emit a link when the public URL can be constructed reliably from the
// stored ID. Calibre and Audiobookshelf IDs are local to those systems, so they
// return null rather than risk a dead link.

export type MetadataSourceLink = { url: string; label: string }

export function metadataSourceLink(
  foreignId: string | undefined | null,
  kind: 'author' | 'book',
): MetadataSourceLink | null {
  const id = (foreignId ?? '').trim()
  if (!id) return null
  const lowerID = id.toLowerCase()

  if (lowerID.startsWith('gb:')) {
    const vol = id.slice(3).trim()
    // Google Books has no canonical author page; only books map cleanly.
    if (kind !== 'book' || !vol) return null
    return { url: `https://books.google.com/books?id=${encodeURIComponent(vol)}`, label: 'Google Books' }
  }

  // Books and authors both route on the slug: hardcover.app/books/<slug> and
  // hardcover.app/authors/<slug>.
  if (lowerID.startsWith('hc:')) {
    const value = id.slice(3).trim()
    // Numeric values are ambiguous: Hardcover permits numeric slugs and also
    // uses numeric database ids as a fallback when a book has no slug.
    if (!/^[a-z0-9][a-z0-9-]*$/i.test(value) || /^\d+$/.test(value)) return null
    return { url: `https://hardcover.app/${kind}s/${encodeURIComponent(value)}`, label: 'Hardcover' }
  }

  if (kind === 'book' && lowerID.startsWith('dnb:')) {
    const controlNumber = id.slice(4).trim()
    if (!/^\d+$/.test(controlNumber)) return null
    return { url: `https://d-nb.info/${controlNumber}`, label: 'DNB' }
  }

  // Book IDs are NB record ids; author IDs are authority-file ids with no
  // public NB page.
  if (kind === 'book' && lowerID.startsWith('nb:')) {
    const record = lowerID.slice(3)
    if (!/^[0-9a-f]{32}$/.test(record)) return null
    return { url: `https://www.nb.no/items/${record}`, label: 'Nasjonalbiblioteket' }
  }

  // Book IDs are the record's ARK, whose public page is the BnF catalogue
  // record. Author IDs are authority record numbers; their ARK needs a
  // check character Bindery does not store, so authors get no link.
  if (kind === 'book' && lowerID.startsWith('bnf:')) {
    const ark = lowerID.slice(4)
    if (!/^cb[0-9]{8,9}[0-9bcdfghjkmnpqrstvwxz]$/.test(ark)) return null
    return { url: `https://catalogue.bnf.fr/ark:/12148/${ark}`, label: 'BnF' }
  }

  // Book IDs are the Alma record number, which the BNE catalogue's record
  // page takes. Author IDs encode a name heading, which has no page.
  if (kind === 'book' && lowerID.startsWith('bne:')) {
    const record = lowerID.slice(4)
    if (!/^\d{8,20}$/.test(record)) return null
    return { url: `https://catalogo.bne.es/discovery/fulldisplay?docid=alma${record}&vid=34BNE_INST:CATALOGO`, label: 'BNE' }
  }

  // No reliable public URL for these providers.
  if (lowerID.startsWith('dnb:') || lowerID.startsWith('nb:') || lowerID.startsWith('bnf:') || lowerID.startsWith('bne:') || lowerID.startsWith('abs:') || lowerID.startsWith('calibre:')) {
    return null
  }

  // Default: OpenLibrary, whose foreign IDs are bare OL keys. Author keys end
  // in A, work keys in W, edition keys in M.
  if (kind === 'author') {
    if (!/^OL\w+A$/i.test(id)) return null
    return { url: `https://openlibrary.org/authors/${id}`, label: 'OpenLibrary' }
  }
  if (/^OL\w+W$/i.test(id)) return { url: `https://openlibrary.org/works/${id}`, label: 'OpenLibrary' }
  if (/^OL\w+M$/i.test(id)) return { url: `https://openlibrary.org/books/${id}`, label: 'OpenLibrary' }
  return null
}

// Human-readable name for a metadata provider key as stored in
// books.metadata_provider / book_identifiers.provider (#1707), and as the book
// search names providers it skipped or lost (#4212). Unknown keys are
// returned as-is so a provider added on the backend still shows something
// truthful instead of being hidden. Every provider cmd/bindery registers must
// have an entry: TestEveryRegisteredProviderHasADisplayName checks this file.
const PROVIDER_NAMES: Record<string, string> = {
  openlibrary: 'OpenLibrary',
  hardcover: 'Hardcover',
  googlebooks: 'Google Books',
  dnb: 'DNB',
  nb: 'Nasjonalbiblioteket',
  bnf: 'BnF',
  bne: 'BNE',
  ranobedb: 'RanobeDB',
  calibre: 'Calibre',
  audiobookshelf: 'Audiobookshelf',
}

export function providerDisplayName(provider: string | undefined | null): string {
  const key = (provider ?? '').trim().toLowerCase()
  if (!key) return ''
  return PROVIDER_NAMES[key] ?? provider!.trim()
}

// Which provider a book foreign ID belongs to, mirroring
// models.BookProviderFromForeignID so the page can name the source even for
// rows whose metadata_provider column was never written. An unprefixed ID is
// OpenLibrary, matching the long-standing books.foreign_id convention.
export function providerFromBookForeignId(foreignId: string | undefined | null): string {
  const id = (foreignId ?? '').trim().toLowerCase()
  if (id.startsWith('gb:')) return 'googlebooks'
  if (id.startsWith('hc:')) return 'hardcover'
  if (id.startsWith('dnb:')) return 'dnb'
  if (id.startsWith('nb:')) return 'nb'
  if (id.startsWith('bnf:')) return 'bnf'
  if (id.startsWith('bne:')) return 'bne'
  if (id.startsWith('calibre:')) return 'calibre'
  if (id.startsWith('abs:')) return 'audiobookshelf'
  if (id.startsWith('manual:')) return 'manual'
  return 'openlibrary'
}

// When a record's provider data was retrieved, for the providers whose
// licence asks for the date next to the credit: BnF's Licence Ouverte /
// Open Licence 2.0 asks for the source and the date of the data (#3144), and
// BNE asks for the same credit with its CC0 records (#4479).
// Bindery keeps no fetch time per field, so this is the row's own: when its
// metadata was last fetched (a rebind, or an author's metadata refresh),
// else when it was added. Returns a calendar date (YYYY-MM-DD) or null.
export function metadataRetrievedDate(
  record: { lastMetadataRefreshAt?: string | null; createdAt?: string | null } | undefined | null,
): string | null {
  for (const value of [record?.lastMetadataRefreshAt, record?.createdAt]) {
    if (!value) continue
    const when = new Date(value)
    // The zero time a Go time.Time marshals to is not a date.
    if (!Number.isNaN(when.getTime()) && when.getUTCFullYear() > 1) return when.toISOString().slice(0, 10)
  }
  return null
}

// Public page for a Hardcover series (#1708).
//
// hardcover.app routes series on their slug, not on the numeric id Bindery
// stores as hardcoverProviderId, so there is nothing to build a link from until
// the slug is known. Returns null in that case and the caller renders plain
// text, which is the same "no reliable public URL, no link" rule
// metadataSourceLink follows.
export function hardcoverSeriesUrl(slug: string | undefined | null): string | null {
  const value = (slug ?? '').trim()
  if (!value) return null
  return `https://hardcover.app/series/${encodeURIComponent(value)}`
}
