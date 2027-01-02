import { useEffect } from 'react'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, useLocation } from 'react-router'
import WantedPage from './WantedPage'
import { api } from '../api/client'
import { coverColorFor } from '../components/coverPalette'
import { ApiError } from '../api/client'
import enLocale from '../i18n/locales/en.json'
import type { Author, Book, Download, SearchResult } from '../api/client'
import { acceptConfirm, clickBulkAction, confirmDialog } from '../test-utils'
import { useTimeZone } from '../test/useTimeZone'

const authState = { isAdmin: true }
vi.mock('../auth/AuthContext', async importOriginal => ({
  ...await importOriginal<typeof import('../auth/AuthContext')>(),
  useIsAdmin: () => authState.isAdmin,
}))

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listWantedPage: vi.fn(),
      searchBook: vi.fn(),
      grab: vi.fn(),
      uploadEpub: vi.fn(),
      updateBook: vi.fn(),
      bulkActionWanted: vi.fn(),
      updateAuthor: vi.fn(),
      setupState: vi.fn(),
    },
  }
})

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      if (key === 'books.countLabel') return `${String(options?.count)} books`
      if (key === 'wanted.selectBook') return `Select ${String(options?.title)}`
      if (key === 'wanted.uploadEpubForBook') return `Upload EPUB for ${String(options?.title)}`
      if (key === 'wanted.uploadEpubHandedOff') return `Handed ${String(options?.title)} off.`
      if (key === 'wanted.uploadEpubSuccess') return `Imported ${String(options?.title)}.`
      if (key === 'search.grabs') return `${String(options?.n)} grabs`
      if (key === 'wanted.changeFormat') return `Change format for ${String(options?.title)}`
      if (key === 'bookDetail.filteredHeading') return `Filtered (${String(options?.count)})`
      if (key === 'bookDetail.noResultsFiltered') return `None matched, ${String(options?.count)} filtered.`
      if (key === 'bulkActionBar.selected') return `${String(options?.count)} selected`
      if (key === 'wanted.unmonitoredAuthorsTitle') return `${String(options?.count)} books are for unmonitored authors`
      if (key === 'wanted.monitorAuthors') return `Monitor ${String(options?.count)} authors on this page`
      if (key === 'wanted.monitorAuthorsConfirm') return enLocale.wanted.monitorAuthorsConfirm_other.replace('{{count}}', String(options?.count))
      if (key === 'wanted.monitorAuthorsPartial') return `Monitored ${String(options?.done)} of ${String(options?.total)} authors. ${String(options?.denied)} not found or not yours to change, ${String(options?.failed)} failed.`
      if (key === 'wanted.upcomingNote') return `Upcoming until ${String(options?.date)}`

      const labels: Record<string, string> = {
        'wanted.title': 'Wanted',
        'search.grab': 'Grab',
        'search.grabbing': 'Grabbing…',
        'wanted.searchPlaceholder': 'Search by title or author...',
        'wanted.empty': 'No wanted books. Add an author to start tracking.',
        'importHints.heading': 'Already have files on disk?',
        'importHints.body': 'Bindery only auto-imports downloads it grabbed itself.',
        'importHints.manualImport': 'Import them',
        'importHints.scanLibrary': 'Scan Library',
        'wanted.noMatch': 'No books match your search.',
        'wanted.showExcluded': 'Show excluded',
        'wanted.searching': 'Searching...',
        'wanted.noIndexerResults': 'No results found on any indexer.',
        'wanted.ebookNeeded': '📖 needed',
        'wanted.audiobookNeeded': '🎧 needed',
        'wanted.ebookDone': '📖 ✓',
        'wanted.audiobookDone': '🎧 ✓',
        'wanted.unmonitorHint': 'Stop monitoring this book',
        'wanted.excluded': 'Excluded',
        'wanted.grab': 'Grab',
        'wanted.grabbing': 'Grabbing…',
        'wanted.grabbed': '✓ Grabbed',
        'common.loading': 'Loading...',
        'common.search': 'Search',
        'common.unmonitor': 'Unmonitor',
        'wanted.unmonitorBook': 'Unmonitor book',
        'common.blocklist': 'Blocklist',
        'common.selectAllPage': 'Select all on this page',
        'books.mediaEbook': '📖 Ebook',
        'books.mediaAudiobook': '🎧 Audiobook',
        'books.mediaBoth': '📖🎧 Both',
        'bulkActionBar.clear': 'Clear',
        'wanted.colTitleAuthor': 'Title & author',
        'wanted.colFormat': 'Format',
        'wanted.colActions': 'Actions',
        'wanted.authorUnknown': 'Author unknown',
        'wanted.uploadEpub': 'Upload EPUB',
        'wanted.authorNotMonitored': 'Author not monitored',
        'wanted.unmonitoredAuthorsBody': enLocale.wanted.unmonitoredAuthorsBody,
        'wanted.viewUnmonitoredAuthors': 'View unmonitored authors',
        'search.autoGrabDisabled': 'No search was run. Automatic grabbing is off.',
        'search.noDownloadClient': 'No search was run. No download client is enabled.',
      }
      return labels[key] ?? key
    },
  }),
}))

vi.mock('../components/Pagination', () => ({ default: () => null }))

const author: Author = {
  id: 20,
  foreignAuthorId: 'author-20',
  authorName: 'Frank Herbert',
  sortName: 'Herbert, Frank',
  description: '',
  imageUrl: '',
  disambiguation: '',
  ratingsCount: 0,
  averageRating: 0,
  monitored: true,
}

function makeBook(overrides: Partial<Book> & Pick<Book, 'id' | 'title'>): Book {
  const { id, title, ...rest } = overrides
  return {
    id,
    foreignBookId: `book-${id}`,
    authorId: author.id,
    title,
    description: '',
    imageUrl: '',
    releaseDate: undefined,
    genres: [],
    monitored: true,
    status: 'wanted',
    filePath: '',
    mediaType: 'ebook',
    ebookFilePath: '',
    audiobookFilePath: '',
    excluded: false,
    author,
    ...rest,
  }
}

// pageOf is what GET /wanted/missing?limit= answers: one page and the total
// matching the query. pageOf(books) is the whole result on one page.
function pageOf(items: Book[], total = items.length, offset = 0) {
  return { items, total, limit: 50, offset }
}

// serverLike answers listWantedPage the way the server does: it filters by the
// search (substring of title or author), then slices the page asked for and
// reports how many matched.
function serverLike(all: Book[]) {
  vi.mocked(api.listWantedPage).mockImplementation(async ({ limit, offset, search }) => {
    const q = (search ?? '').trim().toLowerCase()
    const matching = q
      ? all.filter(b => b.title.toLowerCase().includes(q) || (b.author?.authorName ?? '').toLowerCase().includes(q))
      : all
    return { items: matching.slice(offset, offset + limit), total: matching.length, limit, offset }
  })
}

function makeResult({ guid, title, ...rest }: Partial<SearchResult> & { guid: string; title: string }): SearchResult {
  return {
    guid,
    title,
    indexerId: 9,
    indexerName: 'Wanted Indexer',
    size: 1572864,
    nzbUrl: 'https://indexer.example.com/release.nzb',
    grabs: 12,
    pubDate: '2026-05-01',
    protocol: 'usenet',
    ...rest,
  }
}

function makeDownload(overrides: Partial<Download> = {}): Download {
  return {
    id: 44,
    guid: 'download-guid',
    title: 'Queued release',
    status: 'queued',
    size: 1572864,
    protocol: 'usenet',
    errorMessage: '',
    addedAt: '2026-05-01T12:00:00Z',
    ...overrides,
  }
}

type Located = { pathname: string; state: unknown }

function LocationProbe({ onLocation }: { onLocation: (location: Located) => void }) {
  const location = useLocation()
  useEffect(() => {
    onLocation({ pathname: location.pathname, state: location.state })
  }, [location, onLocation])
  return null
}

function renderWantedPage(onLocation?: (location: Located) => void) {
  return render(
    <MemoryRouter>
      {onLocation && <LocationProbe onLocation={onLocation} />}
      <WantedPage />
    </MemoryRouter>,
  )
}

beforeEach(() => {
  authState.isAdmin = true
  vi.clearAllMocks()
  vi.mocked(api.setupState).mockReset()
  document.title = 'Bindery'
  vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([]))
  vi.mocked(api.searchBook).mockResolvedValue({ results: [], debug: null })
  vi.mocked(api.grab).mockResolvedValue(makeDownload())
  vi.mocked(api.updateBook).mockImplementation(async (id, patch) => makeBook({ id, title: 'Updated Book', ...patch }))
  vi.mocked(api.bulkActionWanted).mockResolvedValue({ results: {} })
})

afterEach(() => {
  vi.useRealTimers()
})

describe('WantedPage', () => {
  it('renders the empty wanted list state', async () => {
    renderWantedPage()

    expect(await screen.findByText('No wanted books. Add an author to start tracking.')).toBeInTheDocument()
    expect(screen.getByText('0 books')).toBeInTheDocument()
    expect(api.listWantedPage).toHaveBeenCalledWith({ limit: 50, offset: 0, search: undefined, includeExcluded: false })
  })

  it('surfaces the Manual Import and Scan Library hints in the empty state', async () => {
    renderWantedPage()

    expect(await screen.findByText('No wanted books. Add an author to start tracking.')).toBeInTheDocument()
    const manualImport = screen.getByRole('link', { name: 'Import them' })
    expect(manualImport).toHaveAttribute('href', '/import?view=folder')
    const scanLibrary = screen.getByRole('link', { name: 'Scan Library' })
    expect(scanLibrary).toHaveAttribute('href', '/import')
  })

  it('renders a row with the book title and its author', async () => {
    const tolkien: Author = { ...author, id: 99, authorName: 'J.R.R. Tolkien' }
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'The Hobbit', authorId: 99, author: tolkien, releaseDate: '1937-09-21' }),
    ]))

    renderWantedPage()

    expect(await screen.findByRole('link', { name: 'The Hobbit' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'J.R.R. Tolkien' })).toBeInTheDocument()
    // author line also carries the release year
    expect(screen.getByText(/1937/)).toBeInTheDocument()
  })

  it('renders gracefully and shows a fallback when a book has no author', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Orphan Book', author: undefined }),
    ]))

    renderWantedPage()

    expect(await screen.findByRole('link', { name: 'Orphan Book' })).toBeInTheDocument()
    expect(screen.getByText('Author unknown')).toBeInTheDocument()
  })

  it('uploads a file dropped on the selected Wanted title and refreshes the list', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValueOnce(pageOf([
      makeBook({ id: 1, title: 'First book' }),
      makeBook({ id: 2, title: 'Selected book' }),
    ])).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'First book' })]))
    vi.mocked(api.uploadEpub).mockResolvedValue({ status: 'imported' })
    renderWantedPage()

    const file = new File(['ebook bytes'], 'my-book.epub', { type: 'application/epub+zip' })
    const target = await screen.findByRole('button', { name: 'Upload EPUB for Selected book' })
    expect(fireEvent.dragOver(target)).toBe(false)
    fireEvent.drop(target, { dataTransfer: { files: [file] } })

    expect(api.uploadEpub).toHaveBeenCalledWith(2, file)
    expect(await screen.findByRole('status')).toHaveTextContent('Imported Selected book.')
    await waitFor(() => expect(screen.queryByRole('link', { name: 'Selected book' })).not.toBeInTheDocument())
  })

  it('hides Upload EPUB for audiobook only books', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Ebook title' }),
      makeBook({ id: 2, title: 'Audio title', mediaType: 'audiobook' }),
    ]))
    renderWantedPage()

    expect(await screen.findByRole('button', { name: 'Upload EPUB for Ebook title' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Upload EPUB for Audio title' })).not.toBeInTheDocument()
  })

  // #4782: WCAG 2.5.8 wants 24 px targets. jsdom has no layout, so this checks the
  // classes that carry the size; the rendered height was checked in a browser.
  it('gives the Upload EPUB button and the author link a 24 px minimum target', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Ebook title' })]))
    renderWantedPage()

    const upload = await screen.findByRole('button', { name: 'Upload EPUB for Ebook title' })
    expect(upload).toHaveClass('inline-flex', 'min-h-6', 'items-center')
    expect(screen.getByRole('link', { name: 'Frank Herbert' })).toHaveClass('inline-block', 'py-1')
    expect(screen.getByRole('link', { name: 'Frank Herbert' })).toHaveAttribute('title', 'Frank Herbert')
  })

  it('says the file was handed to the drop folder when the server hands it off', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 3, title: 'Dune' })]))
    vi.mocked(api.uploadEpub).mockResolvedValue({ status: 'handed-off' })
    renderWantedPage()

    const target = await screen.findByRole('button', { name: 'Upload EPUB for Dune' })
    fireEvent.drop(target, { dataTransfer: { files: [new File(['x'], 'dune.epub')] } })

    expect(await screen.findByRole('status')).toHaveTextContent('Handed Dune off.')
  })

  it('offers no upload to a non admin user', async () => {
    authState.isAdmin = false
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    const { container } = renderWantedPage()

    expect(await screen.findByRole('link', { name: 'Dune' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Upload EPUB for Dune' })).not.toBeInTheDocument()
    expect(container.querySelector('input[type="file"]')).toBeNull()
  })

  it('hides Upload EPUB once the book has an ebook', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune', ebookFilePath: '/books/Dune.epub' }),
    ]))
    renderWantedPage()

    expect(await screen.findByRole('link', { name: 'Dune' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Upload EPUB for Dune' })).not.toBeInTheDocument()
  })

  it('rejects a drop of several files without sending a request', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    renderWantedPage()

    const target = await screen.findByRole('button', { name: 'Upload EPUB for Dune' })
    fireEvent.drop(target, { dataTransfer: { files: [new File(['a'], 'a.epub'), new File(['b'], 'b.epub')] } })

    expect(await screen.findByRole('alert')).toHaveTextContent('wanted.uploadEpubFile')
    expect(api.uploadEpub).not.toHaveBeenCalled()
  })

  it('disables every Upload EPUB button while a file is being sent', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune' }),
      makeBook({ id: 2, title: 'Emma' }),
    ]))
    let finish: (v: { status: 'imported' }) => void = () => {}
    vi.mocked(api.uploadEpub).mockReturnValue(new Promise(resolve => { finish = resolve }))
    renderWantedPage()

    const first = await screen.findByRole('button', { name: 'Upload EPUB for Dune' })
    const second = screen.getByRole('button', { name: 'Upload EPUB for Emma' })
    fireEvent.drop(first, { dataTransfer: { files: [new File(['x'], 'dune.epub')] } })
    await waitFor(() => expect(second).toBeDisabled())
    expect(first).toBeDisabled()
    fireEvent.drop(second, { dataTransfer: { files: [new File(['y'], 'emma.epub')] } })
    expect(api.uploadEpub).toHaveBeenCalledTimes(1)

    finish({ status: 'imported' })
    await waitFor(() => expect(second).toBeEnabled())
  })

  it('uses the clicked row for the file picker and lets the admin retry a rejected upload', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 7, title: 'Selected book' }),
    ]))
    vi.mocked(api.uploadEpub).mockRejectedValueOnce(new Error('This book already has an ebook'))
    const { container } = renderWantedPage()

    const target = await screen.findByRole('button', { name: 'Upload EPUB for Selected book' })
    const input = container.querySelector<HTMLInputElement>('input[type="file"]')!
    const file = new File(['ebook bytes'], 'my-book.epub')
    fireEvent.click(target)
    fireEvent.change(input, { target: { files: [file] } })

    expect(api.uploadEpub).toHaveBeenCalledWith(7, file)
    expect(await screen.findByRole('alert')).toHaveTextContent('This book already has an ebook')
    await waitFor(() => expect(target).toBeEnabled())
  })

  it('rejects invalid and oversized EPUBs before sending a request', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    renderWantedPage()

    const target = await screen.findByRole('button', { name: 'Upload EPUB for Dune' })
    fireEvent.drop(target, { dataTransfer: { files: [new File(['pdf'], 'book.pdf')] } })
    expect(await screen.findByRole('alert')).toHaveTextContent('wanted.uploadEpubFile')

    const oversized = new File(['ebook'], 'book.epub')
    Object.defineProperty(oversized, 'size', { value: 32 * 1024 * 1024 + 1 })
    fireEvent.drop(target, { dataTransfer: { files: [oversized] } })
    expect(await screen.findByRole('alert')).toHaveTextContent('wanted.uploadEpubSize')
    expect(api.uploadEpub).not.toHaveBeenCalled()
  })

  // A cover that fails to load, such as a stored cover the list returned raw
  // before #3146, shows the shared cover placeholder rather than a broken image.
  it('shows the cover placeholder when a cover fails to load', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Fjellvinden', imageUrl: '/api/v1/images?url=bindery-cover%3Agone.jpg' }),
    ]))

    const { container } = renderWantedPage()

    await screen.findByRole('link', { name: 'Fjellvinden' })
    fireEvent.error(container.querySelector('img')!)
    expect(container.querySelector('img')).toBeNull()
    // The shared placeholder: the book's own palette ground, seeded by its id,
    // where the old fallback was a fixed grey box.
    const tile = container.querySelector('.w-8.h-11[aria-hidden]')!
    expect(tile.className).toContain(coverColorFor(1).className.split(' ')[0])
    expect(tile.className).not.toContain('bg-slate-200')
  })

  it('renders the column header row with a select-all checkbox', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    expect(screen.getByText('Title & author')).toBeInTheDocument()
    expect(screen.getByText('Format')).toBeInTheDocument()
    expect(screen.getByText('Actions')).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: 'Select all on this page' })).toBeInTheDocument()
  })

  it('searches on the server with the search box', async () => {
    serverLike([
      makeBook({ id: 1, title: 'Dune' }),
      makeBook({ id: 2, title: 'Hyperion' }),
    ])

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.change(screen.getByPlaceholderText('Search by title or author...'), {
      target: { value: 'hyper' },
    })

    // The box commits after a pause and the server answers for the query.
    await waitFor(() => expect(api.listWantedPage).toHaveBeenLastCalledWith(
      expect.objectContaining({ search: 'hyper', offset: 0 }),
    ))
    await waitFor(() => expect(screen.queryByRole('link', { name: 'Dune' })).not.toBeInTheDocument())
    expect(screen.getByRole('link', { name: 'Hyperion' })).toBeInTheDocument()
    expect(screen.getByText('1 books')).toBeInTheDocument()
  })

  it('shows the no match message when the search finds nothing, not the empty state', async () => {
    serverLike([makeBook({ id: 1, title: 'Dune' })])
    renderWantedPage()
    await screen.findByRole('link', { name: 'Dune' })

    fireEvent.change(screen.getByPlaceholderText('Search by title or author...'), { target: { value: 'zzz' } })

    expect(await screen.findByText('No books match your search.')).toBeInTheDocument()
    expect(screen.queryByText('No wanted books. Add an author to start tracking.')).not.toBeInTheDocument()
  })

  // The page asks the server for one page, not the whole list: 120 wanted
  // books means 50 rows on screen and a total of 120 in the header.
  it('asks the server for one page and shows the total', async () => {
    serverLike(Array.from({ length: 120 }, (_, i) => makeBook({ id: i + 1, title: `Book ${i + 1}` })))
    renderWantedPage()

    await screen.findByRole('link', { name: 'Book 1' })
    expect(screen.getAllByRole('link', { name: /^Book \d+$/ })).toHaveLength(50)
    expect(screen.getByText('120 books')).toBeInTheDocument()
    expect(api.listWantedPage).toHaveBeenCalledWith(expect.objectContaining({ limit: 50, offset: 0 }))
  })

  it('removing a book on screen lowers the total with it', async () => {
    serverLike([makeBook({ id: 1, title: 'Dune' }), makeBook({ id: 2, title: 'Hyperion' })])
    vi.mocked(api.updateBook).mockImplementation(() => new Promise(() => {}))
    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    expect(screen.getByText('2 books')).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: 'Unmonitor book' })[0])
    expect(await screen.findByText('1 books')).toBeInTheDocument()
  })

  it('changes a book format with the per-row format control', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    const formatSelect = screen.getByRole('combobox', { name: 'Change format for Dune' })
    expect(formatSelect).toHaveValue('ebook')
    fireEvent.change(formatSelect, { target: { value: 'audiobook' } })

    await waitFor(() => expect(api.updateBook).toHaveBeenCalledWith(1, { mediaType: 'audiobook' }))
  })

  it('selecting a row drives the bulk action bar and select-all toggles every row', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune' }),
      makeBook({ id: 2, title: 'Hyperion' }),
    ]))

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    expect(screen.queryByText('1 selected')).not.toBeInTheDocument()

    // per-row selection
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Dune' }))
    expect(screen.getByText('1 selected')).toBeInTheDocument()

    // select-all picks up every row
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all on this page' }))
    expect(screen.getByText('2 selected')).toBeInTheDocument()

    // select-all again clears
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all on this page' }))
    expect(screen.queryByText(/selected/)).not.toBeInTheDocument()
  })

  it('searches a wanted book and renders result metadata', async () => {
    const book = makeBook({ id: 1, title: 'Dune' })
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([book]))
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [
        makeResult({
          guid: 'dune-release',
          title: 'Dune 2026 EPUB',
          indexerName: 'Arrakis Indexer',
          language: 'en',
        }),
      ],
      debug: null,
    })

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))

    await waitFor(() => expect(api.searchBook).toHaveBeenCalledWith(1, expect.objectContaining({ sources: 'defer' })))
    expect(await screen.findByText('Dune 2026 EPUB')).toBeInTheDocument()
    expect(screen.getByText(/Arrakis Indexer/)).toBeInTheDocument()
    expect(screen.getByText(/1.5 MB/)).toBeInTheDocument()
    expect(screen.getByText(/12 grabs/)).toBeInTheDocument()
    expect(screen.getByText('en')).toBeInTheDocument()
  })

  describe('two phase search (#4604)', () => {
    type Resp = Awaited<ReturnType<typeof api.searchBook>>
    const deferred = () => {
      let resolve!: (v: Resp) => void
      let reject!: (e: unknown) => void
      const promise = new Promise<Resp>((res, rej) => { resolve = res; reject = rej })
      return { promise, resolve, reject }
    }
    const slskd = (guid: string, title: string) => makeResult({ guid, title, indexerName: 'Soulseek', protocol: 'soulseek' })

    it('shows the indexer results before Soulseek answers, then appends its rows', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      const phase2 = deferred()
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only'
          ? phase2.promise
          : Promise.resolve({ results: [makeResult({ guid: 'idx', title: 'Dune Indexer Release' })], debug: null, sourcesPending: true }))

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      expect(await screen.findByText('Dune Indexer Release')).toBeInTheDocument()
      expect(api.searchBook).toHaveBeenCalledWith(1, expect.objectContaining({ sources: 'only' }))
      expect(screen.getByTestId('sources-status')).toHaveTextContent('searchSources.pending')
      // The row's own button is usable again while Soulseek is still asked.
      expect(screen.getByRole('button', { name: 'Search' })).toBeEnabled()

      await act(async () => { phase2.resolve({ results: [slskd('sl', 'Dune Soulseek Release')], debug: null }) })
      const rows = screen.getAllByText(/Dune (Indexer|Soulseek) Release/).map(e => e.textContent)
      expect(rows).toEqual(['Dune Indexer Release', 'Dune Soulseek Release'])
      expect(screen.getByTestId('sources-status')).toBeEmptyDOMElement()
    })

    it('keeps the indexer results and says so when the Soulseek phase fails', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only'
          ? Promise.reject(new Error('boom'))
          : Promise.resolve({ results: [makeResult({ guid: 'idx', title: 'Dune Indexer Release' })], debug: null, sourcesPending: true }))

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      await waitFor(() => expect(screen.getByTestId('sources-status')).toHaveTextContent('searchSources.failed'))
      expect(screen.getByText('Dune Indexer Release')).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Search' })).toBeEnabled()
    })

    it('treats an error on the Soulseek source row as a failed phase', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only'
          ? Promise.resolve({ results: [], debug: { sources: [{ name: 'Soulseek', error: 'timed out' }] } } as unknown as Resp)
          : Promise.resolve({ results: [makeResult({ guid: 'idx', title: 'Dune Indexer Release' })], debug: null, sourcesPending: true }))

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      await waitFor(() => expect(screen.getByTestId('sources-status')).toHaveTextContent('searchSources.failed'))
    })

    it('adds the filtered counts of both phases', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only'
          ? Promise.resolve({ results: [], filtered: [makeResult({ guid: 'f2', title: 'F2' })], filteredTotal: 5, debug: null })
          : Promise.resolve({ results: [], filtered: [makeResult({ guid: 'f1', title: 'F1' })], filteredTotal: 3, debug: null, sourcesPending: true }))

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      expect(await screen.findByText('Filtered (8)')).toBeInTheDocument()
    })

    it('aborts the first row search and drops its late answer when another row is searched', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
        makeBook({ id: 1, title: 'Dune' }),
        makeBook({ id: 2, title: 'Emma' }),
      ]))
      const signals: Record<string, AbortSignal | undefined> = {}
      const phase2 = deferred()
      vi.mocked(api.searchBook).mockImplementation((id, opts) => {
        if (opts?.sources === 'only') {
          signals[`only${id}`] = opts.signal
          return id === 1 ? phase2.promise : Promise.resolve({ results: [], debug: null })
        }
        return Promise.resolve({
          results: [makeResult({ guid: `idx${id}`, title: id === 1 ? 'Dune Indexer Release' : 'Emma Indexer Release' })],
          debug: null,
          sourcesPending: true,
        })
      })

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      const buttons = screen.getAllByRole('button', { name: 'Search' })
      fireEvent.click(buttons[0])
      await screen.findByText('Dune Indexer Release')
      fireEvent.click(screen.getAllByRole('button', { name: 'Search' })[1])
      await screen.findByText('Emma Indexer Release')

      expect(signals.only1?.aborted).toBe(true)
      await act(async () => { phase2.resolve({ results: [slskd('late', 'Late Dune Soulseek')], debug: null }) })
      expect(screen.queryByText('Late Dune Soulseek')).not.toBeInTheDocument()
      expect(screen.queryByText('Dune Indexer Release')).not.toBeInTheDocument()
    })

    it('still shows the Soulseek rows of a book with ten or more indexer hits', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      const indexerRows = Array.from({ length: 12 }, (_, i) => makeResult({ guid: `i${i}`, title: `Indexer ${i}` }))
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only'
          ? Promise.resolve({ results: [slskd('s1', 'Peer One'), slskd('s2', 'Peer Two')], debug: null })
          : Promise.resolve({ results: indexerRows, debug: null, sourcesPending: true }))

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      expect(await screen.findByText('Peer One')).toBeInTheDocument()
      expect(screen.getByText('Peer Two')).toBeInTheDocument()
      expect(screen.getByText('Indexer 9')).toBeInTheDocument()
      expect(screen.queryByText('Indexer 10')).not.toBeInTheDocument()
    })

    it('does not say there are no results while Soulseek is pending, and does once it answers empty', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      const phase2 = deferred()
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only' ? phase2.promise : Promise.resolve({ results: [], debug: null, sourcesPending: true }))

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      await waitFor(() => expect(screen.getByTestId('sources-status')).toHaveTextContent('searchSources.pending'))
      expect(screen.queryByText('No results found on any indexer.')).not.toBeInTheDocument()
      await act(async () => { phase2.resolve({ results: [], debug: null }) })
      expect(await screen.findByText('No results found on any indexer.')).toBeInTheDocument()
    })

    it('has the status region in the page before the pending text appears', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      const phase1 = deferred()
      vi.mocked(api.searchBook).mockReturnValue(phase1.promise)

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      const region = await screen.findByTestId('sources-status')
      expect(region).toBeEmptyDOMElement()
      vi.mocked(api.searchBook).mockImplementation((_id, opts) =>
        opts?.sources === 'only' ? new Promise(() => {}) : Promise.resolve({ results: [], debug: null, sourcesPending: true }))
      await act(async () => { phase1.resolve({ results: [makeResult({ guid: 'i', title: 'Idx' })], debug: null, sourcesPending: true }) })
      // The same element, now with text: a screen reader announces the change.
      expect(screen.getByTestId('sources-status')).toBe(region)
      expect(region).toHaveTextContent('searchSources.pending')
    })

    it('aborts the Soulseek phase when a grab succeeds', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      vi.mocked(api.grab).mockResolvedValue(makeDownload())
      let signal: AbortSignal | undefined
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        if (opts?.sources === 'only') { signal = opts.signal; return new Promise(() => {}) }
        return Promise.resolve({ results: [makeResult({ guid: 'i1', title: 'Dune Indexer Release' })], debug: null, sourcesPending: true })
      })

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))
      await screen.findByText('Dune Indexer Release')
      await waitFor(() => expect(signal).toBeDefined())
      fireEvent.click(screen.getByRole('button', { name: 'Grab' }))

      await waitFor(() => expect(signal?.aborted).toBe(true))
      await waitFor(() => expect(screen.getByTestId('sources-status')).toBeEmptyDOMElement())
    })

    it('does not abort a newer search when a grab from an older list finishes', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
        makeBook({ id: 1, title: 'Dune' }),
        makeBook({ id: 2, title: 'Emma' }),
      ]))
      let finishGrab!: (d: ReturnType<typeof makeDownload>) => void
      vi.mocked(api.grab).mockReturnValue(new Promise(res => { finishGrab = res }))
      const signals: Record<number, AbortSignal | undefined> = {}
      vi.mocked(api.searchBook).mockImplementation((id, opts) => {
        if (opts?.sources === 'only') { signals[id] = opts.signal; return new Promise(() => {}) }
        return Promise.resolve({ results: [makeResult({ guid: `i${id}`, title: `Indexer ${id}` })], debug: null, sourcesPending: true })
      })

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getAllByRole('button', { name: 'Search' })[0])
      await screen.findByText('Indexer 1')
      fireEvent.click(screen.getByRole('button', { name: 'Grab' }))
      fireEvent.click(screen.getAllByRole('button', { name: 'Search' })[1])
      await screen.findByText('Indexer 2')
      await waitFor(() => expect(signals[2]).toBeDefined())
      await act(async () => { finishGrab(makeDownload()) })

      expect(signals[2]?.aborted).toBe(false)
    })

    it('closes the panel of an earlier search when another row is searched, even if that search fails', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
        makeBook({ id: 1, title: 'Dune' }),
        makeBook({ id: 2, title: 'Emma' }),
      ]))
      vi.spyOn(console, 'error').mockImplementation(() => {})
      vi.mocked(api.searchBook).mockImplementation((id, opts) => {
        if (id === 2) return Promise.reject(new Error('down'))
        return opts?.sources === 'only'
          ? new Promise(() => {})
          : Promise.resolve({ results: [makeResult({ guid: 'i1', title: 'Dune Indexer Release' })], debug: null, sourcesPending: true })
      })

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getAllByRole('button', { name: 'Search' })[0])
      await screen.findByText('Dune Indexer Release')
      fireEvent.click(screen.getAllByRole('button', { name: 'Search' })[1])

      await waitFor(() => expect(screen.queryByText('Dune Indexer Release')).not.toBeInTheDocument())
      expect(screen.queryByText('searchSources.pending')).not.toBeInTheDocument()
    })

    it('clears a stale Soulseek line when the next search fails and the one after has nothing pending', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      vi.spyOn(console, 'error').mockImplementation(() => {})
      let call = 0
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        if (opts?.sources === 'only') return new Promise(() => {})
        call += 1
        if (call === 2) return Promise.reject(new Error('down'))
        return Promise.resolve({ results: [makeResult({ guid: `i${call}`, title: `Run ${call}` })], debug: null, sourcesPending: call === 1 })
      })

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))
      await waitFor(() => expect(screen.getByTestId('sources-status')).toHaveTextContent('searchSources.pending'))
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))
      await waitFor(() => expect(screen.getByRole('button', { name: 'Search' })).toBeEnabled())
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))

      await screen.findByText('Run 3')
      expect(screen.getByTestId('sources-status')).toBeEmptyDOMElement()
    })

    it('aborts the search in flight when the page unmounts', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      let signal: AbortSignal | undefined
      vi.mocked(api.searchBook).mockImplementation((_id, opts) => {
        if (opts?.sources === 'only') { signal = opts.signal; return new Promise(() => {}) }
        return Promise.resolve({ results: [], debug: null, sourcesPending: true })
      })

      const { unmount } = renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))
      await waitFor(() => expect(signal).toBeDefined())
      unmount()
      expect(signal?.aborted).toBe(true)
    })

    it('shows the row as searching until the indexers answer, and again enabled after a failure', async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
      const phase1 = deferred()
      vi.mocked(api.searchBook).mockReturnValue(phase1.promise)
      vi.spyOn(console, 'error').mockImplementation(() => {})

      renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))
      expect(await screen.findByRole('button', { name: 'Searching...' })).toBeDisabled()
      await act(async () => { phase1.reject(new Error('down')) })
      expect(screen.getByRole('button', { name: 'Search' })).toBeEnabled()
    })
  })

  it('renders the no-results message after an empty search', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    vi.mocked(api.searchBook).mockResolvedValue({ results: [], debug: null })

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))

    expect(await screen.findByText('No results found on any indexer.')).toBeInTheDocument()
  })

  it('offers the releases the filters dropped, collapsed, and grabs one by its guid (#3364)', async () => {
    const book = makeBook({ id: 1, title: 'Dune' })
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([book]))
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [makeResult({ guid: 'kept', title: 'Dune 2026 EPUB' })],
      filtered: [makeResult({ guid: 'dropped', title: 'Dune Messiah', nzbUrl: '', rejection: 'title mismatch' })],
      filteredTotal: 7,
      debug: null,
    })
    vi.mocked(api.grab).mockResolvedValue({ id: 5 } as Download)

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))

    // Collapsed: the heading carries the full count, the release is hidden.
    const heading = await screen.findByRole('button', { name: /Filtered/ })
    expect(heading).toHaveTextContent('7')
    expect(screen.queryByText('Dune Messiah')).not.toBeInTheDocument()

    fireEvent.click(heading)
    expect(await screen.findByText('Dune Messiah')).toBeInTheDocument()
    expect(screen.getByText(/title mismatch/)).toBeInTheDocument()

    const row = screen.getByText('Dune Messiah').closest('div.flex.items-center.justify-between') as HTMLElement
    fireEvent.click(within(row).getByRole('button', { name: 'Grab' }))
    await waitFor(() => expect(api.grab).toHaveBeenCalled())
    expect(vi.mocked(api.grab).mock.calls[0][0]).toMatchObject({ guid: 'dropped', bookId: 1 })
  })

  it('does not reload the list after unmount when a grab timer is pending (#3607)', async () => {
    const book = makeBook({ id: 1, title: 'Dune' })
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([book]))
    vi.mocked(api.searchBook).mockResolvedValue({ results: [makeResult({ guid: 'g1', title: 'Dune EPUB' })], debug: null })
    vi.mocked(api.grab).mockResolvedValue({ id: 5 } as Download)

    const view = renderWantedPage()
    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    const row = (await screen.findByText('Dune EPUB')).closest('div.flex.items-center.justify-between') as HTMLElement

    vi.useFakeTimers()
    fireEvent.click(within(row).getByRole('button', { name: 'Grab' }))
    await act(async () => { await vi.advanceTimersByTimeAsync(0) })
    expect(api.grab).toHaveBeenCalled()

    const loadsBefore = vi.mocked(api.listWantedPage).mock.calls.length
    view.unmount()
    await act(async () => { await vi.advanceTimersByTimeAsync(2000) })
    expect(api.listWantedPage).toHaveBeenCalledTimes(loadsBefore)
  })

  it('points at the filtered section when every release was filtered (#3364)', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [],
      filtered: [makeResult({ guid: 'dropped', title: 'Dune Messiah' })],
      debug: null,
    })

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))

    expect(await screen.findByText('None matched, 1 filtered.')).toBeInTheDocument()
    expect(screen.queryByText('No results found on any indexer.')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Filtered/ })).toBeInTheDocument()
  })

  it('shows no filtered section when the server sends none (older server)', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    vi.mocked(api.searchBook).mockResolvedValue({ results: [makeResult({ guid: 'k', title: 'Kept' })], debug: null })

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    await screen.findByText('Kept')
    expect(screen.queryByRole('button', { name: /Filtered/ })).not.toBeInTheDocument()
  })

  // #3247: a pack grabbed from Wanted is labelled and confirmed exactly as on
  // the book page, because the importer will not place it.
  describe('multi-book pack', () => {
    const searchWithPack = async () => {
      vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dominion of Blades' })]))
      vi.mocked(api.searchBook).mockResolvedValue({
        results: [
          makeResult({ guid: 'single', title: 'Dominion of Blades - Matt Dinniman' }),
          makeResult({ guid: 'pack', title: 'Dominion of Blades 1-2', approved: false, pack: 'Dominion of Blades 1-2' }),
        ],
        debug: null,
      })
      renderWantedPage()
      await screen.findByRole('link', { name: 'Dominion of Blades' })
      fireEvent.click(screen.getByRole('button', { name: 'Search' }))
      const packRow = (await screen.findByText('Dominion of Blades 1-2')).closest('div.flex.items-center.justify-between') as HTMLElement
      const singleRow = screen.getByText('Dominion of Blades - Matt Dinniman').closest('div.flex.items-center.justify-between') as HTMLElement
      return { packRow, singleRow }
    }

    it('labels only the pack', async () => {
      const { packRow, singleRow } = await searchWithPack()
      expect(within(packRow).getByText('search.pack.label')).toBeInTheDocument()
      expect(within(singleRow).queryByText('search.pack.label')).not.toBeInTheDocument()
    })

    it('asks before grabbing a pack and grabs it on confirm', async () => {
      const { packRow } = await searchWithPack()
      fireEvent.click(within(packRow).getByRole('button', { name: 'Grab' }))
      const dialog = await screen.findByRole('dialog')
      expect(within(dialog).getByText('search.pack.confirmTitle')).toBeInTheDocument()
      expect(api.grab).not.toHaveBeenCalled()
      fireEvent.click(within(dialog).getByRole('button', { name: 'search.pack.confirm' }))
      await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(1))
      expect(vi.mocked(api.grab).mock.calls[0][0]).toMatchObject({ guid: 'pack', bookId: 1 })
    })

    it('does not grab a pack when the confirmation is cancelled', async () => {
      const { packRow } = await searchWithPack()
      fireEvent.click(within(packRow).getByRole('button', { name: 'Grab' }))
      const dialog = await screen.findByRole('dialog')
      fireEvent.click(within(dialog).getByRole('button', { name: /cancel/i }))
      await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
      expect(api.grab).not.toHaveBeenCalled()
    })

    it('grabs a single book without asking', async () => {
      const { singleRow } = await searchWithPack()
      fireEvent.click(within(singleRow).getByRole('button', { name: 'Grab' }))
      await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(1))
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
  })

  it('grabs a result, shows transient states, and refreshes wanted books', async () => {
    const book = makeBook({ id: 1, title: 'Dune' })
    let resolveGrab: (download: Download) => void = () => {}
    vi.mocked(api.listWantedPage)
      .mockResolvedValueOnce(pageOf([book]))
      .mockResolvedValueOnce(pageOf([]))
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [
        makeResult({
          guid: 'dune-release',
          title: 'Dune 2026 EPUB',
          nzbUrl: 'https://indexer.example.com/dune.nzb',
        }),
      ],
      debug: null,
    })
    vi.mocked(api.grab).mockImplementation(() => new Promise(resolve => { resolveGrab = resolve }))

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))

    expect(screen.getByRole('button', { name: 'Grabbing…' })).toBeDisabled()
    expect(api.grab).toHaveBeenCalledWith({
      guid: 'dune-release',
      title: 'Dune 2026 EPUB',
      nzbUrl: 'https://indexer.example.com/dune.nzb',
      size: 1572864,
      bookId: 1,
      indexerId: 9,
      protocol: 'usenet',
      mediaType: 'ebook',
    })

    vi.useFakeTimers()
    await act(async () => {
      resolveGrab(makeDownload({ guid: 'dune-release', title: 'Dune 2026 EPUB' }))
    })

    expect(screen.getByRole('button', { name: '✓ Grabbed' })).toBeDisabled()

    await act(async () => {
      vi.advanceTimersByTime(1200)
      await Promise.resolve()
    })

    expect(api.listWantedPage).toHaveBeenCalledTimes(2)
    expect(screen.queryByText('Dune 2026 EPUB')).not.toBeInTheDocument()
    expect(screen.getByText('No wanted books. Add an author to start tracking.')).toBeInTheDocument()
  })

  // #2933: a dual-format book's search classifies each result, and that, not
  // the book's 'both', is what the grab must carry.
  it('grabs an audiobook result of a dual-format book as an audiobook', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune', mediaType: 'both' })]))
    vi.mocked(api.searchBook).mockResolvedValue({
      results: [makeResult({ guid: 'dune-audio', title: 'Dune Unabridged', mediaType: 'audiobook' })],
      debug: null,
    })

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Grab' }))

    await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(1))
    expect(api.grab).toHaveBeenCalledWith(expect.objectContaining({ guid: 'dune-audio', mediaType: 'audiobook' }))
  })

  it('unmonitors a single wanted book and removes it from the list', async () => {
    const book = makeBook({ id: 1, title: 'Dune' })
    let resolveUpdate: (book: Book) => void = () => {}
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([book]))
    vi.mocked(api.updateBook).mockImplementation(() => new Promise(resolve => { resolveUpdate = resolve }))

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'Unmonitor book' }))

    expect(api.updateBook).toHaveBeenCalledWith(1, { monitored: false })
    expect(screen.queryByRole('link', { name: 'Dune' })).not.toBeInTheDocument()

    await act(async () => {
      resolveUpdate({ ...book, monitored: false })
    })

    await waitFor(() => expect(screen.queryByRole('link', { name: 'Dune' })).not.toBeInTheDocument())
    expect(screen.getByText('No wanted books. Add an author to start tracking.')).toBeInTheDocument()
  })

  it.each([
    ['Search', 'search'],
    ['Unmonitor', 'unmonitor'],
    ['Blocklist', 'blocklist'],
  ] as const)('runs the bulk %s action and refreshes the list', async (label, action) => {
    const initialBooks = [
      makeBook({ id: 1, title: 'Dune' }),
      makeBook({ id: 2, title: 'Hyperion' }),
    ]
    const refreshedBooks = action === 'search'
      ? [
          makeBook({ id: 1, title: 'Dune Refreshed' }),
          makeBook({ id: 2, title: 'Hyperion Refreshed' }),
        ]
      : []
    vi.mocked(api.listWantedPage)
      .mockResolvedValueOnce(pageOf(initialBooks))
      .mockResolvedValueOnce(pageOf(refreshedBooks))

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByTitle('Select Dune'))
    fireEvent.click(screen.getByTitle('Select Hyperion'))

    clickBulkAction(label, action === 'blocklist' ? 'menu' : undefined)
    // Blocklisting takes each book off Wanted for good, so it asks first and
    // says how many.
    if (action === 'blocklist') {
      expect(within(await screen.findByTestId('confirm-dialog')).getByText(/wanted\.blocklistSelectedConfirm|Blocklist 2 books/)).toBeInTheDocument()
      expect(api.bulkActionWanted).not.toHaveBeenCalled()
      await acceptConfirm()
    }

    await waitFor(() => expect(api.bulkActionWanted).toHaveBeenCalledWith([1, 2], action))
    await waitFor(() => expect(api.listWantedPage).toHaveBeenCalledTimes(2))
    expect(screen.queryByText('2 selected')).not.toBeInTheDocument()
    if (action === 'search') {
      expect(await screen.findByRole('link', { name: 'Dune Refreshed' })).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'Hyperion Refreshed' })).toBeInTheDocument()
    } else {
      expect(await screen.findByText('No wanted books. Add an author to start tracking.')).toBeInTheDocument()
    }
    expect(screen.queryByRole('link', { name: 'Dune' })).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Hyperion' })).not.toBeInTheDocument()
  })

  // #2669: with automatic grabbing off the server refuses the search instead
  // of queueing it. Before the fix every entry came back ok:true, the page
  // cleared the selection and reloaded, and the user saw a button flash and
  // no other sign that nothing had happened.
  it('tells the user nothing was searched when automatic grabbing is off, and keeps the selection', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune' }),
      makeBook({ id: 2, title: 'Hyperion' }),
    ]))
    vi.mocked(api.bulkActionWanted).mockResolvedValue({
      results: {
        1: { ok: false, code: 'auto_grab_disabled', error: 'automatic grabbing is disabled' },
        2: { ok: false, code: 'auto_grab_disabled', error: 'automatic grabbing is disabled' },
      },
    })

    renderWantedPage()

    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByTitle('Select Dune'))
    fireEvent.click(screen.getByTitle('Select Hyperion'))

    clickBulkAction('Search')

    expect(await screen.findByText('No search was run. Automatic grabbing is off.')).toBeInTheDocument()
    // The selection survives, so flipping the setting and pressing Search
    // again does not mean re-picking every book.
    expect(screen.getByText('2 selected')).toBeInTheDocument()
    // And the list is not reloaded, because nothing changed.
    expect(api.listWantedPage).toHaveBeenCalledTimes(1)
  })
})

// #4656: with no enabled download client the server refuses the search with
// its own code. Before the fix it answered ok:true, ran every indexer and then
// dropped the results, while the page just reloaded.
describe('WantedPage with no download client (#4656)', () => {
  const refused = {
    results: {
      1: { ok: false, code: 'no_download_client', error: 'no download client is enabled' },
      2: { ok: false, code: 'no_download_client', error: 'no download client is enabled' },
    },
  }

  it('says no client is enabled when the selection Search is refused, and keeps the selection', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune' }),
      makeBook({ id: 2, title: 'Hyperion' }),
    ]))
    vi.mocked(api.bulkActionWanted).mockResolvedValue(refused)

    renderWantedPage()
    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByTitle('Select Dune'))
    fireEvent.click(screen.getByTitle('Select Hyperion'))
    clickBulkAction('Search')

    expect(await screen.findByText('No search was run. No download client is enabled.')).toBeInTheDocument()
    expect(screen.queryByText('No search was run. Automatic grabbing is off.')).not.toBeInTheDocument()
    expect(screen.getByText('2 selected')).toBeInTheDocument()
    expect(api.listWantedPage).toHaveBeenCalledTimes(1)
  })

  it('says no client is enabled when Search this page is refused, without reloading', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune' }),
      makeBook({ id: 2, title: 'Hyperion' }),
    ]))
    vi.mocked(api.bulkActionWanted).mockResolvedValue(refused)

    renderWantedPage()
    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: 'wanted.searchPage' }))
    await acceptConfirm()

    expect(await screen.findByText('No search was run. No download client is enabled.')).toBeInTheDocument()
    expect(api.listWantedPage).toHaveBeenCalledTimes(1)
  })

  // #4760: with no client enabled the bulk search is not the main action.
  it('marks Search this page aria-disabled with a linked reason when no download client is enabled', async () => {
    vi.mocked(api.setupState).mockResolvedValue({ hasIndexer: true, hasClient: false, hasAuthor: true, hasGrab: false, hasImport: false, complete: false })
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))

    renderWantedPage()
    await screen.findByRole('link', { name: 'Dune' })
    const link = await screen.findByRole('link', { name: 'search.addClientToDownload' })
    expect(link).toHaveAttribute('href', '/settings?tab=clients')
    const button = screen.getByRole('button', { name: 'wanted.searchPage' })
    expect(button).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(button)
    expect(vi.mocked(api.bulkActionWanted)).not.toHaveBeenCalled()
  })

  it('leaves Search this page alone when a client is enabled or the answer is unknown', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    for (const answer of [
      () => Promise.resolve({ hasIndexer: true, hasClient: true, hasAuthor: true, hasGrab: true, hasImport: true, complete: true }),
      () => Promise.reject(new Error('boom')),
      () => new Promise<never>(() => {}),
    ]) {
      vi.mocked(api.setupState).mockImplementation(answer)
      const { unmount } = renderWantedPage()
      await screen.findByRole('link', { name: 'Dune' })
      await act(async () => { await Promise.resolve() })
      expect(screen.getByRole('button', { name: 'wanted.searchPage' })).not.toHaveAttribute('aria-disabled')
      expect(screen.queryByRole('link', { name: 'search.addClientToDownload' })).not.toBeInTheDocument()
      unmount()
    }
  })

  it('names the download client setting in the English message', () => {
    expect(enLocale.search.noDownloadClient).toContain('Settings, Download Clients')
  })
})

describe('WantedPage — live polling (#1161)', () => {
  it('polls the wanted list so background changes appear without a reload', async () => {
    vi.useFakeTimers()
    vi.mocked(api.listWantedPage)
      .mockResolvedValueOnce(pageOf([makeBook({ id: 1, title: 'Stays Wanted' }), makeBook({ id: 2, title: 'Grabbed Away' })]))
      .mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Stays Wanted' })]))

    renderWantedPage()
    await act(async () => { await vi.advanceTimersByTimeAsync(0) }) // initial load
    expect(screen.getByText('Grabbed Away')).toBeInTheDocument()
    expect(vi.mocked(api.listWantedPage).mock.calls.length).toBe(1)

    // A background auto-grab removes book 2 from the wanted set; the 5s poll
    // reflects it without a manual reload.
    await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
    expect(vi.mocked(api.listWantedPage).mock.calls.length).toBeGreaterThan(1)
    expect(screen.queryByText('Grabbed Away')).not.toBeInTheDocument()
    expect(screen.getByText('Stays Wanted')).toBeInTheDocument()
  })
})

describe('WantedPage — book link nav state (#2548, book side)', () => {
  it('carries {ids, index} scoped to pageItems (this page’s slice), not the unpaginated filtered list', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Elantris' }),
      makeBook({ id: 2, title: 'Mistborn' }),
    ]))
    let located: Located | undefined
    renderWantedPage(loc => { located = loc })

    await screen.findByText('Mistborn')
    fireEvent.click(screen.getByText('Mistborn'))

    await waitFor(() => expect(located?.pathname).toBe('/book/2'))
    expect(located?.state).toEqual({ ids: [1, 2], index: 1, hopDepth: 1 })
  })

  it('narrows the carried ids to the search-filtered set, not every wanted book', async () => {
    serverLike([
      makeBook({ id: 1, title: 'Elantris' }),
      makeBook({ id: 2, title: 'Mistborn' }),
      makeBook({ id: 3, title: 'Warbreaker' }),
    ])
    let located: Located | undefined
    renderWantedPage(loc => { located = loc })

    await screen.findByText('Mistborn')
    fireEvent.change(screen.getByPlaceholderText('Search by title or author...'), {
      target: { value: 'Mist' },
    })
    // Narrows the visible list to just Mistborn — Elantris and Warbreaker
    // must also be dropped from the carried ids, not just hidden.
    await waitFor(() => expect(screen.queryByText('Elantris')).not.toBeInTheDocument())

    fireEvent.click(screen.getByText('Mistborn'))

    await waitFor(() => expect(located?.pathname).toBe('/book/2'))
    expect(located?.state).toEqual({ ids: [2], index: 0, hopDepth: 1 })
  })
})

// A book whose author is unmonitored is never searched by the sweep (#2742),
// so on this page it is indistinguishable from one whose grab is slow. The row
// says which it is, and only for the rows it applies to.
describe('WantedPage row unmonitor button', () => {
  it('names the book, not the author, in the shipped English wording (#4664)', () => {
    expect(enLocale.wanted.unmonitorBook).toBe('Unmonitor book')
  })

  it('labels the row button Unmonitor book next to the author warning', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune', authorUnmonitored: true })]))
    render(<MemoryRouter><WantedPage /></MemoryRouter>)
    await screen.findByText('Dune')
    expect(screen.getByTestId('wanted-author-unmonitored')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Unmonitor book' })).toBeInTheDocument()
  })
})

describe('WantedPage author monitoring hint', () => {
  const renderPage = () => render(<MemoryRouter><WantedPage /></MemoryRouter>)

  it('marks only the affected rows, with a short label, and says why once above the list', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune', authorUnmonitored: true }),
      makeBook({ id: 2, title: 'Messiah' }),
      makeBook({ id: 3, title: 'Children of Dune', authorUnmonitored: true }),
    ]))
    renderPage()
    await screen.findByText('Dune')
    expect(screen.getAllByTestId('wanted-author-unmonitored')).toHaveLength(2)
    expect(screen.queryByText(/not searched automatically/)).not.toBeInTheDocument()
    const banner = screen.getByTestId('wanted-unmonitored-banner')
    expect(banner).toHaveTextContent('2 books are for unmonitored authors')
    expect(within(banner).getByRole('link', { name: 'View unmonitored authors' })).toHaveAttribute('href', '/authors')
    // The banner must not claim Bindery never searches: monitoring a book or
    // pressing Search still runs one search (#4734).
    expect(banner).toHaveTextContent('automatic searches skip these books')
    expect(banner).toHaveTextContent('Turning Monitored on for a book, or pressing Search, can still search once.')
    expect(banner).not.toHaveTextContent('never searches')
  })

  it('shows no banner when no row is for an unmonitored author', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 2, title: 'Messiah' })]))
    renderPage()
    await screen.findByText('Messiah')
    expect(screen.queryByTestId('wanted-unmonitored-banner')).not.toBeInTheDocument()
  })

  it('the link opens Authors on the unmonitored filter', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune', authorUnmonitored: true })]))
    renderPage()
    await screen.findByText('Dune')
    fireEvent.click(screen.getByRole('link', { name: 'View unmonitored authors' }))
    expect(localStorage.getItem('bindery.filter.authors.monitored')).toBe('unmonitored')
    localStorage.removeItem('bindery.filter.authors.monitored')
  })

  it('monitors each distinct author of the rows on the page after a confirm that names the count', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune', authorId: 20, authorUnmonitored: true }),
      makeBook({ id: 2, title: 'Messiah', authorId: 20, authorUnmonitored: true }),
      makeBook({ id: 3, title: 'Emma', authorId: 21, authorUnmonitored: true }),
      makeBook({ id: 4, title: 'Persuasion', authorId: 22 }),
    ]))
    vi.mocked(api.updateAuthor).mockResolvedValue(author)
    renderPage()
    await screen.findByText('Dune')
    fireEvent.click(screen.getByRole('button', { name: 'Monitor 2 authors on this page' }))
    expect(api.updateAuthor).not.toHaveBeenCalled()
    const body = confirmDialog()
    expect(body).toHaveTextContent('Monitor 2 authors from this page?')
    expect(body).toHaveTextContent('including ones on other pages')
    expect(body).toHaveTextContent('only while automatic grabbing is on')
    expect(body).toHaveTextContent('daily profile refresh')
    expect(body).toHaveTextContent('Authors that are not on this page are not changed.')
    await acceptConfirm()
    await waitFor(() => expect(api.updateAuthor).toHaveBeenCalledTimes(2))
    expect(api.updateAuthor).toHaveBeenCalledWith(20, { monitored: true })
    expect(api.updateAuthor).toHaveBeenCalledWith(21, { monitored: true })
    await waitFor(() => expect(api.listWantedPage).toHaveBeenCalledTimes(2))
  })

  it('reports a partial failure with counts, reloads, and re-enables the button', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Dune', authorId: 20, authorUnmonitored: true }),
      makeBook({ id: 2, title: 'Emma', authorId: 21, authorUnmonitored: true }),
      makeBook({ id: 3, title: 'Ulysses', authorId: 22, authorUnmonitored: true }),
    ]))
    vi.mocked(api.updateAuthor).mockImplementation(async id => {
      if (id === 21) throw new ApiError(404, { error: 'not found' }, 'Not Found')
      if (id === 22) throw new ApiError(500, { error: 'secret internal detail' }, 'Server Error')
      return author
    })
    renderPage()
    await screen.findByText('Dune')
    fireEvent.click(screen.getByRole('button', { name: 'Monitor 3 authors on this page' }))
    await acceptConfirm()
    expect(await screen.findByText('Monitored 1 of 3 authors. 1 not found or not yours to change, 1 failed.')).toBeInTheDocument()
    expect(screen.queryByText(/secret internal detail/)).not.toBeInTheDocument()
    await waitFor(() => expect(api.listWantedPage).toHaveBeenCalledTimes(2))
    expect(screen.getByRole('button', { name: 'Monitor 3 authors on this page' })).toBeEnabled()
  })
})

// An Upcoming book (#2523) is held out of the scheduled search until its
// release date, so the row says so, and only for the rows it applies to.
describe('WantedPage upcoming books', () => {
  it('marks a held row as upcoming and leaves the others alone', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Oathbringer', searchHeldUntil: '2027-01-15T00:00:00Z' }),
      makeBook({ id: 2, title: 'Dune' }),
    ]))
    renderWantedPage()
    await screen.findByText('Oathbringer')
    expect(screen.getAllByTestId('wanted-upcoming')).toHaveLength(1)
  })

  it('asks the server for only the upcoming books when filtered', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' })]))
    renderWantedPage()
    await screen.findByRole('link', { name: 'Dune' })
    fireEvent.click(screen.getByRole('button', { name: /^common\.filters/ }))
    fireEvent.click(screen.getByRole('radio', { name: 'wanted.upcomingOnly' }))
    await waitFor(() => expect(api.listWantedPage).toHaveBeenLastCalledWith(expect.objectContaining({ upcoming: 'only' })))
  })
})

// The hold ends on the release date, which the server sends as UTC midnight.
// It is a calendar date, so a browser west of UTC must not show the day before.
describe('WantedPage upcoming date west of UTC', () => {
  useTimeZone('America/Los_Angeles')

  it('runs in a zone west of UTC', () => {
    expect(new Date('2027-01-15T00:00:00Z').getDate()).toBe(14)
  })

  it('shows the release day, not the day before', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Oathbringer', searchHeldUntil: '2027-01-15T00:00:00Z' }),
    ]))
    renderWantedPage()
    await screen.findByText('Oathbringer')
    const note = screen.getByTestId('wanted-upcoming').textContent ?? ''
    expect(note).toContain('15')
    expect(note).toContain('2027')
    expect(note).not.toContain('14')
  })

  it('leaves the date blank rather than printing an unparseable one', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([
      makeBook({ id: 1, title: 'Oathbringer', searchHeldUntil: 'nope' }),
    ]))
    renderWantedPage()
    await screen.findByText('Oathbringer')
    expect(screen.getByTestId('wanted-upcoming').textContent).toBe('Upcoming until ')
  })
})

describe('WantedPage filter bar', () => {
  it('sends sort and format to the server, and searches the page on screen after confirming', async () => {
    vi.mocked(api.listWantedPage).mockResolvedValue(pageOf([makeBook({ id: 1, title: 'Dune' }), makeBook({ id: 2, title: 'Hyperion' })]))
    renderWantedPage()
    await screen.findByRole('link', { name: 'Dune' })

    fireEvent.click(screen.getByRole('button', { name: 'books.sortLabel' }))
    fireEvent.click(screen.getByRole('radio', { name: 'books.sortNewest' }))
    await waitFor(() => expect(api.listWantedPage).toHaveBeenLastCalledWith(expect.objectContaining({ sort: 'date-new' })))

    fireEvent.click(screen.getByRole('button', { name: /^common\.filters/ }))
    fireEvent.click(screen.getByRole('radio', { name: 'common.audiobook' }))
    await waitFor(() => expect(api.listWantedPage).toHaveBeenLastCalledWith(expect.objectContaining({ mediaType: 'audiobook', sort: 'date-new' })))

    // One page-level search instead of a green Search button per row. While
    // it runs the row buttons are off, so no book is sent twice.
    let finish: (v: unknown) => void = () => {}
    vi.mocked(api.bulkActionWanted).mockImplementationOnce(() => new Promise(r => { finish = r }) as never)
    fireEvent.click(await screen.findByRole('button', { name: 'wanted.searchPage' }))
    await acceptConfirm()
    await waitFor(() => expect(api.bulkActionWanted).toHaveBeenCalledWith([1, 2], 'search'))
    for (const b of screen.getAllByRole('button', { name: 'Search' })) expect(b).toBeDisabled()
    await act(async () => { finish({ results: {} }) })
    await waitFor(() => { for (const b of screen.getAllByRole('button', { name: 'Search' })) expect(b).toBeEnabled() })
  })
})
