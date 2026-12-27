import { describe, it, expect, vi, beforeEach, afterEach, onTestFinished } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import AuthorsPage from './AuthorsPage'
import { api } from '../api/client'
import type { Series } from '../api/client'
import { clickBulkAction } from '../test-utils'

const { navigateMock } = vi.hoisted(() => ({
  navigateMock: vi.fn(),
}))

vi.mock('react-router', async importOriginal => {
  const actual = await importOriginal<typeof import('react-router')>()
  return {
    ...actual,
    useNavigate: () => navigateMock,
  }
})

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listAuthors: vi.fn(),
      createSeries: vi.fn(),
      bulkActionAuthors: vi.fn(),
      bulkSetAuthorMonitorMode: vi.fn(),
      refreshAuthor: vi.fn(),
    },
  }
})

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: string | Record<string, unknown>, opts?: Record<string, unknown>) => {
      const labels: Record<string, string> = {
        'authors.booksInLibrary': `${String(opts?.have ?? '')} of ${String(opts?.total ?? '')} in library`,
        'dataTable.selectRow': `Select ${String(opts?.name ?? '')}`,
        'dataTable.selectPage': 'Select all on this page',
        'authors.title': 'Authors',
        'authors.merge': 'Merge',
        'authors.addAuthor': 'Add Author',
        'authors.searchPlaceholder': 'Search authors...',
        'authors.sortAZ': 'A-Z',
        'authors.sortZA': 'Z-A',
        'authors.sortRecent': 'Recent',
        'authors.colName': 'Name',
        'authors.colBooks': 'Books',
        'authors.colRating': 'Rating',
        'authors.colMonitored': 'Monitored',
        'authors.filterMonitored': 'Monitored:',
        'authors.filterAll': 'All',
        'authors.filterMonitoredOnly': 'Monitored',
        'authors.filterUnmonitored': 'Unmonitored',
        'authors.empty': 'No authors found',
        'authors.emptyHint': 'Add an author to get started',
        'authors.bulkRefreshMetadata': 'Refresh metadata',
        'authors.bulkSetMonitorMode': 'Set monitor mode',
        'authors.bulkSetMonitorModeTitle': 'Set monitor mode',
        'authors.bulkSetMonitorModeCount': `Selected authors: ${String((fallback as Record<string, unknown> | undefined)?.count ?? '')}`,
        'authors.bulkApplyMonitorModeToExisting': 'Apply monitor mode to existing books',
        'authors.bulkApplyMonitorModeToExistingHint': 'Otherwise this only affects books discovered in future refreshes.',
        'authors.bulkSetMonitorModeApply': 'Apply monitor mode',
        'authors.bulkSetMonitorModePartial': `Monitor mode was not updated for author ${String((fallback as Record<string, unknown> | undefined)?.id ?? '')}: ${String((fallback as Record<string, unknown> | undefined)?.error ?? '')}`,
        'editAuthorModal.monitorMode': 'Monitor mode',
        'editAuthorModal.monitorLatestCount': 'Latest book count',
        'monitorMode.all': 'All books',
        'monitorMode.future': 'Future books only',
        'monitorMode.latest': 'Latest only',
        'monitorMode.none': 'None',
        'common.monitor': 'Monitor',
        'common.unmonitor': 'Unmonitor',
        'common.search': 'Search',
        'common.delete': 'Delete',
        'common.refresh': 'Refresh',
        'common.cancel': 'Cancel',
        'common.apply': 'Apply',
        'series.addSeries': 'Add Series',
        'series.nameModal.name': 'Name',
        'authors.bulkApplyMonitoringToExisting': 'Also apply to their existing books',
        'authors.bulkApplyMonitoringToExistingHint': 'Rewrites every book of the selected authors to match. Leave it off to change the authors only.',
        'bulkActionBar.clear': 'Clear',
        'bulkActionBar.selected': 'Selected',
        'search.autoGrabDisabled': 'No search was run. Automatic grabbing is off.',
        'search.noDownloadClient': 'No search was run. No download client is enabled.',
      }
      if (labels[key]) return labels[key]
      // Ignore interpolation option objects; fall back to a string only.
      if (typeof fallback === 'string') return fallback
      return key
    },
  }),
}))

vi.mock('../components/usePagination', () => ({
  usePagination: <T,>(items: T[]) => ({
    pageItems: items,
    paginationProps: { page: 1, totalPages: 1, pageSize: 50, totalItems: items.length, onPageChange: vi.fn(), onPageSizeChange: vi.fn() },
    reset: vi.fn(),
  }),
  useServerPagination: (total: number) => ({
    page: 1,
    pageSize: 50,
    setPage: vi.fn(),
    reset: vi.fn(),
    paginationProps: { page: 1, totalPages: 1, pageSize: 50, totalItems: total, onPageChange: vi.fn(), onPageSizeChange: vi.fn() },
  }),
}))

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

vi.mock('../components/Pagination', () => ({ default: () => null }))

describe('AuthorsPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.listAuthors).mockResolvedValue({ items: [], total: 0, limit: 100, offset: 0 })
    vi.mocked(api.bulkSetAuthorMonitorMode).mockResolvedValue({ results: {} })
  })

  // #2669: with automatic grabbing off the server refuses a bulk search
  // instead of queueing it. This page threw the response away, cleared the
  // selection and reloaded, so "Search wanted for these authors" looked like
  // it had worked.
  it.each([
    ['automatic grabbing is off', 'auto_grab_disabled', 'No search was run. Automatic grabbing is off.'],
    // #4656
    ['no download client is enabled', 'no_download_client', 'No search was run. No download client is enabled.'],
  ])('says nothing was searched when %s, and keeps the selection', async (_why, code, message) => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })
    vi.mocked(api.bulkActionAuthors).mockResolvedValue({
      results: { '7': { ok: false, code, error: 'refused' } },
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByTitle('Select Andy Weir'))
    const listCallsBefore = vi.mocked(api.listAuthors).mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: 'Search' }))

    await waitFor(() => expect(api.bulkActionAuthors).toHaveBeenCalledWith([7], 'search', undefined, false))
    expect(await screen.findByRole('alert')).toHaveTextContent(message)
    // The selection survives and the list is not reloaded, because nothing
    // happened.
    expect(screen.getByTitle('Select Andy Weir')).toBeChecked()
    await waitFor(() => expect(vi.mocked(api.listAuthors).mock.calls.length).toBe(listCallsBefore))
  })

  it('requests a bounded server page rather than the whole table (issue #1010)', async () => {
    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )
    // The Authors page must drive server pagination: a finite limit + offset,
    // not an unbounded fetch that the UI then clamps to the first 100 rows.
    await waitFor(() => expect(api.listAuthors).toHaveBeenCalled())
    const arg = vi.mocked(api.listAuthors).mock.calls[0][0]
    expect(arg).toMatchObject({ limit: 50, offset: 0 })
  })

  it('offers another user no Add Series', async () => {
    asAnotherUser()
    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )
    expect(await screen.findByRole('button', { name: 'Add Author' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Add Series' })).toBeNull()
  })

  it('creates a series from the authors toolbar and opens it on the series page', async () => {
    const created: Series = {
      id: 44,
      foreignSeriesId: 'manual:series:44',
      title: 'Dune Chronicles',
      description: '',
      monitored: false,
      books: [],
    }
    vi.mocked(api.createSeries).mockResolvedValue(created)

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    // Add series is a rare action, so it sits in the header's More menu.
    fireEvent.click(await screen.findByRole('button', { name: 'More author actions' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Add Series' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add Series' })
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Dune Chronicles' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Add Series' }))

    await waitFor(() => expect(api.createSeries).toHaveBeenCalledWith({ title: 'Dune Chronicles' }))
    expect(navigateMock).toHaveBeenCalledWith('/series', { state: { seriesId: created.id } })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Add Series' })).not.toBeInTheDocument())
  })

  it('runs the bulk "refresh" action when "Refresh metadata" is clicked', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })
    vi.mocked(api.bulkActionAuthors).mockResolvedValue({ results: {} })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    // Select the author (grid card checkbox carries a "Select <name>" title).
    fireEvent.click(await screen.findByTitle('Select Andy Weir'))

    // The bulk bar appears; click the new "Refresh metadata" action.
    clickBulkAction('Refresh metadata')

    await waitFor(() =>
      expect(api.bulkActionAuthors).toHaveBeenCalledWith([7], 'refresh', undefined, false),
    )
  })

  it('opens the bulk monitor mode modal for selected authors', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByTitle('Select Andy Weir'))
    clickBulkAction('Set monitor mode')

    expect(await screen.findByRole('dialog', { name: 'Set monitor mode' })).toBeInTheDocument()
    expect(screen.getByText('Selected authors: 1')).toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: /apply monitor mode to existing books/i })).toBeChecked()
  })

  it('bulk updates selected authors to latest monitor mode and applies it to existing books', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })
    vi.mocked(api.bulkSetAuthorMonitorMode).mockResolvedValue({ results: { '7': { ok: true } } })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByTitle('Select Andy Weir'))
    clickBulkAction('Set monitor mode')
    fireEvent.change(await screen.findByLabelText('Monitor mode'), { target: { value: 'latest' } })
    fireEvent.change(screen.getByLabelText('Latest book count'), { target: { value: '3' } })
    fireEvent.click(screen.getByRole('button', { name: 'Apply monitor mode' }))

    await waitFor(() =>
      expect(api.bulkSetAuthorMonitorMode).toHaveBeenCalledWith([7], 'latest', {
        monitorLatestCount: 3,
        applyMonitorModeToExisting: true,
      }),
    )
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Set monitor mode' })).not.toBeInTheDocument())
  })

  it('can bulk update monitor mode without applying it to existing books', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByTitle('Select Andy Weir'))
    clickBulkAction('Set monitor mode')
    fireEvent.click(screen.getByRole('checkbox', { name: /apply monitor mode to existing books/i }))
    fireEvent.click(screen.getByRole('button', { name: 'Apply monitor mode' }))

    await waitFor(() =>
      expect(api.bulkSetAuthorMonitorMode).toHaveBeenCalledWith([7], 'none', {
        monitorLatestCount: undefined,
        applyMonitorModeToExisting: false,
      }),
    )
  })

  it('keeps the bulk monitor mode modal open on partial failure', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })
    vi.mocked(api.bulkSetAuthorMonitorMode).mockResolvedValue({ results: { '7': { ok: false, error: 'author not found' } } })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByTitle('Select Andy Weir'))
    clickBulkAction('Set monitor mode')
    fireEvent.click(screen.getByRole('button', { name: 'Apply monitor mode' }))

    expect(await screen.findByRole('alert')).toHaveTextContent('author not found')
    expect(screen.getByRole('dialog', { name: 'Set monitor mode' })).toBeInTheDocument()
  })

  // Regression for the "invisible checkmark in light mode" bug: the grid-card
  // overlay checkbox uses a translucent white backdrop so the empty box is
  // visible over cover art. But @tailwindcss/forms paints the *checked* state
  // with a white checkmark on a `currentColor` (emerald) fill — and under
  // Tailwind v4's cascade layers the `bg-white/80` utility (utilities layer)
  // overrides that fill (base layer), leaving a white check on white. So the
  // opaque backdrop must NOT be present once the box is checked.
  it('drops the opaque white backdrop on a selected grid card so the checkmark shows', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    const checkbox = await screen.findByTitle('Select Andy Weir')
    // Unchecked: the translucent backdrop keeps the empty box visible over art.
    expect(checkbox.className).toContain('bg-white/80')

    fireEvent.click(checkbox)

    // Checked: the white backdrop must be gone so the emerald fill + white
    // checkmark is visible instead of white-on-white.
    expect(checkbox).toBeChecked()
    expect(checkbox.className).not.toContain('bg-white/80')
  })
})

// Secondary row actions moved behind the shared MoreMenu so the row is not a
// wall of buttons. The governing constraint is that decluttering must not cost
// discoverability of a control people use: Refresh and Delete are rare and can
// go behind a menu, the monitored toggle is not and must stay on the row.
// Only OpenLibrary supplies author-level ratings, and only for authors it
// resolved by search. A Hardcover or DNB library saw a full column of em
// dashes. Hiding it outright would have cost OpenLibrary users a real sort
// key, so it is conditional on the page having anything to show.
// The filter and sort pills moved behind two disclosures. The rule this is
// built under is that decluttering must not cost discoverability, so these
// pin the parts that keep an applied filter visible: a count on the trigger
// and a removable chip beside it.
describe('AuthorsPage — filter and sort popovers', () => {
  const seed = () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })
  }

  const renderPage = async () => {
    seed()
    render(<MemoryRouter><AuthorsPage /></MemoryRouter>)
    await screen.findByText('Andy Weir')
  }

  it('keeps every filter option reachable, just one click further in', async () => {
    await renderPage()

    expect(screen.queryByRole('radio', { name: 'Unmonitored' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: /Filters/ }))

    expect(screen.getByRole('radio', { name: 'All' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Monitored' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Unmonitored' })).toBeInTheDocument()
  })

  it('shows an applied filter on the trigger and as a chip, so it is never hidden', async () => {
    await renderPage()

    fireEvent.click(screen.getByRole('button', { name: /Filters/ }))
    fireEvent.click(screen.getByRole('radio', { name: 'Unmonitored' }))

    // The count rides on the trigger itself.
    expect(screen.getByRole('button', { name: /Filters/ })).toHaveTextContent('1')
    // And the value is spelled out beside it, without opening anything.
    expect(screen.getByRole('button', { name: /Clear filter/ })).toHaveTextContent('Unmonitored')
  })

  it('clears the filter from its chip', async () => {
    await renderPage()

    fireEvent.click(screen.getByRole('button', { name: /Filters/ }))
    fireEvent.click(screen.getByRole('radio', { name: 'Unmonitored' }))
    fireEvent.click(screen.getByRole('button', { name: /Clear filter/ }))

    expect(screen.queryByRole('button', { name: /Clear filter/ })).toBeNull()
    expect(screen.getByRole('button', { name: /Filters/ })).not.toHaveTextContent('1')
  })

  it('closes on Escape', async () => {
    await renderPage()

    fireEvent.click(screen.getByRole('button', { name: /Filters/ }))
    expect(screen.getByRole('radio', { name: 'Unmonitored' })).toBeInTheDocument()

    fireEvent.keyDown(document, { key: 'Escape' })
    expect(screen.queryByRole('radio', { name: 'Unmonitored' })).toBeNull()
  })

  // The column headers already sort in table view. Offering a sort control as
  // well invites the two to disagree about what is active.
  // The Sort control used to vanish in table view, which read as a page
  // without sort. The headers and the control drive the same value, so they
  // cannot disagree.
  it('keeps the sort control in table view too', async () => {
    localStorage.setItem('bindery.view.authors', 'table')
    await renderPage()

    fireEvent.click(screen.getByRole('button', { name: /^Sort/ }))
    expect(screen.getByRole('radio', { name: 'Recent' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /Filters/ })).toBeInTheDocument()
  })

  it('offers sort in grid view, where nothing else does', async () => {
    localStorage.setItem('bindery.view.authors', 'grid')
    await renderPage()

    fireEvent.click(screen.getByRole('button', { name: /Sort/ }))
    expect(screen.getByRole('radio', { name: 'Recent' })).toBeInTheDocument()
  })
})

describe('AuthorsPage sort persistence', () => {
  const sorts = () => vi.mocked(api.listAuthors).mock.calls.map(c => (c[0] as { sort?: string }).sort)
  const checkedSort = () => {
    fireEvent.click(screen.getByRole('button', { name: /^Sort/ }))
    return screen.getAllByRole('radio').filter(r => r.getAttribute('aria-checked') === 'true').map(r => r.textContent)
  }

  // Shows the URL as the page sees it, so a test can check what was written.
  function LocationProbe() {
    const location = useLocation()
    return <span data-testid="location-search">{location.search}</span>
  }
  const renderAt = async (url: string) => {
    render(
      <MemoryRouter initialEntries={[url]}>
        <Routes>
          <Route path="/" element={<><AuthorsPage /><LocationProbe /></>} />
        </Routes>
      </MemoryRouter>,
    )
    await waitFor(() => expect(api.listAuthors).toHaveBeenCalled())
  }

  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [{ id: 7, foreignAuthorId: 'OL7', authorName: 'Andy Weir', sortName: 'Weir, Andy', monitored: true } as never],
      total: 1, limit: 100, offset: 0,
    })
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('offers a metadata search from an empty search and opens Add to library on that query', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({ items: [], total: 0, limit: 100, offset: 0 })
    await renderAt('/?q=Zzyzx')
    const button = await screen.findByTestId('authors-search-metadata')
    fireEvent.click(button)
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByDisplayValue('Zzyzx')).toBeInTheDocument()
  })

  it('closes the sort menu once a sort is picked', async () => {
    await renderAt('/')
    await screen.findByText('Andy Weir')

    fireEvent.click(screen.getByRole('button', { name: /^Sort/ }))
    fireEvent.click(screen.getByRole('radio', { name: 'Most books' }))

    expect(screen.queryByRole('radio', { name: 'Most books' })).not.toBeInTheDocument()
    await waitFor(() => expect(sorts()).toContain('books-desc'))
  })

  it('remembers the picked sort for the next visit', async () => {
    await renderAt('/')
    await screen.findByText('Andy Weir')

    fireEvent.click(screen.getByRole('button', { name: /^Sort/ }))
    fireEvent.click(screen.getByRole('radio', { name: 'Most books' }))

    expect(localStorage.getItem('bindery.sort.authors')).toBe('books-desc')
    expect(screen.getByTestId('location-search')).toHaveTextContent('?sort=books-desc')
  })

  // A reload, or coming back to the page from the nav, carries no ?sort=, so
  // the stored choice is what keeps the list in the order the user left it.
  it('restores the stored sort when the URL has none', async () => {
    localStorage.setItem('bindery.sort.authors', 'books-desc')
    await renderAt('/')
    await screen.findByText('Andy Weir')

    expect(sorts()[0]).toBe('books-desc')
    expect(checkedSort()).toEqual(['✓Most books'])
  })

  it('lets a sort in the URL win over the stored one', async () => {
    localStorage.setItem('bindery.sort.authors', 'books-desc')
    await renderAt('/?sort=rating-desc')
    await screen.findByText('Andy Weir')

    expect(sorts()).toEqual(['rating-desc'])
    expect(checkedSort()).toEqual(['✓Highest rated'])
  })

  it('ignores a stored value that is not a sort', async () => {
    localStorage.setItem('bindery.sort.authors', 'nonsense')
    await renderAt('/')
    await screen.findByText('Andy Weir')

    expect(sorts()[0]).toBe('az')
  })

  // Going back to the default keeps the URL clean, and the default is what
  // is stored, so the next visit does not bring the old sort back.
  it('stores the default too, so picking it back sticks', async () => {
    localStorage.setItem('bindery.sort.authors', 'books-desc')
    await renderAt('/')
    await screen.findByText('Andy Weir')

    fireEvent.click(screen.getByRole('button', { name: /^Sort/ }))
    fireEvent.click(screen.getByRole('radio', { name: 'A-Z' }))

    expect(localStorage.getItem('bindery.sort.authors')).toBe('az')
    expect(screen.getByTestId('location-search')).toHaveTextContent(/^$/)
    await waitFor(() => expect(sorts()).toContain('az'))
  })
})

describe('AuthorsPage — rating column', () => {
  const authorWith = (averageRating: number) => ({
    id: 7,
    foreignAuthorId: 'OL7',
    authorName: 'Andy Weir',
    sortName: 'Weir, Andy',
    description: '',
    imageUrl: '',
    disambiguation: '',
    ratingsCount: averageRating > 0 ? 10 : 0,
    averageRating,
    monitored: true,
  })

  const renderTable = async (averageRating: number) => {
    localStorage.setItem('bindery.view.authors', 'table')
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [authorWith(averageRating)],
      total: 1,
      limit: 100,
      offset: 0,
    })
    render(<MemoryRouter><AuthorsPage /></MemoryRouter>)
    await screen.findByText('Andy Weir')
  }

  it('is hidden when no author on the page has a rating', async () => {
    await renderTable(0)
    expect(screen.queryByRole('columnheader', { name: /Rating/ })).toBeNull()
  })

  it('is shown when an author on the page has one', async () => {
    await renderTable(4.25)
    expect(screen.getByRole('columnheader', { name: /Rating/ })).toBeInTheDocument()
    expect(screen.getByText('★ 4.25')).toBeInTheDocument()
  })
})

describe('AuthorsPage — row actions behind an overflow menu', () => {
  beforeEach(() => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 7,
          foreignAuthorId: 'OL7',
          authorName: 'Andy Weir',
          sortName: 'Weir, Andy',
          description: '',
          imageUrl: '',
          disambiguation: '',
          ratingsCount: 0,
          averageRating: 0,
          monitored: true,
        },
      ],
      total: 1,
      limit: 100,
      offset: 0,
    })
    vi.mocked(api.refreshAuthor).mockResolvedValue(undefined as never)
  })

  const renderPage = async () => {
    render(<MemoryRouter><AuthorsPage /></MemoryRouter>)
    await screen.findByText('Andy Weir')
  }

  it('keeps the monitored toggle visible without opening anything', async () => {
    await renderPage()
    expect(screen.getByRole('switch')).toBeInTheDocument()
  })

  it('hides refresh and delete until the menu is opened', async () => {
    await renderPage()

    expect(screen.queryByRole('menuitem', { name: 'Refresh' })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: 'Delete' })).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: /More actions/ }))

    expect(screen.getByRole('menuitem', { name: 'Refresh' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Delete' })).toBeInTheDocument()
  })

  it('still refreshes the author from the menu', async () => {
    await renderPage()

    fireEvent.click(screen.getByRole('button', { name: /More actions/ }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Refresh' }))

    await waitFor(() => expect(api.refreshAuthor).toHaveBeenCalledWith(7))
  })
})

// The Authors half of #1349. The issue is "Sortable column headers +
// unmonitored/unwanted filter in Books & Authors views"; the Books half shipped
// in v1.28.0 and this side never did. Name, Books, Rating and Monitored were
// plain <th> elements, and the backend accepted only az/za/recent, so there was
// no way to order the list by anything but name or recency.
describe('AuthorsPage — sortable column headers', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // The table (and therefore its headers) only renders with rows; an empty
    // list shows the empty state instead.
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 1, authorName: 'Ann', foreignAuthorId: 'OL_A', monitored: true,
          averageRating: 4, imageUrl: '', statistics: { bookCount: 2, availableBookCount: 0, wantedBookCount: 0 },
        },
      ] as never,
      total: 1, limit: 100, offset: 0,
    })
    localStorage.setItem('bindery.view.authors', 'table')
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('sends the whitelisted sort key for each column, and flips on a second click', async () => {
    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )
    await screen.findByRole('columnheader', { name: 'Books' })

    // Scope to the column header: "Monitored" is also the label of a filter
    // chip, so a bare role+name lookup is ambiguous. Re-query before each click
    // too — SortableHeader is declared in the component body, so React remounts
    // the header cells on every render and a captured node goes stale.
    const click = (name: string) =>
      fireEvent.click(within(screen.getByRole('columnheader', { name })).getByRole('button'))
    const sorts = () =>
      vi.mocked(api.listAuthors).mock.calls.map(c => (c[0] as { sort?: string }).sort)

    click('Books')
    await waitFor(() => expect(sorts()).toContain('books-asc'))
    click('Books')
    await waitFor(() => expect(sorts()).toContain('books-desc'))

    click('Rating')
    await waitFor(() => expect(sorts()).toContain('rating-asc'))

    click('Monitored')
    await waitFor(() => expect(sorts()).toContain('monitored-asc'))

    // Name reuses the keys the existing toolbar buttons already send, so the
    // header and the A-Z / Z-A buttons cannot disagree.
    click('Name')
    await waitFor(() => expect(sorts()).toContain('az'))
  })

  it('renders how many books we have and the total from the server instead of an em dash', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 1, authorName: 'Prolific', foreignAuthorId: 'OL_P', monitored: true,
          averageRating: 4, imageUrl: '', statistics: { bookCount: 12, availableBookCount: 5, wantedBookCount: 0 },
        },
      ] as never,
      total: 1, limit: 100, offset: 0,
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    // Before the backend populated Statistics on the list path this cell was
    // always "—", because the field is `json:"statistics,omitempty"` and no
    // code ever set it on a row read back from SQLite.
    expect(await screen.findByText('5 / 12')).toBeInTheDocument()
  })

  it('shows a dash, not 0 / 0, for an author with no books', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 1, authorName: 'Empty', foreignAuthorId: 'OL_E', monitored: true,
          averageRating: 4, imageUrl: '', statistics: { bookCount: 0, availableBookCount: 0, wantedBookCount: 0 },
        },
      ] as never,
      total: 1, limit: 100, offset: 0,
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    await screen.findByText('Empty')
    expect(screen.queryByText('0 / 0')).not.toBeInTheDocument()
  })

  it('hides the in library line on a grid card for an author with no books', async () => {
    localStorage.setItem('bindery.view.authors', 'grid')
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 1, authorName: 'Empty', foreignAuthorId: 'OL_E', monitored: true,
          averageRating: 4, imageUrl: '', statistics: { bookCount: 0, availableBookCount: 0, wantedBookCount: 0 },
        },
      ] as never,
      total: 1, limit: 100, offset: 0,
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    await screen.findByText('Empty')
    expect(screen.queryByText(/in library/)).not.toBeInTheDocument()
  })

  it('shows have and total on each card in the grid view', async () => {
    localStorage.setItem('bindery.view.authors', 'grid')
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        {
          id: 1, authorName: 'Prolific', foreignAuthorId: 'OL_P', monitored: true,
          averageRating: 4, imageUrl: '', statistics: { bookCount: 12, availableBookCount: 5, wantedBookCount: 0 },
        },
      ] as never,
      total: 1, limit: 100, offset: 0,
    })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    expect(await screen.findByText('5 of 12 in library')).toBeInTheDocument()
  })
})

describe('AuthorsPage — Previous/Next router state (#2548)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.listAuthors).mockResolvedValue({
      items: [
        { id: 7, authorName: 'Ursula K. Le Guin', foreignAuthorId: 'OL_U', monitored: true, averageRating: 0, imageUrl: '' },
        { id: 8, authorName: 'Vernor Vinge', foreignAuthorId: 'OL_V', monitored: true, averageRating: 0, imageUrl: '' },
      ] as never,
      total: 2, limit: 50, offset: 0,
    })
  })

  it('hands the whole loaded page as router state, so the detail page can step Previous/Next with no server round trip', async () => {
    let capturedState: unknown = null
    function StateProbe() {
      capturedState = useLocation().state
      return null
    }

    render(
      <MemoryRouter initialEntries={['/']}>
        <Routes>
          <Route path="/" element={<AuthorsPage />} />
          <Route path="/author/:id" element={<StateProbe />} />
        </Routes>
      </MemoryRouter>,
    )

    // Vernor Vinge is index 1 of the two-author fixture page — the state
    // must carry both ids (for a further Next once there) and this row's
    // own index (for AuthorDetailPage's ids[index] === authorId sanity check).
    fireEvent.click(await screen.findByText('Vernor Vinge'))

    await waitFor(() => expect(capturedState).toEqual({ ids: [7, 8], index: 1 }))
  })
})

// The Authors page bulk Unmonitor wrote only the author flag, so a user who
// turned off 200 authors was left with every book under them still monitored
// and no bulk way to change that (#2742). The action now offers the cascade the
// single author path has, unticked by default.
describe('AuthorsPage bulk monitoring cascade', () => {
  const oneAuthor = {
    items: [
      {
        id: 7,
        foreignAuthorId: 'OL7',
        authorName: 'Andy Weir',
        sortName: 'Weir, Andy',
        description: '',
        imageUrl: '',
        disambiguation: '',
        ratingsCount: 0,
        averageRating: 0,
        monitored: true,
      },
    ],
    total: 1,
    limit: 100,
    offset: 0,
  }

  it('leaves the books alone by default', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue(oneAuthor)
    vi.mocked(api.bulkActionAuthors).mockResolvedValue({ results: {} })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByTitle('Select Andy Weir'))
    fireEvent.click(await screen.findByRole('button', { name: 'Unmonitor' }))

    const box = await screen.findByRole('checkbox', { name: /also apply to their existing books/i })
    expect(box).not.toBeChecked()

    fireEvent.click(screen.getByRole('button', { name: 'Apply' }))

    await waitFor(() =>
      expect(api.bulkActionAuthors).toHaveBeenCalledWith([7], 'unmonitor', undefined, false),
    )
  })

  it('cascades to the existing books when asked', async () => {
    vi.mocked(api.listAuthors).mockResolvedValue(oneAuthor)
    vi.mocked(api.bulkActionAuthors).mockResolvedValue({ results: {} })

    render(
      <MemoryRouter>
        <AuthorsPage />
      </MemoryRouter>,
    )

    fireEvent.click(await screen.findByTitle('Select Andy Weir'))
    fireEvent.click(await screen.findByRole('button', { name: 'Unmonitor' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: /also apply to their existing books/i }))
    fireEvent.click(screen.getByRole('button', { name: 'Apply' }))

    await waitFor(() =>
      expect(api.bulkActionAuthors).toHaveBeenCalledWith([7], 'unmonitor', undefined, true),
    )
  })
})

// #3960: once something is selected, the whole card toggles like the book
// cards on the author page (#2456) instead of opening the author.
describe('AuthorsPage grid card selection mode (#3960)', () => {
  const author = (id: number, authorName: string) => ({
    id, foreignAuthorId: `OL${id}`, authorName, sortName: authorName, description: '', imageUrl: '',
    disambiguation: '', ratingsCount: 0, averageRating: 0, monitored: true,
  })

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.listAuthors).mockResolvedValue({ items: [author(7, 'Andy Weir'), author(8, 'Becky Chambers')], total: 2, limit: 100, offset: 0 })
  })

  const renderGrid = async () => {
    render(
      <MemoryRouter initialEntries={['/authors']}>
        <Routes>
          <Route path="/authors" element={<AuthorsPage />} />
          <Route path="/author/:id" element={<p>author detail</p>} />
        </Routes>
      </MemoryRouter>,
    )
    await screen.findByTitle('Select Becky Chambers')
    const link = (name: string) => screen.getByText(name, { selector: 'h3' }).closest('a') as HTMLAnchorElement
    return { link, box: (name: string) => screen.getByTitle(`Select ${name}`) }
  }

  it('opens the author on a card click while nothing is selected', async () => {
    const { link } = await renderGrid()
    fireEvent.click(link('Becky Chambers'))
    expect(await screen.findByText('author detail')).toBeInTheDocument()
  })

  it('toggles a card on a plain click while selecting, and lets a modified click through', async () => {
    const { link, box } = await renderGrid()
    fireEvent.click(box('Andy Weir'))

    fireEvent.click(link('Becky Chambers'))
    expect(box('Becky Chambers')).toBeChecked()
    expect(screen.queryByText('author detail')).not.toBeInTheDocument()

    fireEvent.click(link('Becky Chambers'))
    expect(box('Becky Chambers')).not.toBeChecked()

    // Ctrl click keeps open in a new tab: not handled as a toggle.
    fireEvent.click(link('Becky Chambers'), { ctrlKey: true })
    expect(box('Becky Chambers')).not.toBeChecked()
  })

  it('toggles on Enter and Space while selecting and leaves the keys alone otherwise', async () => {
    const { link, box } = await renderGrid()
    // Not selecting: Enter is not swallowed, so the link still activates.
    expect(fireEvent.keyDown(link('Becky Chambers'), { key: 'Enter' })).toBe(true)
    expect(fireEvent.keyDown(link('Becky Chambers'), { key: ' ' })).toBe(true)
    expect(box('Becky Chambers')).not.toBeChecked()

    fireEvent.click(box('Andy Weir'))
    expect(fireEvent.keyDown(link('Becky Chambers'), { key: 'Enter' })).toBe(false)
    expect(box('Becky Chambers')).toBeChecked()
    expect(fireEvent.keyDown(link('Becky Chambers'), { key: ' ' })).toBe(false)
    expect(box('Becky Chambers')).not.toBeChecked()
    expect(screen.queryByText('author detail')).not.toBeInTheDocument()
  })
})
