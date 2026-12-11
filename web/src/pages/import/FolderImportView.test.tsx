import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'

// i18n: render the bare key, appending interpolation values (except defaultValue)
// so count/name assertions stay stable. Mirrors FolderScanSection.test.
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: unknown) => {
      if (!options || typeof options !== 'object') return key
      let out = key
      for (const [k, v] of Object.entries(options as Record<string, unknown>)) {
        if (k === 'defaultValue') continue
        out += ` ${k}=${String(v)}`
      }
      return out
    },
  }),
}))

vi.mock('../../api/client', () => ({
  api: {
    scanFolder: vi.fn(),
    listImportFolders: vi.fn(),
    batchImport: vi.fn(),
    listBooks: vi.fn(),
    // Reached through resolveBookQuery / CatalogueAdder (#1719).
    searchBooks: vi.fn(),
    lookupISBN: vi.fn(),
    lookupASIN: vi.fn(),
    addBook: vi.fn(),
    startMatchAll: vi.fn(),
    matchAllStatus: vi.fn(() => Promise.resolve({ status: 'idle', total: 0, done: 0, failed: 0, proposals: [] })),
    cancelMatchAll: vi.fn(() => Promise.resolve()),
  },
}))

import { api } from '../../api/client'
import type { Book, FolderScanResponse } from '../../api/client'
import FolderImportView from './FolderImportView'

const mockScan = api.scanFolder as ReturnType<typeof vi.fn>
const mockFolders = api.listImportFolders as ReturnType<typeof vi.fn>
const mockBatch = api.batchImport as ReturnType<typeof vi.fn>
const mockListBooks = api.listBooks as ReturnType<typeof vi.fn>
const mockSearchBooks = api.searchBooks as ReturnType<typeof vi.fn>
const mockLookupISBN = api.lookupISBN as ReturnType<typeof vi.fn>
const mockLookupASIN = api.lookupASIN as ReturnType<typeof vi.fn>
const mockAddBook = api.addBook as ReturnType<typeof vi.fn>

function scanResult(): FolderScanResponse {
  return {
    truncated: false,
    items: [
      {
        path: '/dl/Confident Book', name: 'Confident Book', match: 'confident',
        parsedTitle: 'Confident Book', parsedAuthor: 'A. Writer', detectedFormat: 'ebook',
        book: { id: 11, title: 'Confident Book', author: { authorName: 'A. Writer' } } as never,
        alreadyImported: false,
      },
      {
        path: '/dl/Maybe Book', name: 'Maybe Book', match: 'ambiguous',
        parsedTitle: 'Maybe Book', parsedAuthor: '', detectedFormat: 'ebook',
        candidates: [
          { id: 21, title: 'Maybe Book (1)', author: { authorName: 'X' } } as never,
          { id: 22, title: 'Maybe Book (2)', author: { authorName: 'Y' } } as never,
        ],
        alreadyImported: false,
      },
      {
        path: '/dl/Orphan', name: 'Orphan', match: 'none',
        parsedTitle: 'Orphan', parsedAuthor: '', detectedFormat: 'audiobook',
        alreadyImported: false,
      },
    ],
  }
}

async function scan() {
  mockScan.mockResolvedValue(scanResult())
  render(<FolderImportView />)
  fireEvent.change(screen.getByPlaceholderText('manualImport.pathPlaceholder'), { target: { value: '/dl' } })
  fireEvent.click(screen.getByText('manualImport.scan'))
  await waitFor(() => expect(screen.getByText('Confident Book')).toBeInTheDocument())
}

// The three per-row Import buttons render in MATCH_ORDER: confident, ambiguous, none.
function rowImportButtons() {
  return screen.getAllByText('manualImport.import') as HTMLButtonElement[]
}

describe('FolderImportView', () => {
  beforeEach(() => vi.clearAllMocks())

  it('renders scan results grouped by match status', async () => {
    await scan()
    expect(mockScan).toHaveBeenCalledWith('/dl', { includeImported: false })

    // One heading per non-empty group (plus a badge per row using the same key).
    expect(screen.getAllByText(/manualImport\.group\.confident/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/manualImport\.group\.ambiguous/).length).toBeGreaterThan(0)
    expect(screen.getAllByText(/manualImport\.group\.none/).length).toBeGreaterThan(0)

    // Every discovered unit is listed.
    expect(screen.getByText('Confident Book')).toBeInTheDocument()
    expect(screen.getByText('Maybe Book')).toBeInTheDocument()
    expect(screen.getByText('Orphan')).toBeInTheDocument()

    // Confident is preselected; its candidate radios don't exist, the none row
    // shows a library search box.
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()
    expect(screen.getByPlaceholderText('manualImport.searchPlaceholder')).toBeInTheDocument()
  })

  it('browses configured roots and uses the selected folder', async () => {
    mockFolders
      .mockResolvedValueOnce({ directories: ['/books', '/downloads'] })
      .mockResolvedValueOnce({ path: '/downloads', directories: ['/downloads/unsorted'] })
    render(<FolderImportView />)

    fireEvent.click(screen.getByText('manualImport.browse'))
    expect(await screen.findByText('/downloads')).toBeInTheDocument()
    expect(mockFolders).toHaveBeenCalledWith(undefined)

    fireEvent.click(screen.getByText('/downloads'))
    // Children show their own name; the full path is the button's title.
    expect(await screen.findByText('unsorted')).toHaveAttribute('title', '/downloads/unsorted')
    expect(mockFolders).toHaveBeenLastCalledWith('/downloads')

    fireEvent.click(screen.getByText('manualImport.browseUse'))
    expect(screen.getByPlaceholderText('manualImport.pathPlaceholder')).toHaveValue('/downloads')
  })

  it('goes back to the root list and closes', async () => {
    mockFolders
      .mockResolvedValueOnce({ path: '/downloads', directories: ['/downloads/unsorted'] })
      .mockResolvedValueOnce({ directories: ['/books', '/downloads'] })
    render(<FolderImportView />)
    fireEvent.click(screen.getByText('manualImport.browse'))
    expect(await screen.findByText('unsorted')).toBeInTheDocument()

    fireEvent.click(screen.getByText('manualImport.browseRoots'))
    expect(await screen.findByText('/books')).toBeInTheDocument()
    expect(mockFolders).toHaveBeenLastCalledWith(undefined)

    fireEvent.click(screen.getByText('manualImport.browseClose'))
    expect(screen.queryByText('/books')).not.toBeInTheDocument()
  })

  it('says when the folder list was cut short', async () => {
    mockFolders.mockResolvedValueOnce({ path: '/downloads', directories: ['/downloads/a'], truncated: true })
    render(<FolderImportView />)
    fireEvent.click(screen.getByText('manualImport.browse'))
    expect(await screen.findByText('manualImport.browseTruncated')).toBeInTheDocument()
  })

  it('enables import for an ambiguous unit once a candidate is picked', async () => {
    await scan()
    // Ambiguous row's per-row Import button starts disabled (no book chosen).
    expect(rowImportButtons()[1].disabled).toBe(true)
    // Bulk count reflects only the preselected confident unit.
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()

    // Pick the second candidate radio for the ambiguous unit.
    const radios = screen.getAllByRole('radio') as HTMLInputElement[]
    fireEvent.click(radios[1])

    expect(rowImportButtons()[1].disabled).toBe(false)
    expect(screen.getByText(/manualImport\.importSelected count=2/)).toBeInTheDocument()
  })

  it('submits the chosen items to the batch API', async () => {
    await scan()
    // Resolve the ambiguous unit too.
    fireEvent.click((screen.getAllByRole('radio') as HTMLInputElement[])[1])

    mockBatch.mockResolvedValue({
      accepted: 2, failed: 0,
      results: [
        { path: '/dl/Confident Book', accepted: true, downloadId: 5 },
        { path: '/dl/Maybe Book', accepted: true, downloadId: 6 },
      ],
    })
    fireEvent.click(screen.getByText(/manualImport\.importSelected count=2/))

    await waitFor(() => expect(mockBatch).toHaveBeenCalledTimes(1))
    expect(mockBatch).toHaveBeenCalledWith([
      { path: '/dl/Confident Book', bookId: 11, format: 'ebook' },
      { path: '/dl/Maybe Book', bookId: 22, format: 'ebook' },
    ])
    // Per-item success surfaced.
    await waitFor(() => expect(screen.getAllByText('manualImport.queued').length).toBe(2))
  })

  it('does not submit a none unit that has no selection', async () => {
    await scan()
    mockBatch.mockResolvedValue({
      accepted: 1, failed: 0,
      results: [{ path: '/dl/Confident Book', accepted: true, downloadId: 5 }],
    })
    // Only the confident unit is selected; the unresolved none unit is excluded.
    fireEvent.click(screen.getByText(/manualImport\.importSelected count=1/))

    await waitFor(() => expect(mockBatch).toHaveBeenCalledTimes(1))
    const submitted = mockBatch.mock.calls[0][0] as Array<{ path: string }>
    expect(submitted.map(i => i.path)).toEqual(['/dl/Confident Book'])
    expect(submitted.some(i => i.path === '/dl/Orphan')).toBe(false)
  })

  it('resolves a none unit against an existing catalogue book via search', async () => {
    await scan()
    const picked: Book = { id: 99, title: 'Found In Library', author: { authorName: 'Z' } } as never
    mockListBooks.mockResolvedValue({ items: [picked], total: 1 })

    const search = screen.getByPlaceholderText('manualImport.searchPlaceholder')
    fireEvent.change(search, { target: { value: 'found' } })

    // Debounced search resolves and offers the existing book; pick it.
    const option = await screen.findByText('Found In Library')
    fireEvent.click(option)

    // The none unit now counts toward the import selection.
    expect(screen.getByText(/manualImport\.importSelected count=2/)).toBeInTheDocument()

    mockBatch.mockResolvedValue({
      accepted: 2, failed: 0,
      results: [
        { path: '/dl/Confident Book', accepted: true, downloadId: 5 },
        { path: '/dl/Orphan', accepted: true, downloadId: 7 },
      ],
    })
    fireEvent.click(screen.getByText(/manualImport\.importSelected count=2/))
    await waitFor(() => expect(mockBatch).toHaveBeenCalledTimes(1))
    expect(mockBatch).toHaveBeenCalledWith(
      expect.arrayContaining([{ path: '/dl/Orphan', bookId: 99, format: 'audiobook' }]),
    )
  })

  it('creates an unmatched unit\'s book from a metadata search and imports against it', async () => {
    await scan()

    // The metadata search is offered only on the unresolved `none` unit.
    fireEvent.click(screen.getByText('manualImport.metadataOpen'))

    // Prefilled from what the scan parsed out of the file, so the user edits a
    // query instead of retyping one.
    const term = screen.getByPlaceholderText('manualImport.metadataPlaceholder') as HTMLInputElement
    expect(term.value).toBe('Orphan')

    mockSearchBooks.mockResolvedValue([
      { foreignBookId: 'OL1W', title: 'Orphan Works', author: { authorName: 'A. Writer', foreignAuthorId: 'OL9A' } },
    ])
    fireEvent.click(screen.getByText('manualImport.metadataSearch'))
    await screen.findByText('Orphan Works')

    mockAddBook.mockResolvedValue({ id: 77, title: 'Orphan Works', author: { authorName: 'A. Writer' } })
    fireEvent.click(screen.getByText('manualImport.metadataAdd'))
    await waitFor(() => expect(mockAddBook).toHaveBeenCalledTimes(1))

    // searchOnAdd MUST be false: the file is already on disk, so searching
    // indexers for it would grab a second copy.
    expect(mockAddBook).toHaveBeenCalledWith({
      foreignBookId: 'OL1W',
      foreignAuthorId: 'OL9A',
      authorName: 'A. Writer',
      searchOnAdd: false,
    })

    // The created book resolves the unit, which now imports like any other.
    expect(screen.getByText(/manualImport\.importSelected count=2/)).toBeInTheDocument()
    mockBatch.mockResolvedValue({
      accepted: 2, failed: 0,
      results: [
        { path: '/dl/Confident Book', accepted: true, downloadId: 5 },
        { path: '/dl/Orphan', accepted: true, downloadId: 7 },
      ],
    })
    fireEvent.click(screen.getByText(/manualImport\.importSelected count=2/))
    await waitFor(() => expect(mockBatch).toHaveBeenCalledTimes(1))
    expect(mockBatch).toHaveBeenCalledWith(
      expect.arrayContaining([{ path: '/dl/Orphan', bookId: 77, format: 'audiobook' }]),
    )
  })

  it('routes an ISBN query to the lookup endpoint rather than the term search', async () => {
    await scan()
    fireEvent.click(screen.getByText('manualImport.metadataOpen'))
    fireEvent.change(screen.getByPlaceholderText('manualImport.metadataPlaceholder'), {
      target: { value: '978-0-441-47812-5' },
    })
    mockLookupISBN.mockResolvedValue({ foreignBookId: 'OL2W', title: 'Dune', author: { authorName: 'Frank Herbert' } })
    fireEvent.click(screen.getByText('manualImport.metadataSearch'))

    await screen.findByText('Dune')
    expect(mockLookupISBN).toHaveBeenCalledWith('9780441478125')
    expect(mockSearchBooks).not.toHaveBeenCalled()
  })

  // A numeric ASIN is shaped like an ISBN-10, so it must reach the ASIN lookup
  // and not the ISBN one (#4200).
  it('prefills the file\'s ASIN, looks it up as an ASIN and offers a title search', async () => {
    const res = scanResult()
    res.items[2].asin = '177424845X'
    mockScan.mockResolvedValue(res)
    render(<FolderImportView />)
    fireEvent.change(screen.getByPlaceholderText('manualImport.pathPlaceholder'), { target: { value: '/dl' } })
    fireEvent.click(screen.getByText('manualImport.scan'))
    fireEvent.click(await screen.findByText('manualImport.metadataOpen'))

    const term = screen.getByPlaceholderText('manualImport.metadataPlaceholder') as HTMLInputElement
    expect(term.value).toBe('177424845X')
    expect(mockLookupASIN).not.toHaveBeenCalled()

    mockLookupASIN.mockRejectedValue(new Error('No book found for ASIN 177424845X.'))
    fireEvent.click(screen.getByText('manualImport.metadataSearch'))
    await screen.findByRole('alert')
    expect(mockLookupASIN).toHaveBeenCalledWith('177424845X')
    expect(mockLookupISBN).not.toHaveBeenCalled()
    expect(mockSearchBooks).not.toHaveBeenCalled()

    mockSearchBooks.mockResolvedValue([{ foreignBookId: 'OL4W', title: 'Orphan Found', author: { authorName: 'A. Writer' } }])
    fireEvent.click(screen.getByText('manualImport.metadataByTitle'))
    await screen.findByText('Orphan Found')
    expect(mockSearchBooks).toHaveBeenCalledWith('Orphan')
    expect(term.value).toBe('Orphan')
    expect(screen.queryByText('manualImport.metadataByTitle')).not.toBeInTheDocument()
  })

  // The book offered for a file's ASIN is never ticked, and can be rejected
  // without picking it first (#4200).
  it('leaves an ASIN candidate unticked and keeps the searches beside it', async () => {
    const res = scanResult()
    res.items = [{
      ...res.items[2], match: 'ambiguous', asin: 'B07X7KKYSC',
      candidates: [{ id: 31, title: 'Tagged Book', author: { authorName: 'Z' } } as never],
    }]
    mockScan.mockResolvedValue(res)
    render(<FolderImportView />)
    fireEvent.change(screen.getByPlaceholderText('manualImport.pathPlaceholder'), { target: { value: '/dl' } })
    fireEvent.click(screen.getByText('manualImport.scan'))

    expect(await screen.findByRole('radio')).not.toBeChecked()
    expect(screen.getByRole('checkbox', { name: /manualImport\.selectUnit/ })).not.toBeChecked()
    expect(screen.getByPlaceholderText('manualImport.searchPlaceholder')).toBeInTheDocument()
    fireEvent.click(screen.getByText('manualImport.metadataOpen'))
    expect((screen.getByPlaceholderText('manualImport.metadataPlaceholder') as HTMLInputElement).value).toBe('B07X7KKYSC')
  })

  it('refuses to add a metadata result that carries no author name', async () => {
    await scan()
    fireEvent.click(screen.getByText('manualImport.metadataOpen'))
    mockSearchBooks.mockResolvedValue([{ foreignBookId: 'OL3W', title: 'Authorless', author: undefined }])
    fireEvent.click(screen.getByText('manualImport.metadataSearch'))

    await screen.findByText('Authorless')
    const addBtn = screen.getByText('manualImport.metadataAdd') as HTMLButtonElement
    expect(addBtn.disabled).toBe(true)
    fireEvent.click(addBtn)
    expect(mockAddBook).not.toHaveBeenCalled()
  })

  it('re-scans with includeImported when "show already imported" is toggled on', async () => {
    await scan()
    mockScan.mockClear()
    mockScan.mockResolvedValue({
      truncated: false,
      items: [{
        path: '/dl/Already Imported', name: 'Already Imported', match: 'confident',
        parsedTitle: 'Already Imported', parsedAuthor: '', detectedFormat: 'ebook',
        book: { id: 33, title: 'Already Imported' } as never, alreadyImported: true,
      }],
    })

    fireEvent.click(screen.getByLabelText('manualImport.showImported'))

    expect(mockScan).toHaveBeenCalledWith('/dl', { includeImported: true })
    await waitFor(() => expect(screen.getByText('manualImport.alreadyImported')).toBeInTheDocument())
  })

  it('labels a source already handed off to the external tool and leaves it unticked', async () => {
    await scan()
    mockScan.mockClear()
    mockScan.mockResolvedValue({
      truncated: false,
      items: [{
        path: '/dl/Moby Dick.epub', name: 'Moby Dick.epub', match: 'confident',
        parsedTitle: 'Moby Dick', parsedAuthor: 'Herman Melville', detectedFormat: 'ebook',
        book: { id: 44, title: 'Moby Dick' } as never, alreadyImported: true, handedOff: true,
      }],
    })
    fireEvent.click(screen.getByLabelText('manualImport.showImported'))

    await waitFor(() => expect(screen.getByText('manualImport.handedOff')).toBeInTheDocument())
    expect(screen.queryByText('manualImport.alreadyImported')).not.toBeInTheDocument()
    const rowCheckbox = screen.getByLabelText('manualImport.selectUnit name=Moby Dick.epub') as HTMLInputElement
    expect(rowCheckbox.checked).toBe(false)
  })

  it('shows the truncation banner even when filtering leaves no items (#2480)', async () => {
    mockScan.mockResolvedValue({ truncated: true, items: [] })
    render(<FolderImportView />)
    fireEvent.change(screen.getByPlaceholderText('manualImport.pathPlaceholder'), { target: { value: '/dl' } })
    fireEvent.click(screen.getByText('manualImport.scan'))

    await waitFor(() => expect(screen.getByText('manualImport.emptyHidesImported')).toBeInTheDocument())
    expect(screen.getByText('manualImport.truncated')).toBeInTheDocument()
  })

  it('says already imported files are hidden rather than calling the folder empty (#2480)', async () => {
    mockScan.mockResolvedValue({ truncated: false, items: [] })
    render(<FolderImportView />)
    fireEvent.change(screen.getByPlaceholderText('manualImport.pathPlaceholder'), { target: { value: '/dl' } })
    fireEvent.click(screen.getByText('manualImport.scan'))

    await waitFor(() => expect(screen.getByText('manualImport.emptyHidesImported')).toBeInTheDocument())
    expect(screen.queryByText('manualImport.empty')).not.toBeInTheDocument()

    // With nothing filtered, an empty result really is an empty folder.
    fireEvent.click(screen.getByLabelText('manualImport.showImported'))
    await waitFor(() => expect(screen.getByText('manualImport.empty')).toBeInTheDocument())
    expect(screen.queryByText('manualImport.emptyHidesImported')).not.toBeInTheDocument()
  })

  it('clears a stale truncation banner once a later scan reports untruncated', async () => {
    mockScan.mockResolvedValue({ truncated: true, items: [] })
    render(<FolderImportView />)
    fireEvent.change(screen.getByPlaceholderText('manualImport.pathPlaceholder'), { target: { value: '/dl' } })
    fireEvent.click(screen.getByText('manualImport.scan'))
    await waitFor(() => expect(screen.getByText('manualImport.truncated')).toBeInTheDocument())

    // A second scan (e.g. after narrowing the folder) that is NOT truncated
    // must not leave the earlier banner showing.
    mockScan.mockResolvedValue({ truncated: false, items: [] })
    fireEvent.click(screen.getByText('manualImport.scan'))
    await waitFor(() => expect(screen.queryByText('manualImport.truncated')).not.toBeInTheDocument())
  })

  it('does not let "select all" re-select an already-imported unit', async () => {
    await scan()
    mockScan.mockClear()
    mockScan.mockResolvedValue({
      truncated: false,
      items: [{
        path: '/dl/Already Imported', name: 'Already Imported', match: 'confident',
        parsedTitle: 'Already Imported', parsedAuthor: '', detectedFormat: 'ebook',
        book: { id: 33, title: 'Already Imported' } as never, alreadyImported: true,
      }],
    })
    fireEvent.click(screen.getByLabelText('manualImport.showImported'))
    await screen.findByText('Already Imported')

    // Starts unchecked and the per-row Import button starts disabled — the
    // whole point of not preselecting an already-imported match.
    const rowCheckbox = screen.getByLabelText('manualImport.selectUnit name=Already Imported') as HTMLInputElement
    expect(rowCheckbox.checked).toBe(false)
    const importButtons = screen.getAllByText('manualImport.import') as HTMLButtonElement[]
    expect(importButtons[importButtons.length - 1].disabled).toBe(true)

    // "Select all matched" must not silently sweep it in.
    fireEvent.click(screen.getByLabelText('manualImport.selectAll'))
    expect(rowCheckbox.checked).toBe(false)

    // Checking it by hand is still how you'd deliberately re-import it.
    fireEvent.click(rowCheckbox)
    expect(rowCheckbox.checked).toBe(true)
    expect(importButtons[importButtons.length - 1].disabled).toBe(false)
  })

  it('applies one pick to every track in the folder (#2935)', async () => {
    const book = { id: 44, title: 'The Primal Hunter', author: { authorName: 'Zogarth' } } as never
    const track = (n: string) => ({
      path: `/dl/Hunter/${n}.mp3`, name: `${n}.mp3`, match: 'none' as const,
      parsedTitle: n, parsedAuthor: '', detectedFormat: 'audiobook', alreadyImported: false,
    })
    mockScan.mockResolvedValue({
      truncated: false,
      items: [
        { ...track('01'), match: 'confident', book },
        track('02'),
        track('03'),
        { path: '/dl/Other/01.mp3', name: 'other 01.mp3', match: 'none', parsedTitle: '', parsedAuthor: '', detectedFormat: 'audiobook', alreadyImported: false },
      ],
    })
    render(<FolderImportView />)
    fireEvent.change(screen.getByPlaceholderText('manualImport.pathPlaceholder'), { target: { value: '/dl' } })
    fireEvent.click(screen.getByText('manualImport.scan'))
    await screen.findByText('01.mp3')

    // Only the matched track offers it, counting its two folder mates and not
    // the track in another folder.
    const apply = screen.getByText(/manualImport\.applyToTracks count=2/)
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()
    fireEvent.click(apply)

    expect(screen.queryByText(/manualImport\.applyToTracks/)).not.toBeInTheDocument()
    expect(screen.getByText(/manualImport\.importSelected count=3/)).toBeInTheDocument()

    mockBatch.mockResolvedValue({ accepted: 3, failed: 0, results: [] })
    fireEvent.click(screen.getByText(/manualImport\.importSelected count=3/))
    await waitFor(() => expect(mockBatch).toHaveBeenCalledTimes(1))
    expect(mockBatch).toHaveBeenCalledWith([
      { path: '/dl/Hunter/01.mp3', bookId: 44, format: 'audiobook' },
      { path: '/dl/Hunter/02.mp3', bookId: 44, format: 'audiobook' },
      { path: '/dl/Hunter/03.mp3', bookId: 44, format: 'audiobook' },
    ])
  })
})

describe('FolderImportView Match all', () => {
  const mockStart = api.startMatchAll as ReturnType<typeof vi.fn>
  const proposal = (confident: boolean) => ({
    path: '/dl/Orphan', foreignBookId: 'OL1W', foreignAuthorId: 'OL1A', authorName: 'New Author',
    title: 'Orphan', source: 'search' as const, score: confident ? 1 : 0.9, confident,
  })
  const finished = (p: ReturnType<typeof proposal>) => ({ status: 'completed', total: 2, done: 2, failed: 0, proposals: [p] })

  beforeEach(() => vi.clearAllMocks())

  it('ticks a confident proposal and imports it by proposal, adding nothing before that', async () => {
    mockStart.mockResolvedValue(finished(proposal(true)))
    mockBatch.mockResolvedValue({ accepted: 1, failed: 0, results: [] })
    await scan()
    fireEvent.click(screen.getByText('manualImport.matchAll'))
    await waitFor(() => expect(screen.getByText(/manualImport\.importSelected count=2/)).toBeInTheDocument())
    expect(mockStart).toHaveBeenCalledWith('/dl', [
      { path: '/dl/Maybe Book', asin: undefined, title: 'Maybe Book', author: '' },
      { path: '/dl/Orphan', asin: undefined, title: 'Orphan', author: '' },
    ])
    expect(mockBatch).not.toHaveBeenCalled()
    expect(mockAddBook).not.toHaveBeenCalled()

    fireEvent.click(screen.getByText(/manualImport\.importSelected count=2/))
    await waitFor(() => expect(mockBatch).toHaveBeenCalledTimes(2))
    expect(mockBatch).toHaveBeenNthCalledWith(2, [{
      path: '/dl/Orphan', format: 'audiobook',
      proposal: { foreignBookId: 'OL1W', foreignAuthorId: 'OL1A', authorName: 'New Author' },
    }])
  })

  it('leaves a weak proposal unticked, also under Select all, and Clear removes it', async () => {
    mockStart.mockResolvedValue(finished(proposal(false)))
    await scan()
    fireEvent.click(screen.getByText('manualImport.matchAll'))
    await waitFor(() => expect(screen.getByText('manualImport.clear')).toBeInTheDocument())
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()

    fireEvent.click(screen.getByLabelText('manualImport.selectAll'))
    expect(screen.getByText(/manualImport\.importSelected count=0/)).toBeInTheDocument()
    fireEvent.click(screen.getByLabelText('manualImport.selectAll'))
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()

    fireEvent.click(screen.getByText('manualImport.clear'))
    expect(screen.queryByText('manualImport.clear')).not.toBeInTheDocument()
  })
})

describe('FolderImportView Match all safety', () => {
  const mockStart = api.startMatchAll as ReturnType<typeof vi.fn>
  const mockStatus = api.matchAllStatus as ReturnType<typeof vi.fn>
  const mockCancel = api.cancelMatchAll as ReturnType<typeof vi.fn>
  const proposal = (path: string, extra: object = {}) => ({
    path, foreignBookId: 'OL1W', foreignAuthorId: 'OL1A', authorName: 'New Author',
    title: 'Orphan', source: 'search' as const, score: 1, confident: true, ...extra,
  })
  const run = (status: string, proposals: object[]) => ({ status, folder: '/dl', total: 2, done: 2, failed: 0, proposals })

  beforeEach(() => vi.clearAllMocks())

  async function matchAll(proposals: object[]) {
    mockStart.mockResolvedValue(run('completed', proposals))
    await scan()
    fireEvent.click(screen.getByText('manualImport.matchAll'))
    await waitFor(() => expect(screen.getAllByText('manualImport.clear')).toHaveLength(proposals.length))
  }

  it('does not tick a proposal on an ambiguous row, also under Select all', async () => {
    await matchAll([proposal('/dl/Maybe Book')])
    fireEvent.click(screen.getByLabelText('manualImport.selectAll'))
    fireEvent.click(screen.getByLabelText('manualImport.selectAll'))
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()
  })

  it('leaves different units proposed as one new book unticked', async () => {
    await matchAll([proposal('/dl/Maybe Book'), proposal('/dl/Orphan')])
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()
  })

  it('does not tick a library book that already has a file', async () => {
    await matchAll([proposal('/dl/Orphan', { libraryHasFile: true, libraryBook: { id: 5, title: 'Orphan' } })])
    expect(screen.getByText(/manualImport\.importSelected count=1/)).toBeInTheDocument()
  })

  it('offers a run found on load, and Resume scans its folder and applies it', async () => {
    mockStatus.mockResolvedValue(run('completed', [proposal('/dl/Orphan')]))
    mockScan.mockResolvedValue(scanResult())
    render(<FolderImportView />)
    fireEvent.click(await screen.findByText('manualImport.matchAllResume'))
    await waitFor(() => expect(screen.getByText(/manualImport\.importSelected count=2/)).toBeInTheDocument())
    expect(mockScan).toHaveBeenCalledWith('/dl', { includeImported: false })
  })

  it('can stop a run found on load', async () => {
    mockStatus.mockResolvedValue(run('running', []))
    render(<FolderImportView />)
    fireEvent.click(await screen.findByText('manualImport.matchAllStop'))
    expect(mockCancel).toHaveBeenCalled()
    expect(screen.queryByText('manualImport.matchAllResume')).not.toBeInTheDocument()
  })
})
