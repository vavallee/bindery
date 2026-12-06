import { beforeEach, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { apiUrl, server } from '../test/msw'
import { booksApi } from './books'

interface Seen {
  method: string
  path: string
  query: string
  body: unknown
}

function record(responses: Record<string, () => Response> = {}): Seen[] {
  const seen: Seen[] = []
  server.use(
    http.all(apiUrl('*'), async ({ request }) => {
      const url = new URL(request.url)
      const path = url.pathname.replace('/api/v1', '')
      const text = request.method === 'GET' ? '' : await request.text()
      seen.push({ method: request.method, path, query: url.search, body: text ? JSON.parse(text) : undefined })
      const make = responses[`${request.method} ${path}`]
      return make ? make() : HttpResponse.json({})
    }),
  )
  return seen
}

describe('booksApi request shapes', () => {
  beforeEach(() => {
    window.history.pushState(null, '', '/')
  })

  it('encodes metadata search and lookup terms', async () => {
    const seen = record()
    await booksApi.searchAuthors('le guin')
    await booksApi.searchBooks('a/b')
    await booksApi.searchBooksWithOutcome('a/b')
    await booksApi.lookupISBN('978-0')
    await booksApi.lookupASIN('B00 X')
    await booksApi.lookupHardcover('howl-of-the-hearthworld')
    expect(seen.map(s => [s.path, Object.fromEntries(new URLSearchParams(s.query))])).toEqual([
      ['/search/author', { term: 'le guin' }],
      ['/search/book', { term: 'a/b' }],
      ['/search/book', { term: 'a/b', withOutcome: '1' }],
      ['/book/lookup', { isbn: '978-0' }],
      ['/book/lookup', { asin: 'B00 X' }],
      ['/book/lookup', { hardcover: 'howl-of-the-hearthworld' }],
    ])
  })

  it('posts addBook, addManualBook and reassignFile with their JSON bodies', async () => {
    const seen = record()
    await booksApi.addBook({ foreignBookId: 'OL1W', foreignAuthorId: 'OL1A', searchOnAdd: true, mediaType: 'audiobook' })
    await booksApi.addManualBook({ title: 'The Last Church', authorName: 'Graham McNeill', seriesTitle: 'The Horus Heresy', seriesPosition: '9.5' })
    await booksApi.reassignFile({ path: '/dl/x.epub', targetBookId: 3, format: 'ebook' })
    expect(seen.map(s => [s.method, s.path, s.body])).toEqual([
      ['POST', '/author/book', { foreignBookId: 'OL1W', foreignAuthorId: 'OL1A', searchOnAdd: true, mediaType: 'audiobook' }],
      ['POST', '/author/book/manual', { title: 'The Last Church', authorName: 'Graham McNeill', seriesTitle: 'The Horus Heresy', seriesPosition: '9.5' }],
      ['POST', '/queue/manual-import/reassign', { path: '/dl/x.epub', targetBookId: 3, format: 'ebook' }],
    ])
  })

  it('adds the format to the reassign preview only when one is given', async () => {
    const seen = record()
    await booksApi.reassignFilePreview({ path: '/dl/x.epub', targetBookId: 3 })
    await booksApi.reassignFilePreview({ path: '/dl/x.m4b', targetBookId: 4, format: 'audiobook' })
    expect(Object.fromEntries(new URLSearchParams(seen[0].query))).toEqual({ path: '/dl/x.epub', targetBookId: '3' })
    expect(Object.fromEntries(new URLSearchParams(seen[1].query))).toEqual({ path: '/dl/x.m4b', targetBookId: '4', format: 'audiobook' })
    expect(seen[0].path).toBe('/queue/manual-import/reassign/preview')
  })

  it('sends every listBooks filter and omits the query string when there are none', async () => {
    const seen = record({ 'GET /book': () => HttpResponse.json({ items: [], total: 0, limit: 0, offset: 0 }) })
    await booksApi.listBooks()
    await booksApi.listBooks({
      authorId: 2, status: 'wanted', monitored: false, includeExcluded: true, limit: 5, offset: 10,
      search: 'dune', mediaType: 'ebook', sort: 'title', releaseFrom: '2026-01-01', releaseBefore: '2026-02-01',
      language: 'ita',
    })
    expect(seen[0].query).toBe('')
    expect(Object.fromEntries(new URLSearchParams(seen[1].query))).toEqual({
      authorId: '2', status: 'wanted', monitored: 'false', includeExcluded: 'true', limit: '5', offset: '10',
      search: 'dune', mediaType: 'ebook', sort: 'title', releaseFrom: '2026-01-01', releaseBefore: '2026-02-01',
      language: 'ita',
    })
  })

  it('asks for the languages in the library', async () => {
    const seen = record({
      'GET /book/languages': () => HttpResponse.json([{ code: 'ita', count: 3 }, { code: '', count: 1 }]),
    })
    const res = await booksApi.bookLanguages()
    expect(seen[0].path).toBe('/book/languages')
    expect(res).toEqual([{ code: 'ita', count: 3 }, { code: '', count: 1 }])
  })

  it('collects every page of books for listAllBooks', async () => {
    let call = 0
    const seen = record({
      'GET /book': () => {
        call++
        return call === 1
          ? HttpResponse.json({ items: [{ id: 1 }], total: 2, limit: 500, offset: 0 })
          : HttpResponse.json({ items: [{ id: 2 }], total: 2, limit: 500, offset: 1 })
      },
    })
    const books = await booksApi.listAllBooks({ authorId: 9 })
    expect(books.map(b => b.id)).toEqual([1, 2])
    expect(seen.map(s => new URLSearchParams(s.query).get('offset'))).toEqual(['0', '1'])
    expect(new URLSearchParams(seen[1].query).get('authorId')).toBe('9')
  })

  it('asks for the file names behind one tracked path', async () => {
    const seen = record({
      'GET /book/4/files': () => HttpResponse.json({ files: [{ name: 'a.mp3', sizeBytes: 1 }], truncated: false }),
    })
    const res = await booksApi.getBookFileNames(4, '/lib/My Book')
    expect(res.files[0].name).toBe('a.mp3')
    expect(new URLSearchParams(seen[0].query).get('path')).toBe('/lib/My Book')
  })

  it('maps the single book actions onto the right verbs and bodies', async () => {
    const seen = record({
      'DELETE /book/4': () => new HttpResponse(null, { status: 204 }),
    })
    await booksApi.getBook(4)
    await booksApi.updateBook(4, { monitored: false })
    await booksApi.deleteBook(4)
    await booksApi.deleteBook(4, true)
    await booksApi.deleteBookFile(4, '?format=ebook')
    await booksApi.searchBook(4)
    await booksApi.getLastSearchDebug()
    await booksApi.enrichAudiobook(4)
    await booksApi.toggleExcluded(4)
    await booksApi.getBookSeriesExclusions(4)
    await booksApi.rebindBook(4, 'hardcover', 'hc:1')
    await booksApi.rebindBook(4, 'openlibrary', 'OL1W', true)
    expect(seen.map(s => [s.method, s.path + s.query, s.body])).toEqual([
      ['GET', '/book/4', undefined],
      ['PUT', '/book/4', { monitored: false }],
      ['DELETE', '/book/4', undefined],
      ['DELETE', '/book/4?deleteFiles=true', undefined],
      ['DELETE', '/book/4/file?format=ebook', undefined],
      ['POST', '/book/4/search', undefined],
      ['GET', '/search/last-debug', undefined],
      ['POST', '/book/4/enrich-audiobook', undefined],
      ['PUT', '/book/4/exclude', undefined],
      ['GET', '/book/4/series-exclusions', undefined],
      ['POST', '/book/4/rebind', { provider: 'hardcover', foreign_id: 'hc:1', force: false }],
      ['POST', '/book/4/rebind', { provider: 'openlibrary', foreign_id: 'OL1W', force: true }],
    ])
  })
})
