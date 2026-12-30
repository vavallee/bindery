// A Torznab indexer with a fixed catalogue, for the with-clients scenario.
//
// It answers t=caps, t=search and t=book. For a book in CATALOGUE it returns
// three releases whatever the query shape was, so the specs can check how the
// app ranks and labels them:
//
//   correct       "Author - Title (Year) [EPUB]"
//   wrong author  the same title by someone else
//   narrator      the narrator credited where the author belongs
//
// Every release link is a magnet, so grabbing one never fetches anything.
// Requests are recorded in `requests` for specs that assert what was asked.
import http from 'node:http'
import { createHash } from 'node:crypto'
import type { AddressInfo } from 'node:net'

export interface CatalogueBook {
  title: string
  author: string
  year: number
}

// The books the with-clients library can search for. Add a row here, and to
// tests/ux/seed/main.go if the book must also exist in the library.
export const CATALOGUE: CatalogueBook[] = [
  { title: 'The Stone Sky', author: 'N. K. Jemisin', year: 2017 },
  { title: 'Wind and Truth', author: 'Brandon Sanderson', year: 2024 },
  { title: 'Going Postal', author: 'Terry Pratchett', year: 2004 },
  { title: 'Record of a Spaceborn Few', author: 'Becky Chambers', year: 2018 },
  { title: 'Emma', author: 'Jane Austen', year: 1815 },
  { title: 'Kafka on the Shore', author: 'Haruki Murakami', year: 2002 },
]

export const WRONG_AUTHOR = 'Marcus Imposter'
export const NARRATOR = 'Gifted Reader'

export interface Release {
  guid: string
  title: string
  size: number
  magnet: string
  kind: 'correct' | 'wrong-author' | 'narrator'
}

const words = (s: string) => s.toLowerCase().normalize('NFKD').replace(/[^\p{L}\p{N}]+/gu, ' ').trim().split(' ').filter(Boolean)

export function releasesFor(book: CatalogueBook): Release[] {
  const make = (kind: Release['kind'], title: string, size: number): Release => {
    const hash = createHash('sha1').update(title).digest('hex')
    return { guid: `ux-${hash.slice(0, 12)}`, title, size, kind, magnet: `magnet:?xt=urn:btih:${hash}&dn=${encodeURIComponent(title)}` }
  }
  return [
    make('correct', `${book.author} - ${book.title} (${book.year}) [EPUB]`, 2_400_000),
    make('wrong-author', `${WRONG_AUTHOR} - ${book.title} (${book.year}) [EPUB]`, 1_900_000),
    make('narrator', `${NARRATOR} - ${book.title} (${book.year}) [EPUB]`, 2_100_000),
  ]
}

const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/"/g, '&quot;')

const CAPS = `<?xml version="1.0" encoding="UTF-8"?>
<caps><server title="Mock Torznab"/><searching><search available="yes" supportedParams="q"/><book-search available="yes" supportedParams="q,title,author"/></searching>
<categories><category id="7000" name="Books"><subcat id="7020" name="Books/EBook"/></category><category id="3000" name="Audio"><subcat id="3030" name="Audio/Audiobook"/></category></categories></caps>`

function feed(releases: Release[], now: Date): string {
  const items = releases.map(r => `<item><title>${esc(r.title)}</title><guid isPermaLink="false">${r.guid}</guid>
<link>${esc(r.magnet)}</link><pubDate>${new Date(now.getTime() - 3600_000).toUTCString()}</pubDate><category>Books/EBook</category>
<enclosure url="${esc(r.magnet)}" length="${r.size}" type="application/x-bittorrent"/>
<torznab:attr name="category" value="7020"/><torznab:attr name="seeders" value="25"/><torznab:attr name="peers" value="30"/>
<torznab:attr name="size" value="${r.size}"/><torznab:attr name="downloadvolumefactor" value="1"/></item>`).join('\n')
  return `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Mock Torznab</title>
<response offset="0" total="${releases.length}"/>
${items}
</channel></rss>`
}

export interface Torznab {
  url: string
  /** Every request path and query the app sent, in order. */
  requests: string[]
  close(): Promise<void>
}

export async function startTorznab(): Promise<Torznab> {
  const requests: string[] = []
  const server = http.createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://mock')
    requests.push(url.pathname + url.search)
    res.setHeader('Content-Type', 'application/xml')
    const t = url.searchParams.get('t')
    if (t === 'caps') return void res.end(CAPS)
    const text = [url.searchParams.get('q'), url.searchParams.get('title'), url.searchParams.get('author')].filter(Boolean).join(' ')
    const asked = new Set(words(text))
    const hits = CATALOGUE.filter(b => words(b.title).every(w => asked.has(w)))
    res.end(feed(hits.flatMap(releasesFor), new Date()))
  })
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve))
  const { port } = server.address() as AddressInfo
  return {
    url: `http://127.0.0.1:${port}`,
    requests,
    close: () => new Promise<void>(resolve => { server.closeAllConnections(); server.close(() => resolve()) }),
  }
}
