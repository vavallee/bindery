import { useEffect } from 'react'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useTimeZone } from '../test/useTimeZone'
import { http, HttpResponse } from 'msw'
import { MemoryRouter, useLocation } from 'react-router'
import BooksPage from './BooksPage'
import { apiUrl, server } from '../test/msw'
import { api, type Book } from '../api/client'

// BooksPage talks to the API through the real `api` client. Most tests mock at
// the network layer with MSW so the fetch/parse path is exercised end to end;
// the stale-response regression spies on listBooks only to control completion
// order precisely.
//
// i18n and Pagination are stubbed exactly like the other list-page tests
// (WantedPage/QueuePage/AuthorsPage) so the assertions can target stable,
// human-readable strings.
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: string | Record<string, unknown>, extra?: Record<string, unknown>) => {
      const labels: Record<string, string> = {
        'books.title': 'Books',
        'books.countLabel': 'books',
        'books.searchPlaceholder': 'Search by title or author...',
        'books.sortLabel': 'Sort:',
        'books.sortTitleAZ': 'A-Z',
        'books.sortTitleZA': 'Z-A',
        'books.sortNewest': 'Newest',
        'books.sortOldest': 'Oldest',
        'books.sortAuthorAZ': 'Author A-Z',
        'books.sortAuthorZA': 'Author Z-A',
        'books.typeLabel': 'Type:',
        'books.empty': 'No books in your library yet',
        'books.emptyHint':
          'Add a book directly, or add an author to monitor their catalogue.',
        'books.noMatch': 'No books match your search.',
        'books.statusWanted': 'Wanted',
        'books.statusImported': 'In library',
        'books.statusSkipped': 'Skipped',
        'books.colTitle': 'Title',
        'books.colAuthor': 'Author',
        'books.colYear': 'Year',
        'books.colType': 'Type',
        'books.colStatus': 'Status',
        'addToLibrary.title': 'Add to library',
        'addToLibrary.addBook': 'Add Book',
        'addToLibrary.description': 'Search by author, title, ISBN, or ASIN.',
        'addToLibrary.searchPlaceholderBook': 'Title, ISBN, or ASIN',
        'addToLibrary.searching': 'Searching...',
        'addToLibrary.select': 'Select',
        'addToLibrary.selectBook': `Select ${(options as Record<string, unknown> | undefined)?.title ?? ''}`,
        'addToLibrary.book.confirmAdd': 'Add book',
        'addToLibrary.backToResults': 'Back to results',
        'addToLibrary.book.format': 'Format',
        'addToLibrary.book.formatLabel': 'Format to add',
        'addToLibrary.book.formatHint': 'Choose which format to add',
        'addToLibrary.book.defaultFormat': 'Default',
        'addToLibrary.book.autoSearchLabel': 'Search indexers after adding',
        'addToLibrary.book.autoSearchHint': 'Try to grab the book automatically after adding it to wanted.',
        'addToLibrary.adding': 'Adding...',
        'common.all': 'All',
        'common.loading': 'Loading...',
        'common.ebook': 'Ebook',
        'common.audiobook': 'Audiobook',
        'common.both': 'Both',
        'common.search': 'Search',
        'common.cancel': 'Cancel',
        'search.autoGrabDisabled': 'No search was run. Automatic grabbing is off.',
        'search.noDownloadClient': 'No search was run. No download client is enabled.',
      }
      if (labels[key]) return labels[key]
      if (typeof options === 'string') return options.replace(/\{\{(\w+)\}\}/g, (_, k: string) => String(extra?.[k] ?? ''))
      return key
    },
  }),
}))

// Pagination renders nothing here; its own behaviour is covered elsewhere and
// it is irrelevant to the data/empty/error states under test.
vi.mock('../components/Pagination', () => ({ default: () => null }))

function makeBook(overrides: Partial<Book> & Pick<Book, 'id' | 'title'>): Book {
  const { id, title, ...rest } = overrides
  return {
    id,
    foreignBookId: `book-${id}`,
    authorId: 1,
    title,
    description: '',
    imageUrl: '',
    releaseDate: undefined,
    genres: [],
    monitored: true,
    status: 'imported',
    filePath: '',
    mediaType: 'ebook',
    ebookFilePath: '',
    audiobookFilePath: '',
    excluded: false,
    author: undefined,
    ...rest,
  }
}

// useNeedsSetup fires these on mount; an empty config keeps the onboarding
// guidance out of the way so the empty-state assertion stays focused.
function stubSetupEndpoints() {
  server.use(
    http.get(apiUrl('/indexer'), () => HttpResponse.json([])),
    http.get(apiUrl('/downloadclient'), () => HttpResponse.json([])),
    // The unified Add dialog (#1227) fans out to the author search alongside
    // the book search and reads the primary-provider setting on open.
    http.get(apiUrl('/search/author'), () => HttpResponse.json([])),
    http.get(apiUrl('/setting/metadata.primary_provider'), () => new HttpResponse(null, { status: 404 })),
  )
}

type Located = { pathname: string; state: unknown }

function LocationProbe({ onLocation }: { onLocation: (location: Located) => void }) {
  const location = useLocation()
  useEffect(() => {
    onLocation({ pathname: location.pathname, state: location.state })
  }, [location, onLocation])
  return null
}

function renderBooksPage(onLocation?: (location: Located) => void) {
  return render(
    <MemoryRouter>
      {onLocation && <LocationProbe onLocation={onLocation} />}
      <BooksPage />
    </MemoryRouter>,
  )
}

beforeEach(() => {
  document.title = 'Bindery'
  stubSetupEndpoints()
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('BooksPage', () => {
  // #2805: the server has always accepted author-az / author-za, but only the
  // table's column header reached them, so the grid could not group by author.
  it('sorts the grid by author from the sort menu', async () => {
    const sorts: (string | null)[] = []
    server.use(
      http.get(apiUrl('/book'), ({ request }) => {
        sorts.push(new URL(request.url).searchParams.get('sort'))
        return HttpResponse.json({ items: [makeBook({ id: 1, title: 'Dune' })], total: 1, limit: 50, offset: 0 })
      }),
    )
    renderBooksPage()
    await waitFor(() => expect(sorts).toContain('title-az'))
    fireEvent.click(screen.getByRole('button', { name: /Sort/ }))
    fireEvent.click(await screen.findByRole('radio', { name: 'Author Z-A' }))
    await waitFor(() => expect(sorts.at(-1)).toBe('author-za'))
  })

  // #2669: with automatic grabbing off the server refuses a bulk search
  // instead of queueing it. This page ignored the response envelope entirely,
  // so it cleared the selection and reloaded as if the search had run.
  it.each([
    ['automatic grabbing is off', 'auto_grab_disabled', 'No search was run. Automatic grabbing is off.'],
    // #4656
    ['no download client is enabled', 'no_download_client', 'No search was run. No download client is enabled.'],
  ])('says nothing was searched when %s, and keeps the selection', async (_why, code, message) => {
    let listCalls = 0
    server.use(
      http.get(apiUrl('/book'), () => {
        listCalls++
        return HttpResponse.json({
          items: [makeBook({ id: 1, title: 'Dune', status: 'wanted' })],
          total: 1,
          limit: 50,
          offset: 0,
        })
      }),
      http.post(apiUrl('/book/bulk'), () =>
        HttpResponse.json({
          results: { 1: { ok: false, code, error: 'refused' } },
        }),
      ),
    )

    renderBooksPage()

    fireEvent.click(await screen.findByTitle('Select Dune'))
    const callsBefore = listCalls
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))

    expect(await screen.findByRole('alert')).toHaveTextContent(message)
    // The selection survives, so a retry after flipping the switch does not
    // mean re-picking every book, and the list is not reloaded because
    // nothing changed.
    expect(screen.getByTitle('Select Dune')).toBeChecked()
    await waitFor(() => expect(listCalls).toBe(callsBefore))
  })

  it('renders book titles returned by the server', async () => {
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({
          items: [
            makeBook({ id: 1, title: 'Dune' }),
            makeBook({ id: 2, title: 'Hyperion' }),
          ],
          total: 2,
          limit: 50,
          offset: 0,
        }),
      ),
    )

    renderBooksPage()

    // In the default grid view the title appears both as the card heading and
    // (for cover-less books) inside the placeholder, so assert via the heading.
    expect(
      await screen.findByRole('heading', { name: 'Dune' }),
    ).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Hyperion' })).toBeInTheDocument()
    // The phone keyboard's return key reads Search on the search box.
    expect(screen.getByPlaceholderText('Search by title or author...')).toHaveAttribute('enterkeyhint', 'search')
    // The empty state must not show when the library has books.
    expect(
      screen.queryByText('No books in your library yet'),
    ).not.toBeInTheDocument()
  })

  it('shows the empty-state copy and hint when the server returns no books', async () => {
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({ items: [], total: 0, limit: 50, offset: 0 }),
      ),
    )

    renderBooksPage()

    expect(
      await screen.findByText('No books in your library yet'),
    ).toBeInTheDocument()
    expect(
      screen.getByText(
        'Add a book directly, or add an author to monitor their catalogue.',
      ),
    ).toBeInTheDocument()
    // The "no match" copy is for a filtered empty result, not a truly empty library.
    expect(screen.queryByText('No books match your search.')).not.toBeInTheDocument()
  })

  it('does not crash and leaves the page in a handled empty state when the server errors', async () => {
    // load()'s catch() swallows the error (console.error) and clears loading,
    // so a 500 must not throw; the page should settle out of the loading state
    // with no books rendered.
    const consoleError = vi.spyOn(console, 'error').mockImplementation(() => {})
    server.use(
      http.get(apiUrl('/book'), () => new HttpResponse(null, { status: 500 })),
    )

    renderBooksPage()

    // The page header always renders; its presence proves no crash/unmount.
    expect(await screen.findByRole('heading', { name: 'Books' })).toBeInTheDocument()
    // Once the rejected request settles, the loading indicator is gone and the
    // empty-state copy is shown (books stays []).
    expect(
      await screen.findByText('No books in your library yet'),
    ).toBeInTheDocument()
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
    expect(consoleError).toHaveBeenCalled()

    consoleError.mockRestore()
  })

  it('offers a metadata search from an empty search and opens Add to library on that query', async () => {
    server.use(
      http.get(apiUrl('/book'), () => HttpResponse.json({ items: [], total: 0, limit: 50, offset: 0 })),
      http.get(apiUrl('/search/book'), () => HttpResponse.json({
        results: [],
        providers: { answered: ['openlibrary'], failed: [], failedReasons: {}, skipped: [] },
      })),
    )
    render(
      <MemoryRouter initialEntries={['/?q=Zzyzx']}>
        <BooksPage />
      </MemoryRouter>,
    )
    const button = await screen.findByTestId('books-search-metadata')
    expect(button).toHaveTextContent('Search metadata for "Zzyzx"')
    fireEvent.click(button)
    expect(screen.getByRole('dialog', { name: 'Add to library' })).toBeInTheDocument()
    expect(screen.getByPlaceholderText('Title, ISBN, or ASIN')).toHaveValue('Zzyzx')
  })

  it('does not offer a metadata search when only a filter, not a search, emptied the list', async () => {
    server.use(
      http.get(apiUrl('/book'), () => HttpResponse.json({ items: [], total: 0, limit: 50, offset: 0 })),
    )
    render(
      <MemoryRouter initialEntries={['/?media=audiobook']}>
        <BooksPage />
      </MemoryRouter>,
    )
    await screen.findByText('No books match your search.')
    expect(screen.queryByTestId('books-search-metadata')).not.toBeInTheDocument()
  })

  it('opens Add Book from the page and reloads after a successful add', async () => {
    let listCalls = 0
    server.use(
      http.get(apiUrl('/book'), () => {
        listCalls++
        return HttpResponse.json({ items: [], total: 0, limit: 50, offset: 0 })
      }),
      // Add to library asks for the provider outcome envelope (#4212).
      http.get(apiUrl('/search/book'), () => HttpResponse.json({
        results: [makeBook({ id: 0, title: 'Dune', foreignBookId: 'OL1W' })],
        providers: { answered: ['openlibrary'], failed: [], failedReasons: {}, skipped: [] },
      })),
      http.post(apiUrl('/author/book'), () => HttpResponse.json(
        makeBook({ id: 1, title: 'Dune', foreignBookId: 'OL1W' }),
      )),
    )

    renderBooksPage()
    await screen.findByText('No books in your library yet')

    const addBookButton = screen.getByRole('button', { name: 'Add Book' })
    fireEvent.click(addBookButton)
    expect(screen.getByRole('dialog', { name: 'Add to library' })).toBeInTheDocument()

    fireEvent.change(screen.getByPlaceholderText('Title, ISBN, or ASIN'), { target: { value: 'Dune' } })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    await screen.findByText('Dune')
    fireEvent.click(screen.getByRole('button', { name: 'Select Dune' }))
    fireEvent.click(screen.getByRole('button', { name: 'Add book' }))

    await waitFor(() => expect(listCalls).toBeGreaterThanOrEqual(2))
    expect(screen.queryByRole('dialog', { name: 'Add to library' })).not.toBeInTheDocument()
    await waitFor(() => expect(addBookButton).toHaveFocus())
  })

  it('ignores an older list response while the post-add refresh is pending', async () => {
    let resolveInitial!: (page: Awaited<ReturnType<typeof api.listBooks>>) => void
    let resolveRefresh!: (page: Awaited<ReturnType<typeof api.listBooks>>) => void
    const initial = new Promise<Awaited<ReturnType<typeof api.listBooks>>>(resolve => {
      resolveInitial = resolve
    })
    const refresh = new Promise<Awaited<ReturnType<typeof api.listBooks>>>(resolve => {
      resolveRefresh = resolve
    })
    const addedBook = makeBook({ id: 1, title: 'Dune', foreignBookId: 'OL1W' })
    const listBooks = vi.spyOn(api, 'listBooks')
      .mockReturnValueOnce(initial)
      .mockReturnValueOnce(refresh)
    server.use(
      // Add to library asks for the provider outcome envelope (#4212).
      http.get(apiUrl('/search/book'), () => HttpResponse.json({
        results: [makeBook({ id: 0, title: 'Dune', foreignBookId: 'OL1W' })],
        providers: { answered: ['openlibrary'], failed: [], failedReasons: {}, skipped: [] },
      })),
      http.post(apiUrl('/author/book'), () => HttpResponse.json(addedBook)),
    )

    renderBooksPage()
    fireEvent.click(screen.getByRole('button', { name: 'Add Book' }))
    fireEvent.change(screen.getByPlaceholderText('Title, ISBN, or ASIN'), { target: { value: 'Dune' } })
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))
    await screen.findByText('Dune')
    fireEvent.click(screen.getByRole('button', { name: 'Select Dune' }))
    fireEvent.click(screen.getByRole('button', { name: 'Add book' }))

    await waitFor(() => expect(listBooks).toHaveBeenCalledTimes(2))
    expect(screen.getByText('Loading...')).toBeInTheDocument()

    await act(async () => {
      resolveInitial({
        items: [makeBook({ id: 99, title: 'Stale result' })],
        total: 1,
        limit: 50,
        offset: 0,
      })
    })
    expect(screen.queryByRole('heading', { name: 'Stale result' })).not.toBeInTheDocument()
    expect(screen.getByText('Loading...')).toBeInTheDocument()

    await act(async () => {
      resolveRefresh({ items: [addedBook], total: 1, limit: 50, offset: 0 })
    })
    expect(screen.getByRole('heading', { name: 'Dune' })).toBeInTheDocument()
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
  })
})

// Column-header sorting on the Books table. Reported by a user on v1.30.1 as
// "book titles are sortable by published date but not type or status" — the
// sort works and has since v1.28.0 (#1349), but nothing on screen said so:
// the Sort toolbar above the table lists only title and date, Tailwind v4's
// Preflight gives <button> no pointer cursor, and the ▲/▼ marker only appeared
// on the column already being sorted. An unsorted Type header was therefore
// indistinguishable from plain text.
describe('BooksPage — sortable column headers', () => {
  beforeEach(() => {
    // The table view is where the headers live; the page defaults to grid.
    localStorage.setItem('bindery.view.books', 'table')
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('sorts by type and status from the column headers, not just title and date', async () => {
    const sorts: string[] = []
    server.use(
      http.get(apiUrl('/book'), ({ request }) => {
        sorts.push(new URL(request.url).searchParams.get('sort') ?? '')
        return HttpResponse.json({
          items: [makeBook({ id: 1, title: 'Dune' })],
          total: 1,
          limit: 50,
          offset: 0,
        })
      }),
    )

    renderBooksPage()
    await screen.findByRole('button', { name: 'Type' })

    // Re-query before every click. SortableHeader is declared inside the
    // component body, so each render produces a new component identity and
    // React remounts the header cells — a node captured before a click is
    // detached by the time the next one lands.
    const click = (name: string) =>
      fireEvent.click(screen.getByRole('button', { name }))

    click('Type')
    await waitFor(() => expect(sorts).toContain('type-az'))
    // A second click on the same column flips the direction.
    click('Type')
    await waitFor(() => expect(sorts).toContain('type-za'))

    click('Status')
    await waitFor(() => expect(sorts).toContain('status-az'))
  })

  // A header sort the Sort popover did not list left it with nothing
  // checked, so the control read as if no sort were on.
  it('shows a header sort as the checked option in the Sort popover', async () => {
    localStorage.setItem('bindery.view.books', 'table')
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({ items: [makeBook({ id: 1, title: 'Dune' })], total: 1, limit: 50, offset: 0 }),
      ),
    )
    renderBooksPage()
    fireEvent.click(await screen.findByRole('button', { name: 'Status' }))
    fireEvent.click(screen.getByRole('button', { name: /^Sort/ }))
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Status A–Z' })).toHaveAttribute('aria-checked', 'true'))
    localStorage.clear()
  })

  it('offers added-date sorts and sends the sort key to the API (#4211)', async () => {
    const sorts: (string | null)[] = []
    server.use(
      http.get(apiUrl('/book'), ({ request }) => {
        sorts.push(new URL(request.url).searchParams.get('sort'))
        return HttpResponse.json({ items: [makeBook({ id: 1, title: 'Dune' })], total: 1, limit: 50, offset: 0 })
      }),
    )
    renderBooksPage()
    fireEvent.click(await screen.findByRole('button', { name: /^Sort/ }))
    expect(screen.getByRole('radio', { name: 'Added, oldest' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('radio', { name: 'Added, newest' }))
    await waitFor(() => expect(sorts).toContain('added-new'))
  })

  it('marks every sortable header as clickable, not only the active one', async () => {
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({
          items: [makeBook({ id: 1, title: 'Dune' })],
          total: 1,
          limit: 50,
          offset: 0,
        }),
      ),
    )

    renderBooksPage()

    // Title is the default sort, so it is the active column; Type and Status
    // are inactive. All three must still look interactive — that inactive
    // columns looked inert is the whole of the reported bug.
    for (const name of ['Title', 'Type', 'Status']) {
      const header = await screen.findByRole('button', { name })
      expect(header.className).toContain('cursor-pointer')
      expect(header).toHaveAttribute('title')
    }
  })
})

describe('BooksPage — filter chips, table cells and select-all', () => {
  beforeEach(() => {
    localStorage.setItem('bindery.view.books', 'table')
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('shows a chip per active filter, clears it, and says nothing matches when the list is empty', async () => {
    localStorage.setItem('bindery.filter.books.monitored', 'unmonitored')
    const media: Array<string | null> = []
    server.use(
      http.get(apiUrl('/book'), ({ request }) => {
        media.push(new URL(request.url).searchParams.get('mediaType'))
        return HttpResponse.json({ items: [], total: 0, limit: 50, offset: 0 })
      }),
    )
    render(
      <MemoryRouter initialEntries={['/?media=audiobook']}>
        <BooksPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('No books match your search.')).toBeInTheDocument()
    expect(media[media.length - 1]).toBe('audiobook')
    const chips = screen.getAllByText('✕').map(x => x.closest('button')!)
    expect(chips.map(c => c.textContent)).toEqual([
      expect.stringContaining('Audiobook'),
      expect.stringContaining('Unmonitored'),
    ])

    fireEvent.click(chips[0])
    await waitFor(() => expect(media[media.length - 1]).toBeNull())
    fireEvent.click(screen.getAllByText('✕')[0].closest('button')!)
    await waitFor(() => expect(screen.getByText('No books in your library yet')).toBeInTheDocument())
  })

  // #1160: the language filter offers the languages the library holds, most
  // common first, with the books that have none last.
  it('filters by a language the library holds, or by books with no language', async () => {
    const langs: Array<string | null> = []
    server.use(
      http.get(apiUrl('/book/languages'), () =>
        HttpResponse.json([{ code: 'ita', count: 3 }, { code: '', count: 2 }, { code: 'eng', count: 1 }])),
      http.get(apiUrl('/book'), ({ request }) => {
        langs.push(new URL(request.url).searchParams.get('language'))
        return HttpResponse.json({ items: [makeBook({ id: 1, title: 'Dune' })], total: 1, limit: 50, offset: 0 })
      }),
    )
    renderBooksPage()
    await waitFor(() => expect(langs.length).toBeGreaterThan(0))
    expect(langs.at(-1)).toBeNull()

    const languageGroup = async () => {
      if (!screen.queryByRole('radiogroup', { name: 'Language:' })) {
        fireEvent.click(screen.getByRole('button', { name: /Filters/ }))
      }
      return screen.findByRole('radiogroup', { name: 'Language:' })
    }
    const group = await languageGroup()
    const names = within(group).getAllByRole('radio')
      .map(r => r.getAttribute('aria-label') || r.textContent?.replace('✓', '').trim())
    expect(names).toEqual(['All', 'Italian (3)', 'English (1)', 'No language (2)'])

    fireEvent.click(within(group).getByRole('radio', { name: 'Italian (3)' }))
    await waitFor(() => expect(langs.at(-1)).toBe('ita'))
    const chip = () => screen.getAllByText('✕').map(x => x.closest('button')!)
    expect(chip().map(c => c.textContent)).toEqual([expect.stringContaining('Italian')])

    fireEvent.click(within(await languageGroup()).getByRole('radio', { name: 'No language (2)' }))
    await waitFor(() => expect(langs.at(-1)).toBe('unknown'))
    expect(chip().map(c => c.textContent)).toEqual([expect.stringContaining('No language')])

    fireEvent.click(chip()[0])
    await waitFor(() => expect(langs.at(-1)).toBeNull())
  })

  it('reads a hand typed language as the listed option and names mul and und plainly', async () => {
    const langs: Array<string | null> = []
    server.use(
      http.get(apiUrl('/book/languages'), () =>
        HttpResponse.json([{ code: 'eng', count: 4 }, { code: 'mul', count: 1 }, { code: '', count: 2 }])),
      http.get(apiUrl('/book'), ({ request }) => {
        langs.push(new URL(request.url).searchParams.get('language'))
        return HttpResponse.json({ items: [makeBook({ id: 1, title: 'Dune' })], total: 1, limit: 50, offset: 0 })
      }),
    )
    const { unmount } = render(
      <MemoryRouter initialEntries={['/?lang=en']}>
        <BooksPage />
      </MemoryRouter>,
    )
    await waitFor(() => expect(langs.at(-1)).toBe('eng'))
    fireEvent.click(screen.getByRole('button', { name: /Filters/ }))
    const group = await screen.findByRole('radiogroup', { name: 'Language:' })
    const radios = within(group).getAllByRole('radio')
    expect(radios.map(r => r.getAttribute('aria-label') || r.textContent?.replace('✓', '').trim()))
      .toEqual(['All', 'English (4)', 'Multiple languages (1)', 'No language (2)'])
    expect(within(group).getByRole('radio', { name: 'English (4)' })).toHaveAttribute('aria-checked', 'true')
    unmount()

    // "und" names no language, so it is the No language filter.
    render(
      <MemoryRouter initialEntries={['/?lang=und']}>
        <BooksPage />
      </MemoryRouter>,
    )
    await waitFor(() => expect(langs.at(-1)).toBe('unknown'))
    expect(screen.queryByText(/Root/)).toBeNull()
  })

  it('renders author, year and format cells, and select-all on the page toggles every row', async () => {
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({
          items: [
            makeBook({ id: 1, title: 'Dune', releaseDate: '1965-08-01T00:00:00Z', mediaType: 'both', author: { id: 1, authorName: 'Frank Herbert' } as Book['author'] }),
            makeBook({ id: 2, title: 'Emma', mediaType: 'audiobook' }),
          ],
          total: 2,
          limit: 50,
          offset: 0,
        }),
      ),
    )
    renderBooksPage()

    expect(await screen.findByRole('link', { name: 'Frank Herbert' })).toHaveAttribute('href', '/author/1')
    expect(screen.getByText('1965')).toBeInTheDocument()
    expect(screen.getByText(/📖🎧 Ebook \+ Audiobook/)).toBeInTheDocument()
    expect(screen.getByText('🎧 Audiobook')).toBeInTheDocument()

    const all = screen.getByRole('checkbox', { name: 'Select all on this page' })
    fireEvent.click(all)
    await waitFor(() => expect(screen.getAllByRole('checkbox').every(c => (c as HTMLInputElement).checked)).toBe(true))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all on this page' }))
    await waitFor(() => expect(screen.getAllByRole('checkbox').some(c => (c as HTMLInputElement).checked)).toBe(false))
  })
})

// Previous/Next navigation (#2548, book side): BookDetailPage reads this
// page's currently loaded ids/order back as router state to step between
// books without a round trip to this list.
describe('BooksPage — book link nav state (#2548)', () => {
  afterEach(() => {
    localStorage.clear()
  })

  it('carries {ids, index} on the grid card link, matching page order', async () => {
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({
          items: [makeBook({ id: 1, title: 'Dune' }), makeBook({ id: 2, title: 'Hyperion' })],
          total: 2,
          limit: 50,
          offset: 0,
        }),
      ),
    )
    let located: Located | undefined
    renderBooksPage(loc => { located = loc })

    await screen.findByRole('heading', { name: 'Hyperion' })
    const card = screen.getByRole('heading', { name: 'Hyperion' }).closest('div[class*="border"]')!
    fireEvent.click(card.querySelector('a')!)

    await waitFor(() => expect(located?.pathname).toBe('/book/2'))
    expect(located?.state).toEqual({ ids: [1, 2], index: 1, hopDepth: 1 })
  })

  it('navigates client-side from anywhere in a table row (not a full page reload) and carries the same nav state as the title link', async () => {
    localStorage.setItem('bindery.view.books', 'table')
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({
          items: [makeBook({ id: 1, title: 'Dune' }), makeBook({ id: 2, title: 'Hyperion' })],
          total: 2,
          limit: 50,
          offset: 0,
        }),
      ),
    )
    let located: Located | undefined
    renderBooksPage(loc => { located = loc })

    // Click a cell that is part of the row but not the title <Link> itself —
    // this only reaches BookDetailPage's router state if the row click is a
    // client-side navigate(), not the window.location.href hard reload it
    // used to be.
    const row = (await screen.findByText('Hyperion')).closest('tr')!
    fireEvent.click(row.querySelector('td:last-child')!)

    await waitFor(() => expect(located?.pathname).toBe('/book/2'))
    expect(located?.state).toEqual({ ids: [1, 2], index: 1, hopDepth: 1 })
  })
})

// Release dates are UTC midnight calendar dates; a viewer west of UTC must
// still see the same year, not the year before.
describe('BooksPage release year time zone', () => {
  useTimeZone('America/New_York')

  it('shows 2014 for a Jan 1 UTC release in New York', async () => {
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({
          items: [makeBook({ id: 1, title: 'Year Only', releaseDate: '2014-01-01T00:00:00Z' })],
          total: 1,
          limit: 50,
          offset: 0,
        }),
      ),
    )
    renderBooksPage()
    expect(await screen.findByText('2014')).toBeInTheDocument()
    expect(screen.queryByText('2013')).toBeNull()
  })
})

// #3960: the books grid follows the same selection mode as the author page
// (#2456) and the Authors grid: once something is selected, a card click
// toggles it instead of opening the book.
describe('BooksPage grid card selection mode (#3960)', () => {
  beforeEach(() => {
    server.use(
      http.get(apiUrl('/book'), () =>
        HttpResponse.json({
          items: [makeBook({ id: 1, title: 'Dune' }), makeBook({ id: 2, title: 'Hyperion' })],
          total: 2,
          limit: 50,
          offset: 0,
        }),
      ),
    )
  })

  it('opens the book while nothing is selected, and toggles it by click or key while selecting', async () => {
    let located: Located | undefined
    renderBooksPage(loc => { located = loc })
    await screen.findByTitle('Select Hyperion')
    const card = () => screen.getByRole('link', { name: 'Hyperion' })
    const box = () => screen.getByTitle('Select Hyperion')

    fireEvent.click(screen.getByTitle('Select Dune'))
    fireEvent.click(card())
    expect(box()).toBeChecked()
    expect(fireEvent.keyDown(card(), { key: ' ' })).toBe(false)
    expect(box()).not.toBeChecked()
    expect(fireEvent.keyDown(card(), { key: 'Enter' })).toBe(false)
    expect(box()).toBeChecked()
    expect(located?.pathname).toBe('/')

    // Clear the selection: the card opens the book again.
    fireEvent.click(screen.getByTitle('Select Dune'))
    fireEvent.click(box())
    expect(fireEvent.keyDown(card(), { key: 'Enter' })).toBe(true)
    fireEvent.click(card())
    await waitFor(() => expect(located?.pathname).toBe('/book/2'))
  })
})
