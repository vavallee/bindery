import { useEffect } from 'react'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { useTimeZone } from '../test/useTimeZone'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import BookDetailPage, { FilteredResultsSection, SearchResultsSection } from './BookDetailPage'
import { api, ApiError } from '../api/client'
import type { Author, Book, BookFile, Download, HistoryEvent, Indexer, SearchResult } from '../api/client'
import en from '../i18n/locales/en.json'

// Resolve a dotted i18n key against the real English locale, applying the
// {{var}} interpolation and the second-arg default-value fallback so tests
// assert against the real strings the page renders.
function resolveKey(key: string): string | undefined {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  let node: any = en
  for (const part of key.split('.')) {
    if (node && typeof node === 'object' && part in node) node = node[part]
    else return undefined
  }
  return typeof node === 'string' ? node : undefined
}

// A stable t() — a fresh reference each render would re-trigger effects with
// `t` in their dependency array (mirrors react-i18next, whose t is stable).
function translate(key: string, arg?: unknown): string {
  // English plural keys (key_one, key_other), picked by a numeric count.
  const count = arg && typeof arg === 'object' ? (arg as { count?: unknown }).count : undefined
  const resolved = resolveKey(key)
    ?? (typeof count === 'number' ? resolveKey(`${key}_${count === 1 ? 'one' : 'other'}`) : undefined)
  const fallback = typeof arg === 'string' ? arg : key
  let str = resolved ?? fallback
  if (arg && typeof arg === 'object') {
    for (const [k, v] of Object.entries(arg as Record<string, unknown>)) {
      str = str.replace(new RegExp(`{{\\s*${k}\\s*}}`, 'g'), String(v))
    }
  }
  return str
}

const translation = { t: translate }

vi.mock('react-i18next', () => ({
  useTranslation: () => translation,
}))

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      getBook: vi.fn(),
      getAuthor: vi.fn(),
      listHistory: vi.fn(),
      searchBook: vi.fn(),
      searchBookAutomatic: vi.fn(),
      getSearchRun: vi.fn(),
      listIndexers: vi.fn(),
      grab: vi.fn(),
      updateBook: vi.fn(),
      uploadBookCover: vi.fn(),
      deleteBook: vi.fn(),
      deleteBookFile: vi.fn(),
      getBookFileNames: vi.fn(),
      toggleExcluded: vi.fn(),
      enrichAudiobook: vi.fn(),
      listAuthorSeries: vi.fn(),
      getBookSeriesExclusions: vi.fn(),
      linkBookToSeries: vi.fn(),
      bookCalibreState: vi.fn().mockResolvedValue({ state: 'off' }),
      setPrimarySeriesForBook: vi.fn(),
      removeBookFromSeries: vi.fn(),
      listAllBooks: vi.fn(),
      mergeBook: vi.fn(),
    },
  }
})

// Series changes are admin only (#468); a test switches to another user.
const authState = { isAdmin: true }
vi.mock('../auth/AuthContext', async importOriginal => ({
  ...await importOriginal<typeof import('../auth/AuthContext')>(),
  useIsAdmin: () => authState.isAdmin,
}))
const asAnotherUser = () => {
  authState.isAdmin = false
  onTestFinished(() => { authState.isAdmin = true })
}

vi.mock('../components/MediaBadge', () => ({
  default: ({ type }: { type?: string }) => <span data-testid={`badge-${type}`}>{type}</span>,
}))

function makeResult({ guid, title, ...rest }: Partial<SearchResult> & { guid: string }): SearchResult {
  return {
    guid,
    indexerId: 3,
    indexerName: 'TestIndexer',
    title: title ?? guid,
    size: 1048576,
    nzbUrl: 'http://example.com/nzb',
    grabs: 0,
    pubDate: '2024-01-01',
    protocol: 'usenet',
    ...rest,
  }
}

const author: Author = {
  id: 7,
  foreignAuthorId: 'author-7',
  authorName: 'Brandon Sanderson',
  sortName: 'Sanderson, Brandon',
  description: '',
  imageUrl: '',
  disambiguation: '',
  ratingsCount: 0,
  averageRating: 0,
  monitored: true,
}

function makeBook(overrides: Partial<Book> = {}): Book {
  return {
    id: 42,
    foreignBookId: 'book-42',
    authorId: author.id,
    title: 'The Final Empire',
    description: 'A skaa thief joins a rebellion.',
    imageUrl: '',
    releaseDate: '2006-07-17T00:00:00Z',
    genres: [],
    monitored: true,
    status: 'wanted',
    filePath: '',
    mediaType: 'ebook',
    ebookFilePath: '',
    audiobookFilePath: '',
    excluded: false,
    language: 'en',
    author,
    ...overrides,
  }
}

function makeFile(overrides: Partial<BookFile> & { id: number }): BookFile {
  return {
    bookId: 42,
    format: 'ebook',
    path: '/library/book.epub',
    sizeBytes: 0,
    createdAt: '2026-05-01T12:00:00Z',
    ...overrides,
  }
}

function makeHistory(overrides: Partial<HistoryEvent> = {}): HistoryEvent {
  return {
    id: 99,
    bookId: 42,
    eventType: 'grabbed',
    sourceTitle: 'The Final Empire release',
    data: '{}',
    createdAt: '2026-05-01T12:00:00Z',
    ...overrides,
  }
}

function makeIndexer(overrides: Partial<Indexer> = {}): Indexer {
  return {
    id: 1,
    name: 'Indexer One',
    type: 'newznab',
    url: 'https://indexer.example.com',
    apiKey: 'test-key',
    categories: [7020],
    priority: 0,
    enabled: true,
    ...overrides,
  }
}

function makeDownload(overrides: Partial<Download> = {}): Download {
  return {
    id: 5,
    guid: 'download-guid',
    title: 'Downloaded release',
    status: 'queued',
    size: 1048576,
    protocol: 'usenet',
    errorMessage: '',
    addedAt: '2026-05-01T12:00:00Z',
    ...overrides,
  }
}

type NavEntry = string | { pathname: string; state?: unknown }

function LocationProbe({ onLocation }: { onLocation?: (location: string) => void }) {
  const location = useLocation()
  useEffect(() => {
    onLocation?.(`${location.pathname}${location.search}${location.hash}`)
  }, [location, onLocation])
  return null
}

// Unlike LocationProbe above, this also exposes router `state` — needed to
// verify the exact {ids, index, hopDepth} payload a Previous/Next hop
// carries, not just where it lands.
function StateProbe({ onState }: { onState?: (state: unknown) => void }) {
  const location = useLocation()
  useEffect(() => {
    onState?.(location.state)
  }, [location, onState])
  return null
}

function renderBookDetailPage(
  initialPath: NavEntry | NavEntry[] = '/book/42',
  onLocation?: (location: string) => void,
  onState?: (state: unknown) => void,
) {
  // A multi-entry array simulates real browser history (e.g. arriving from
  // the Books list) so Back's navigate(-1) has somewhere to land.
  const initialEntries = Array.isArray(initialPath) ? initialPath : [initialPath]

  return render(
    <MemoryRouter initialEntries={initialEntries} initialIndex={initialEntries.length - 1}>
      <LocationProbe onLocation={onLocation} />
      <StateProbe onState={onState} />
      <Routes>
        <Route path="/book/:id" element={<BookDetailPage />} />
        <Route path="/settings" element={<div>Settings Page</div>} />
        <Route path="/author/:id" element={<div>Author Page</div>} />
        <Route path="/books" element={<div>Books Page</div>} />
      </Routes>
    </MemoryRouter>,
  )
}

const noop = () => {}

beforeEach(() => {
  vi.clearAllMocks()
  document.title = 'Bindery'
  vi.mocked(api.getBook).mockResolvedValue(makeBook())
  vi.mocked(api.getAuthor).mockResolvedValue({ ...author, monitored: true })
  vi.mocked(api.listHistory).mockResolvedValue({ items: [], total: 0, limit: 100, offset: 0 })
  vi.mocked(api.searchBook).mockResolvedValue({ results: [], debug: null })
  vi.mocked(api.searchBookAutomatic).mockResolvedValue({ results: { '42': { ok: true } } })
  vi.mocked(api.listIndexers).mockResolvedValue([])
  vi.mocked(api.grab).mockResolvedValue(makeDownload())
  vi.mocked(api.updateBook).mockImplementation(async (_id, patch) => makeBook(patch))
  vi.mocked(api.deleteBook).mockResolvedValue(undefined)
  vi.mocked(api.deleteBookFile).mockImplementation(async () => makeBook())
  vi.mocked(api.getBookFileNames).mockResolvedValue({ files: [], truncated: false })
  vi.mocked(api.toggleExcluded).mockImplementation(async () => makeBook({ excluded: true }))
  vi.mocked(api.enrichAudiobook).mockImplementation(async () => makeBook())
  vi.mocked(api.listAuthorSeries).mockResolvedValue([])
  vi.mocked(api.getBookSeriesExclusions).mockResolvedValue([])
  // jsdom has no clipboard by default.
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText: vi.fn().mockResolvedValue(undefined) },
    configurable: true,
  })
  Object.defineProperty(window, 'isSecureContext', {
    value: true,
    configurable: true,
  })
  Object.defineProperty(document, 'execCommand', {
    value: vi.fn().mockReturnValue(false),
    configurable: true,
  })
})

describe('SearchResultsSection — dual-format book', () => {
  it('renders separate Ebooks and Audiobooks sections', () => {
    const results = [
      makeResult({ guid: 'eb1', title: 'Book epub', mediaType: 'ebook' }),
      makeResult({ guid: 'au1', title: 'Book mp3', mediaType: 'audiobook' }),
    ]
    render(
      <SearchResultsSection results={results} bookMediaType="both" grabbing={null} onGrab={noop} />,
    )
    expect(screen.getByText(/^Ebooks/)).toBeInTheDocument()
    expect(screen.getByText(/^Audiobooks/)).toBeInTheDocument()
    expect(screen.getByText('Book epub')).toBeInTheDocument()
    expect(screen.getByText('Book mp3')).toBeInTheDocument()
  })

  it('renders ebook badges for ebook results', () => {
    const results = [makeResult({ guid: 'eb1', title: 'Ebook title', mediaType: 'ebook' })]
    render(
      <SearchResultsSection results={results} bookMediaType="both" grabbing={null} onGrab={noop} />,
    )
    expect(screen.getByTestId('badge-ebook')).toBeInTheDocument()
  })

  it('renders audiobook badges for audiobook results', () => {
    const results = [makeResult({ guid: 'au1', title: 'Audio title', mediaType: 'audiobook' })]
    render(
      <SearchResultsSection results={results} bookMediaType="both" grabbing={null} onGrab={noop} />,
    )
    expect(screen.getByTestId('badge-audiobook')).toBeInTheDocument()
  })

  it('caps each section at 20 results', () => {
    const ebooks = Array.from({ length: 25 }, (_, i) =>
      makeResult({ guid: `eb${i}`, title: `Ebook ${i}`, mediaType: 'ebook' }),
    )
    const audiobooks = Array.from({ length: 25 }, (_, i) =>
      makeResult({ guid: `au${i}`, title: `Audio ${i}`, mediaType: 'audiobook' }),
    )
    const { container } = render(
      <SearchResultsSection results={[...ebooks, ...audiobooks]} bookMediaType="both" grabbing={null} onGrab={noop} />,
    )
    const grabBtns = Array.from(container.querySelectorAll('button')).filter(b => b.textContent === en.search.grab)
    expect(grabBtns.length).toBe(40) // 20 per section
  })

  it('omits a section when it has no results', () => {
    const results = [makeResult({ guid: 'eb1', title: 'Only ebook', mediaType: 'ebook' })]
    render(
      <SearchResultsSection results={results} bookMediaType="both" grabbing={null} onGrab={noop} />,
    )
    expect(screen.queryByText(/^Audiobooks/)).toBeNull()
  })
})

describe('SearchResultsSection — single-format book', () => {
  it('renders a flat list without section labels', () => {
    const results = [
      makeResult({ guid: 'r1', title: 'Result 1' }),
      makeResult({ guid: 'r2', title: 'Result 2' }),
    ]
    render(
      <SearchResultsSection results={results} bookMediaType="ebook" grabbing={null} onGrab={noop} />,
    )
    expect(screen.getByText(/^Results/)).toBeInTheDocument()
    expect(screen.queryByText(/^Ebooks/)).toBeNull()
    expect(screen.queryByText(/^Audiobooks/)).toBeNull()
  })

  it('caps flat list at 20 results', () => {
    const results = Array.from({ length: 25 }, (_, i) =>
      makeResult({ guid: `r${i}`, title: `Result ${i}` }),
    )
    const { container } = render(
      <SearchResultsSection results={results} bookMediaType="ebook" grabbing={null} onGrab={noop} />,
    )
    expect(Array.from(container.querySelectorAll('button')).filter(b => b.textContent === en.search.grab).length).toBe(20)
  })

  it('renders an indexer detail link when infoUrl is present', () => {
    const results = [
      makeResult({ guid: 'r1', title: 'Linked', infoUrl: 'https://indexer.example/details/1' }),
    ]
    render(
      <SearchResultsSection results={results} bookMediaType="ebook" grabbing={null} onGrab={noop} />,
    )
    const link = screen.getByRole('link', { name: /indexer/ })
    expect(link).toHaveAttribute('href', 'https://indexer.example/details/1')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
  })

  it('renders no detail link when infoUrl is absent', () => {
    const results = [makeResult({ guid: 'r1', title: 'Unlinked' })]
    render(
      <SearchResultsSection results={results} bookMediaType="ebook" grabbing={null} onGrab={noop} />,
    )
    expect(screen.queryByRole('link', { name: /indexer/ })).toBeNull()
  })
})

describe('BookDetailPage — header & metadata', () => {
  it('loads book details and history', async () => {
    vi.mocked(api.listHistory).mockResolvedValue({ items: [makeHistory()], total: 1, limit: 100, offset: 0 })

    renderBookDetailPage()

    expect(await screen.findByRole('heading', { name: 'The Final Empire' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Brandon Sanderson' })).toBeInTheDocument()
    expect(screen.getByText('A skaa thief joins a rebellion.')).toBeInTheDocument()
    expect(api.getBook).toHaveBeenCalledWith(42)
    expect(api.listHistory).toHaveBeenCalledWith({ bookId: 42 })
  })

  it('maps the ISO-639 language code to a full word', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ language: 'eng' }))
    renderBookDetailPage()
    expect(await screen.findByText('English')).toBeInTheDocument()
  })

  it('labels the published date', async () => {
    renderBookDetailPage()
    expect(await screen.findByText(/^Published /)).toBeInTheDocument()
  })

  it('shows only the year when the release date is a year only Jan 1', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ releaseDate: '1962-01-01T00:00:00Z' }))
    renderBookDetailPage()
    expect(await screen.findByText('Published 1962')).toBeInTheDocument()
  })

  it('shows the full date when the release date is a real day', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ releaseDate: '1962-03-15T00:00:00Z' }))
    renderBookDetailPage()
    expect(await screen.findByText(/^Published .*Mar.*15.*1962/)).toBeInTheDocument()
  })

  it('links the author byline to the author page', async () => {
    renderBookDetailPage()
    const link = await screen.findByRole('link', { name: 'Brandon Sanderson' })
    expect(link).toHaveAttribute('href', '/author/7')
  })

  // #4813: a name with no spaces used to run past the screen edge. jsdom has no
  // layout, so this checks the class that lets the browser break the token.
  it('lets a long author name with no spaces wrap', async () => {
    renderBookDetailPage()
    const link = await screen.findByRole('link', { name: 'Brandon Sanderson' })
    expect(link.className).toContain('[overflow-wrap:anywhere]')
  })
})

describe('BookDetailPage Open in BookOrbit', () => {
  it('links to the book in BookOrbit in a new tab', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ bookOrbitUrl: 'https://books.example.com/bookorbit/book/61' }))
    renderBookDetailPage()
    const link = await screen.findByRole('link', { name: /Open this book in BookOrbit/ })
    expect(link).toHaveAttribute('href', 'https://books.example.com/bookorbit/book/61')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link.getAttribute('rel')).toContain('noopener')
    expect(link.getAttribute('rel')).toContain('noreferrer')
    expect(link).toHaveTextContent('Open in BookOrbit')
  })

  it('renders nothing when the book has no BookOrbit link', async () => {
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.queryByText(/Open in BookOrbit/)).not.toBeInTheDocument()
  })

  it('renders nothing for a non admin even if a link slipped into the payload', async () => {
    asAnotherUser()
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ bookOrbitUrl: 'https://books.example.com/book/61' }))
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.queryByText(/Open in BookOrbit/)).not.toBeInTheDocument()
  })
})

// Every delete lives in the File section's More menu. Opens it and picks one.
async function sectionDelete(name: string | RegExp) {
  const actions = within(await screen.findByTestId('file-section-actions'))
  fireEvent.click(actions.getByRole('button', { name: /More/ }))
  fireEvent.click(await screen.findByRole('menuitem', { name }))
}

describe('BookDetailPage — file section actions', () => {
  // A tracked row names itself with ?path=, which is the only form that can
  // pick one file out of several of the same format (#2408).
  it('links a tracked row to its own path', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ bookFiles: [makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' })] }),
    )
    renderBookDetailPage()
    const download = await screen.findByRole('link', { name: 'Download book.epub' })
    expect(download).toHaveAttribute('href', '/api/v1/book/42/file?path=%2Flibrary%2Fbook.epub')
  })

  // The bug as reported: three ebooks on one book, Download always served the
  // first. Every row must reach its own file.
  it('gives every file of one format its own download link', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/retail.epub' }),
          makeFile({ id: 2, format: 'ebook', path: '/library/proper.epub' }),
          makeFile({ id: 3, format: 'ebook', path: '/library/v2.epub' }),
        ],
      }),
    )
    renderBookDetailPage()
    await screen.findByTestId('file-group-ebook')
    const hrefs = ['retail.epub', 'proper.epub', 'v2.epub'].map(
      name => screen.getByRole('link', { name: `Download ${name}` }).getAttribute('href'),
    )
    expect(hrefs).toEqual([
      '/api/v1/book/42/file?path=%2Flibrary%2Fretail.epub',
      '/api/v1/book/42/file?path=%2Flibrary%2Fproper.epub',
      '/api/v1/book/42/file?path=%2Flibrary%2Fv2.epub',
    ])
    // Three distinct targets, not one link repeated three times.
    expect(new Set(hrefs).size).toBe(3)
  })

  // A row read off the legacy per-format columns has no book_files entry, so
  // ?path= would 404. ?format= is exact there because that fallback yields at
  // most one row per format.
  it('falls back to ?format= for an untracked per-format row', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ bookFiles: [], ebookFilePath: '/library/legacy.epub' }),
    )
    renderBookDetailPage()
    const download = await screen.findByRole('link', { name: 'Download legacy.epub' })
    expect(download).toHaveAttribute('href', '/api/v1/book/42/file?format=ebook')
  })

  // The bare legacy file_path row's format is only the media-type proxy; the
  // server resolves ?format= against the path's on-disk shape, and the two
  // can disagree (a book declared audiobook whose file_path is an epub would
  // 404 on download and 400 on delete). Format-less is exact here because the
  // row only exists when it is the book's only file.
  it('goes format-less for the bare legacy file_path row', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ mediaType: 'audiobook', filePath: '/library/legacy-thing' }),
    )
    renderBookDetailPage()
    const download = await screen.findByRole('link', { name: 'Download legacy-thing' })
    expect(download).toHaveAttribute('href', '/api/v1/book/42/file')

    await sectionDelete('Delete all files')
    fireEvent.click(await screen.findByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Delete from disk' }))
    await waitFor(() => expect(api.deleteBookFile).toHaveBeenCalledWith(42, ''))
  })

  it('shows the format badge for a single-format book', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ mediaType: 'ebook' }))
    renderBookDetailPage()
    expect(await screen.findByTestId('badge-ebook')).toBeInTheDocument()
  })

  it('opens the re-bind modal', async () => {
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Re-bind' }))
    expect(await screen.findByText('Re-bind metadata')).toBeInTheDocument()
  })

  // Exclude and Rename files moved behind the File card's More menu so the row
  // doesn't present six equally-weighted actions.
  it('toggles exclude via api.toggleExcluded, from the More menu', async () => {
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /More/ }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Exclude' }))
    await waitFor(() => expect(api.toggleExcluded).toHaveBeenCalledWith(42))
  })

  it('keeps Download on the row, deletes in the section menu, Fix match on the row, Re-bind under Metadata source', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ filePath: '/library/book.epub' }))
    renderBookDetailPage()
    const group = within(await screen.findByTestId('file-group-ebook'))
    // Download moved to the row (#2408): a group of several files has no one
    // file to hand back, so the group header cannot honestly offer it.
    expect(group.getByRole('link', { name: 'Download book.epub' })).toBeInTheDocument()
    // No always-visible red delete: one screen had four ways to delete one
    // file. Every delete is in the File section's More menu.
    expect(group.queryByRole('button', { name: /Delete file/ })).toBeNull()
    expect(within(screen.getByTestId('file-section-actions')).queryByRole('button', { name: 'Re-bind' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Re-bind' })).toBeInTheDocument()
    // Fix match is a per-file action, so it is on the file's row only.
    expect(screen.queryByRole('button', { name: 'Fix match' })).toBeNull()
    fireEvent.click(group.getByRole('button', { name: 'More actions for book.epub' }))
    expect(await screen.findByRole('menuitem', { name: 'Fix match' })).toBeEnabled()
    // With one file, deleting it is Delete all files, not a second row item.
    expect(screen.queryByRole('menuitem', { name: 'Delete this file' })).toBeNull()
    fireEvent.keyDown(document, { key: 'Escape' })
    // …and the overflow ones off the row, until a menu is opened.
    expect(screen.queryByRole('button', { name: 'Exclude' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Rename files' })).toBeNull()
  })

  it('moves Fix match into the row menus once there are several files', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' }),
          makeFile({ id: 2, format: 'ebook', path: '/library/book.mobi' }),
        ],
      }),
    )
    renderBookDetailPage()
    await screen.findByTestId('file-group-ebook')
    expect(screen.queryByRole('button', { name: 'Fix match' })).toBeNull()
    // Each row menu is distinctly named, not N anonymous "More" buttons.
    fireEvent.click(screen.getByRole('button', { name: 'More actions for book.mobi' }))
    expect(await screen.findByRole('menuitem', { name: 'Fix match' })).toBeEnabled()
  })

  it('opens the rename-files modal from the section More menu', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ ebookFilePath: '/library/book.epub' }))
    renderBookDetailPage()
    const actions = within(await screen.findByTestId('file-section-actions'))
    fireEvent.click(actions.getByRole('button', { name: /More/ }))
    expect(await screen.findByRole('menuitem', { name: 'Rename files' })).toBeEnabled()
  })

  it('scopes a format delete to that format after confirmation', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'both',
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' }),
          makeFile({ id: 2, format: 'audiobook', path: '/library/book-audio' }),
        ],
      }),
    )
    renderBookDetailPage()
    await sectionDelete('Delete Ebook files')
    // ConfirmDialog gates the confirm button behind the acknowledgement.
    fireEvent.click(await screen.findByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Delete from disk' }))
    await waitFor(() => expect(api.deleteBookFile).toHaveBeenCalledWith(42, '?format=ebook'))
  })

  // The dialog must name every path the request will remove: the old
  // window.confirm printed one path derived from the book's media type while
  // a format-less DELETE removed every file on the book.
  it('lists every path the pending delete will remove', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' }),
          makeFile({ id: 2, format: 'ebook', path: '/library/book.mobi' }),
        ],
      }),
    )
    renderBookDetailPage()
    await sectionDelete('Delete all files')

    const dialog = await screen.findByText(/Permanently delete 2 file/)
    expect(dialog).toBeInTheDocument()
    const body = dialog.parentElement as HTMLElement
    expect(within(body).getByText('/library/book.epub')).toBeInTheDocument()
    expect(within(body).getByText('/library/book.mobi')).toBeInTheDocument()
  })

  it('sends a format-less delete only from the explicit delete-all action', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'both',
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' }),
          makeFile({ id: 2, format: 'audiobook', path: '/library/book-audio' }),
        ],
      }),
    )
    renderBookDetailPage()
    const actions = within(await screen.findByTestId('file-section-actions'))
    fireEvent.click(actions.getByRole('button', { name: /More/ }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete all files' }))
    fireEvent.click(await screen.findByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Delete from disk' }))
    await waitFor(() => expect(api.deleteBookFile).toHaveBeenCalledWith(42, ''))
  })

  it('deregisters a single row by path without touching disk', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        bookFiles: [makeFile({ id: 1, format: 'ebook', path: '/library/stale copy.epub' })],
      }),
    )
    renderBookDetailPage()
    const group = within(await screen.findByTestId('file-group-ebook'))
    fireEvent.click(group.getByRole('button', { name: /More/ }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Forget this file' }))
    fireEvent.click(await screen.findByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Forget file' }))
    await waitFor(() =>
      expect(api.deleteBookFile).toHaveBeenCalledWith(42, '?path=%2Flibrary%2Fstale%20copy.epub'),
    )
  })

  it('deletes one tracked row by path without deleting siblings', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/keep.epub' }),
          makeFile({ id: 2, format: 'ebook', path: '/library/delete.epub' }),
        ],
      }),
    )
    renderBookDetailPage()
    const group = within(await screen.findByTestId('file-group-ebook'))
    fireEvent.click(group.getByRole('button', { name: 'More actions for delete.epub' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete this file' }))
    expect(await screen.findByText('Delete this file')).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Delete from disk' }))
    await waitFor(() =>
      expect(api.deleteBookFile).toHaveBeenCalledWith(42, '?path=%2Flibrary%2Fdelete.epub&delete=true'),
    )
  })

  // Legacy rows predate migration 028 and have no book_files entry, so
  // deregister would 404 against a path the server cannot resolve.
  it('disables deregister for untracked legacy rows', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ filePath: '/library/legacy.epub' }))
    renderBookDetailPage()
    const group = within(await screen.findByTestId('file-group-ebook'))
    fireEvent.click(group.getByRole('button', { name: /More/ }))
    expect(await screen.findByRole('menuitem', { name: 'Forget this file' })).toBeDisabled()
  })

  it('copies the file path to the clipboard', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ filePath: '/library/book.epub' }))
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Copy file path/ }))
    await waitFor(() =>
      expect(navigator.clipboard.writeText).toHaveBeenCalledWith('/library/book.epub'),
    )
  })
})

describe('BookDetailPage — search', () => {
  it('searches indexers and renders results', async () => {
    vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [makeResult({ guid: 'r1', title: 'A Result' })],
      debug: null,
    })

    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))
    await waitFor(() => expect(api.searchBook).toHaveBeenCalledWith(42, expect.objectContaining({ sources: 'defer' })))
    expect(await screen.findByText('A Result')).toBeInTheDocument()
    expect(api.listIndexers).toHaveBeenCalled()
  })

  // #4604: the indexer results show before slskd is done, and the Soulseek
  // results are appended below them.
  describe('Soulseek phase', () => {
    type Resp = Awaited<ReturnType<typeof api.searchBook>>
    const clickSearch = async () => fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    it('renders the indexer results at once with a status line, then appends the Soulseek ones', async () => {
      let resolveSecond: (v: Resp) => void = () => {}
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only'
          ? new Promise(resolve => { resolveSecond = resolve })
          : Promise.resolve({ results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true }))
      renderBookDetailPage()
      await clickSearch()

      expect(await screen.findByText('Usenet Release')).toBeInTheDocument()
      const status = screen.getByTestId('sources-status')
      expect(status).toHaveAttribute('aria-live', 'polite')
      expect(within(status).getByText(en.searchSources.pending)).toBeInTheDocument()

      await act(async () => {
        resolveSecond({ results: [makeResult({ guid: 'slskd:1', title: 'Peer Release', protocol: 'soulseek' })], debug: null })
      })
      const peer = await screen.findByText('Peer Release')
      const usenet = screen.getByText('Usenet Release')
      expect(usenet.compareDocumentPosition(peer) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
      expect(within(screen.getByTestId('sources-status')).queryByText(en.searchSources.pending)).not.toBeInTheDocument()
    })

    it('keeps the indexer results and says so when the Soulseek phase fails', async () => {
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only'
          ? Promise.reject(new Error('slskd down'))
          : Promise.resolve({ results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true }))
      renderBookDetailPage()
      await clickSearch()

      expect(await within(await screen.findByTestId('sources-status')).findByText(en.searchSources.failed)).toBeInTheDocument()
      expect(screen.getByText('Usenet Release')).toBeInTheDocument()
    })

    it('does not show "no results" while Soulseek is still searching', async () => {
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only' ? new Promise(() => {}) : Promise.resolve({ results: [], debug: null, sourcesPending: true }))
      renderBookDetailPage()
      await clickSearch()

      await screen.findByText(en.searchSources.pending)
      expect(screen.queryByText(en.bookDetail.noResults)).not.toBeInTheDocument()
    })

    it('clears a stale Soulseek line when the next search fails before its first phase answers', async () => {
      let call = 0
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        if (opts?.sources === 'only') return new Promise(() => {})
        call += 1
        return call === 1
          ? Promise.resolve({ results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true })
          : Promise.reject(new Error('indexers down'))
      })
      renderBookDetailPage()
      await clickSearch()
      await screen.findByText(en.searchSources.pending)

      await clickSearch()
      await screen.findByText('indexers down')
      expect(screen.queryByText(en.searchSources.pending)).not.toBeInTheDocument()
    })

    it('aborts the old search when a new one starts and drops its late Soulseek answer', async () => {
      const signals: Array<AbortSignal | undefined> = []
      let resolveOldSecond: (v: Resp) => void = () => {}
      let call = 0
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        signals.push(opts?.signal)
        call += 1
        if (opts?.sources === 'only') return new Promise(resolve => { resolveOldSecond = resolve })
        return Promise.resolve({
          results: [makeResult({ guid: `u${call}`, title: `Usenet ${call}` })], debug: null, sourcesPending: call === 1,
        })
      })
      renderBookDetailPage()
      await clickSearch()
      await screen.findByText('Usenet 1')
      await waitFor(() => expect(signals).toHaveLength(2))

      await clickSearch()
      await screen.findByText('Usenet 3')
      expect(signals[1]?.aborted).toBe(true)

      await act(async () => {
        resolveOldSecond({ results: [makeResult({ guid: 'slskd:old', title: 'Old Peer', protocol: 'soulseek' })], debug: null })
      })
      expect(screen.queryByText('Old Peer')).not.toBeInTheDocument()
    })

    it('a grab while Soulseek is pending cancels it and leaves the cleared list empty', async () => {
      let resolveSecond: (v: Resp) => void = () => {}
      const signals: Array<AbortSignal | undefined> = []
      vi.mocked(api.getBook).mockResolvedValue(makeBook())
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        signals.push(opts?.signal)
        return opts?.sources === 'only'
          ? new Promise(resolve => { resolveSecond = resolve })
          : Promise.resolve({ results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true })
      })
      vi.mocked(api.grab).mockResolvedValue(makeDownload({ guid: 'u1' }))
      renderBookDetailPage()
      await clickSearch()
      await screen.findByText(en.searchSources.pending)

      fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))
      await waitFor(() => expect(screen.queryByText('Usenet Release')).not.toBeInTheDocument())
      expect(screen.queryByText(en.searchSources.pending)).not.toBeInTheDocument()
      expect(signals[1]?.aborted).toBe(true)

      await act(async () => {
        resolveSecond({ results: [makeResult({ guid: 'slskd:1', title: 'Peer Release', protocol: 'soulseek' })], debug: null })
      })
      expect(screen.queryByText('Peer Release')).not.toBeInTheDocument()
    })

    it('says so when slskd answers with an error instead of results', async () => {
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => Promise.resolve(opts?.sources === 'only'
        ? { results: [], debug: { sources: [{ name: 'slskd', resultCount: 0, durationMs: 9, error: 'timed out after 45s' }] } as unknown as Resp['debug'] }
        : { results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true }))
      renderBookDetailPage()
      await clickSearch()

      expect(await within(await screen.findByTestId('sources-status')).findByText(en.searchSources.failed)).toBeInTheDocument()
      expect(screen.getByText('Usenet Release')).toBeInTheDocument()
    })

    it('does not list a release twice and adds the filtered totals of both phases', async () => {
      const filteredRow = (guid: string) => makeResult({ guid, title: `Filtered ${guid}` })
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => Promise.resolve(opts?.sources === 'only'
        ? { results: [makeResult({ guid: 'u1', title: 'Usenet Release' }), makeResult({ guid: 'slskd:1', title: 'Peer Release', protocol: 'soulseek' })],
            filtered: [filteredRow('f2')], filteredTotal: 3, debug: null }
        : { results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], filtered: [filteredRow('f1')], filteredTotal: 2, debug: null, sourcesPending: true }))
      renderBookDetailPage()
      await clickSearch()

      await screen.findByText('Peer Release')
      expect(screen.getAllByText('Usenet Release')).toHaveLength(1)
      expect(screen.getByText('Filtered (5)')).toBeInTheDocument()
    })

    it('a slow grab finishing does not cancel or clear a search started meanwhile', async () => {
      let resolveGrab: (d: Download) => void = () => {}
      const signals: Array<AbortSignal | undefined> = []
      let phaseOnes = 0
      vi.mocked(api.getBook).mockResolvedValue(makeBook())
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        signals.push(opts?.signal)
        if (opts?.sources === 'only') return new Promise(() => {})
        phaseOnes += 1
        return Promise.resolve({ results: [makeResult({ guid: `u${phaseOnes}`, title: `Usenet ${phaseOnes}` })], debug: null, sourcesPending: true })
      })
      vi.mocked(api.grab).mockImplementation(() => new Promise(resolve => { resolveGrab = resolve }))
      renderBookDetailPage()
      await clickSearch()
      fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))
      await clickSearch()
      await screen.findByText('Usenet 2')
      await waitFor(() => expect(signals).toHaveLength(4))

      await act(async () => { resolveGrab(makeDownload({ guid: 'u1' })) })
      expect(signals[3]?.aborted).toBe(false)
      expect(screen.getByText('Usenet 2')).toBeInTheDocument()
      expect(screen.getByText(en.searchSources.pending)).toBeInTheDocument()
    })

    it('a failed grab leaves the pending Soulseek search running', async () => {
      const signals: Array<AbortSignal | undefined> = []
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        signals.push(opts?.signal)
        return opts?.sources === 'only'
          ? new Promise(() => {})
          : Promise.resolve({ results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true })
      })
      vi.mocked(api.grab).mockRejectedValue(new Error('no client'))
      renderBookDetailPage()
      await clickSearch()
      fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))
      await waitFor(() => expect(api.grab).toHaveBeenCalled())
      await waitFor(() => expect(screen.getByRole('button', { name: 'Grab' })).toBeEnabled())
      expect(signals[1]?.aborted).toBe(false)
      expect(screen.getByText('Usenet Release')).toBeInTheDocument()
      expect(screen.getByText(en.searchSources.pending)).toBeInTheDocument()
    })

    it('a declined pack confirmation leaves the pending Soulseek search running', async () => {
      const signals: Array<AbortSignal | undefined> = []
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        signals.push(opts?.signal)
        return opts?.sources === 'only'
          ? new Promise(() => {})
          : Promise.resolve({ results: [makeResult({ guid: 'p1', title: 'Pack 1-2', approved: false, rejection: 'multi-book pack', pack: 'Pack 1-2' })], debug: null, sourcesPending: true })
      })
      renderBookDetailPage()
      await clickSearch()
      fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))
      const dialog = await screen.findByRole('dialog')
      fireEvent.click(within(dialog).getByRole('button', { name: /cancel/i }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(signals[1]?.aborted).toBe(false)
      expect(screen.getByText('Pack 1-2')).toBeInTheDocument()
      expect(screen.getByText(en.searchSources.pending)).toBeInTheDocument()
    })

    it('keeps the Soulseek rows that came with an error row and still shows the note', async () => {
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => Promise.resolve(opts?.sources === 'only'
        ? { results: [makeResult({ guid: 'slskd:1', title: 'Peer Release', protocol: 'soulseek' })],
            debug: { sources: [{ name: 'a', resultCount: 1, durationMs: 1 }, { name: 'b', resultCount: 0, durationMs: 1, error: 'timed out' }] } as unknown as Resp['debug'] }
        : { results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true }))
      renderBookDetailPage()
      await clickSearch()
      expect(await screen.findByText('Peer Release')).toBeInTheDocument()
      expect(within(screen.getByTestId('sources-status')).getByText(en.searchSources.failed)).toBeInTheDocument()
    })

    it('adds the Soulseek source rows to the search details panel', async () => {
      const baseDebug = { query: {}, indexers: [], pipeline: { rawCount: 1 }, filters: [], startedAt: '', durationMs: 1 }
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => Promise.resolve(opts?.sources === 'only'
        ? { results: [], debug: { ...baseDebug, sources: [{ name: 'my slskd', resultCount: 0, durationMs: 5 }] } as unknown as Resp['debug'] }
        : { results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: baseDebug as unknown as Resp['debug'], sourcesPending: true }))
      renderBookDetailPage()
      await clickSearch()
      await screen.findByText('Usenet Release')
      fireEvent.click(await screen.findByRole('button', { name: /Search details/ }))
      expect(await screen.findByText('Sources (1)')).toBeInTheDocument()
      expect(screen.getByText(/my slskd/)).toBeInTheDocument()
    })

    it('aborts the pending Soulseek search when the page is left', async () => {
      const signals: Array<AbortSignal | undefined> = []
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        signals.push(opts?.signal)
        return opts?.sources === 'only'
          ? new Promise(() => {})
          : Promise.resolve({ results: [makeResult({ guid: 'u1', title: 'Usenet Release' })], debug: null, sourcesPending: true })
      })
      const view = renderBookDetailPage()
      await clickSearch()
      await waitFor(() => expect(signals).toHaveLength(2))
      view.unmount()
      expect(signals.every(sig => sig?.aborted)).toBe(true)
    })
  })

  // #1636: a sweep can take 10 to 18 seconds and the results render far
  // below the fold, so on a long book page nothing visibly happened. The
  // button now spins while the search runs and the results are scrolled into
  // view when they land, unless they are already on screen or the reader
  // scrolled away on their own while waiting.
  function mockScrolling(regionTop: number) {
    const scrollIntoView = vi.fn()
    const original = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = scrollIntoView
    const rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue(
      { top: regionTop, bottom: regionTop + 200, left: 0, right: 800, width: 800, height: 200, x: 0, y: regionTop, toJSON: () => ({}) } as DOMRect,
    )
    return {
      scrollIntoView,
      restore: () => {
        Element.prototype.scrollIntoView = original
        rect.mockRestore()
      },
    }
  }

  it('shows a spinner while searching and brings the results into view when they land', async () => {
    const { scrollIntoView, restore } = mockScrolling(2000)
    try {
      let resolveSearch: (v: { results: SearchResult[]; debug: null }) => void = () => {}
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation(() => new Promise(resolve => { resolveSearch = resolve }))

      renderBookDetailPage()

      fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

      const busy = await screen.findByRole('button', { name: /Searching all indexers/ })
      expect(busy).toBeDisabled()
      expect(busy).toHaveAttribute('aria-busy', 'true')
      expect(within(busy).getByTestId('search-spinner')).toBeInTheDocument()
      expect(scrollIntoView).not.toHaveBeenCalled()

      await act(async () => {
        resolveSearch({ results: [makeResult({ guid: 'r1', title: 'A Result' })], debug: null })
      })

      expect(await screen.findByText('A Result')).toBeInTheDocument()
      await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(1))
      const target = scrollIntoView.mock.instances[0] as unknown as HTMLElement
      expect(target).toHaveAttribute('data-testid', 'search-results-region')
      expect(within(target).getByText('A Result')).toBeInTheDocument()
      expect(screen.queryByTestId('search-spinner')).not.toBeInTheDocument()
    } finally {
      restore()
    }
  })

  it('brings an empty result into view too, since that is the answer the user waited for', async () => {
    const { scrollIntoView, restore } = mockScrolling(2000)
    try {
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockResolvedValue({ results: [], debug: null })

      renderBookDetailPage()

      fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

      expect(await screen.findByText(/No results on any indexer/)).toBeInTheDocument()
      await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(1))
    } finally {
      restore()
    }
  })

  it('does not scroll when the results are already on screen', async () => {
    const { scrollIntoView, restore } = mockScrolling(300)
    try {
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockResolvedValue({ results: [makeResult({ guid: 'r1', title: 'A Result' })], debug: null })

      renderBookDetailPage()

      fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

      expect(await screen.findByText('A Result')).toBeInTheDocument()
      await new Promise(r => setTimeout(r, 20))
      expect(scrollIntoView).not.toHaveBeenCalled()
    } finally {
      restore()
    }
  })

  // A manual test on dev: with no indexers the "No indexers configured" box
  // landed just under the fold. Its top edge was on screen, which counted as
  // visible, so nothing moved and the click looked dead. Anything not fully
  // on screen is now brought into view, instantly and only as far as needed.
  it('brings the no indexers message into view when it starts on screen but ends below the fold', async () => {
    const { scrollIntoView, restore } = mockScrolling(window.innerHeight - 40)
    try {
      vi.mocked(api.listIndexers).mockResolvedValue([])
      vi.mocked(api.searchBook).mockResolvedValue({ results: [], debug: null })

      renderBookDetailPage()

      fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

      expect(await screen.findByText(/No indexers configured/)).toBeInTheDocument()
      await waitFor(() => expect(scrollIntoView).toHaveBeenCalledTimes(1))
      expect(scrollIntoView).toHaveBeenCalledWith({ block: 'nearest', behavior: 'auto' })
      const target = scrollIntoView.mock.instances[0] as unknown as HTMLElement
      expect(within(target).getByText(/No indexers configured/)).toBeInTheDocument()
    } finally {
      restore()
    }
  })

  it.each([
    ['the wheel', () => fireEvent.wheel(window)],
    ['a touch drag', () => fireEvent.touchMove(window)],
    ['Page Down', () => fireEvent.keyDown(window, { key: 'PageDown' })],
  ])('does not pull back a reader who scrolled with %s while waiting', async (_how, scroll) => {
    const { scrollIntoView, restore } = mockScrolling(2000)
    try {
      let resolveSearch: (v: { results: SearchResult[]; debug: null }) => void = () => {}
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockImplementation(() => new Promise(resolve => { resolveSearch = resolve }))

      renderBookDetailPage()

      fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))
      await screen.findByRole('button', { name: /Searching all indexers/ })
      scroll()

      await act(async () => {
        resolveSearch({ results: [makeResult({ guid: 'r1', title: 'A Result' })], debug: null })
      })

      expect(await screen.findByText('A Result')).toBeInTheDocument()
      await new Promise(r => setTimeout(r, 20))
      expect(scrollIntoView).not.toHaveBeenCalled()
    } finally {
      restore()
    }
  })

  // GET /indexer is admin only, and the search fetched it alongside the
  // releases with Promise.all, so a user role account got "admin role
  // required" and lost the results. The indexer list is a hint for the empty
  // state, never a reason to drop the answer.
  it.each([
    ['a non admin, without asking for the admin only list', true],
    ['an admin whose indexer list fails', false],
  ])('still shows the results for %s', async (_who, nonAdmin) => {
    if (nonAdmin) asAnotherUser()
    vi.mocked(api.listIndexers).mockRejectedValue(new Error('admin role required'))
    vi.mocked(api.searchBook).mockResolvedValue({ results: [makeResult({ guid: 'r1', title: 'A Result' })], debug: null })

    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    expect(await screen.findByText('A Result')).toBeInTheDocument()
    expect(screen.queryByText('admin role required')).toBeNull()
    if (nonAdmin) expect(api.listIndexers).not.toHaveBeenCalled()
  })

  it('falls back to the generic empty message when the indexer list is unknown', async () => {
    asAnotherUser()
    vi.mocked(api.searchBook).mockResolvedValue({ results: [], debug: null })

    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    expect(await screen.findByText(/No results on any indexer/)).toBeInTheDocument()
    expect(screen.queryByText(/No indexers configured/)).toBeNull()
  })

  it('shows an empty search state when no indexers are configured', async () => {
    vi.mocked(api.listIndexers).mockResolvedValue([])
    vi.mocked(api.searchBook).mockResolvedValue({ results: [], debug: null })

    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    expect(await screen.findByText(/No indexers configured/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Settings' })).toHaveAttribute('href', '/settings')
  })

  it('grabs a result, refreshes book and history, and clears results', async () => {
    let resolveGrab: (download: Download) => void = () => {}
    vi.mocked(api.getBook)
      .mockResolvedValueOnce(makeBook())
      .mockResolvedValueOnce(makeBook({ status: 'wanted' }))
    vi.mocked(api.listHistory)
      .mockResolvedValueOnce({ items: [], total: 0, limit: 100, offset: 0 })
      .mockResolvedValueOnce({ items: [makeHistory({ sourceTitle: 'Grab refreshed history' })], total: 1, limit: 100, offset: 0 })
    vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [
        makeResult({
          guid: 'grab-guid',
          title: 'Grab Me',
          nzbUrl: 'https://indexer.example.com/grab-guid.nzb',
          size: 2147483648,
          grabs: 4,
          protocol: 'torrent',
        }),
      ],
      debug: null,
    })
    vi.mocked(api.grab).mockImplementation(() => new Promise(resolve => { resolveGrab = resolve }))

    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))

    expect(screen.getByRole('button', { name: 'Grabbing…' })).toBeDisabled()
    expect(api.grab).toHaveBeenCalledWith({
      guid: 'grab-guid',
      title: 'Grab Me',
      nzbUrl: 'https://indexer.example.com/grab-guid.nzb',
      size: 2147483648,
      bookId: 42,
      indexerId: 3,
      protocol: 'torrent',
      mediaType: 'ebook',
    })

    resolveGrab(makeDownload({ guid: 'grab-guid', title: 'Grab Me', protocol: 'torrent' }))

    await waitFor(() => expect(api.getBook).toHaveBeenCalledTimes(2))
    expect(api.listHistory).toHaveBeenLastCalledWith({ bookId: 42 })
    expect(await screen.findByText('Grab refreshed history')).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByText('Grab Me')).not.toBeInTheDocument())
  })

  // #2933: the combined search of a dual-format book groups results under
  // Ebooks and Audiobooks. Grabbing from the Audiobooks group must say
  // 'audiobook', not the book's 'both', or the client files it under its
  // ebook category.
  it.each([
    ['Audiobooks', 'au-guid', 'Primal Hunter 9 audio', 'audiobook'],
    ['Ebooks', 'eb-guid', 'Primal Hunter 9 ebook', 'ebook'],
  ])('grabs from the %s group of a combined search with that media type', async (heading, guid, title, mediaType) => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ mediaType: 'both' }))
    vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [
        makeResult({ guid: 'eb-guid', title: 'Primal Hunter 9 ebook', mediaType: 'ebook' }),
        makeResult({ guid: 'au-guid', title: 'Primal Hunter 9 audio', mediaType: 'audiobook' }),
      ],
      debug: null,
    })

    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: /Search ebook \+ audiobook indexers/ }))
    const group = (await screen.findByRole('heading', { name: new RegExp(`^${heading}`) })).closest('section')!
    fireEvent.click(within(group).getByRole('button', { name: 'Grab' }))

    await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(1))
    expect(api.grab).toHaveBeenCalledWith(expect.objectContaining({ guid, title, mediaType }))
  })

  // #3247: a multi-book pack is labelled with the words it matched and can
  // still be grabbed, but only after a confirmation that says the importer
  // will not place it.
  describe('multi-book pack', () => {
    const searchWithPack = () => {
      vi.mocked(api.getBook).mockResolvedValue(makeBook())
      vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
      vi.mocked(api.searchBook).mockResolvedValue({
        results: [
          makeResult({ guid: 'single-guid', title: 'Dominion of Blades - Matt Dinniman' }),
          makeResult({
            guid: 'pack-guid',
            title: 'Dominion of Blades 1-2',
            approved: false,
            rejection: 'multi-book pack: release is titled "Dominion of Blades 1-2"',
            pack: 'Dominion of Blades 1-2',
          }),
        ],
        debug: null,
      })
    }
    const packRow = async () => {
      renderBookDetailPage()
      fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))
      return (await screen.findByText('Dominion of Blades 1-2')).closest('.rounded') as HTMLElement
    }

    it('labels only the pack, with the matched words', async () => {
      searchWithPack()
      const row = await packRow()
      const label = within(row).getByText(en.search.pack.label)
      expect(label).toHaveAttribute('title', 'Matched "Dominion of Blades 1-2"')
      const single = screen.getByText('Dominion of Blades - Matt Dinniman').closest('.rounded') as HTMLElement
      expect(within(single).queryByText(en.search.pack.label)).not.toBeInTheDocument()
    })

    it('asks before grabbing a pack and grabs it on confirm', async () => {
      searchWithPack()
      const row = await packRow()
      fireEvent.click(within(row).getByRole('button', { name: 'Grab' }))

      const dialog = await screen.findByRole('dialog')
      expect(within(dialog).getByText(en.search.pack.confirmTitle)).toBeInTheDocument()
      expect(api.grab).not.toHaveBeenCalled()

      fireEvent.click(within(dialog).getByRole('button', { name: en.search.pack.confirm }))
      await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(1))
      expect(api.grab).toHaveBeenCalledWith(expect.objectContaining({ guid: 'pack-guid' }))
    })

    it('does not grab a pack when the confirmation is cancelled', async () => {
      searchWithPack()
      const row = await packRow()
      fireEvent.click(within(row).getByRole('button', { name: 'Grab' }))

      const dialog = await screen.findByRole('dialog')
      fireEvent.click(within(dialog).getByRole('button', { name: /cancel/i }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(api.grab).not.toHaveBeenCalled()
    })

    it('grabs a single book without asking', async () => {
      searchWithPack()
      await packRow()
      const single = screen.getByText('Dominion of Blades - Matt Dinniman').closest('.rounded') as HTMLElement
      fireEvent.click(within(single).getByRole('button', { name: 'Grab' }))
      await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(1))
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
  })
})

// #2334: releases the relevance and language filters removed come back in a
// separate `filtered` list, collapsed by default, and grab through the same
// path as any other release.
describe('FilteredResultsSection', () => {
  const dropped = makeResult({
    guid: 'dropped-guid',
    title: 'Odd Name Release',
    nzbUrl: 'https://indexer.example.com/dropped.nzb',
    approved: false,
    rejection: 'title/author keywords did not match release name',
  })

  it('renders nothing when no release was filtered', () => {
    const { container } = render(
      <FilteredResultsSection filtered={[]} grabbing={null} onGrab={noop} />,
    )
    expect(container).toBeEmptyDOMElement()
  })

  it('is collapsed by default and expands to the releases with their reasons', () => {
    render(<FilteredResultsSection filtered={[dropped]} grabbing={null} onGrab={noop} />)

    const toggle = screen.getByRole('button', { name: /Filtered \(1\)/ })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Odd Name Release')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Grab' })).not.toBeInTheDocument()

    fireEvent.click(toggle)

    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(screen.getByText('Odd Name Release')).toBeInTheDocument()
    expect(screen.getByText(/title\/author keywords did not match release name/)).toBeInTheDocument()

    fireEvent.click(toggle)
    expect(screen.queryByText('Odd Name Release')).not.toBeInTheDocument()
  })

  it('says how many were left out when the server capped the list', () => {
    render(<FilteredResultsSection filtered={[dropped]} total={150} grabbing={null} onGrab={noop} />)

    fireEvent.click(screen.getByRole('button', { name: /Filtered \(150\)/ }))

    expect(screen.getByText(/Showing 1 of 150/)).toBeInTheDocument()
  })
})

describe('BookDetailPage — filtered releases', () => {
  const droppedRelease = makeResult({
    guid: 'dropped-guid',
    title: 'Odd Name Release',
    nzbUrl: 'https://indexer.example.com/dropped.nzb',
    size: 5242880,
    protocol: 'torrent',
    approved: false,
    rejection: 'title/author keywords did not match release name',
  })

  beforeEach(() => {
    vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [makeResult({ guid: 'kept-guid', title: 'Kept Release' })],
      filtered: [droppedRelease],
      filteredTotal: 1,
      debug: null,
    })
  })

  it('shows a collapsed Filtered section below the results', async () => {
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    expect(await screen.findByText('Kept Release')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Filtered \(1\)/ })).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('Odd Name Release')).not.toBeInTheDocument()
  })

  it('shows no Filtered section when the server sent none', async () => {
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [makeResult({ guid: 'kept-guid', title: 'Kept Release' })],
      debug: null,
    })
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    expect(await screen.findByText('Kept Release')).toBeInTheDocument()
    expect(screen.queryByTestId('filtered-results')).not.toBeInTheDocument()
  })

  it('offers filtered releases even when nothing else survived', async () => {
    vi.mocked(api.searchBook).mockResolvedValue({ results: [], filtered: [droppedRelease], filteredTotal: 1, debug: null })
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    expect(await screen.findByRole('button', { name: /Filtered \(1\)/ })).toBeInTheDocument()
    expect(screen.getByText(/No releases matched this book, but 1 were filtered out/)).toBeInTheDocument()
    expect(screen.queryByText(/No results on any indexer/)).not.toBeInTheDocument()
  })

  it('keeps the plain no results text when nothing was filtered either', async () => {
    vi.mocked(api.searchBook).mockResolvedValue({ results: [], filtered: [], debug: null })
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))

    expect(await screen.findByText(/No results on any indexer/)).toBeInTheDocument()
    expect(screen.queryByText(/were filtered out/)).not.toBeInTheDocument()
  })

  it('grabs a filtered release through the existing grab call', async () => {
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))
    fireEvent.click(await screen.findByRole('button', { name: /Filtered \(1\)/ }))

    const row = screen.getByText('Odd Name Release').closest('div.flex.items-center.justify-between')!
    fireEvent.click(within(row as HTMLElement).getByRole('button', { name: 'Grab' }))

    await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(1))
    expect(api.grab).toHaveBeenCalledWith({
      guid: 'dropped-guid',
      title: 'Odd Name Release',
      nzbUrl: 'https://indexer.example.com/dropped.nzb',
      size: 5242880,
      bookId: 42,
      indexerId: 3,
      protocol: 'torrent',
      mediaType: 'ebook',
    })
  })

  it('keeps the already imported confirmation for a filtered release', async () => {
    vi.mocked(api.grab)
      .mockRejectedValueOnce(new ApiError(409, { error: 'already imported', forceAvailable: true }, 'Conflict'))
      .mockResolvedValueOnce(makeDownload())
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))
    fireEvent.click(await screen.findByRole('button', { name: /Filtered \(1\)/ }))

    const row = screen.getByText('Odd Name Release').closest('div.flex.items-center.justify-between')!
    fireEvent.click(within(row as HTMLElement).getByRole('button', { name: 'Grab' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Grab anyway' }))

    await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(2))
    expect(api.grab).toHaveBeenLastCalledWith(expect.objectContaining({ guid: 'dropped-guid', force: true }))
  })
})

describe('BookDetailPage — media type selector', () => {
  it('renders the selector with the current mediaType selected', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ mediaType: 'ebook' }))
    renderBookDetailPage()
    const select = (await screen.findByLabelText('Media type')) as HTMLSelectElement
    expect(select.value).toBe('ebook')
  })

  it('calls api.updateBook with the new mediaType on change', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ mediaType: 'ebook' }))
    vi.mocked(api.updateBook).mockResolvedValue(makeBook({ mediaType: 'both' }))

    renderBookDetailPage()

    const select = await screen.findByLabelText('Media type')
    fireEvent.change(select, { target: { value: 'both' } })

    await waitFor(() => expect(api.updateBook).toHaveBeenCalledWith(42, { mediaType: 'both' }))
  })
})

describe('BookDetailPage — dual-format book', () => {
  it('renders one group per format, both visible at once', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'both',
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' }),
          makeFile({ id: 2, format: 'audiobook', path: '/library/book-audio' }),
        ],
      }),
    )
    renderBookDetailPage()

    // No switcher: hiding one format behind a toggle is what made a
    // registered file invisible in the first place.
    expect(await screen.findByText('/library/book.epub')).toBeInTheDocument()
    expect(screen.getByText('/library/book-audio')).toBeInTheDocument()
    expect(screen.getByTestId('file-group-ebook')).toBeInTheDocument()
    expect(screen.getByTestId('file-group-audiobook')).toBeInTheDocument()
  })

  it('scopes each group download and delete to its own format', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'both',
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' }),
          makeFile({ id: 2, format: 'audiobook', path: '/library/book-audio' }),
        ],
      }),
    )
    renderBookDetailPage()

    const audio = within(await screen.findByTestId('file-group-audiobook'))
    // Download is per row and tracked, so it names its own path; deleting a
    // whole format is in the section menu and stays format-scoped.
    expect(audio.getByRole('link', { name: 'Download book-audio' })).toHaveAttribute(
      'href',
      '/api/v1/book/42/file?path=%2Flibrary%2Fbook-audio',
    )
    await sectionDelete('Delete Audiobook files')
    fireEvent.click(await screen.findByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Delete from disk' }))
    await waitFor(() => expect(api.deleteBookFile).toHaveBeenCalledWith(42, '?format=audiobook'))
  })

  // The live specimen from the bug report: media_type says audiobook, but
  // book_files holds an epub too. Both files must be visible, each badged by
  // its own format — not by the book's.
  it('shows a file whose format disagrees with the declared media type', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'audiobook',
        bookFiles: [
          makeFile({ id: 1, format: 'audiobook', path: '/library/redshirts-audio' }),
          makeFile({ id: 2, format: 'ebook', path: '/library/redshirts.epub' }),
        ],
      }),
    )
    renderBookDetailPage()

    expect(await screen.findByText('/library/redshirts.epub')).toBeInTheDocument()
    expect(screen.getByText('/library/redshirts-audio')).toBeInTheDocument()

    const ebookGroup = within(screen.getByTestId('file-group-ebook'))
    expect(ebookGroup.getByTestId('badge-ebook')).toBeInTheDocument()
    // Deleting the epub's format must delete only the epub.
    await sectionDelete('Delete Ebook files')
    fireEvent.click(await screen.findByRole('checkbox'))
    fireEvent.click(screen.getByRole('button', { name: 'Delete from disk' }))
    await waitFor(() => expect(api.deleteBookFile).toHaveBeenCalledWith(42, '?format=ebook'))
  })

  // #3579: an audiobook is registered by its folder, so the row's path alone
  // does not name the parts. Every file inside shows.
  it('lists every file name of a multi-file audiobook folder', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'audiobook',
        bookFiles: [makeFile({ id: 1, format: 'audiobook', path: '/library/redshirts-audio' })],
      }),
    )
    vi.mocked(api.getBookFileNames).mockResolvedValue({
      files: [
        { name: 'part1.mp3', sizeBytes: 1024 },
        { name: 'part2.mp3', sizeBytes: 2048 },
        { name: 'Disc 2/part3.mp3', sizeBytes: 0 },
      ],
      truncated: false,
    })
    renderBookDetailPage()

    const names = within(await screen.findByTestId('file-names-/library/redshirts-audio'))
    expect(names.getByText('part1.mp3')).toBeInTheDocument()
    expect(names.getByText('part2.mp3')).toBeInTheDocument()
    expect(names.getByText('Disc 2/part3.mp3')).toBeInTheDocument()
    expect(api.getBookFileNames).toHaveBeenCalledWith(42, '/library/redshirts-audio')
  })

  it('collapses a long file list behind a summary and keeps a short one open', async () => {
    const audio = makeBook({
      mediaType: 'audiobook',
      bookFiles: [makeFile({ id: 1, format: 'audiobook', path: '/library/long-audio' })],
    })
    vi.mocked(api.getBook).mockResolvedValue(audio)
    const mk = (n: number) => ({
      files: Array.from({ length: n }, (_, i) => ({ name: `part${i + 1}.mp3`, sizeBytes: 10 })),
      truncated: false,
    })

    vi.mocked(api.getBookFileNames).mockResolvedValue(mk(25))
    const long = renderBookDetailPage()
    const longBox = await screen.findByTestId('file-names-/library/long-audio')
    const details = longBox.querySelector('details')
    expect(details).not.toBeNull()
    expect(details).not.toHaveAttribute('open')
    expect(within(longBox).getByRole('region', { hidden: true })).toHaveClass('overflow-y-auto')
    expect(within(longBox).getByText('part25.mp3')).toBeInTheDocument()
    long.unmount()

    vi.mocked(api.getBookFileNames).mockResolvedValue(mk(12))
    renderBookDetailPage()
    const shortBox = await screen.findByTestId('file-names-/library/long-audio')
    expect(shortBox.querySelector('details')).toBeNull()
    expect(within(shortBox).getByText('part12.mp3')).toBeInTheDocument()
  })

  it('does not look up names for an ebook row, whose path already names the file', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ bookFiles: [makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' })] }),
    )
    renderBookDetailPage()
    await screen.findByTestId('file-group-ebook')
    expect(api.getBookFileNames).not.toHaveBeenCalled()
  })

  it('shows nothing extra when the audiobook row is one file its path already names', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'audiobook',
        bookFiles: [makeFile({ id: 1, format: 'audiobook', path: '/library/book.m4b' })],
      }),
    )
    vi.mocked(api.getBookFileNames).mockResolvedValue({ files: [{ name: 'book.m4b', sizeBytes: 5 }], truncated: false })
    renderBookDetailPage()
    await screen.findByTestId('file-group-audiobook')
    await waitFor(() => expect(api.getBookFileNames).toHaveBeenCalled())
    expect(screen.queryByTestId('file-names-/library/book.m4b')).toBeNull()
  })

  // The old format switcher told you a wanted format was "Not downloaded";
  // the list must too, or the missing half of a dual-format book vanishes.
  it('shows a Not downloaded placeholder for a wanted format with no file', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'both',
        bookFiles: [makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' })],
      }),
    )
    renderBookDetailPage()

    const audio = within(await screen.findByTestId('file-group-audiobook'))
    expect(audio.getByText('Not downloaded')).toBeInTheDocument()
    // A placeholder offers no actions — nothing to download or delete.
    expect(audio.queryByRole('link', { name: 'Download' })).toBeNull()
    expect(audio.queryByRole('button', { name: /Delete file/ })).toBeNull()
    // The format that IS on disk renders normally next to it.
    expect(within(screen.getByTestId('file-group-ebook')).getByText('/library/book.epub')).toBeInTheDocument()
  })

  it('renders no placeholder for a format the book does not want', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'ebook',
        bookFiles: [makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' })],
      }),
    )
    renderBookDetailPage()
    await screen.findByTestId('file-group-ebook')
    expect(screen.queryByTestId('file-group-audiobook')).toBeNull()
  })

  it('keeps the plain no-file line when nothing at all is on disk', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ mediaType: 'both' }))
    renderBookDetailPage()
    expect(await screen.findByText('No file on disk')).toBeInTheDocument()
    expect(screen.queryByTestId('file-group-ebook')).toBeNull()
    expect(screen.queryByTestId('file-group-audiobook')).toBeNull()
  })

  it('marks only the clicked row as Copied', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        bookFiles: [
          makeFile({ id: 1, format: 'ebook', path: '/library/book.epub' }),
          makeFile({ id: 2, format: 'ebook', path: '/library/book.mobi' }),
        ],
      }),
    )
    renderBookDetailPage()
    await screen.findByTestId('file-group-ebook')

    const copyButtons = screen.getAllByRole('button', { name: /Copy file path/ })
    expect(copyButtons).toHaveLength(2)
    fireEvent.click(copyButtons[0])
    await waitFor(() => expect(copyButtons[0]).toHaveTextContent('Copied'))
    expect(copyButtons[1]).toHaveTextContent('Copy')
    expect(copyButtons[1]).not.toHaveTextContent('Copied')
  })

  it('renders legacy per-format paths when book_files is empty', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        mediaType: 'both',
        ebookFilePath: '/library/legacy.epub',
        audiobookFilePath: '/library/legacy-audio',
      }),
    )
    renderBookDetailPage()

    expect(await screen.findByText('/library/legacy.epub')).toBeInTheDocument()
    expect(screen.getByText('/library/legacy-audio')).toBeInTheDocument()
  })

  // The legacy single file_path carries no format. The server infers it by
  // stat-ing the path; the browser cannot, so the media type is the proxy.
  it('labels a legacy single file_path by the book media type', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ mediaType: 'audiobook', filePath: '/library/legacy-audio' }),
    )
    renderBookDetailPage()

    expect(await screen.findByTestId('file-group-audiobook')).toBeInTheDocument()
    expect(screen.queryByTestId('file-group-ebook')).toBeNull()
  })
})

describe('BookDetailPage — history section', () => {
  it('renders the humanised event label', async () => {
    vi.mocked(api.listHistory).mockResolvedValue({
      items: [makeHistory({ eventType: 'bookImported', sourceTitle: 'A.Desolation.Called.Peace' })],
      total: 1,
      limit: 100,
      offset: 0,
    })
    renderBookDetailPage()
    expect(await screen.findByText('Book imported')).toBeInTheDocument()
    expect(screen.getByText('A.Desolation.Called.Peace')).toBeInTheDocument()
  })

  it('decodes HTML entities a provider left in a release name', async () => {
    vi.mocked(api.listHistory).mockResolvedValue({
      items: [makeHistory({ eventType: 'grabbed', sourceTitle: 'Pride &amp; Prejudice &#8211; Austen' })],
      total: 1,
      limit: 100,
      offset: 0,
    })
    renderBookDetailPage()
    expect(await screen.findByText('Pride & Prejudice – Austen')).toBeInTheDocument()
  })
})

describe('BookDetailPage — danger zone', () => {
  it('opens the confirm modal and keeps confirm disabled until acknowledged', async () => {
    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: 'More' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete book + files…' }))

    const confirm = await screen.findByRole('button', { name: 'Delete book + files' })
    expect(confirm).toBeDisabled()

    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    expect(confirm).toBeEnabled()
  })

  it('calls api.deleteBook only after acknowledging and confirming', async () => {
    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: 'More' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete book + files…' }))
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Delete book + files' }))

    await waitFor(() => expect(api.deleteBook).toHaveBeenCalledWith(42, false))
  })

  it('does not call api.deleteBook when the modal is cancelled', async () => {
    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: 'More' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete book + files…' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))

    await waitFor(() =>
      expect(screen.queryByRole('checkbox', { name: /I understand/ })).not.toBeInTheDocument(),
    )
    expect(api.deleteBook).not.toHaveBeenCalled()
  })

  it('passes deleteFiles=true to api.deleteBook when the book has files', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ filePath: '/library/book.epub' }))
    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('button', { name: 'More' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete book + files…' }))
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Delete book + files' }))

    await waitFor(() => expect(api.deleteBook).toHaveBeenCalledWith(42, true))
  })
})

// Live refresh while an import is in flight (#2423). The #1161 version armed
// on book statuses nothing ever wrote, and its tests passed only on a mocked
// status the server could not produce. This one arms on importInFlight, which
// the server sets from the book's download rows (TestBookGet_ImportInFlight
// pins that side).
describe('BookDetailPage live refresh while an import is in flight (#2423)', () => {
  it('reloads the book every 5s while importInFlight is set, and stops once the import lands', async () => {
    vi.useFakeTimers()
    try {
      vi.mocked(api.getBook)
        .mockResolvedValueOnce(makeBook({ importInFlight: true }))
        .mockResolvedValue(makeBook({ status: 'imported', filePath: '/library/book.epub' }))

      renderBookDetailPage()
      await act(async () => { await vi.advanceTimersByTimeAsync(0) })
      expect(api.getBook).toHaveBeenCalledTimes(1)
      const historyLoads = vi.mocked(api.listHistory).mock.calls.length

      // One tick: the book is reloaded, comes back without the flag, and the
      // history is pulled again so the import shows there too.
      await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      expect(api.getBook).toHaveBeenCalledTimes(2)
      expect(vi.mocked(api.listHistory).mock.calls.length).toBeGreaterThan(historyLoads)

      // Disarmed: nothing more is fetched.
      await act(async () => { await vi.advanceTimersByTimeAsync(15000) })
      expect(api.getBook).toHaveBeenCalledTimes(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not poll a book with no import in flight', async () => {
    vi.useFakeTimers()
    try {
      vi.mocked(api.getBook).mockResolvedValue(makeBook())
      renderBookDetailPage()
      await act(async () => { await vi.advanceTimersByTimeAsync(0) })
      await act(async () => { await vi.advanceTimersByTimeAsync(15000) })
      expect(api.getBook).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })
})

// Regression guard for the File card's two-column grid.
//
// Separating the two tracks with a comma instead of an underscore compiles to
// `grid-template-columns:92px<comma>1fr`, which is invalid CSS — every browser
// drops the declaration and the card silently collapses to a single track. The
// class name still *looks* right in the DOM and the build still succeeds, so
// nothing catches it. jsdom's CSS parser rejects the same value a browser does,
// so round-tripping the arbitrary value through a style declaration reproduces
// the real failure without a build.
//
// NB: the broken class is deliberately not spelled out literally anywhere in
// this repo. Tailwind scans raw source text, comments included, so writing it
// out re-emits the invalid rule into the shipped CSS.
describe('BookDetailPage — File card grid (regression: invalid arbitrary value)', () => {
  // Pull the grid-cols-[…] arbitrary value off the File card and resolve it the
  // way a browser would: assign it, then read back what survived parsing.
  function computedTracks(el: Element): string {
    const cls = Array.from(el.classList).find(c => c.startsWith('grid-cols-['))
    if (!cls) throw new Error(`no grid-cols-[…] class on ${el.className}`)
    const raw = cls.slice('grid-cols-['.length, -1).replace(/_/g, ' ')
    const probe = document.createElement('div')
    probe.style.gridTemplateColumns = raw
    return probe.style.gridTemplateColumns
  }

  it('declares two grid tracks that survive CSS parsing', async () => {
    const { container } = renderBookDetailPage()
    await screen.findByText(resolveKey('bookDetail.fileHeading')!)

    const grid = container.querySelector('[class*="grid-cols-["]')
    expect(grid, 'File card grid element').not.toBeNull()

    const tracks = computedTracks(grid!)
    // A comma in the arbitrary value makes this empty — the browser drops it.
    expect(tracks, 'grid-template-columns was rejected by the CSS parser').not.toBe('')
    expect(tracks.split(/\s+/).filter(Boolean)).toHaveLength(2)
  })

  it('uses underscore, not comma, as the arbitrary-value separator', async () => {
    const { container } = renderBookDetailPage()
    await screen.findByText(resolveKey('bookDetail.fileHeading')!)

    const grid = container.querySelector('[class*="grid-cols-["]')
    expect(grid!.className).not.toMatch(/grid-cols-\[[^\]]*,/)
  })
})

describe('BookDetailPage — header', () => {
  it('surfaces series name and position in the meta row', async () => {
    // series_books has been populated since v0.7.0; the page never showed it.
    vi.mocked(api.listAuthorSeries).mockResolvedValue([
      {
        id: 7,
        foreignSeriesId: 'ol:s7',
        title: 'Discworld',
        description: '',
        monitored: true,
        books: [{ seriesId: 7, bookId: 42, positionInSeries: '3' }],
      },
      // A series the author is in but this book is not — must not appear.
      {
        id: 8,
        foreignSeriesId: 'ol:s8',
        title: 'Long Earth',
        description: '',
        monitored: true,
        books: [{ seriesId: 8, bookId: 99, positionInSeries: '1' }],
      },
    ] as unknown as Awaited<ReturnType<typeof api.listAuthorSeries>>)

    renderBookDetailPage()
    expect(await screen.findByText('Discworld #3')).toBeInTheDocument()
    expect(screen.queryByText(/Long Earth/)).toBeNull()
  })

  it('offers no membership controls when the book is in one series', async () => {
    // Nothing to choose between, so the section would be pure noise (#2525).
    vi.mocked(api.listAuthorSeries).mockResolvedValue([
      {
        id: 7,
        foreignSeriesId: 'ol:s7',
        title: 'Discworld',
        description: '',
        monitored: true,
        books: [{ seriesId: 7, bookId: 42, positionInSeries: '3', primarySeries: true }],
      },
    ] as unknown as Awaited<ReturnType<typeof api.listAuthorSeries>>)

    renderBookDetailPage()
    await screen.findByText('Discworld #3')
    expect(screen.queryByText(resolveKey('bookDetail.series.heading')!)).toBeNull()
  })

  it('lists the series the book was taken out of and restores one where it was (#2554)', async () => {
    vi.mocked(api.listAuthorSeries).mockResolvedValue([
      {
        id: 7,
        foreignSeriesId: 'ol:s7',
        title: 'Discworld',
        description: '',
        monitored: true,
        books: [{ seriesId: 7, bookId: 42, positionInSeries: '3', primarySeries: true }],
      },
    ] as unknown as Awaited<ReturnType<typeof api.listAuthorSeries>>)
    vi.mocked(api.getBookSeriesExclusions).mockResolvedValue([
      { seriesForeignId: 'ol:s8', seriesId: 8, seriesTitle: 'Rincewind', position: '2' },
      // A series that no longer exists has nothing to restore to.
      { seriesForeignId: 'ol:gone', seriesId: 0, seriesTitle: '', position: '' },
    ])
    vi.mocked(api.linkBookToSeries).mockResolvedValue({} as never)

    renderBookDetailPage()
    // One membership, so the section is there only for the kept-out series.
    expect(await screen.findByText(resolveKey('bookDetail.series.keptOutExplainer')!)).toBeInTheDocument()
    expect(screen.queryByText(resolveKey('bookDetail.series.explainer')!)).toBeNull()
    const keptOut = screen.getByRole('list', { name: resolveKey('bookDetail.series.keptOutHeading')! })
    expect(within(keptOut).getAllByRole('listitem')).toHaveLength(1)
    expect(within(keptOut).getByText('Rincewind #2')).toBeInTheDocument()

    // Under 44px on its own, so it carries the touch hit area.
    expect(within(keptOut).getByRole('button', { name: resolveKey('bookDetail.series.restore')! }).className.split(/\s+/)).toContain('touch-target')
    fireEvent.click(within(keptOut).getByRole('button', { name: resolveKey('bookDetail.series.restore')! }))
    // The book already has a primary series, so the restored one is not.
    await waitFor(() => expect(api.linkBookToSeries).toHaveBeenCalledWith(8, { bookId: 42, positionInSeries: '2', primarySeries: false }))
    await waitFor(() => expect(api.getBookSeriesExclusions).toHaveBeenCalledTimes(2))
  })

  it('shows another user the book\'s series without the controls that need an admin', async () => {
    asAnotherUser()
    vi.mocked(api.listAuthorSeries).mockResolvedValue([
      { id: 7, foreignSeriesId: 'ol:s7', title: 'Fjellserien', description: '', monitored: true,
        books: [{ seriesId: 7, bookId: 42, positionInSeries: '1', primarySeries: true }] },
      { id: 8, foreignSeriesId: 'ol:s8', title: 'Havserien', description: '', monitored: true,
        books: [{ seriesId: 8, bookId: 42, positionInSeries: '', primarySeries: false }] },
    ] as unknown as Awaited<ReturnType<typeof api.listAuthorSeries>>)
    vi.mocked(api.getBookSeriesExclusions).mockResolvedValue([
      { seriesForeignId: 'ol:s9', seriesId: 9, seriesTitle: 'Skogserien', position: '2' },
    ])

    renderBookDetailPage()
    const heading = await screen.findByText(resolveKey('bookDetail.series.heading')!)
    const section = heading.closest('section')!
    expect(within(section).getAllByRole('listitem')).toHaveLength(2)
    expect(within(section).queryAllByRole('button')).toHaveLength(0)
    expect(screen.queryByText(resolveKey('bookDetail.series.keptOutExplainer')!)).toBeNull()
  })

  it('says so when restoring a series fails', async () => {
    vi.mocked(api.getBookSeriesExclusions).mockResolvedValue([
      { seriesForeignId: 'ol:s8', seriesId: 8, seriesTitle: 'Rincewind', position: '2' },
    ])
    vi.mocked(api.linkBookToSeries).mockRejectedValue(new Error('series mutations are admin only'))

    renderBookDetailPage()
    const keptOut = await screen.findByRole('list', { name: resolveKey('bookDetail.series.keptOutHeading')! })
    fireEvent.click(within(keptOut).getByRole('button', { name: resolveKey('bookDetail.series.restore')! }))
    expect(await screen.findByText('series mutations are admin only')).toBeInTheDocument()
  })

  it('names the series the renamer uses and lets you change it', async () => {
    // #2525: two primary rows meant the renamer picked one by query-plan order
    // and nothing on the page said which, or let the user say otherwise.
    const memberships = [
      {
        id: 7,
        foreignSeriesId: 'hc-series:kdt',
        title: "King's Dark Tidings",
        description: '',
        monitored: true,
        books: [{ seriesId: 7, bookId: 42, positionInSeries: '1', primarySeries: true }],
      },
      {
        id: 8,
        foreignSeriesId: 'hc-series:universe',
        title: "King's Dark Tidings Universe",
        description: '',
        monitored: true,
        books: [{ seriesId: 8, bookId: 42, positionInSeries: '', primarySeries: false }],
      },
    ]
    vi.mocked(api.listAuthorSeries).mockResolvedValue(
      memberships as unknown as Awaited<ReturnType<typeof api.listAuthorSeries>>,
    )
    vi.mocked(api.setPrimarySeriesForBook).mockResolvedValue(
      {} as Awaited<ReturnType<typeof api.setPrimarySeriesForBook>>,
    )

    renderBookDetailPage()
    const heading = await screen.findByText(resolveKey('bookDetail.series.heading')!)
    const section = heading.closest('section')!
    const rows = within(section).getAllByRole('listitem')
    expect(rows).toHaveLength(2)
    // The primary one is labelled and offers no promote button.
    expect(within(rows[0]).getByText(resolveKey('bookDetail.series.namesFiles')!)).toBeInTheDocument()
    expect(
      within(rows[0]).queryByRole('button', { name: resolveKey('bookDetail.series.useForNaming')! }),
    ).toBeNull()

    fireEvent.click(
      within(rows[1]).getByRole('button', { name: resolveKey('bookDetail.series.useForNaming')! }),
    )
    await waitFor(() => expect(api.setPrimarySeriesForBook).toHaveBeenCalledWith(8, 42))
  })

  it('removes a single membership behind a confirmation, without touching the book', async () => {
    vi.mocked(api.listAuthorSeries).mockResolvedValue([
      {
        id: 7,
        foreignSeriesId: 'hc-series:kdt',
        title: "King's Dark Tidings",
        description: '',
        monitored: true,
        books: [{ seriesId: 7, bookId: 42, positionInSeries: '1', primarySeries: true }],
      },
      {
        id: 8,
        foreignSeriesId: 'hc-series:universe',
        title: "King's Dark Tidings Universe",
        description: '',
        monitored: true,
        books: [{ seriesId: 8, bookId: 42, positionInSeries: '', primarySeries: false }],
      },
    ] as unknown as Awaited<ReturnType<typeof api.listAuthorSeries>>)
    vi.mocked(api.removeBookFromSeries).mockResolvedValue(
      undefined as Awaited<ReturnType<typeof api.removeBookFromSeries>>,
    )

    renderBookDetailPage()
    const heading = await screen.findByText(resolveKey('bookDetail.series.heading')!)
    const section = heading.closest('section')!
    const rows = within(section).getAllByRole('listitem')
    fireEvent.click(within(rows[1]).getByRole('button', { name: resolveKey('bookDetail.series.remove')! }))

    const dialog = await screen.findByTestId('confirm-dialog')
    expect(within(dialog).getByText("King's Dark Tidings Universe")).toBeInTheDocument()
    fireEvent.click(within(dialog).getByRole('button', { name: resolveKey('bookDetail.series.remove')! }))
    await waitFor(() => expect(api.removeBookFromSeries).toHaveBeenCalledWith(8, 42))
    expect(api.deleteBook).not.toHaveBeenCalled()
  })

  it('renders no series row when the book is in none', async () => {
    vi.mocked(api.listAuthorSeries).mockResolvedValue([])
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.queryByText(/#\d/)).toBeNull()
  })

  it('survives the series lookup failing', async () => {
    vi.mocked(api.listAuthorSeries).mockRejectedValue(new Error('boom'))
    renderBookDetailPage()
    // The page still renders; series is simply absent.
    expect(
      await screen.findByRole('heading', { name: 'The Final Empire' }),
    ).toBeInTheDocument()
    expect(screen.queryByText(/#\d/)).toBeNull()
  })

  it('puts Edit in the header, not the File card', async () => {
    renderBookDetailPage()
    const edit = await screen.findByRole('button', { name: /Edit/ })
    const fileHeading = screen.getByText(resolveKey('bookDetail.fileHeading')!)
    // Edit edits metadata, so it must sit above the File section in the DOM.
    expect(
      edit.compareDocumentPosition(fileHeading) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy()
  })

  // Deleting the book used to own a "Danger zone" section: a heading, a
  // rose-tinted full-width card and the page's only solid red button, for one
  // action. AuthorDetailPage has always carried the equivalent Delete as a
  // danger item in its More menu, so the two pages disagreed and the book page
  // shouted. It now matches: red TEXT in the menu, no solid red anywhere on the
  // page itself, and the solid red kept for the confirm dialog, which is where
  // the decision is actually made.
  it('carries Delete book as a danger menu item, with no solid red on the page', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ filePath: '/library/book.epub' }))
    renderBookDetailPage()

    await screen.findByTestId('file-group-ebook')
    expect(document.querySelector('.bg-red-600')).toBeNull()

    fireEvent.click(within(screen.getByTestId('file-section-actions')).getByRole('button', { name: 'More' }))
    const deleteBook = await screen.findByRole('menuitem', { name: 'Delete book + files…' })
    expect(deleteBook.className).toContain('text-danger')
    expect(deleteBook.className).not.toContain('bg-red-600')
  })

  // The section is gone, not restyled. A heading that names a zone is the thing
  // that made one action look like a region of the page.
  it('no longer renders a Danger zone heading', async () => {
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'File' })
    expect(screen.queryByRole('heading', { name: /Danger zone/i })).toBeNull()
  })
})

// #1707: the page never said which provider its metadata came from, so with
// OpenLibrary, Hardcover, Google Books and DNB all in play a user could not
// tell what record they were looking at or whether to re-bind. The identifier
// is the requirement and it has to be copyable; a link out is a bonus for the
// providers whose public URL can be built from the stored id.
describe('BookDetailPage metadata source (#1707)', () => {
  it('names the provider and shows the id it is bound to', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ foreignBookId: 'hc:12345', metadataProvider: 'hardcover' }),
    )
    renderBookDetailPage()

    const list = await screen.findByTestId('metadata-source-list')
    expect(within(list).getByText('Hardcover')).toBeInTheDocument()
    expect(within(list).getByText('hc:12345')).toBeInTheDocument()
  })

  // #3144: BnF's Licence Ouverte asks for the source and the date.
  it('credits the BnF with the date its record was retrieved', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        foreignBookId: 'bnf:cb48780493c', metadataProvider: 'bnf',
        createdAt: '2026-10-02T09:00:00Z', lastMetadataRefreshAt: '2026-10-09T18:30:00Z',
      }),
    )
    renderBookDetailPage()

    const credit = await screen.findByTestId('bnf-source-credit')
    expect(credit.textContent).toBe('Data from the BnF, Licence Ouverte / Open Licence 2.0, retrieved 2026-10-09')
  })

  // #4479: BNE asks for the source and the retrieval date.
  it('credits the BNE with the date its record was retrieved', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        foreignBookId: 'bne:991000717389708606', metadataProvider: 'bne',
        createdAt: '2026-12-01T09:00:00Z', lastMetadataRefreshAt: '2026-12-15T18:30:00Z',
      }),
    )
    renderBookDetailPage()

    const credit = await screen.findByTestId('bne-source-credit')
    expect(credit.textContent).toBe('Origen de los datos: Biblioteca Nacional de España (CC0 1.0), retrieved 2026-12-15')
    expect(screen.queryByTestId('bnf-source-credit')).toBeNull()
  })

  it('shows no BnF credit on a book from another provider', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ foreignBookId: 'OL27448W', metadataProvider: 'openlibrary', createdAt: '2026-10-02T09:00:00Z' }),
    )
    renderBookDetailPage()

    await screen.findByTestId('metadata-source-list')
    expect(screen.queryByTestId('bnf-source-credit')).toBeNull()
  })

  it('falls back to the foreign-id prefix when the provider column is empty', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ foreignBookId: 'dnb:1234567890', metadataProvider: '' }),
    )
    renderBookDetailPage()

    const list = await screen.findByTestId('metadata-source-list')
    expect(within(list).getByText('DNB')).toBeInTheDocument()
    expect(within(list).getByText('dnb:1234567890')).toBeInTheDocument()
  })

  it('copies an id to the clipboard', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ foreignBookId: 'OL27448W', metadataProvider: 'openlibrary' }),
    )
    renderBookDetailPage()

    const list = await screen.findByTestId('metadata-source-list')
    await act(async () => {
      fireEvent.click(within(list).getByRole('button', { name: 'Copy OL27448W' }))
    })

    expect(navigator.clipboard.writeText).toHaveBeenCalledWith('OL27448W')
    await waitFor(() => expect(within(list).getByText('Copied')).toBeInTheDocument())
  })

  it('links out only for a provider whose public URL is constructible', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ foreignBookId: 'OL27448W', metadataProvider: 'openlibrary' }),
    )
    renderBookDetailPage()

    const list = await screen.findByTestId('metadata-source-list')
    expect(within(list).getByRole('link', { name: /View on OpenLibrary/ })).toHaveAttribute(
      'href',
      'https://openlibrary.org/works/OL27448W',
    )
  })

  it('uploads a cover picked from the book page (#3017)', async () => {
    const file = new File([new Uint8Array([0x89, 0x50, 0x4e, 0x47])], 'cover.png', { type: 'image/png' })
    vi.mocked(api.uploadBookCover).mockResolvedValue(makeBook({ imageUrl: '/api/v1/images?url=covers%3A%2F%2Fabc' }))
    renderBookDetailPage()
    const input = await screen.findByLabelText('Upload cover')
    fireEvent.change(input, { target: { files: [file] } })
    await waitFor(() => expect(api.uploadBookCover).toHaveBeenCalledWith(42, file))
    expect(await screen.findByRole('img', { name: makeBook().title })).toHaveAttribute('src', '/api/v1/images?url=covers%3A%2F%2Fabc')
    // With a cover in place the same control offers to change it.
    expect(screen.getByLabelText('Change cover')).toBeInTheDocument()
  })

  it('gives the cover upload control a touch sized hit area', async () => {
    renderBookDetailPage()
    const input = await screen.findByLabelText('Upload cover')
    expect(input.closest('label')).toHaveClass('touch-target')
  })

  it('says why a cover upload was refused', async () => {
    vi.mocked(api.uploadBookCover).mockRejectedValue(new Error('send a JPEG, PNG, WebP or GIF image'))
    renderBookDetailPage()
    fireEvent.change(await screen.findByLabelText('Upload cover'), { target: { files: [new File(['x'], 'notes.txt')] } })
    expect(await screen.findByText('send a JPEG, PNG, WebP or GIF image')).toBeInTheDocument()
    expect(screen.getByLabelText('Upload cover')).not.toBeDisabled()
  })

  it('keeps an ambiguous numeric Hardcover id visible without linking it', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ foreignBookId: 'hc:12345', metadataProvider: 'hardcover' }),
    )
    renderBookDetailPage()

    const list = await screen.findByTestId('metadata-source-list')
    expect(within(list).getByText('hc:12345')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Links' })).not.toBeInTheDocument()
  })

  // The identity map from #1705 is what makes "which record am I looking at"
  // answerable when the same book has been resolved through two providers.
  it('lists every other provider id the same book is known by', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        foreignBookId: 'OL27448W',
        metadataProvider: 'openlibrary',
        identifiers: [
          {
            bookId: 42,
            provider: 'openlibrary',
            foreignBookId: 'OL27448W',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
          {
            bookId: 42,
            provider: 'hardcover',
            foreignBookId: 'hc:12345',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
        ],
      }),
    )
    renderBookDetailPage()

    const list = await screen.findByTestId('metadata-source-list')
    const rows = within(list).getAllByRole('listitem')
    // The primary id is not repeated even though the map also carries it.
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByText('OpenLibrary')).toBeInTheDocument()
    expect(within(rows[0]).getByText('Current')).toBeInTheDocument()
    expect(within(rows[1]).getByText('Hardcover')).toBeInTheDocument()
    expect(within(rows[1]).getByText('hc:12345')).toBeInTheDocument()
    expect(within(rows[1]).queryByText('Current')).not.toBeInTheDocument()
  })

  it('shows trustworthy upstream links in an operable disclosure', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({
        foreignBookId: 'OL27448W',
        metadataProvider: 'openlibrary',
        identifiers: [
          {
            bookId: 42,
            provider: 'hardcover',
            foreignBookId: 'hc:project-hail-mary',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
          {
            bookId: 42,
            provider: 'dnb',
            foreignBookId: 'dnb:1234567890',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
          {
            bookId: 42,
            provider: 'audiobookshelf',
            foreignBookId: 'abs:local-item',
            createdAt: '2026-01-01T00:00:00Z',
            updatedAt: '2026-01-01T00:00:00Z',
          },
        ],
      }),
    )
    renderBookDetailPage()

    const trigger = await screen.findByRole('button', { name: 'Links' })
    expect(trigger).not.toHaveAttribute('aria-haspopup')
    expect(trigger).toHaveAttribute('aria-controls')
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    fireEvent.pointerEnter(trigger.parentElement!, { pointerType: 'mouse' })
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    fireEvent.pointerDown(document.body)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    fireEvent.pointerEnter(trigger.parentElement!, { pointerType: 'mouse' })
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    fireEvent.click(trigger)
    fireEvent.pointerLeave(trigger.parentElement!, { pointerType: 'mouse' })
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    fireEvent.pointerEnter(trigger.parentElement!, { pointerType: 'mouse' })
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    fireEvent.pointerLeave(trigger.parentElement!, { pointerType: 'mouse' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    fireEvent.pointerDown(document.body)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    fireEvent.focus(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(trigger)
    expect(trigger).toHaveAttribute('aria-expanded', 'true')
    const menu = screen.getByTestId('book-links-menu')
    expect(trigger).toHaveAttribute('aria-controls', menu.id)
    expect(menu).not.toHaveAttribute('hidden')
    const links = within(menu).getAllByRole('link')
    expect(links).toHaveLength(3)
    expect(within(menu).getByRole('link', { name: /View on OpenLibrary/ })).toHaveAttribute(
      'href',
      'https://openlibrary.org/works/OL27448W',
    )
    expect(within(menu).getByRole('link', { name: /View on Hardcover/ })).toHaveAttribute(
      'href',
      'https://hardcover.app/books/project-hail-mary',
    )
    const dnb = within(menu).getByRole('link', { name: /View on DNB/ })
    expect(dnb).toHaveAttribute('href', 'https://d-nb.info/1234567890')
    expect(dnb).toHaveAttribute('target', '_blank')
    expect(dnb).toHaveAttribute('rel', 'noopener noreferrer')
    fireEvent.keyDown(dnb, { key: 'Escape' })
    expect(trigger).toHaveAttribute('aria-expanded', 'false')
    expect(menu).toHaveAttribute('hidden')
    expect(trigger).toHaveFocus()
  })

  it('hides the Links control when no trustworthy upstream URL exists', async () => {
    vi.mocked(api.getBook).mockResolvedValue(
      makeBook({ foreignBookId: 'abs:local-item', metadataProvider: 'audiobookshelf' }),
    )
    renderBookDetailPage()

    await screen.findByTestId('metadata-source-list')
    expect(screen.queryByRole('button', { name: 'Links' })).not.toBeInTheDocument()
  })
})

describe('BookDetailPage — monitor toggle (#2417)', () => {
  it('renders a switch carrying the monitored state', async () => {
    renderBookDetailPage()
    // Named by its visible text; the state is aria-checked, the action the tooltip.
    const toggle = await screen.findByRole('switch', { name: 'Monitored' })
    expect(toggle).toHaveAttribute('aria-checked', 'true')
    expect(toggle).toHaveAttribute('title', 'Unmonitor')
  })

  it('unmonitors a monitored book and reflects it in the status badge', async () => {
    renderBookDetailPage()

    fireEvent.click(await screen.findByRole('switch', { name: 'Monitored' }))

    await waitFor(() => expect(api.updateBook).toHaveBeenCalledWith(42, { monitored: false }))
    expect(await screen.findByRole('switch', { name: 'Monitored' })).toHaveAttribute('aria-checked', 'false')
    expect(screen.getByText('Not monitored')).toBeInTheDocument()
  })

  it('monitors an unmonitored book', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ monitored: false }))
    renderBookDetailPage()

    const toggle = await screen.findByRole('switch', { name: 'Monitored' })
    expect(toggle).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(toggle)

    await waitFor(() => expect(api.updateBook).toHaveBeenCalledWith(42, { monitored: true }))
    expect(await screen.findByRole('switch', { name: 'Monitored' })).toHaveAttribute('aria-checked', 'true')
  })

  it('disables the switch while the update is in flight, so one click sends one PUT', async () => {
    let settle: ((book: Book) => void) | undefined
    vi.mocked(api.updateBook).mockImplementation(() => new Promise<Book>(resolve => { settle = resolve }))

    renderBookDetailPage()
    const toggle = await screen.findByRole('switch', { name: 'Monitored' })
    fireEvent.click(toggle)

    await waitFor(() => expect(toggle).toBeDisabled())
    fireEvent.click(toggle)
    expect(api.updateBook).toHaveBeenCalledTimes(1)

    await act(async () => { settle?.(makeBook({ monitored: false })) })
    expect(await screen.findByRole('switch', { name: 'Monitored' })).toBeEnabled()
  })
})

describe('BookDetailPage — Previous/Next navigation (#2548, book side)', () => {
  it('hides the controls when there is no router state at all (opened from Wanted, a search result, or after a refresh)', async () => {
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.queryByLabelText('Previous book')).toBeNull()
    expect(screen.queryByLabelText('Next book')).toBeNull()
  })

  it('renders Previous/Next from router state and follows Next to the right id, carrying the chain state', async () => {
    let lastLocation = ''
    let capturedState: unknown
    vi.mocked(api.getBook).mockImplementation((id: number) =>
      Promise.resolve(makeBook({ id, title: id === 42 ? 'The Final Empire' : 'The Well of Ascension' })))
    renderBookDetailPage(
      { pathname: '/book/42', state: { ids: [40, 42, 43, 44, 45], index: 1, hopDepth: 1 } },
      loc => { lastLocation = loc },
      s => { capturedState = s },
    )
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByLabelText('Next book'))

    await waitFor(() => expect(lastLocation).toBe('/book/43'))
    await screen.findByRole('heading', { name: 'The Well of Ascension' })
    // index moves 1 -> 2 and hopDepth increments 1 -> 2 — the actual payload
    // the next hop's Previous/Next links will carry, not just where we landed.
    expect(capturedState).toEqual({ ids: [40, 42, 43, 44, 45], index: 2, hopDepth: 2 })
  })

  it('follows Previous to the right id, carrying the chain state (Previous is a separate code path from Next)', async () => {
    let lastLocation = ''
    let capturedState: unknown
    vi.mocked(api.getBook).mockImplementation((id: number) =>
      Promise.resolve(makeBook({ id, title: id === 42 ? 'The Final Empire' : 'Mistborn Prequel' })))
    renderBookDetailPage(
      { pathname: '/book/42', state: { ids: [40, 42, 43, 44, 45], index: 1, hopDepth: 1 } },
      loc => { lastLocation = loc },
      s => { capturedState = s },
    )
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByLabelText('Previous book'))

    await waitFor(() => expect(lastLocation).toBe('/book/40'))
    await screen.findByRole('heading', { name: 'Mistborn Prequel' })
    expect(capturedState).toEqual({ ids: [40, 42, 43, 44, 45], index: 0, hopDepth: 2 })
  })

  it('hides Previous at the first position and shows only Next', async () => {
    renderBookDetailPage({ pathname: '/book/42', state: { ids: [42, 43], index: 0 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.queryByLabelText('Previous book')).toBeNull()
    expect(screen.getByLabelText('Next book')).toBeInTheDocument()
  })

  it('hides Next at the last position and shows only Previous', async () => {
    renderBookDetailPage({ pathname: '/book/42', state: { ids: [41, 42], index: 1 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.getByLabelText('Previous book')).toBeInTheDocument()
    expect(screen.queryByLabelText('Next book')).toBeNull()
  })

  it('hides the controls for a single-book list (both ends null)', async () => {
    renderBookDetailPage({ pathname: '/book/42', state: { ids: [42], index: 0 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.queryByLabelText('Previous book')).toBeNull()
    expect(screen.queryByLabelText('Next book')).toBeNull()
  })

  it('ignores state that does not match this book (stale browser back/forward state)', async () => {
    // ids[index] is 99, not 42 — a mismatch that must be treated as no
    // navigation info rather than pointing at the wrong neighbour.
    renderBookDetailPage({ pathname: '/book/42', state: { ids: [98, 99, 100], index: 1 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })
    expect(screen.queryByLabelText('Previous book')).toBeNull()
    expect(screen.queryByLabelText('Next book')).toBeNull()
  })

  it('Back uses browser history with a neutral label inside a Previous/Next chain, since there is no single canonical list to jump to', async () => {
    let lastLocation = ''
    renderBookDetailPage(
      ['/author/7', { pathname: '/book/42', state: { ids: [40, 42, 43], index: 1 } }],
      loc => { lastLocation = loc },
    )
    await screen.findByRole('heading', { name: 'The Final Empire' })

    const backButton = screen.getByRole('button', { name: '← Back' })
    expect(screen.queryByRole('link', { name: '← Books' })).toBeNull()
    fireEvent.click(backButton)

    await waitFor(() => expect(lastLocation).toBe('/author/7'))
  })

  // Series, the dashboard and library search link to a book without list
  // state. Back must return to that page, not jump to /books (#4663).
  it.each([
    ['series', '/series/3'],
    ['library search', '/search?q=empire'],
    ['dashboard', '/'],
  ])('Back returns to the %s page a book was opened from without list state', async (_name, origin) => {
    let lastLocation = ''
    // An earlier entry too, so going back more than one step would show.
    renderBookDetailPage(['/settings', origin, '/book/42'], loc => { lastLocation = loc })
    await screen.findByRole('heading', { name: 'The Final Empire' })

    expect(screen.queryByRole('link', { name: '← Books' })).toBeNull()
    const back = screen.getByRole('button', { name: '← Back' })
    expect(back).toHaveClass('touch-target')
    fireEvent.click(back)

    await waitFor(() => expect(lastLocation).toBe(origin))
  })

  it('falls back to a real /books link when opened directly with no history state', async () => {
    let lastLocation = ''
    renderBookDetailPage(
      '/book/42',
      loc => { lastLocation = loc },
    )
    await screen.findByRole('heading', { name: 'The Final Empire' })

    const booksLink = screen.getByRole('link', { name: '← Books' })
    expect(booksLink).toHaveAttribute('href', '/books')
    expect(screen.queryByRole('button', { name: '← Back' })).toBeNull()

    fireEvent.click(booksLink)
    await waitFor(() => expect(lastLocation).toBe('/books'))
  })

  it('Back skips the entire Previous/Next chain in one jump, not just the immediately previous book, after several hops', async () => {
    let lastLocation = ''
    vi.mocked(api.getBook).mockImplementation((id: number) => Promise.resolve(makeBook({
      id,
      title: id === 42 ? 'The Final Empire' : id === 43 ? 'The Well of Ascension' : 'The Hero of Ages',
    })))
    // History: /books (index 0), then two real hops in via Next (indices 1
    // and 2) before landing here — hopDepth on the current page reflects
    // that depth, and Back must walk back all of it in a single navigate(),
    // not just the one entry a plain navigate(-1) would undo.
    renderBookDetailPage(
      ['/books', { pathname: '/book/42', state: { ids: [42, 43, 44], index: 0, hopDepth: 1 } }],
      loc => { lastLocation = loc },
    )
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByLabelText('Next book'))
    await screen.findByRole('heading', { name: 'The Well of Ascension' })

    fireEvent.click(screen.getByLabelText('Next book'))
    await screen.findByRole('heading', { name: 'The Hero of Ages' })

    fireEvent.click(screen.getByRole('button', { name: '← Back' }))

    // Without hopDepth, navigate(-1) would only undo the last hop, landing
    // back on "The Well of Ascension" — one book short of the list.
    await waitFor(() => expect(lastLocation).toBe('/books'))
  })

  it('clears stale search results from the previous book after Next, proving the key-remount actually resets state', async () => {
    vi.mocked(api.getBook).mockImplementation((id: number) =>
      Promise.resolve(makeBook({ id, title: id === 42 ? 'The Final Empire' : 'The Well of Ascension' })))
    vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [makeResult({ guid: 'r1', title: 'A Result For Book 42' })],
      debug: null,
    })

    renderBookDetailPage({ pathname: '/book/42', state: { ids: [42, 43], index: 0 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByRole('button', { name: /Search ebook indexers/ }))
    expect(await screen.findByText('A Result For Book 42')).toBeInTheDocument()

    fireEvent.click(screen.getByLabelText('Next book'))
    await screen.findByRole('heading', { name: 'The Well of Ascension' })

    // Without the remount, `results` would still hold book 42's search hit.
    expect(screen.queryByText('A Result For Book 42')).not.toBeInTheDocument()
  })

  // The load effect's own setAsinDraft(b.asin || '') on every id change would
  // mask a removed key={id} here — asinDraft resets whether or not the page
  // remounts, so this doesn't actually prove the remount does anything.
  it('clears a typed ASIN draft from the previous book after Next (remount resets more than just search results)', async () => {
    vi.mocked(api.getBook).mockImplementation((id: number) => Promise.resolve(makeBook({
      id,
      title: id === 42 ? 'The Final Empire' : 'The Well of Ascension',
      mediaType: 'audiobook',
    })))

    renderBookDetailPage({ pathname: '/book/42', state: { ids: [42, 43], index: 0 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })

    const asinInput = screen.getByLabelText('ASIN (Audible identifier)') as HTMLInputElement
    // The placeholder reads as an example, not as this book's ASIN (#4667).
    expect(asinInput).toHaveAttribute('placeholder', 'for example, B08GB58KD5')
    // An ASIN is an uppercase code, not a word to correct.
    expect(asinInput).toHaveAttribute('autocapitalize', 'characters')
    expect(asinInput).toHaveAttribute('autocorrect', 'off')
    expect(asinInput).toHaveAttribute('spellcheck', 'false')
    fireEvent.change(asinInput, { target: { value: 'B0DRAFTVALUE' } })
    expect(asinInput).toHaveValue('B0DRAFTVALUE')

    fireEvent.click(screen.getByLabelText('Next book'))
    await screen.findByRole('heading', { name: 'The Well of Ascension' })

    // Without the remount, asinDraft would still hold book 42's typed value.
    expect(screen.getByLabelText('ASIN (Audible identifier)')).toHaveValue('')
  })

  // Unlike asinDraft above, nothing in the load effect touches `error` on a
  // successful load — it's only ever cleared by the action that set it. If
  // key={id} were removed, book 43's page would render with book 42's stale
  // save-failure banner still up, since nothing else resets it.
  it('clears a failed-save error banner from the previous book after Next', async () => {
    vi.mocked(api.getBook).mockImplementation((id: number) =>
      Promise.resolve(makeBook({ id, title: id === 42 ? 'The Final Empire' : 'The Well of Ascension' })))
    vi.mocked(api.updateBook).mockRejectedValue(new Error('Save failed'))

    renderBookDetailPage({ pathname: '/book/42', state: { ids: [42, 43], index: 0 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByRole('switch', { name: 'Monitored' }))
    expect(await screen.findByText('Save failed')).toBeInTheDocument()

    fireEvent.click(screen.getByLabelText('Next book'))
    await screen.findByRole('heading', { name: 'The Well of Ascension' })

    // Without the remount, the banner from book 42's failed save would still
    // be showing here — the load effect never clears `error` on success.
    expect(screen.queryByText('Save failed')).not.toBeInTheDocument()
  })

  // The nav row used to sit below the loading/not-found early returns, so a
  // book deleted since the list loaded stranded the visitor on "Book not
  // found" with no way out except a manual URL edit.
  it('keeps Back and Previous/Next available when the current book in the chain is not found', async () => {
    vi.mocked(api.getBook).mockImplementation((id: number) =>
      id === 43 ? Promise.reject(new ApiError(404, { error: 'not found' }, 'Not Found')) : Promise.resolve(makeBook({ id })))

    renderBookDetailPage({ pathname: '/book/43', state: { ids: [42, 43, 44], index: 1, hopDepth: 1 } })

    await screen.findByText('Book not found')
    expect(screen.getByRole('button', { name: '← Back' })).toBeInTheDocument()
    expect(screen.getByLabelText('Previous book')).toBeInTheDocument()
    expect(screen.getByLabelText('Next book')).toBeInTheDocument()
  })

  it('shows a hint and a link back to Books for a missing book (#4762)', async () => {
    vi.mocked(api.getBook).mockRejectedValue(new ApiError(404, { error: 'not found' }, 'Not Found'))
    renderBookDetailPage({ pathname: '/book/43' })
    expect(await screen.findByText('Book not found')).toBeInTheDocument()
    expect(screen.getByText(/deleted, or the link may be wrong/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Back to Books' })).toHaveAttribute('href', '/books')
  })

  it('treats a 400 for the id as not found (#4762)', async () => {
    vi.mocked(api.getBook).mockRejectedValue(new ApiError(400, { error: 'invalid id' }, 'Bad Request'))
    renderBookDetailPage({ pathname: '/book/43' })
    expect(await screen.findByText('Book not found')).toBeInTheDocument()
  })

  it('keeps the loading line while a 401 sends the browser to login (#4762)', async () => {
    vi.mocked(api.getBook).mockRejectedValue(new Error('unauthorized'))
    renderBookDetailPage({ pathname: '/book/43' })
    await waitFor(() => expect(api.getBook).toHaveBeenCalled())
    await act(async () => { await Promise.resolve() })
    expect(screen.getByText('Loading…')).toBeInTheDocument()
    expect(screen.queryByText('Could not load this book')).toBeNull()
    expect(screen.queryByText('Book not found')).toBeNull()
  })

  it('offers Retry on a load failure and refetches (#4762)', async () => {
    vi.mocked(api.getBook)
      .mockRejectedValueOnce(new ApiError(502, { error: 'bad gateway' }, 'Bad Gateway'))
      .mockResolvedValue(makeBook({ id: 43, title: 'Recovered Book' }))
    renderBookDetailPage({ pathname: '/book/43' })
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    expect(await screen.findByRole('heading', { name: 'Recovered Book' })).toBeInTheDocument()
    expect(api.getBook).toHaveBeenCalledTimes(2)
  })

  it('does not call a server failure "not found" (#4762)', async () => {
    vi.mocked(api.getBook).mockRejectedValue(new ApiError(500, { error: 'database is locked' }, 'Internal Server Error'))
    renderBookDetailPage({ pathname: '/book/43' })
    expect(await screen.findByText('Could not load this book')).toBeInTheDocument()
    expect(screen.getByText('database is locked')).toBeInTheDocument()
    expect(screen.queryByText('Book not found')).toBeNull()
  })

  // The loading branch is the one every single hop passes through (briefly),
  // unlike not-found above which only hits on a deleted book — so this is the
  // common case the reordered nav row actually fixes.
  it('keeps Back and Previous/Next available while the next book is still loading', async () => {
    let settle: ((book: Book) => void) | undefined
    vi.mocked(api.getBook)
      .mockResolvedValueOnce(makeBook({ id: 42 }))
      .mockImplementationOnce(() => new Promise<Book>(resolve => { settle = resolve }))

    renderBookDetailPage({ pathname: '/book/42', state: { ids: [42, 43, 44], index: 0 } })
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByLabelText('Next book'))

    expect(await screen.findByText('Loading…')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '← Back' })).toBeInTheDocument()
    expect(screen.getByLabelText('Previous book')).toBeInTheDocument()
    expect(screen.getByLabelText('Next book')).toBeInTheDocument()

    await act(async () => { settle?.(makeBook({ id: 43, title: 'The Well of Ascension' })) })
    await screen.findByRole('heading', { name: 'The Well of Ascension' })
  })
})

// #2668 (ThatDeltaGuy): the book page's only search button is the interactive
// one (POST /book/{id}/search returns releases and never grabs), so there was
// no way to fire the automatic search for a single book. The automatic path is
// scheduler.SearchAndGrabBook, reachable from the API only through
// POST /book/bulk with action "search", which already checks ownership and
// already refuses with code auto_grab_disabled when the global switch is off.
describe('BookDetailPage automatic search (#2668)', () => {
  const autoLabel = translate('bookDetail.autoSearch')

  it('offers an automatic search alongside the interactive one', async () => {
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    expect(screen.getByRole('button', { name: new RegExp(translate('bookDetail.searchEbookIndexers')) })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: new RegExp(autoLabel) })).toBeInTheDocument()
  })

  it('runs the automatic path for this book and not the interactive one', async () => {
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))

    await waitFor(() => expect(api.searchBookAutomatic).toHaveBeenCalledWith(42))
    expect(api.searchBook).not.toHaveBeenCalled()
    expect(await screen.findByText(translate('bookDetail.autoSearchStarted'))).toBeInTheDocument()
  })

  it('says nothing was searched when automatic grabbing is off', async () => {
    vi.mocked(api.searchBookAutomatic).mockResolvedValue({
      results: { '42': { ok: false, code: 'auto_grab_disabled', error: 'automatic grabbing is disabled' } },
    })

    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))

    expect(await screen.findByText(translate('search.autoGrabDisabledSingleBook'))).toBeInTheDocument()
    // Never both: a refusal must not also read as a started search.
    expect(screen.queryByText(translate('bookDetail.autoSearchStarted'))).toBeNull()
    // The refusal names the tab the switch actually lives on, and points at
    // the interactive button on this very page rather than telling the reader
    // to open a single book, which is where they already are.
    expect(translate('search.autoGrabDisabledSingleBook')).toContain('Metadata Profiles')
  })

  // #4656: no enabled download client. The automatic search is refused with
  // its own message, and the interactive search still works, because a
  // catalogue only install searches by hand.
  it('says no download client is enabled, and leaves the interactive search usable', async () => {
    vi.mocked(api.searchBookAutomatic).mockResolvedValue({
      results: { '42': { ok: false, code: 'no_download_client', error: 'no download client is enabled' } },
    })

    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))

    expect(await screen.findByText(translate('search.noDownloadClientSingleBook'))).toBeInTheDocument()
    expect(screen.queryByText(translate('bookDetail.autoSearchStarted'))).toBeNull()
    expect(screen.queryByText(translate('search.autoGrabDisabledSingleBook'))).toBeNull()
    expect(translate('search.noDownloadClientSingleBook')).toContain('Settings, Download Clients')

    const manual = screen.getByRole('button', { name: new RegExp(translate('bookDetail.searchEbookIndexers')) })
    expect(manual).toBeEnabled()
    fireEvent.click(manual)
    await waitFor(() => expect(api.searchBook).toHaveBeenCalled())
  })

  // #4656 review: the client outcomes land only after every indexer answered,
  // usually after the short wait behind the button. The run is then watched
  // in the background and "started" is replaced when it ends.
  describe('watching a run that outlasts the button wait', () => {
    // getSearchRun answers "running" until 5 s of (fake) time have passed.
    const finishAfter5s = (outcome: string) => {
      const t0 = Date.now()
      vi.mocked(api.searchBookAutomatic).mockResolvedValue({ results: { '42': { ok: true, queued: true, runId: 'r1' } } })
      vi.mocked(api.getSearchRun).mockImplementation(async () => (
        Date.now() - t0 < 5000
          ? { id: 'r1', state: 'running', bookId: 42, indexers: 2 }
          : { id: 'r1', state: 'finished', bookId: 42, indexers: 2, outcome }
      ))
    }
    const start = async () => {
      const view = renderBookDetailPage()
      await act(async () => { await vi.advanceTimersByTimeAsync(0) })
      fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))
      // The three looks behind the button: still running.
      await act(async () => { await vi.advanceTimersByTimeAsync(1000) })
      expect(screen.getByText(translate('bookDetail.autoSearchStarted'))).toBeInTheDocument()
      return view
    }

    it.each([
      ['no download client for protocol', 'bookDetail.autoSearchNoClientForProtocol'],
      ['no eligible download client for media type', 'bookDetail.autoSearchNoClientForFormat'],
    ])('replaces "started" when the run ends after 5 s with %s', async (outcome, key) => {
      vi.useFakeTimers()
      try {
        finishAfter5s(outcome)
        await start()
        await act(async () => { await vi.advanceTimersByTimeAsync(6000) })
        expect(screen.getByText(translate(key))).toBeInTheDocument()
        expect(screen.queryByText(translate('bookDetail.autoSearchStarted'))).toBeNull()
        // Finished: no more looks.
        const calls = vi.mocked(api.getSearchRun).mock.calls.length
        await act(async () => { await vi.advanceTimersByTimeAsync(20000) })
        expect(api.getSearchRun).toHaveBeenCalledTimes(calls)
      } finally {
        vi.useRealTimers()
      }
    })

    it('stops watching when the page unmounts', async () => {
      vi.useFakeTimers()
      try {
        finishAfter5s('no download client for protocol')
        const view = await start()
        const calls = vi.mocked(api.getSearchRun).mock.calls.length
        view.unmount()
        await act(async () => { await vi.advanceTimersByTimeAsync(70000) })
        expect(api.getSearchRun).toHaveBeenCalledTimes(calls)
      } finally {
        vi.useRealTimers()
      }
    })

    it('stops watching when an interactive search starts', async () => {
      vi.useFakeTimers()
      try {
        finishAfter5s('no download client for protocol')
        await start()
        const calls = vi.mocked(api.getSearchRun).mock.calls.length
        fireEvent.click(screen.getByRole('button', { name: new RegExp(translate('bookDetail.searchEbookIndexers')) }))
        await act(async () => { await vi.advanceTimersByTimeAsync(70000) })
        expect(api.getSearchRun).toHaveBeenCalledTimes(calls)
        expect(screen.queryByText(translate('bookDetail.autoSearchNoClientForProtocol'))).toBeNull()
      } finally {
        vi.useRealTimers()
      }
    })

    // A second click stops the first watch, so its late outcome cannot
    // overwrite what the second click said (here a refusal).
    it('stops watching when Automatic search is pressed again', async () => {
      vi.useFakeTimers()
      try {
        finishAfter5s('no download client for protocol')
        await start()
        vi.mocked(api.searchBookAutomatic).mockResolvedValue({
          results: { '42': { ok: false, code: 'no_download_client', error: 'no download client is enabled' } },
        })
        fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))
        await act(async () => { await vi.advanceTimersByTimeAsync(70000) })
        expect(screen.getByText(translate('search.noDownloadClientSingleBook'))).toBeInTheDocument()
        expect(screen.queryByText(translate('bookDetail.autoSearchNoClientForProtocol'))).toBeNull()
      } finally {
        vi.useRealTimers()
      }
    })

    it('gives up after about a minute and keeps "started"', async () => {
      vi.useFakeTimers()
      try {
        finishAfter5s('no download client for protocol')
        vi.mocked(api.getSearchRun).mockResolvedValue({ id: 'r1', state: 'running', bookId: 42, indexers: 2 })
        await start()
        await act(async () => { await vi.advanceTimersByTimeAsync(65000) })
        const calls = vi.mocked(api.getSearchRun).mock.calls.length
        expect(calls).toBeLessThanOrEqual(3 + 31)
        await act(async () => { await vi.advanceTimersByTimeAsync(60000) })
        expect(api.getSearchRun).toHaveBeenCalledTimes(calls)
        expect(screen.getByText(translate('bookDetail.autoSearchStarted'))).toBeInTheDocument()
      } finally {
        vi.useRealTimers()
      }
    })
  })

  describe('with a queued run', () => {
    const queue = (run: Partial<import('../api/bulk').SearchRun> | Error = {}) => {
      vi.mocked(api.searchBookAutomatic).mockResolvedValue({ results: { '42': { ok: true, queued: true, runId: 'r1' } } })
      if (run instanceof Error) vi.mocked(api.getSearchRun).mockRejectedValue(run)
      else vi.mocked(api.getSearchRun).mockResolvedValue({ id: 'r1', state: 'finished', bookId: 42, outcome: 'no results', indexers: 0, ...run })
    }
    const idx = (enabled: boolean) => ({ id: 1, name: 'x', enabled }) as never
    const click = async () => {
      renderBookDetailPage()
      await screen.findByRole('heading', { name: 'The Final Empire' })
      fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))
    }
    const started = () => translate('bookDetail.autoSearchStarted')

    it('says none is configured when the run found nothing and there are no indexers', async () => {
      queue()
      vi.mocked(api.listIndexers).mockResolvedValue([])
      await click()
      expect(await screen.findByText(translate('bookDetail.autoSearchNoIndexers'))).toBeInTheDocument()
      expect(screen.queryByText(started())).toBeNull()
    })

    it('says every indexer is disabled when some exist and none is enabled', async () => {
      queue({ indexers: 2 })
      vi.mocked(api.listIndexers).mockResolvedValue([idx(false), idx(false)])
      await click()
      expect(await screen.findByText(translate('bookDetail.autoSearchAllIndexersDisabled'))).toBeInTheDocument()
    })

    it('keeps the started wording when an enabled indexer found nothing', async () => {
      queue({ indexers: 1 })
      vi.mocked(api.listIndexers).mockResolvedValue([idx(true)])
      await click()
      expect(await screen.findByText(started())).toBeInTheDocument()
    })

    it('says a download is already in flight when the run skipped every format', async () => {
      queue({ outcome: 'download in flight', indexers: 1 })
      await click()
      expect(await screen.findByText(translate('bookDetail.autoSearchInFlight'))).toBeInTheDocument()
      expect(screen.queryByText(started())).toBeNull()
      expect(api.listIndexers).not.toHaveBeenCalled()
    })

    // #4656: the run reached the indexers but nothing they returned could go
    // to an enabled client. Say why instead of "started".
    it('says no enabled client takes the releases when the run ended on the protocol', async () => {
      queue({ outcome: 'no download client for protocol', indexers: 1 })
      await click()
      expect(await screen.findByText(translate('bookDetail.autoSearchNoClientForProtocol'))).toBeInTheDocument()
      expect(screen.queryByText(started())).toBeNull()
      expect(api.listIndexers).not.toHaveBeenCalled()
      expect(translate('bookDetail.autoSearchNoClientForProtocol')).toContain('Settings, Download Clients')
    })

    it('says no enabled client takes this format when the run ended on the media type', async () => {
      queue({ outcome: 'no eligible download client for media type', indexers: 1 })
      await click()
      expect(await screen.findByText(translate('bookDetail.autoSearchNoClientForFormat'))).toBeInTheDocument()
      expect(screen.queryByText(started())).toBeNull()
      expect(translate('bookDetail.autoSearchNoClientForFormat')).toContain('Settings, Download Clients')
    })

    it('keeps the started wording for a skipped run, without asking for indexers', async () => {
      queue({ outcome: 'unmonitored author' })
      vi.mocked(api.listIndexers).mockResolvedValue([])
      await click()
      expect(await screen.findByText(started())).toBeInTheDocument()
      expect(api.listIndexers).not.toHaveBeenCalled()
    })

    it('waits for a queued run to finish', async () => {
      queue()
      vi.mocked(api.getSearchRun)
        .mockResolvedValueOnce({ id: 'r1', state: 'queued', bookId: 42, indexers: 0 })
        .mockResolvedValueOnce({ id: 'r1', state: 'running', bookId: 42, indexers: 0 })
        .mockResolvedValueOnce({ id: 'r1', state: 'finished', bookId: 42, outcome: 'no results', indexers: 0 })
      vi.mocked(api.listIndexers).mockResolvedValue([])
      await click()
      expect(await screen.findByText(translate('bookDetail.autoSearchNoIndexers'), {}, { timeout: 3000 })).toBeInTheDocument()
      expect(api.getSearchRun).toHaveBeenCalledTimes(3)
    })

    it('keeps the started wording when the run never finishes within the wait', async () => {
      queue({ state: 'running', outcome: undefined })
      await click()
      expect(await screen.findByText(started(), {}, { timeout: 3000 })).toBeInTheDocument()
      expect(api.getSearchRun).toHaveBeenCalledTimes(3)
      expect(api.listIndexers).not.toHaveBeenCalled()
    })

    it('keeps the started wording when the indexer list is forbidden', async () => {
      queue()
      vi.mocked(api.listIndexers).mockRejectedValue(new Error('forbidden'))
      await click()
      expect(await screen.findByText(started())).toBeInTheDocument()
    })

    it('keeps the started wording when the run lookup fails', async () => {
      queue(new Error('boom'))
      await click()
      expect(await screen.findByText(started())).toBeInTheDocument()
      expect(api.listIndexers).not.toHaveBeenCalled()
    })
  })

  it('surfaces a per book error from the automatic path', async () => {
    vi.mocked(api.searchBookAutomatic).mockResolvedValue({
      results: { '42': { ok: false, error: 'book not found' } },
    })

    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))

    expect(await screen.findByText('book not found')).toBeInTheDocument()
  })

  // The outcome used to land in a banner under the header card, which on a
  // long page or a phone sits below the fold, so the click looked dead. It
  // now shows beside the button that was pressed, as a live status.
  it.each([
    ['started', () => {}, () => translate('bookDetail.autoSearchStarted')],
    ['refused because automatic grabbing is off', () => {
      vi.mocked(api.searchBookAutomatic).mockResolvedValue({
        results: { '42': { ok: false, code: 'auto_grab_disabled', error: 'automatic grabbing is disabled' } },
      })
    }, () => translate('search.autoGrabDisabledSingleBook')],
    ['a per book error', () => {
      vi.mocked(api.searchBookAutomatic).mockResolvedValue({ results: { '42': { ok: false, error: 'book not found' } } })
    }, () => 'book not found'],
    ['a failed request', () => {
      vi.mocked(api.searchBookAutomatic).mockRejectedValue(new Error('server unavailable'))
    }, () => 'server unavailable'],
  ])('shows the automatic search outcome next to its button: %s', async (_case, arrange, expected) => {
    arrange()
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    const button = screen.getByRole('button', { name: new RegExp(autoLabel) })
    fireEvent.click(button)

    const status = await within(button.parentElement as HTMLElement).findByRole('status')
    await waitFor(() => expect(status).toHaveTextContent(expected()))
  })

  it('clears the started notice when the interactive search is run next', async () => {
    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    fireEvent.click(screen.getByRole('button', { name: new RegExp(autoLabel) }))
    expect(await screen.findByText(translate('bookDetail.autoSearchStarted'))).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: new RegExp(translate('bookDetail.searchEbookIndexers')) }))

    await waitFor(() => expect(api.searchBook).toHaveBeenCalled())
    // A stale "automatic search started" banner above a fresh list of releases
    // reads as if the list came from the automatic run.
    await waitFor(() => expect(screen.queryByText(translate('bookDetail.autoSearchStarted'))).toBeNull())
  })

  it('hides the automatic search when every monitored format is already on disk', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({
      status: 'imported',
      ebookFilePath: '/books/Sanderson/The Final Empire.epub',
    }))

    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    // SearchAndGrabBook computes neededFormats() and returns without searching
    // when nothing is needed, so a button here could only ever do nothing.
    expect(screen.queryByRole('button', { name: new RegExp(autoLabel) })).toBeNull()
    expect(screen.getByRole('button', { name: new RegExp(translate('bookDetail.searchEbookIndexers')) })).toBeInTheDocument()
  })

  it('still offers it when only the audiobook half of a dual format book is missing', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({
      mediaType: 'both',
      ebookFilePath: '/books/Sanderson/The Final Empire.epub',
    }))

    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })

    expect(screen.getByRole('button', { name: new RegExp(autoLabel) })).toBeInTheDocument()
  })
})

describe('BookDetailPage — audnex enrich', () => {
  // A 409 from enrich means the book was edited during the Audnex lookup and
  // kept changing on the server's one retry (#2926). The page shows the
  // server's explanation rather than the generic failure text.
  it('shows the server message when the book changed during enrichment', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ mediaType: 'audiobook', asin: 'B000000001' }))
    vi.mocked(api.enrichAudiobook).mockRejectedValue(
      new ApiError(409, { error: 'This book changed while it was being enriched. Try again.', reason: 'changed' }, 'Conflict'))

    renderBookDetailPage()
    await screen.findByRole('heading', { name: 'The Final Empire' })
    fireEvent.click(screen.getByRole('button', { name: 'Enrich from audnex' }))

    expect(await screen.findByText('This book changed while it was being enriched. Try again.')).toBeInTheDocument()
    expect(screen.queryByText('Enrich failed')).not.toBeInTheDocument()
  })
})

describe('BookDetailPage — metadata you already have', () => {
  // Genres were saved and editable but shown nowhere; the monitored switch had
  // no visible label and read as Monitored only by inference.
  it('shows the genres and labels the monitored switch', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ genres: ['Dystopia', 'Classics'] }))
    renderBookDetailPage()
    const genres = await screen.findByRole('list', { name: 'Genres' })
    expect(within(genres).getAllByRole('listitem').map(li => li.textContent)).toEqual(['Dystopia', 'Classics'])
    expect(screen.getByRole('switch')).toHaveTextContent('Monitored')
  })
})

// Release dates are UTC midnight calendar dates; a viewer west of UTC must
// still see the same day, not the day before.
describe('BookDetailPage release date time zone', () => {
  useTimeZone('America/New_York')

  it('shows Jan 2, 2014 for a Jan 2 UTC midnight release date in New York', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ releaseDate: '2014-01-02T00:00:00Z' }))
    renderBookDetailPage()
    expect(await screen.findByText(/Jan 2, 2014/)).toBeInTheDocument()
    expect(screen.queryByText(/Jan 1, 2014/)).toBeNull()
  })

  it('shows the year 2014, not 2013, for a Jan 1 UTC midnight release date in New York', async () => {
    vi.mocked(api.getBook).mockResolvedValue(makeBook({ releaseDate: '2014-01-01T00:00:00Z' }))
    renderBookDetailPage()
    expect(await screen.findByText('Published 2014')).toBeInTheDocument()
  })
})

describe('BookDetailPage history rows', () => {
  const missingTypes: Array<[string, string]> = [
    ['bookRenamed', 'File renamed'],
    ['downloadFolderImported', 'Folder imported'],
    ['bookFileDeleted', 'File deleted'],
    ['downloadStalled', 'Download stalled'],
    ['downloadRequeued', 'Download requeued'],
    ['bookRebound', 'Rebound'],
    ['bookFileMoved', 'File moved'],
    ['bookLanguageCorrected', 'Language corrected'],
  ]

  it.each(missingTypes)('labels a %s event instead of showing the raw type', async (eventType, label) => {
    vi.mocked(api.listHistory).mockResolvedValue({
      items: [makeHistory({ eventType, sourceTitle: '' })], total: 1, limit: 100, offset: 0,
    })
    renderBookDetailPage()
    expect(await screen.findByText(label)).toBeInTheDocument()
    expect(screen.queryByText(eventType)).not.toBeInTheDocument()
  })

  it('labels a held drop as held, not as a folder import', async () => {
    vi.mocked(api.listHistory).mockResolvedValue({
      items: [makeHistory({ eventType: 'downloadFolderImported', data: '{"mode":"drop-hold"}' })], total: 1, limit: 100, offset: 0,
    })
    renderBookDetailPage()
    expect(await screen.findByText('Held for pair')).toBeInTheDocument()
    expect(screen.queryByText('Folder imported')).not.toBeInTheDocument()
  })

  it.each(['importFailed', 'downloadFailed', 'importRejected'])('shows the reason on a %s row', async eventType => {
    vi.mocked(api.listHistory).mockResolvedValue({
      items: [makeHistory({ eventType, data: '{"message":"no files matched the book"}' })], total: 1, limit: 100, offset: 0,
    })
    renderBookDetailPage()
    expect(await screen.findByText('no files matched the book')).toBeInTheDocument()
  })

  it('renders a row whose data is the string null without throwing', async () => {
    vi.mocked(api.listHistory).mockResolvedValue({
      items: [makeHistory({ eventType: 'downloadFolderImported', data: 'null' })], total: 1, limit: 100, offset: 0,
    })
    renderBookDetailPage()
    expect(await screen.findByText('Folder imported')).toBeInTheDocument()
  })

  it('does not print the message of an event that is not a failure', async () => {
    vi.mocked(api.listHistory).mockResolvedValue({
      items: [makeHistory({ eventType: 'grabbed', data: '{"message":"queued"}' })], total: 1, limit: 100, offset: 0,
    })
    renderBookDetailPage()
    await screen.findByText('Release grabbed')
    expect(screen.queryByText('queued')).not.toBeInTheDocument()
  })
})

describe('BookDetailPage failed grab', () => {
  async function grabAndFail(error: unknown) {
    vi.mocked(api.listIndexers).mockResolvedValue([makeIndexer()])
    vi.mocked(api.searchBook).mockResolvedValue({ results: [makeResult({ guid: 'g1', title: 'Grab Me' })], debug: null })
    vi.mocked(api.grab).mockRejectedValue(error)
    renderBookDetailPage()
    fireEvent.click(await screen.findByRole('button', { name: /Search ebook indexers/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))
    return screen.findByRole('alert')
  }

  it('says the status when a proxy answers 503 with an empty body', async () => {
    const alert = await grabAndFail(new ApiError(503, { error: '' }, ''))
    expect(alert).toHaveTextContent('The server could not start that download (503). Try again.')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Grab' })).toBeEnabled())
  })

  it('shows the server message on a 400', async () => {
    const alert = await grabAndFail(new ApiError(400, { error: 'release has no download link' }, 'Bad Request'))
    expect(alert).toHaveTextContent('release has no download link')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Grab' })).toBeEnabled())
  })

  it('says the server could not be reached on a network failure', async () => {
    const alert = await grabAndFail(new TypeError('Failed to fetch'))
    expect(alert).toHaveTextContent('Could not reach the server to start that download')
    await waitFor(() => expect(screen.getByRole('button', { name: 'Grab' })).toBeEnabled())
  })
})

describe('SearchResultsSection: Soulseek results', () => {
  const soulseek = makeResult({
    guid: 'slskd:1',
    title: 'Dune [EPUB]',
    indexerId: null,
    protocol: 'soulseek',
    mediaType: 'ebook',
    soulseek: { username: 'peer1', freeSlot: true, queueLength: 0, uploadSpeed: 1000, fileCount: 1, format: 'epub' },
  })

  it('shows the badge, the peer and the free slot, with Grab enabled', () => {
    const onGrab = vi.fn()
    render(<SearchResultsSection results={[soulseek]} grabbing={null} onGrab={onGrab} />)
    expect(screen.getByTestId('soulseek-badge')).toBeInTheDocument()
    expect(screen.getByTestId('soulseek-user')).toHaveTextContent('peer1')
    expect(screen.getByTestId('soulseek-slot')).toHaveTextContent(en.search.soulseek.freeSlot)
    const grab = screen.getByRole('button', { name: en.search.grab })
    expect(grab).not.toBeDisabled()
    expect(grab).not.toHaveAttribute('aria-disabled')
    fireEvent.click(grab)
    expect(onGrab).toHaveBeenCalledWith(soulseek)
  })

  // #4655: the Soulseek phase appends its rows after the indexer rows, and a
  // single cut at 20 hid them all behind a book with 20 or more indexer hits.
  describe('with more than 20 indexer rows', () => {
    const indexerRows = (n: number, mediaType = 'ebook') => Array.from({ length: n }, (_, i) =>
      makeResult({ guid: `g-${mediaType}-${i}`, title: `Indexer ${mediaType} ${i}`, mediaType }))
    const soulseekRows = (n: number, mediaType = 'ebook') => Array.from({ length: n }, (_, i) =>
      makeResult({
        guid: `slskd:${mediaType}:${i}`, title: `Soulseek ${mediaType} ${i}`, indexerId: null, protocol: 'soulseek', mediaType,
        soulseek: { username: `peer${i}`, freeSlot: true, queueLength: 0, uploadSpeed: 1000, fileCount: 1, format: 'epub' },
      }))

    it('still lists the Soulseek rows after 25 indexer rows', () => {
      render(<SearchResultsSection results={[...indexerRows(25), ...soulseekRows(3)]} grabbing={null} onGrab={noop} />)
      for (let i = 0; i < 3; i++) expect(screen.getByText(`Soulseek ebook ${i}`)).toBeInTheDocument()
      expect(screen.getByText('Indexer ebook 19')).toBeInTheDocument()
      expect(screen.queryByText('Indexer ebook 20')).toBeNull()
    })

    const more = (source: 'Indexer' | 'Soulseek', n: number) =>
      (n === 1 ? en.bookDetail.results[`showMore${source}_one`] : en.bookDetail.results[`showMore${source}_other`]).replace('{{count}}', String(n))

    it('shows the hidden indexer rows after Show more, keeping focus on the toggle', () => {
      render(<SearchResultsSection results={[...indexerRows(25), ...soulseekRows(3)]} grabbing={null} onGrab={noop} />)
      // The name says the source and how many rows it hides, not the total.
      const toggle = screen.getByRole('button', { name: more('Indexer', 5) })
      expect(toggle).toHaveAttribute('aria-expanded', 'false')
      expect(screen.queryByRole('button', { name: /Soulseek result/ })).toBeNull()
      toggle.focus()
      fireEvent.click(toggle)
      expect(screen.getAllByRole('button', { name: en.search.grab })).toHaveLength(28)
      expect(screen.getByText('Indexer ebook 24')).toBeInTheDocument()
      expect(screen.getByText('Soulseek ebook 2')).toBeInTheDocument()
      // The same button, now Show fewer, still holds focus.
      const fewer = screen.getByRole('button', { name: en.bookDetail.results.showFewerIndexer })
      expect(fewer).toBe(toggle)
      expect(fewer).toHaveAttribute('aria-expanded', 'true')
      expect(document.activeElement).toBe(fewer)
      fireEvent.click(fewer)
      expect(screen.queryByText('Indexer ebook 24')).toBeNull()
    })

    it('cuts the Soulseek rows at 20 too, with their own Show more', () => {
      render(<SearchResultsSection results={[...indexerRows(3), ...soulseekRows(24)]} grabbing={null} onGrab={noop} />)
      expect(screen.getByText('Soulseek ebook 19')).toBeInTheDocument()
      expect(screen.queryByText('Soulseek ebook 20')).toBeNull()
      expect(screen.getAllByRole('button', { name: en.search.grab })).toHaveLength(23)
      expect(screen.queryByRole('button', { name: /indexer result/ })).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: more('Soulseek', 4) }))
      expect(screen.getByText('Soulseek ebook 23')).toBeInTheDocument()
      expect(screen.getAllByRole('button', { name: en.search.grab })).toHaveLength(27)
    })

    it('uses the singular for one hidden row', () => {
      render(<SearchResultsSection results={indexerRows(21)} grabbing={null} onGrab={noop} />)
      expect(screen.getByRole('button', { name: more('Indexer', 1) })).toBeInTheDocument()
    })

    it('offers no Show more when every row is listed', () => {
      render(<SearchResultsSection results={[...indexerRows(20), ...soulseekRows(3)]} grabbing={null} onGrab={noop} />)
      expect(screen.getAllByRole('button', { name: en.search.grab })).toHaveLength(23)
      expect(screen.queryByRole('button', { name: /^Show / })).toBeNull()
    })

    it('keeps the Soulseek rows in each format section of a dual format book', () => {
      render(
        <SearchResultsSection
          results={[...indexerRows(25, 'ebook'), ...indexerRows(22, 'audiobook'), ...soulseekRows(2, 'ebook'), ...soulseekRows(2, 'audiobook')]}
          bookMediaType="both" grabbing={null} onGrab={noop}
        />,
      )
      for (const m of ['ebook', 'audiobook']) {
        expect(screen.getByText(`Soulseek ${m} 0`)).toBeInTheDocument()
        expect(screen.getByText(`Soulseek ${m} 1`)).toBeInTheDocument()
      }
      // Each section has its own toggle, for its own hidden count.
      fireEvent.click(screen.getByRole('button', { name: en.bookDetail.results.showMoreIndexer_other.replace('{{count}}', '2') }))
      expect(screen.getByText('Indexer audiobook 21')).toBeInTheDocument()
      expect(screen.queryByText('Indexer ebook 24')).toBeNull()
    })
  })

  it('has Grab enabled for a Soulseek and an indexer result side by side', () => {
    const idx = makeResult({ guid: 'g1', title: 'Dune epub', mediaType: 'ebook' })
    render(<SearchResultsSection results={[soulseek, idx]} grabbing={null} onGrab={noop} />)
    const buttons = screen.getAllByRole('button', { name: en.search.grab })
    expect(buttons).toHaveLength(2)
    expect(buttons.filter(b => b.getAttribute('aria-disabled') === 'true')).toHaveLength(0)
  })

  // #1358: merging a book into another is admin only, so the menu item is not
  // offered to anyone else.
  describe('merge into another book', () => {
    const openMenu = async () => {
      const actions = within(await screen.findByTestId('file-section-actions'))
      fireEvent.click(actions.getByRole('button', { name: /More/ }))
    }

    it('offers the item to an admin and opens the dialog', async () => {
      vi.mocked(api.getBook).mockResolvedValue(makeBook())
      vi.mocked(api.listAllBooks).mockResolvedValue([makeBook({ id: 43, title: 'The Well of Ascension' })])
      renderBookDetailPage()
      await openMenu()
      fireEvent.click(await screen.findByRole('menuitem', { name: 'Merge into another book…' }))
      expect(await screen.findByRole('dialog', { name: 'Merge into another book' })).toBeInTheDocument()
      expect(api.listAllBooks).toHaveBeenCalledWith({ authorId: author.id })
    })

    it('does not offer the item to another user or a requester', async () => {
      asAnotherUser()
      vi.mocked(api.getBook).mockResolvedValue(makeBook())
      renderBookDetailPage()
      await openMenu()
      await screen.findByRole('menuitem', { name: 'Rename files' })
      expect(screen.queryByRole('menuitem', { name: 'Merge into another book…' })).toBeNull()
    })

    it('opens the book that stays after a merge, with the result in a status message', async () => {
      vi.mocked(api.getBook).mockImplementation(async id =>
        id === 43 ? makeBook({ id: 43, title: 'The Well of Ascension' }) : makeBook(),
      )
      vi.mocked(api.listAllBooks).mockResolvedValue([makeBook({ id: 43, title: 'The Well of Ascension' })])
      const plan = { winnerId: 43, loserId: 42, winnerTitle: 'The Well of Ascension', loserTitle: 'The Final Empire' }
      vi.mocked(api.mergeBook).mockImplementation(async (_id, data) =>
        ({ merged: !data.dryRun, dryRun: data.dryRun, undoable: false, note: '', plan }))
      const locations: string[] = []
      renderBookDetailPage('/book/42', l => locations.push(l))
      await openMenu()
      fireEvent.click(await screen.findByRole('menuitem', { name: 'Merge into another book…' }))
      fireEvent.click(await screen.findByRole('radio', { name: /The Well of Ascension/ }))
      fireEvent.click(screen.getByRole('button', { name: 'Check this merge' }))
      fireEvent.click(await screen.findByRole('checkbox', { name: /I understand/ }))
      fireEvent.click(screen.getByRole('button', { name: 'Merge books' }))
      await waitFor(() => expect(locations.at(-1)).toBe('/book/43'))
      expect(await screen.findByText('Merged “The Final Empire” into “The Well of Ascension”.')).toBeInTheDocument()
      expect(screen.queryByRole('dialog')).toBeNull()
    })
  })
})

describe('BookDetailPage unmonitored author note (#4734)', () => {
  async function noteFor(book: Partial<Book>, authorMonitored: boolean) {
    vi.mocked(api.getBook).mockResolvedValue(makeBook(book))
    vi.mocked(api.getAuthor).mockResolvedValue({ ...author, monitored: authorMonitored })
    renderBookDetailPage()
    await screen.findByRole('heading', { name: /The Final Empire/ })
    await waitFor(() => expect(api.getAuthor).toHaveBeenCalled())
    // Let the author answer land before asserting an absence.
    await act(async () => {})
    return screen.queryByTestId('book-unmonitored-author-note')
  }

  it('says turning this on can search once for an unmonitored, wanted book of an unmonitored author', async () => {
    const note = await noteFor({ monitored: false, status: 'wanted' }, false)
    expect(note).toHaveTextContent('Turning this on can search your indexers once, even though automatic searches are off for this author.')
  })

  it('shows no note when the book is already monitored', async () => {
    expect(await noteFor({ monitored: true, status: 'wanted' }, false)).toBeNull()
  })

  it('shows no note when the book is not wanted', async () => {
    expect(await noteFor({ monitored: false, status: 'imported' }, false)).toBeNull()
  })

  it('shows no note when the author is monitored', async () => {
    expect(await noteFor({ monitored: false, status: 'wanted' }, true)).toBeNull()
  })
})
