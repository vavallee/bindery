import { describe, it, expect, vi, beforeEach, afterEach, onTestFinished } from 'vitest'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { ModalHistoryProvider } from '../components/useModal'
import SeriesPage from './SeriesPage'
import { api, ApiError } from '../api/client'
import type { Book, Series, SeriesHardcoverLink, SeriesHardcoverSearchResult, SystemStatus } from '../api/client'
import i18n from '../i18n'
import { acceptConfirm } from '../test-utils'
// What GET /series really sends, held to it by series_partly_owned_test.go.
import partlyOwnedResponse from './__fixtures__/seriesPartlyOwned.json'

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      status: vi.fn(),
      listBooks: vi.fn(),
      listAuthors: vi.fn(),
      listAllBooks: vi.fn(),
      listAllAuthors: vi.fn(),
      listSeries: vi.fn(),
      createSeries: vi.fn(),
      updateSeries: vi.fn(),
      deleteSeries: vi.fn(),
      mergeSeries: vi.fn(),
      deleteBook: vi.fn(),
      monitorSeries: vi.fn(),
      linkBookToSeries: vi.fn(),
      fillSeries: vi.fn(),
      fillSeriesAll: vi.fn(),
      applySeriesGenres: vi.fn(),
      clearSeriesGenres: vi.fn(),
      autoLinkSeriesHardcover: vi.fn(),
      getSeriesHardcoverLink: vi.fn(),
      searchHardcoverSeries: vi.fn(),
      linkSeriesHardcover: vi.fn(),
      unlinkSeriesHardcover: vi.fn(),
      getSeriesHardcoverDiff: vi.fn(),
      unmonitorSeriesSplitParts: vi.fn(),
      listSeriesDuplicates: vi.fn(),
    },
  }
})

// Series changes are admin only (#468); one test switches to another user.
const authState = { isAdmin: true }
vi.mock('../auth/AuthContext', async importOriginal => ({
  ...await importOriginal<typeof import('../auth/AuthContext')>(),
  useIsAdmin: () => authState.isAdmin,
}))

function renderSeriesPage(series: Series[], status: SystemStatus = { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: true, hardcoverTokenConfigured: true }) {
  vi.mocked(api.listSeries).mockResolvedValue(series)
  vi.mocked(api.status).mockResolvedValue(status)
  // A queued mockResolvedValueOnce still wins over this default.
  vi.mocked(api.listSeriesDuplicates).mockResolvedValue({ groups: [] })
  return render(
    <MemoryRouter>
      <SeriesPage />
    </MemoryRouter>,
  )
}

describe('SeriesPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.status).mockResolvedValue({ version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: true, hardcoverTokenConfigured: true })
    vi.mocked(api.listBooks).mockResolvedValue({ items: [], total: 0, limit: 100, offset: 0 })
    vi.mocked(api.listAuthors).mockResolvedValue({ items: [], total: 0, limit: 100, offset: 0 })
    vi.mocked(api.listAllBooks).mockResolvedValue([])
    vi.mocked(api.listAllAuthors).mockResolvedValue([])
    vi.mocked(api.getSeriesHardcoverLink).mockRejectedValue(new Error('not linked'))
    vi.mocked(api.searchHardcoverSeries).mockResolvedValue([])
  })

  it('filters series by title and restores the list when search is cleared', async () => {
    renderSeriesPage([
      { id: 1, foreignSeriesId: 'series-1', title: 'The Stormlight Archive', description: '', monitored: true, books: [] },
      { id: 2, foreignSeriesId: 'series-2', title: 'Café Chronicles', description: '', monitored: false, books: [] },
    ])

    expect(await screen.findByRole('heading', { name: 'The Stormlight Archive' })).toBeInTheDocument()
    const search = screen.getByRole('searchbox', { name: 'Search series…' })
    fireEvent.change(search, { target: { value: '  CAFE  ' } })
    expect(screen.getByRole('heading', { name: 'Café Chronicles' })).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'The Stormlight Archive' })).not.toBeInTheDocument()

    fireEvent.change(search, { target: { value: 'missing series' } })
    expect(screen.getByRole('status')).toHaveTextContent('No series match "missing series"')
    expect(screen.queryByRole('heading', { level: 3 })).not.toBeInTheDocument()
    expect(screen.queryByText(/Series come from your metadata provider/)).not.toBeInTheDocument()

    fireEvent.change(search, { target: { value: '' } })
    expect(screen.getByRole('heading', { name: 'The Stormlight Archive' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Café Chronicles' })).toBeInTheDocument()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    expect(api.listSeries).toHaveBeenCalledTimes(1)
  })

  it('shows placeholder rows while the series load', () => {
    vi.mocked(api.listSeries).mockReturnValue(new Promise(() => {}))
    render(<MemoryRouter><SeriesPage /></MemoryRouter>)
    const status = screen.getByRole('status')
    expect(status).toHaveTextContent('Loading…')
    expect(status.querySelector('[aria-hidden="true"]')?.children.length).toBe(4)
  })

  // The status decides the Hardcover controls; it must not leave the list
  // unrendered when it fails.
  it('still lists the series when the status request fails', async () => {
    vi.mocked(api.listSeries).mockResolvedValue([])
    vi.mocked(api.status).mockRejectedValue(new Error('down'))
    render(<MemoryRouter><SeriesPage /></MemoryRouter>)
    expect(await screen.findByText('No series found')).toBeInTheDocument()
  })

  // A failed load used to render as "No series found" with a hint blaming
  // the metadata provider.
  it('says a failed load failed, with a retry, instead of the empty state', async () => {
    vi.mocked(api.listSeries).mockRejectedValueOnce(new Error('boom')).mockResolvedValueOnce([])
    render(<MemoryRouter><SeriesPage /></MemoryRouter>)
    expect(await screen.findByText('Could not load series')).toBeInTheDocument()
    expect(screen.queryByText('No series found')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('No series found')).toBeInTheDocument()
  })

  it('keeps the empty-library guidance when there are no series to search', async () => {
    renderSeriesPage([])

    expect(await screen.findByText('No series found')).toBeInTheDocument()
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'Stormlight' } })
    expect(screen.getByText(/Series come from your metadata provider/)).toBeInTheDocument()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  // #3457: the list holds every series, so the one a link names can sit far
  // below the top. It opens and scrolls into view, once the list is in.
  it('opens and scrolls to the series named in router state (#3457)', async () => {
    const scrolled: string[] = []
    const original = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = function scrollIntoView(this: Element) { scrolled.push(this.id) }
    try {
      const mk = (id: number, title: string): Series => ({
        id, foreignSeriesId: `s-${id}`, title, description: '', monitored: true, books: [],
      })
      vi.mocked(api.listSeries).mockResolvedValue([mk(1, 'Alpha'), mk(2, 'Mistborn'), mk(3, 'Zeta')])
      vi.mocked(api.status).mockResolvedValue({ version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: true, hardcoverTokenConfigured: true })
      render(
        <MemoryRouter initialEntries={[{ pathname: '/series', state: { seriesId: 2 } }]}>
          <SeriesPage />
        </MemoryRouter>,
      )
      await screen.findByRole('heading', { name: 'Mistborn' })
      await waitFor(() => expect(scrolled).toEqual(['series-2']))
    } finally {
      Element.prototype.scrollIntoView = original
    }
  })

  it('hides Hardcover controls when enhanced Hardcover API is disabled', async () => {
    renderSeriesPage([
      {
        id: 11,
        foreignSeriesId: 'series-11',
        title: 'The Stormlight Archive',
        description: '',
        monitored: true,
        books: [],
        hardcoverLink: {
          id: 1,
          seriesId: 11,
          hardcoverSeriesId: 'hc-series:42',
          hardcoverProviderId: '42',
          hardcoverTitle: 'The Stormlight Archive',
          hardcoverAuthorName: 'Brandon Sanderson',
          hardcoverBookCount: 10,
          confidence: 1,
          linkedBy: 'manual',
          linkedAt: '2026-01-01T00:00:00Z',
          createdAt: '2026-01-01T00:00:00Z',
          updatedAt: '2026-01-01T00:00:00Z',
        },
      },
    ], { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: false, hardcoverTokenConfigured: true, enhancedHardcoverDisabledReason: 'env_disabled' })

    expect(await screen.findByRole('heading', { name: 'The Stormlight Archive' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /link/i })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Search' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('heading', { name: 'The Stormlight Archive' }))
    expect(screen.queryByText(/Hardcover:/)).not.toBeInTheDocument()
    expect(api.getSeriesHardcoverDiff).not.toHaveBeenCalled()
  })

  it('does not promise automatic checks the code never runs', async () => {
    // series.monitored is written by this toggle and read back for display,
    // and nothing else consumes it: no scheduled job checks a series for new
    // books and Fill gaps ignores the flag. The label used to say "Monitor
    // series" / "Monitored", which is what led to #2523. It must not claim
    // recurring attention until something actually schedules it.
    renderSeriesPage([{
      id: 13,
      foreignSeriesId: 'series-13',
      title: 'Mistborn',
      description: '',
      monitored: true,
      books: [],
    }])

    await screen.findByRole('heading', { name: 'Mistborn' })
    expect(screen.queryByText('Monitored')).toBeNull()
    expect(screen.queryByRole('switch', { name: /monitor/i })).toBeNull()
    const toggle = screen.getByRole('switch', { name: /shortlist/i })
    // Scoped to the switch: the Shortlisted filter button (#2871) carries the
    // same word.
    expect(within(toggle).getByText('Shortlisted')).toBeInTheDocument()
    expect(toggle).toHaveAttribute('title', expect.stringContaining('series checking'))
  })

  it('shows how the last scheduled check went and saves what a monitored series adds (#2523)', async () => {
    vi.mocked(api.monitorSeries).mockResolvedValue({ monitored: true })
    renderSeriesPage([{
      id: 14,
      foreignSeriesId: 'series-14',
      title: 'Stormlight',
      description: '',
      monitored: true,
      monitoring: { mode: 'upcoming', lastCheckAt: '2026-11-05T09:00:00Z', lastStatus: 'ok', lastCreated: 2 },
      books: [],
    }, {
      id: 15,
      foreignSeriesId: 'series-15',
      title: 'Unlinked Saga',
      description: '',
      monitored: true,
      monitoring: { mode: 'upcoming', lastCheckAt: '2026-11-05T09:00:00Z', lastStatus: 'no_link', lastCreated: 0 },
      books: [],
    }])

    await screen.findByRole('heading', { name: 'Stormlight' })
    const statuses = screen.getAllByTestId('series-check-status')
    expect(statuses[0]).toHaveTextContent(/added 2 books/)
    expect(statuses[1]).toHaveTextContent('not linked to Hardcover')

    const selects = screen.getAllByRole('combobox', { name: 'What to add' })
    fireEvent.change(selects[0], { target: { value: 'all' } })
    await waitFor(() => expect(api.monitorSeries).toHaveBeenCalledWith(14, true, 'all'))
  })

  it('offers a genre override before a series has books', async () => {
    vi.mocked(api.applySeriesGenres).mockResolvedValue({ updated: 0 })
    const promptSpy = vi.spyOn(window, 'prompt').mockReturnValue('Fantasy, Epic')

    try {
      renderSeriesPage([{
        id: 12,
        foreignSeriesId: 'series-12',
        title: 'Empty Series',
        description: '',
        monitored: true,
        books: [],
      }])

      fireEvent.click(await screen.findByRole('heading', { name: 'Empty Series' }))
      fireEvent.click(screen.getByRole('button', { name: 'Set genre' }))

      await waitFor(() => expect(api.applySeriesGenres).toHaveBeenCalledWith(12, ['Fantasy', 'Epic']))
      expect(await screen.findByText('Genres set on 0 books')).toBeInTheDocument()
    } finally {
      promptSpy.mockRestore()
    }
  })

  it('seeds the genre prompt with the current override and clears it when emptied', async () => {
    vi.mocked(api.clearSeriesGenres).mockResolvedValue({ cleared: true })
    const promptSpy = vi.spyOn(window, 'prompt').mockReturnValue('')

    try {
      renderSeriesPage([{
        id: 14,
        foreignSeriesId: 'series-14',
        title: 'Overridden Series',
        description: '',
        monitored: true,
        genreOverride: ['Fantasy', 'Epic'],
        genreOverrideSet: true,
        books: [],
      }])

      fireEvent.click(await screen.findByRole('heading', { name: 'Overridden Series' }))
      // An active override is visible on the control itself, not hidden state.
      fireEvent.click(screen.getByRole('button', { name: 'Genre \u2713' }))

      // The prompt must arrive pre-filled, otherwise editing means retyping.
      expect(promptSpy).toHaveBeenCalledWith(expect.any(String), 'Fantasy, Epic')
      await waitFor(() => expect(api.clearSeriesGenres).toHaveBeenCalledWith(14))
      expect(api.applySeriesGenres).not.toHaveBeenCalled()
      expect(await screen.findByText('Genre override removed')).toBeInTheDocument()
    } finally {
      promptSpy.mockRestore()
    }
  })

  it('links expanded series book rows to their book pages', async () => {
    renderSeriesPage([
      {
        id: 7,
        foreignSeriesId: 'series-7',
        title: 'Defiance of the Fall',
        description: '',
        monitored: true,
        books: [
          {
            seriesId: 7,
            bookId: 102,
            positionInSeries: '2',
            book: {
              id: 102,
              foreignBookId: 'book-102',
              authorId: 12,
              title: 'Defiance of the Fall 2',
              description: '',
              imageUrl: '',
              releaseDate: '2020-01-01',
              genres: [],
              monitored: true,
              status: 'imported',
              filePath: '',
              mediaType: 'ebook',
              ebookFilePath: '',
              audiobookFilePath: '',
              excluded: false,
            },
          },
        ],
      },
    ])

    fireEvent.click(await screen.findByRole('heading', { name: 'Defiance of the Fall' }))

    const bookLink = screen.getByRole('link', { name: /Defiance of the Fall 2/ })
    expect(bookLink).toHaveAttribute('href', '/book/102')
  })

  it('does not count an excluded book as missing and marks it excluded (#2324)', async () => {
    renderSeriesPage(
      [
        {
          id: 30,
          foreignSeriesId: 'series-30',
          title: 'Foundation',
          description: '',
          monitored: true,
          books: [
            {
              seriesId: 30,
              bookId: 201,
              positionInSeries: '1',
              book: {
                id: 201,
                foreignBookId: 'book-201',
                authorId: 5,
                title: 'Foundation',
                description: '',
                imageUrl: '',
                releaseDate: '1951-01-01',
                genres: [],
                monitored: true,
                status: 'imported',
                filePath: '',
                mediaType: 'ebook',
                ebookFilePath: '',
                audiobookFilePath: '',
                excluded: false,
              },
            },
            {
              seriesId: 30,
              bookId: 202,
              positionInSeries: '2',
              book: {
                id: 202,
                foreignBookId: 'book-202',
                authorId: 5,
                title: 'Second Foundation',
                description: '',
                imageUrl: '',
                releaseDate: '1953-01-01',
                genres: [],
                monitored: true,
                status: 'wanted',
                filePath: '',
                mediaType: 'ebook',
                ebookFilePath: '',
                audiobookFilePath: '',
                excluded: true,
              },
            },
          ],
        },
      ],
      { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: false, hardcoverTokenConfigured: true },
    )

    // The only outstanding book is one the user excluded, so the series is not
    // missing anything and the amber "missing" pill must not show.
    const heading = await screen.findByRole('heading', { name: 'Foundation' })
    expect(screen.queryByText('1 missing')).not.toBeInTheDocument()

    // The excluded book carries an "Excluded" marker, not shown as a plain wanted book.
    fireEvent.click(heading)
    expect(await screen.findByText('Excluded')).toBeInTheDocument()
  })

  it('marks split edition parts, leaves them out of the missing count and unmonitors them (#3048)', async () => {
    const book = (id: number, title: string, status: Book['status'], monitored: boolean): Book => ({
      id, foreignBookId: `book-${id}`, authorId: 5, title, description: '', imageUrl: '',
      releaseDate: '2010-08-31', genres: [], monitored, status, filePath: '', mediaType: 'ebook',
      ebookFilePath: '', audiobookFilePath: '', excluded: false,
    })
    const stormlight: Series = {
      id: 40,
      foreignSeriesId: 'series-40',
      title: 'The Stormlight Archive',
      description: '',
      monitored: true,
      splitEditionPartBookIds: [302, 303],
      books: [
        { seriesId: 40, bookId: 301, positionInSeries: '1', book: book(301, 'The Way of Kings', 'imported', true) },
        { seriesId: 40, bookId: 302, positionInSeries: '1.1', book: book(302, 'The Way of Kings, Part 1', 'wanted', true) },
        { seriesId: 40, bookId: 303, positionInSeries: '1.2', book: book(303, 'The Way of Kings, Part 2', 'wanted', true) },
      ],
    }
    vi.mocked(api.unmonitorSeriesSplitParts).mockResolvedValue({ unmonitored: 2 })
    renderSeriesPage([stormlight], { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: false, hardcoverTokenConfigured: true })

    const heading = await screen.findByRole('heading', { name: 'The Stormlight Archive' })
    // The two parts are not gaps: the whole is imported.
    expect(screen.queryByText('2 missing')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Fill gaps' })).not.toBeInTheDocument()

    fireEvent.click(heading)
    expect(await screen.findAllByText('Split part')).toHaveLength(2)

    vi.mocked(api.listSeries).mockResolvedValue([{
      ...stormlight,
      books: stormlight.books!.map(b => b.bookId === 301 ? b : { ...b, book: { ...b.book!, monitored: false } }),
    }])
    fireEvent.click(screen.getByRole('button', { name: 'Unmonitor 2 split parts' }))
    await acceptConfirm()
    await waitFor(() => expect(api.unmonitorSeriesSplitParts).toHaveBeenCalledWith(40))
    expect(await screen.findByText('2 split parts unmonitored')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Unmonitor 2 split parts' })).not.toBeInTheDocument()
  })

  it('opens the Hardcover series link modal from the Search control', async () => {
    vi.mocked(api.autoLinkSeriesHardcover).mockResolvedValue({
      linked: false,
      reason: 'low confidence',
      candidates: [
        {
          foreignId: 'hc-series:42',
          providerId: '42',
          title: 'The Stormlight Archive',
          authorName: 'Brandon Sanderson',
          bookCount: 10,
          readersCount: 19323,
          books: null as unknown as string[],
          confidence: 0.7,
        },
      ],
    })

    renderSeriesPage([
      {
        id: 9,
        foreignSeriesId: 'series-9',
        title: 'Rhythm of War',
        description: '',
        monitored: true,
        books: [],
      },
    ])

    fireEvent.click(await screen.findByRole('button', { name: 'Search' }))

    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(screen.getByText('The Stormlight Archive')).toBeInTheDocument()
    expect(screen.getByText('70% match')).toBeInTheDocument()
  })

  it('auto-links a matching Hardcover series and loads its diff', async () => {
    const link: SeriesHardcoverLink = {
      id: 4,
      seriesId: 14,
      hardcoverSeriesId: 'hc-series:77',
      hardcoverProviderId: '77',
      hardcoverTitle: 'Mistborn',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 3,
      confidence: 0.94,
      linkedBy: 'auto',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    vi.mocked(api.autoLinkSeriesHardcover).mockResolvedValue({
      linked: true,
      link,
      candidates: [],
    })
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
      seriesId: 14,
      link,
      present: [],
      missing: [
        {
          foreignBookId: 'hc:well-of-ascension',
          providerId: '78',
          title: 'The Well of Ascension',
          position: '2',
          authorName: 'Brandon Sanderson',
        },
      ],
      localOnly: [],
      uncertain: [],
      covered: [],
      presentCount: 2,
      missingCount: 1,
    })

    renderSeriesPage([
      {
        id: 14,
        foreignSeriesId: 'series-14',
        title: 'Mistborn',
        description: '',
        monitored: true,
        books: [],
      },
    ])

    fireEvent.click(await screen.findByRole('button', { name: 'Search' }))

    await waitFor(() => expect(api.autoLinkSeriesHardcover).toHaveBeenCalledWith(14))
    expect(await screen.findByRole('button', { name: 'Auto link' })).toBeInTheDocument()
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText('Currently linked')).toBeInTheDocument()
    expect(within(dialog).getByText('Brandon Sanderson')).toBeInTheDocument()
    await waitFor(() => expect(api.getSeriesHardcoverDiff).toHaveBeenCalledWith(14))

    fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    fireEvent.click(screen.getByRole('heading', { name: 'Mistborn' }))

    expect(await screen.findByText('2 matched · 1 missing')).toBeInTheDocument()
  })

  it('opens linked Hardcover series without auto-linking again', async () => {
    renderSeriesPage([
      {
        id: 10,
        foreignSeriesId: 'series-10',
        title: 'The Stormlight Archive',
        description: '',
        monitored: true,
        books: [],
        hardcoverLink: {
          id: 1,
          seriesId: 10,
          hardcoverSeriesId: 'hc-series:42',
          hardcoverProviderId: '42',
          hardcoverTitle: 'The Stormlight Archive',
          hardcoverAuthorName: 'Brandon Sanderson',
          hardcoverBookCount: 10,
          confidence: 1,
          linkedBy: 'manual',
          linkedAt: '2026-01-01T00:00:00Z',
          createdAt: '2026-01-01T00:00:00Z',
          updatedAt: '2026-01-01T00:00:00Z',
        },
      },
    ])

    fireEvent.click(await screen.findByRole('button', { name: 'Manual link' }))

    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(screen.getByText('Currently linked')).toBeInTheDocument()
    expect(screen.getByText('Brandon Sanderson')).toBeInTheDocument()
    expect(api.autoLinkSeriesHardcover).not.toHaveBeenCalled()
  })

  it('confirms a manually selected Hardcover link from the modal', async () => {
    const result: SeriesHardcoverSearchResult = {
      foreignId: 'hc-series:42',
      providerId: '42',
      title: 'The Stormlight Archive',
      authorName: 'Brandon Sanderson',
      bookCount: 10,
      readersCount: 19323,
      books: ['The Way of Kings'],
      confidence: 0.68,
    }
    const link: SeriesHardcoverLink = {
      id: 2,
      seriesId: 12,
      hardcoverSeriesId: result.foreignId,
      hardcoverProviderId: result.providerId,
      hardcoverTitle: result.title,
      hardcoverAuthorName: result.authorName,
      hardcoverBookCount: result.bookCount,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    vi.mocked(api.autoLinkSeriesHardcover).mockResolvedValue({
      linked: false,
      reason: 'low confidence',
      candidates: [result],
    })
    vi.mocked(api.linkSeriesHardcover).mockResolvedValue(link)

    renderSeriesPage([
      {
        id: 12,
        foreignSeriesId: 'series-12',
        title: 'Stormlight',
        description: '',
        monitored: true,
        books: [],
      },
    ])

    fireEvent.click(await screen.findByRole('button', { name: 'Search' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Confirm Selection' }))

    await waitFor(() => expect(api.linkSeriesHardcover).toHaveBeenCalledWith(12, result))
    expect(await screen.findByRole('button', { name: 'Manual link' })).toBeInTheDocument()
  })

  it('removes an existing Hardcover link from the modal', async () => {
    const hardcoverLink: SeriesHardcoverLink = {
      id: 3,
      seriesId: 13,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 10,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    vi.mocked(api.getSeriesHardcoverLink).mockResolvedValue(hardcoverLink)
    vi.mocked(api.unlinkSeriesHardcover).mockResolvedValue({ success: true })

    renderSeriesPage([
      {
        id: 13,
        foreignSeriesId: 'series-13',
        title: 'The Stormlight Archive',
        description: '',
        monitored: true,
        books: [],
        hardcoverLink,
      },
    ])

    fireEvent.click(await screen.findByRole('button', { name: 'Manual link' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Remove Link' }))

    await waitFor(() => expect(api.unlinkSeriesHardcover).toHaveBeenCalledWith(13))
    await waitFor(() => expect(within(dialog).queryByText('Currently linked')).not.toBeInTheDocument())
  })

  it('creates a manual series from the page header', async () => {
    const created: Series = {
      id: 15,
      foreignSeriesId: 'manual:series:15',
      title: 'Dune Chronicles',
      description: '',
      monitored: false,
      books: [],
    }
    vi.mocked(api.listSeries).mockResolvedValueOnce([]).mockResolvedValueOnce([created])
    vi.mocked(api.createSeries).mockResolvedValue(created)

    renderSeriesPage([])

    fireEvent.click(await screen.findByRole('button', { name: 'Add Series' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add Series' })
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Dune Chronicles' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Add Series' }))

    await waitFor(() => expect(api.createSeries).toHaveBeenCalledWith({ title: 'Dune Chronicles' }))
    expect(await screen.findByRole('heading', { name: 'Dune Chronicles' })).toBeInTheDocument()
  })

  describe('adding a series from Hardcover (#1706)', () => {
    const stormlightResult: SeriesHardcoverSearchResult = {
      foreignId: 'hc-series:42',
      providerId: '42',
      slug: 'the-stormlight-archive',
      title: 'The Stormlight Archive',
      authorName: 'Brandon Sanderson',
      bookCount: 4,
      readersCount: 900,
      books: ['The Way of Kings', 'Words of Radiance', 'Oathbringer', 'Rhythm of War', 'Wind and Truth'],
    }
    const link: SeriesHardcoverLink = {
      id: 1,
      seriesId: 31,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 4,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    const created: Series = {
      id: 31,
      foreignSeriesId: 'manual:series:31',
      title: 'The Stormlight Archive',
      description: '',
      monitored: false,
      books: [],
      hardcoverLink: link,
    }
    const emptyDiff = { seriesId: 31, link, present: [], missing: [], localOnly: [], uncertain: [], covered: [], presentCount: 0, missingCount: 0 }

    async function openAddModal() {
      fireEvent.click(await screen.findByRole('button', { name: 'Add Series' }))
      return screen.findByRole('dialog', { name: 'Add Series' })
    }

    async function searchFor(dialog: HTMLElement, term: string) {
      fireEvent.change(within(dialog).getByRole('searchbox', { name: 'Search Hardcover for a series' }), { target: { value: term } })
      fireEvent.click(within(dialog).getByRole('button', { name: 'Search' }))
      await within(dialog).findByText('Brandon Sanderson')
    }

    it('offers the Hardcover search only when enhanced Hardcover is on', async () => {
      const off: SystemStatus = { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: false, hardcoverTokenConfigured: true, enhancedHardcoverDisabledReason: 'env_disabled' }
      const view = renderSeriesPage([], off)
      let dialog = await openAddModal()
      expect(within(dialog).queryByRole('searchbox', { name: 'Search Hardcover for a series' })).not.toBeInTheDocument()
      expect(within(dialog).getByLabelText('Name')).toBeInTheDocument()
      view.unmount()

      renderSeriesPage([])
      dialog = await openAddModal()
      expect(within(dialog).getByRole('searchbox', { name: 'Search Hardcover for a series' })).toBeInTheDocument()
      expect(within(dialog).getByLabelText('Name')).toBeInTheDocument()
    })

    it('searches on submit and previews the first books of each result', async () => {
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      renderSeriesPage([])
      const dialog = await openAddModal()

      const box = within(dialog).getByRole('searchbox', { name: 'Search Hardcover for a series' })
      fireEvent.change(box, { target: { value: 'storm' } })
      fireEvent.change(box, { target: { value: 'stormlight' } })
      expect(api.searchHardcoverSeries).not.toHaveBeenCalled()
      fireEvent.keyDown(box, { key: 'Enter' })

      expect(await within(dialog).findByText('Brandon Sanderson')).toBeInTheDocument()
      expect(api.searchHardcoverSeries).toHaveBeenCalledTimes(1)
      expect(api.searchHardcoverSeries).toHaveBeenCalledWith('stormlight', 10)
      expect(within(dialog).getByText('4 books')).toBeInTheDocument()
      expect(within(dialog).getByText('The Way of Kings, Words of Radiance, Oathbringer, Rhythm of War')).toBeInTheDocument()
      expect(api.createSeries).not.toHaveBeenCalled()
    })

    it('creates and links the picked series, expands it and loads its diff without adding books', async () => {
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      vi.mocked(api.createSeries).mockResolvedValue(created)
      vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue(emptyDiff)
      renderSeriesPage([])
      vi.mocked(api.listSeries).mockResolvedValue([created])
      const dialog = await openAddModal()
      await searchFor(dialog, 'stormlight')

      fireEvent.click(within(dialog).getByRole('button', { name: 'Add The Stormlight Archive' }))

      await waitFor(() => expect(api.createSeries).toHaveBeenCalledWith({
        hardcover: {
          foreignId: 'hc-series:42',
          providerId: '42',
          slug: 'the-stormlight-archive',
          title: 'The Stormlight Archive',
          authorName: 'Brandon Sanderson',
          bookCount: 4,
          confidence: undefined,
        },
      }))
      expect(await screen.findByRole('heading', { name: 'The Stormlight Archive' })).toBeInTheDocument()
      await waitFor(() => expect(api.getSeriesHardcoverDiff).toHaveBeenCalledWith(31))
      // Only an expanded card shows its book list.
      expect(await screen.findByText('No books in this series yet')).toBeInTheDocument()
      expect(screen.queryByRole('dialog', { name: 'Add Series' })).not.toBeInTheDocument()
      expect(api.fillSeries).not.toHaveBeenCalled()
      expect(api.fillSeriesAll).not.toHaveBeenCalled()
    })

    it('opens the existing series when the Hardcover series is already in the library', async () => {
      const existing: Series = { ...created, id: 7, title: 'My Stormlight', hardcoverLink: { ...link, seriesId: 7 } }
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      vi.mocked(api.createSeries).mockRejectedValue(new ApiError(409, { error: 'this hardcover series is already in your library', seriesId: 7 }, 'Conflict'))
      vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({ ...emptyDiff, seriesId: 7 })
      renderSeriesPage([existing])
      const dialog = await openAddModal()
      await searchFor(dialog, 'stormlight')

      fireEvent.click(within(dialog).getByRole('button', { name: 'Add The Stormlight Archive' }))

      await waitFor(() => expect(api.getSeriesHardcoverDiff).toHaveBeenCalledWith(7))
      expect(screen.queryByRole('dialog', { name: 'Add Series' })).not.toBeInTheDocument()
      expect(screen.getByText('Already in your library')).toBeInTheDocument()
    })

    it('shows the provider error and keeps the modal open', async () => {
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      vi.mocked(api.createSeries).mockRejectedValue(new ApiError(502, { error: 'metadata provider request failed' }, 'Bad Gateway'))
      renderSeriesPage([])
      const dialog = await openAddModal()
      await searchFor(dialog, 'stormlight')

      fireEvent.click(within(dialog).getByRole('button', { name: 'Add The Stormlight Archive' }))

      expect(await within(dialog).findByText('metadata provider request failed')).toBeInTheDocument()
      expect(screen.getByRole('dialog', { name: 'Add Series' })).toBeInTheDocument()
    })

    it('keeps Enter in the Hardcover search from submitting the modal form', async () => {
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      renderSeriesPage([])
      const dialog = await openAddModal()
      const box = within(dialog).getByRole('searchbox', { name: 'Search Hardcover for a series' })
      fireEvent.change(box, { target: { value: 'stormlight' } })

      // fireEvent returns false when the handler called preventDefault, which
      // is what stops the enclosing form's implicit submit.
      expect(fireEvent.keyDown(box, { key: 'Enter' })).toBe(false)
      await within(dialog).findByText('Brandon Sanderson')
      expect(api.createSeries).not.toHaveBeenCalled()
      expect(within(dialog).queryByText('Series name is required')).not.toBeInTheDocument()
    })

    it('disables Add while a create is in flight so a double click makes one request', async () => {
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      vi.mocked(api.createSeries).mockReturnValue(new Promise(() => {}))
      renderSeriesPage([])
      const dialog = await openAddModal()
      await searchFor(dialog, 'stormlight')

      const add = within(dialog).getByRole('button', { name: 'Add The Stormlight Archive' })
      fireEvent.click(add)
      fireEvent.click(add)

      expect(api.createSeries).toHaveBeenCalledTimes(1)
      expect(add).toBeDisabled()
    })

    it('clears a title search that would hide the series just created', async () => {
      const other: Series = { id: 2, foreignSeriesId: 's-2', title: 'Café Chronicles', description: '', monitored: false, books: [] }
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      vi.mocked(api.createSeries).mockResolvedValue(created)
      vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue(emptyDiff)
      renderSeriesPage([other])
      fireEvent.change(await screen.findByRole('searchbox', { name: 'Search series…' }), { target: { value: 'cafe' } })
      vi.mocked(api.listSeries).mockResolvedValue([other, created])
      const dialog = await openAddModal()
      await searchFor(dialog, 'stormlight')

      fireEvent.click(within(dialog).getByRole('button', { name: 'Add The Stormlight Archive' }))

      expect(await screen.findByRole('heading', { name: 'The Stormlight Archive' })).toBeInTheDocument()
      expect(screen.getByRole('searchbox', { name: 'Search series…' })).toHaveValue('')
    })

    it('clears a title search that would hide the existing series a 409 opens', async () => {
      const other: Series = { id: 2, foreignSeriesId: 's-2', title: 'Café Chronicles', description: '', monitored: false, books: [] }
      const existing: Series = { ...created, id: 7, title: 'My Stormlight', hardcoverLink: { ...link, seriesId: 7 } }
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([stormlightResult])
      vi.mocked(api.createSeries).mockRejectedValue(new ApiError(409, { error: 'already', seriesId: 7 }, 'Conflict'))
      vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({ ...emptyDiff, seriesId: 7 })
      renderSeriesPage([other, existing])
      fireEvent.change(await screen.findByRole('searchbox', { name: 'Search series…' }), { target: { value: 'cafe' } })
      expect(screen.queryByRole('heading', { name: 'My Stormlight' })).not.toBeInTheDocument()
      const dialog = await openAddModal()
      await searchFor(dialog, 'stormlight')

      fireEvent.click(within(dialog).getByRole('button', { name: 'Add The Stormlight Archive' }))

      expect(await screen.findByRole('heading', { name: 'My Stormlight' })).toBeInTheDocument()
      expect(screen.getByRole('searchbox', { name: 'Search series…' })).toHaveValue('')
    })

    it('still creates a series by typing its name', async () => {
      const manual: Series = { id: 15, foreignSeriesId: 'manual:series:15', title: 'Dune Chronicles', description: '', monitored: false, books: [] }
      vi.mocked(api.createSeries).mockResolvedValue(manual)
      renderSeriesPage([])
      vi.mocked(api.listSeries).mockResolvedValue([manual])
      const dialog = await openAddModal()

      fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'Dune Chronicles' } })
      fireEvent.click(within(dialog).getByRole('button', { name: 'Add Series' }))

      await waitFor(() => expect(api.createSeries).toHaveBeenCalledWith({ title: 'Dune Chronicles' }))
      expect(api.searchHardcoverSeries).not.toHaveBeenCalled()
    })
  })

  it('renames and deletes a series without deleting linked books', async () => {
    const initial: Series = {
      id: 20,
      foreignSeriesId: 'manual:series:20',
      title: 'Old Series',
      description: '',
      monitored: false,
      books: [
        {
          seriesId: 20,
          bookId: 201,
          positionInSeries: '1',
          primarySeries: true,
          book: {
            id: 201,
            foreignBookId: 'book-201',
            authorId: 12,
            title: 'Existing Linked Book',
            description: '',
            imageUrl: '',
            genres: [],
            monitored: true,
            status: 'imported',
            filePath: '',
            mediaType: 'ebook',
            ebookFilePath: '',
            audiobookFilePath: '',
            excluded: false,
          },
        },
      ],
    }
    const renamed: Series = { ...initial, title: 'New Series' }
    vi.mocked(api.updateSeries).mockResolvedValue(renamed)
    vi.mocked(api.deleteSeries).mockResolvedValue(undefined)
    vi.mocked(api.deleteBook).mockResolvedValue(undefined)

    renderSeriesPage([initial])

    expect(await screen.findByRole('heading', { name: 'Old Series' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Rename' }))
    const dialog = await screen.findByRole('dialog', { name: 'Rename Series' })
    fireEvent.change(within(dialog).getByLabelText('Name'), { target: { value: 'New Series' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))

    fireEvent.click(await screen.findByRole('heading', { name: 'New Series' }))
    expect(await screen.findByRole('link', { name: /Existing Linked Book/ })).toHaveAttribute('href', '/book/201')
    fireEvent.click(screen.getByRole('button', { name: 'Delete' }))

    // In-app modal since #2359: the warning that linked books survive is on
    // screen instead of inside a window.confirm string.
    expect(await screen.findByText('Delete "New Series" from Series? Linked books will stay in your library.')).toBeInTheDocument()
    await acceptConfirm()

    await waitFor(() => expect(api.deleteSeries).toHaveBeenCalledWith(20))
    expect(api.deleteSeries).toHaveBeenCalledTimes(1)
    expect(api.deleteBook).not.toHaveBeenCalled()
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'New Series' })).not.toBeInTheDocument())
  })

  it('merges another series into one from its Merge dialog and reloads the list (#2554)', async () => {
    const keep: Series = { id: 40, foreignSeriesId: 's:40', title: 'Fjellserien', description: '', monitored: false, books: [] }
    const fold: Series = { id: 41, foreignSeriesId: 's:41', title: 'Serien om fjellet', description: '', monitored: false, books: [] }
    vi.mocked(api.mergeSeries).mockResolvedValue({
      targetId: 40, title: 'Fjellserien', aliases: ['s:41'], hardcoverLinkFrom: 0, genreOverrideFrom: 0, monitored: false,
      sources: [{ id: 41, title: 'Serien om fjellet', foreignSeriesId: 's:41', moved: [], kept: [], conflicts: [] }],
    })
    renderSeriesPage([keep, fold])

    expect(await screen.findByRole('heading', { name: 'Fjellserien' })).toBeInTheDocument()
    fireEvent.click(screen.getAllByRole('button', { name: 'Merge…' })[0])
    fireEvent.click(await screen.findByRole('checkbox', { name: /Serien om fjellet/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(api.mergeSeries).toHaveBeenCalledWith(40, { sourceIds: [41], title: undefined, dryRun: true }))

    vi.mocked(api.listSeries).mockResolvedValue([keep])
    fireEvent.click(await screen.findByRole('button', { name: 'Merge' }))
    await acceptConfirm()
    await waitFor(() => expect(api.mergeSeries).toHaveBeenLastCalledWith(40, { sourceIds: [41], title: undefined, dryRun: false }))
    await waitFor(() => expect(screen.queryByRole('heading', { name: 'Serien om fjellet' })).not.toBeInTheDocument())
  })

  it('links an existing library book to an expanded series', async () => {
    const series: Series = {
      id: 30,
      foreignSeriesId: 'manual:series:30',
      title: 'Dune Chronicles',
      description: '',
      monitored: false,
      books: [
        {
          seriesId: 30,
          bookId: 101,
          positionInSeries: '1',
          primarySeries: true,
          book: {
            id: 101,
            foreignBookId: 'book-101',
            authorId: 12,
            title: 'Dune',
            description: '',
            imageUrl: '',
            genres: [],
            monitored: true,
            status: 'imported',
            filePath: '',
            mediaType: 'ebook',
            ebookFilePath: '',
            audiobookFilePath: '',
            excluded: false,
          },
        },
      ],
    }
    const candidate = {
      id: 102,
      foreignBookId: 'book-102',
      authorId: 12,
      title: 'Dune Messiah',
      description: '',
      imageUrl: '',
      genres: [],
      monitored: true,
      status: 'wanted',
      filePath: '',
      mediaType: 'ebook' as const,
      ebookFilePath: '',
      audiobookFilePath: '',
      excluded: false,
    }
    const updated: Series = {
      ...series,
      books: [...(series.books ?? []), { seriesId: 30, bookId: 102, positionInSeries: '2', primarySeries: true, book: candidate }],
    }
    vi.mocked(api.listAllBooks).mockResolvedValue([series.books![0].book!, candidate])
    vi.mocked(api.listAllAuthors).mockResolvedValue([
      {
        id: 12,
        foreignAuthorId: 'author-12',
        authorName: 'Frank Herbert',
        sortName: 'Herbert, Frank',
        description: '',
        imageUrl: '',
        disambiguation: '',
        ratingsCount: 0,
        averageRating: 0,
        monitored: true,
      },
    ])
    vi.mocked(api.linkBookToSeries).mockResolvedValue(updated)

    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'Dune Chronicles' }))
    fireEvent.click(screen.getByRole('button', { name: 'Add Book' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add Book to Series Dune Chronicles' })

    expect(within(dialog).queryByText('Dune')).not.toBeInTheDocument()
    fireEvent.click(await within(dialog).findByLabelText(/Dune Messiah/))
    fireEvent.change(within(dialog).getByLabelText('Position (optional)'), { target: { value: '2' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Add' }))

    await waitFor(() => expect(api.linkBookToSeries).toHaveBeenCalledWith(30, {
      bookId: 102,
      positionInSeries: '2',
      primarySeries: true,
    }))
    expect(await screen.findByRole('link', { name: /Dune Messiah/ })).toHaveAttribute('href', '/book/102')
  })

  it('shows another user the series and what is missing, without the controls that need an admin', async () => {
    authState.isAdmin = false
    onTestFinished(() => { authState.isAdmin = true })
    const hardcoverLink = {
      id: 1, seriesId: 41, hardcoverSeriesId: 'hc-series:7', hardcoverProviderId: '7', hardcoverTitle: 'Fjellserien',
      hardcoverAuthorName: 'Kari Nordmann', hardcoverBookCount: 2, confidence: 1, linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z', createdAt: '2026-01-01T00:00:00Z', updatedAt: '2026-01-01T00:00:00Z',
    }
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
      seriesId: 41, link: hardcoverLink, present: [], covered: [],
      missing: [{ foreignBookId: 'hc:fjellvinden', providerId: '8', title: 'Fjellvinden', position: '2', authorName: 'Kari Nordmann' }],
      localOnly: [], uncertain: [], presentCount: 0, missingCount: 1,
    })
    renderSeriesPage([{ id: 41, foreignSeriesId: 'series-41', title: 'Fjellserien', description: '', monitored: false, books: [], hardcoverLink }])

    fireEvent.click(await screen.findByRole('heading', { name: 'Fjellserien' }))
    expect(await screen.findByText('Fjellvinden')).toBeInTheDocument()
    for (const name of [/add series/i, /rename/i, /merge/i, /delete/i, /^add$/i, /add all/i, /add book/i]) {
      expect(screen.queryByRole('button', { name })).not.toBeInTheDocument()
    }
    expect(screen.queryByRole('switch')).not.toBeInTheDocument()
    expect(api.listSeriesDuplicates).not.toHaveBeenCalled()
  })

  // Duplicate series (#2173): an admin sees how many titles exist twice.
  it('tells an admin when series appear more than once', async () => {
    vi.mocked(api.listSeriesDuplicates).mockResolvedValueOnce({
      groups: [{
        key: 'fjellserien', suggestedKeepId: 41, sameAuthors: true,
        series: [
          { id: 41, title: 'Fjellserien', foreignSeriesId: 'a', bookCount: 1, authors: [], hardcoverLinked: false, monitored: false },
          { id: 42, title: 'fjellserien', foreignSeriesId: 'b', bookCount: 0, authors: [], hardcoverLinked: false, monitored: false },
        ],
      }],
    })
    renderSeriesPage([
      { id: 41, foreignSeriesId: 'a', title: 'Fjellserien', description: '', monitored: false, books: [] },
      { id: 42, foreignSeriesId: 'b', title: 'fjellserien', description: '', monitored: false, books: [] },
    ])
    expect(await screen.findByTestId('series-duplicates')).toHaveTextContent('1 series title appears more than once')
  })

  it('adds only the selected Hardcover missing book from its row', async () => {
    const hardcoverLink = {
      id: 1,
      seriesId: 40,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 2,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    const series: Series = {
      id: 40,
      foreignSeriesId: 'series-40',
      title: 'The Stormlight Archive',
      description: '',
      monitored: true,
      books: [],
      hardcoverLink,
    }
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
      seriesId: 40,
      link: hardcoverLink,
      present: [],
      missing: [
        {
          foreignBookId: 'hc:words-of-radiance',
          providerId: '102',
          title: 'Words of Radiance',
          position: '2',
          authorName: 'Brandon Sanderson',
        },
      ],
      localOnly: [],
      uncertain: [],
      covered: [],
      presentCount: 0,
      missingCount: 1,
    })
    vi.mocked(api.fillSeries).mockResolvedValue({ queued: 1 })

    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'The Stormlight Archive' }))
    expect(await screen.findByRole('button', { name: 'add all' })).toBeInTheDocument()
    const rowTitle = await screen.findByText('Words of Radiance')
    const row = rowTitle.parentElement?.parentElement
    if (!row) throw new Error('expected Hardcover missing book row')
    fireEvent.click(within(row).getByRole('button', { name: 'add' }))

    await waitFor(() => expect(api.fillSeries).toHaveBeenCalledWith(40, {
      foreignBookId: 'hc:words-of-radiance',
      providerId: '102',
      position: '2',
      mediaType: 'ebook',
    }))
  })

  it('sends the chosen media type when adding a missing Hardcover book (#1124)', async () => {
    const hardcoverLink = {
      id: 1,
      seriesId: 40,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 2,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    const series: Series = {
      id: 40,
      foreignSeriesId: 'series-40',
      title: 'The Stormlight Archive',
      description: '',
      monitored: true,
      books: [],
      hardcoverLink,
    }
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
      seriesId: 40,
      link: hardcoverLink,
      present: [],
      missing: [
        {
          foreignBookId: 'hc:words-of-radiance',
          providerId: '102',
          title: 'Words of Radiance',
          position: '2',
          authorName: 'Brandon Sanderson',
        },
      ],
      localOnly: [],
      uncertain: [],
      covered: [],
      presentCount: 0,
      missingCount: 1,
    })
    vi.mocked(api.fillSeries).mockResolvedValue({ queued: 1 })
    vi.mocked(api.fillSeriesAll).mockResolvedValue({ queued: 1 })

    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'The Stormlight Archive' }))

    expect(await screen.findByRole('button', { name: 'add all' })).toBeInTheDocument()

    // Pick "audiobook" in the format selector, then add the single missing book.
    fireEvent.change(await screen.findByRole('combobox', { name: 'Format to add' }), {
      target: { value: 'audiobook' },
    })
    const rowTitle = await screen.findByText('Words of Radiance')
    const row = rowTitle.parentElement?.parentElement
    if (!row) throw new Error('expected Hardcover missing book row')
    fireEvent.click(within(row).getByRole('button', { name: 'add' }))

    await waitFor(() => expect(api.fillSeries).toHaveBeenCalledWith(40, {
      foreignBookId: 'hc:words-of-radiance',
      providerId: '102',
      position: '2',
      mediaType: 'audiobook',
    }))

    // "add all" carries the same chosen format through the catalog-expansion path.
    fireEvent.click(screen.getByRole('button', { name: 'add all' }))
    await waitFor(() => expect(api.fillSeriesAll).toHaveBeenCalledWith(40, 'audiobook'))
  })

  it('links a Hardcover missing row that maps to an existing library book', async () => {
    const hardcoverLink = {
      id: 1,
      seriesId: 41,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 2,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    const series: Series = {
      id: 41,
      foreignSeriesId: 'series-41',
      title: 'The Stormlight Archive',
      description: '',
      monitored: true,
      books: [],
      hardcoverLink,
    }
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
      seriesId: 41,
      link: hardcoverLink,
      present: [],
      missing: [
        {
          foreignBookId: 'hc:words-of-radiance',
          providerId: '102',
          title: 'Words of Radiance',
          position: '2',
          authorName: 'Brandon Sanderson',
          localBookId: 555,
        },
      ],
      localOnly: [],
      uncertain: [],
      covered: [],
      presentCount: 0,
      missingCount: 1,
    })

    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'The Stormlight Archive' }))

    const bookLink = await screen.findByRole('link', { name: /Words of Radiance/ })
    expect(bookLink).toHaveAttribute('href', '/book/555')
    const row = within(bookLink).queryByRole('button', { name: 'add' })
    expect(row).not.toBeInTheDocument()
  })

  // #2524: a split-edition catalogue row is reported under `covered`, not
  // `missing`, so it must render in its own collapsed section, link to the
  // whole work that covers it, and never show an add button.
  it('shows a covered split-edition row in its own section, linked to the owned whole', async () => {
    const hardcoverLink = {
      id: 1,
      seriesId: 43,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 3,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    const series: Series = {
      id: 43,
      foreignSeriesId: 'series-43',
      title: 'The Stormlight Archive',
      description: '',
      monitored: true,
      books: [],
      hardcoverLink,
    }
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
      seriesId: 43,
      link: hardcoverLink,
      present: [
        {
          foreignBookId: 'hc:the-way-of-kings',
          providerId: '101',
          title: 'The Way of Kings',
          position: '1',
          authorName: 'Brandon Sanderson',
          localBookId: 7,
        },
      ],
      missing: [],
      localOnly: [],
      uncertain: [],
      covered: [
        {
          foreignBookId: 'hc:the-way-of-kings-part-1',
          providerId: '101-1',
          title: 'The Way of Kings, Part 1',
          position: '1.1',
          authorName: 'Brandon Sanderson',
          localBookId: 7,
          localTitle: 'The Way of Kings',
        },
        {
          foreignBookId: 'hc:the-way-of-kings-part-2',
          providerId: '101-2',
          title: 'The Way of Kings, Part 2',
          position: '1.2',
          authorName: 'Brandon Sanderson',
          localBookId: 7,
          localTitle: 'The Way of Kings',
        },
      ],
      presentCount: 1,
      missingCount: 0,
    })

    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'The Stormlight Archive' }))
    // Plural form (i18next _other), not a hand-rolled "s" suffix.
    fireEvent.click(await screen.findByText('2 split editions of books you own'))

    const partLink = await screen.findByRole('link', { name: /The Way of Kings, Part 1/ })
    expect(partLink).toHaveAttribute('href', '/book/7')
    expect(within(partLink).queryByRole('button', { name: 'add' })).not.toBeInTheDocument()
    expect(within(partLink).getByText('Part of The Way of Kings, already in your library')).toBeInTheDocument()
  })

  it('keeps a Hardcover missing row without a library match non-clickable', async () => {
    const hardcoverLink = {
      id: 1,
      seriesId: 42,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 2,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
    const series: Series = {
      id: 42,
      foreignSeriesId: 'series-42',
      title: 'The Stormlight Archive',
      description: '',
      monitored: true,
      books: [],
      hardcoverLink,
    }
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
      seriesId: 42,
      link: hardcoverLink,
      present: [],
      missing: [
        {
          foreignBookId: 'hc:rhythm-of-war',
          providerId: '103',
          title: 'Rhythm of War',
          position: '4',
          authorName: 'Brandon Sanderson',
        },
      ],
      localOnly: [],
      uncertain: [],
      covered: [],
      presentCount: 0,
      missingCount: 1,
    })

    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'The Stormlight Archive' }))

    expect(await screen.findByText('Rhythm of War')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /Rhythm of War/ })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'add' })).toBeInTheDocument()
  })
})

// #1708: near-identical light novel candidates cannot be told apart without
// opening them, so the candidate list and the linked-series display both need a
// way through to hardcover.app. The public page routes on the slug, so a row
// without one renders no link at all rather than one that 404s.
describe('SeriesPage Hardcover links out (#1708)', () => {
  const linkedSeries = (hardcoverSlug?: string): Series => ({
    id: 50,
    foreignSeriesId: 'series-50',
    title: 'The Stormlight Archive',
    description: '',
    monitored: true,
    books: [],
    hardcoverLink: {
      id: 1,
      seriesId: 50,
      hardcoverSeriesId: 'hc-series:42',
      hardcoverProviderId: '42',
      ...(hardcoverSlug ? { hardcoverSlug } : {}),
      hardcoverTitle: 'The Stormlight Archive',
      hardcoverAuthorName: 'Brandon Sanderson',
      hardcoverBookCount: 10,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    },
  })

  const emptyDiff = {
    seriesId: 50,
    present: [],
    missing: [],
    localOnly: [],
    uncertain: [],
    covered: [],
    presentCount: 0,
    missingCount: 0,
  }

  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.status).mockResolvedValue({ version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: true, hardcoverTokenConfigured: true })
    vi.mocked(api.listBooks).mockResolvedValue({ items: [], total: 0, limit: 100, offset: 0 })
    vi.mocked(api.listAuthors).mockResolvedValue({ items: [], total: 0, limit: 100, offset: 0 })
    vi.mocked(api.listAllBooks).mockResolvedValue([])
    vi.mocked(api.listAllAuthors).mockResolvedValue([])
    vi.mocked(api.getSeriesHardcoverLink).mockRejectedValue(new Error('not linked'))
    vi.mocked(api.searchHardcoverSeries).mockResolvedValue([])
  })

  it('links the expanded linked-series row to its Hardcover page', async () => {
    const series = linkedSeries('the-stormlight-archive')
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({ ...emptyDiff, link: series.hardcoverLink! })
    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'The Stormlight Archive' }))

    const link = await screen.findByRole('link', { name: /View on Hardcover/ })
    expect(link).toHaveAttribute('href', 'https://hardcover.app/series/the-stormlight-archive')
    expect(link).toHaveAttribute('target', '_blank')
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
  })

  it('renders no link when the stored link has no slug', async () => {
    const series = linkedSeries()
    vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({ ...emptyDiff, link: series.hardcoverLink! })
    renderSeriesPage([series])

    fireEvent.click(await screen.findByRole('heading', { name: 'The Stormlight Archive' }))

    expect(await screen.findByText(/Hardcover: The Stormlight Archive/)).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /View on Hardcover/ })).not.toBeInTheDocument()
  })

  it('links each Hardcover candidate in the picker, and says so when one has no page', async () => {
    const candidates: SeriesHardcoverSearchResult[] = [
      {
        foreignId: 'hc-series:42',
        providerId: '42',
        slug: 'the-stormlight-archive',
        title: 'The Stormlight Archive',
        authorName: 'Brandon Sanderson',
        bookCount: 10,
        readersCount: 19323,
        books: ['The Way of Kings'],
      },
      {
        foreignId: 'hc-series:43',
        providerId: '43',
        title: 'The Stormlight Archive (manga)',
        authorName: 'Brandon Sanderson',
        bookCount: 3,
        readersCount: 12,
        books: [],
      },
    ]
    vi.mocked(api.searchHardcoverSeries).mockResolvedValue(candidates)
    vi.mocked(api.autoLinkSeriesHardcover).mockResolvedValue({ linked: false, candidates, reason: 'ambiguous candidates' })

    renderSeriesPage([
      {
        id: 51,
        foreignSeriesId: 'series-51',
        title: 'The Stormlight Archive',
        description: '',
        monitored: true,
        books: [],
      },
    ])

    fireEvent.click(await screen.findByRole('button', { name: 'Search' }))
    const dialog = await screen.findByRole('dialog')

    const links = await within(dialog).findAllByRole('link', { name: /View on Hardcover/ })
    expect(links).toHaveLength(1)
    expect(links[0]).toHaveAttribute('href', 'https://hardcover.app/series/the-stormlight-archive')
    expect(within(dialog).getByText('No Hardcover page for this result')).toBeInTheDocument()
  })

  it('still selects a candidate after the link was moved out of the row button', async () => {
    const candidate: SeriesHardcoverSearchResult = {
      foreignId: 'hc-series:42',
      providerId: '42',
      slug: 'the-stormlight-archive',
      title: 'The Stormlight Archive',
      authorName: 'Brandon Sanderson',
      bookCount: 10,
      readersCount: 19323,
      books: [],
    }
    vi.mocked(api.searchHardcoverSeries).mockResolvedValue([candidate])
    vi.mocked(api.autoLinkSeriesHardcover).mockResolvedValue({ linked: false, candidates: [candidate], reason: 'low confidence' })
    vi.mocked(api.linkSeriesHardcover).mockResolvedValue({
      id: 9,
      seriesId: 52,
      hardcoverSeriesId: candidate.foreignId,
      hardcoverProviderId: '42',
      hardcoverSlug: 'the-stormlight-archive',
      hardcoverTitle: candidate.title,
      hardcoverAuthorName: candidate.authorName,
      hardcoverBookCount: 10,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    })

    renderSeriesPage([
      {
        id: 52,
        foreignSeriesId: 'series-52',
        title: 'The Stormlight Archive',
        description: '',
        monitored: true,
        books: [],
      },
    ])

    fireEvent.click(await screen.findByRole('button', { name: 'Search' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(await within(dialog).findByText('The Stormlight Archive'))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Confirm Selection' }))

    // The slug travels with the selection so the backend can store it.
    await waitFor(() => expect(api.linkSeriesHardcover).toHaveBeenCalledWith(52, candidate))
  })
})

// Series page filters (#2871). Every one of them is computed from the series
// list the page already loaded: no per series Hardcover diff, and nothing that
// marks, monitors, searches or fills.
describe('SeriesPage filters', () => {
  const enhancedOff: SystemStatus = { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: false, hardcoverTokenConfigured: false }
  const enhancedOn: SystemStatus = { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: true, hardcoverTokenConfigured: true }

  function book(id: number, status: string, excluded = false): Book {
    return {
      id,
      foreignBookId: `book-${id}`,
      authorId: 1,
      title: `Book ${id}`,
      description: '',
      imageUrl: '',
      genres: [],
      monitored: true,
      status,
      filePath: '',
      mediaType: 'ebook',
      ebookFilePath: '',
      audiobookFilePath: '',
      excluded,
    } as Book
  }

  function series(id: number, title: string, books: Book[], extra: Partial<Series> = {}): Series {
    return {
      id,
      foreignSeriesId: `series-${id}`,
      title,
      description: '',
      monitored: false,
      books: books.map((b, i) => ({ seriesId: id, bookId: b.id, positionInSeries: String(i + 1), book: b })),
      ...extra,
    }
  }

  function link(seriesId: number, hardcoverBookCount: number): SeriesHardcoverLink {
    return {
      id: seriesId,
      seriesId,
      hardcoverSeriesId: `hc-series:${seriesId}`,
      hardcoverProviderId: String(seriesId),
      hardcoverTitle: `HC ${seriesId}`,
      hardcoverAuthorName: 'Someone',
      hardcoverBookCount,
      confidence: 1,
      linkedBy: 'manual',
      linkedAt: '2026-01-01T00:00:00Z',
      createdAt: '2026-01-01T00:00:00Z',
      updatedAt: '2026-01-01T00:00:00Z',
    }
  }

  let currentSearch = ''
  function LocationProbe() {
    currentSearch = useLocation().search
    return null
  }

  function renderAt(list: Series[], status: SystemStatus, entry = '/series') {
    vi.mocked(api.listSeries).mockResolvedValue(list)
    vi.mocked(api.status).mockResolvedValue(status)
    return render(
      <MemoryRouter initialEntries={[entry]}>
        <SeriesPage />
        <LocationProbe />
      </MemoryRouter>,
    )
  }

  const library = [
    series(1, 'Gappy', [book(11, 'imported'), book(12, 'wanted')], { monitored: true }),
    series(2, 'Finished', [book(21, 'imported'), book(22, 'imported')]),
    // Only outstanding book is excluded: not a gap (#2324), so complete.
    series(3, 'Excluded Tail', [book(31, 'imported'), book(32, 'wanted', true)]),
    // Nothing in it at all: neither missing nor complete.
    series(4, 'Empty Shell', []),
  ]

  const headings = () => screen.queryAllByRole('heading', { level: 3 }).map(h => h.textContent)

  beforeEach(() => {
    vi.clearAllMocks()
    currentSearch = ''
  })

  it('narrows to series with missing books and to complete series', async () => {
    renderAt(library, enhancedOff)
    expect(await screen.findByRole('heading', { name: 'Gappy' })).toBeInTheDocument()
    const group = screen.getByRole('group', { name: 'Show series' })

    fireEvent.click(within(group).getByRole('button', { name: 'Missing books' }))
    expect(headings()).toEqual(['Gappy'])
    expect(within(group).getByRole('button', { name: 'Missing books' })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('1 of 4 series')).toBeInTheDocument()

    fireEvent.click(within(group).getByRole('button', { name: 'Complete' }))
    expect(headings()).toEqual(['Finished', 'Excluded Tail'])

    fireEvent.click(within(group).getByRole('button', { name: 'All' }))
    expect(headings()).toEqual(['Gappy', 'Finished', 'Excluded Tail', 'Empty Shell'])
    expect(screen.getByText('4 series')).toBeInTheDocument()

    // Filtering is read only.
    expect(api.fillSeries).not.toHaveBeenCalled()
    expect(api.fillSeriesAll).not.toHaveBeenCalled()
    expect(api.monitorSeries).not.toHaveBeenCalled()
    expect(api.getSeriesHardcoverDiff).not.toHaveBeenCalled()
    expect(api.listSeries).toHaveBeenCalledTimes(1)
  })

  it('treats a wanted book with a library file as owned (#4217)', async () => {
    const partial = book(71, 'wanted')
    renderAt([series(7, 'One Format Owned', [], {
      books: [{ seriesId: 7, bookId: partial.id, positionInSeries: '1', book: partial, inLibrary: true }],
    })], enhancedOff)
    expect(await screen.findByRole('heading', { name: 'One Format Owned' })).toBeInTheDocument()
    expect(screen.queryByText('1 missing')).not.toBeInTheDocument()
    fireEvent.click(within(screen.getByRole('group', { name: 'Show series' })).getByRole('button', { name: 'Complete' }))
    expect(headings()).toEqual(['One Format Owned'])
  })

  it('falls back to status imported when the server sends no inLibrary flag (#4217)', async () => {
    const wanted = book(72, 'wanted')
    const imported = book(73, 'imported')
    renderAt([series(7, 'Old Server', [wanted, imported], {})], enhancedOff)
    expect(await screen.findByText('1 missing')).toBeInTheDocument()
    expect(screen.queryByText(/partly owned/)).not.toBeInTheDocument()
  })

  it('keeps Fill gaps and a partly owned label when the only gap is a partly owned book (#4217)', async () => {
    const partial = { ...book(74, 'wanted'), mediaType: 'both' } as Book
    const done = book(75, 'imported')
    const s = series(8, 'Partial Only', [partial, done], {})
    s.books![0].inLibrary = true
    s.books![1].inLibrary = true
    renderAt([s], enhancedOff)
    expect(await screen.findByRole('heading', { name: 'Partial Only' })).toBeInTheDocument()
    expect(screen.queryByText('1 missing')).not.toBeInTheDocument()
    expect(screen.getByText('1 partly owned')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('heading', { name: 'Partial Only' }))
    expect(await screen.findByRole('button', { name: 'Fill gaps' })).toBeInTheDocument()
    // One definition of owned: still listed as Complete, never as Missing.
    const group = within(screen.getByRole('group', { name: 'Show series' }))
    fireEvent.click(group.getByRole('button', { name: 'Missing books' }))
    expect(headings()).toEqual([])
    fireEvent.click(group.getByRole('button', { name: 'Complete' }))
    expect(headings()).toEqual(['Partial Only'])
  })

  it('shows partly owned and Fill gaps for the response the server sends (#4217)', async () => {
    renderAt(partlyOwnedResponse as unknown as Series[], enhancedOff)
    expect(await screen.findByRole('heading', { name: 'Fixture Partly Owned' })).toBeInTheDocument()
    expect(screen.getByText('1 partly owned')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('heading', { name: 'Fixture Partly Owned' }))
    expect(await screen.findByRole('button', { name: 'Fill gaps' })).toBeInTheDocument()
    expect(screen.getByText('Wanted')).toHaveAttribute('title')
  })

  it('shows the row hint only for a dual format book that is in the library but not imported (#4217)', async () => {
    const both = { ...book(79, 'wanted'), mediaType: 'both' } as Book
    const single = book(80, 'wanted')
    const s = series(12, 'Row Hints', [both, single], {})
    s.books![0].inLibrary = true
    s.books![1].inLibrary = true
    renderAt([s], enhancedOff)
    fireEvent.click(await screen.findByRole('heading', { name: 'Row Hints' }))
    const badges = await screen.findAllByText('Wanted')
    expect(badges).toHaveLength(2)
    const hint = 'One format is in the library, the other is still wanted. Fill gaps queues the missing one.'
    expect(badges[0]).toHaveAttribute('title', hint)
    expect(badges[1]).not.toHaveAttribute('title')
  })

  it('does not label a single format wanted book with a file as partly owned (#4217)', async () => {
    const s = series(10, 'Single Format', [book(77, 'wanted')], {})
    s.books![0].inLibrary = true
    renderAt([s], enhancedOff)
    expect(await screen.findByRole('heading', { name: 'Single Format' })).toBeInTheDocument()
    expect(screen.queryByText(/partly owned/)).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('heading', { name: 'Single Format' }))
    expect(screen.queryByRole('button', { name: 'Fill gaps' })).not.toBeInTheDocument()
  })

  it('disables Fill gaps while a fill runs so a second click cannot double grab (#4217)', async () => {
    const partial = { ...book(78, 'wanted'), mediaType: 'both' } as Book
    const s = series(11, 'Fill Once', [partial], {})
    s.books![0].inLibrary = true
    let finish: (v: { queued: number }) => void = () => {}
    vi.mocked(api.fillSeriesAll).mockReturnValue(new Promise(res => { finish = res }))
    renderAt([s], enhancedOff)
    fireEvent.click(await screen.findByRole('heading', { name: 'Fill Once' }))
    const fill = await screen.findByRole('button', { name: 'Fill gaps' })
    fireEvent.click(fill)
    await waitFor(() => expect(screen.getByRole('button', { name: 'Queuing…' })).toBeDisabled())
    fireEvent.click(screen.getByRole('button', { name: 'Queuing…' }))
    expect(api.fillSeriesAll).toHaveBeenCalledTimes(1)
    await act(async () => { finish({ queued: 1 }) })
  })

  it('does not show Fill gaps for a fully imported series (#4217)', async () => {
    const s = series(9, 'All Done', [book(76, 'imported')], {})
    s.books![0].inLibrary = true
    renderAt([s], enhancedOff)
    fireEvent.click(await screen.findByRole('heading', { name: 'All Done' }))
    expect(screen.queryByRole('button', { name: 'Fill gaps' })).not.toBeInTheDocument()
    expect(screen.queryByText(/partly owned/)).not.toBeInTheDocument()
  })

  it('counts missing exactly as the card badge does when Hardcover linking is on', async () => {
    renderAt([
      // Every local book imported, but Hardcover lists five: the badge says
      // "3 missing", so the filter must call it missing, not complete.
      series(5, 'Hardcover Gap', [book(51, 'imported'), book(52, 'imported')], { hardcoverLink: link(5, 5) }),
      series(6, 'Hardcover Done', [book(61, 'imported')], { hardcoverLink: link(6, 1) }),
    ], enhancedOn)
    expect(await screen.findByText('3 missing')).toBeInTheDocument()
    const group = screen.getByRole('group', { name: 'Show series' })

    fireEvent.click(within(group).getByRole('button', { name: 'Missing books' }))
    expect(headings()).toEqual(['Hardcover Gap'])
    fireEvent.click(within(group).getByRole('button', { name: 'Complete' }))
    expect(headings()).toEqual(['Hardcover Done'])

    // No per series diff fan out to decide either.
    expect(api.getSeriesHardcoverDiff).not.toHaveBeenCalled()
  })

  it('shows unlinked series only when Hardcover linking is on', async () => {
    renderAt([
      series(7, 'Linked', [book(71, 'imported')], { hardcoverLink: link(7, 1) }),
      series(8, 'Unlinked', [book(81, 'imported')]),
    ], enhancedOn)
    expect(await screen.findByRole('heading', { name: 'Linked' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Not linked to Hardcover' }))
    expect(headings()).toEqual(['Unlinked'])
  })

  it('does not offer the unlinked filter without Hardcover linking, even from the URL', async () => {
    renderAt(library, enhancedOff, '/series?filter=unlinked')
    expect(await screen.findByRole('heading', { name: 'Gappy' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Not linked to Hardcover' })).not.toBeInTheDocument()
    expect(headings()).toHaveLength(4)
  })

  it('narrows to shortlisted series', async () => {
    renderAt(library, enhancedOff)
    expect(await screen.findByRole('heading', { name: 'Gappy' })).toBeInTheDocument()
    fireEvent.click(within(screen.getByRole('group', { name: 'Show series' })).getByRole('button', { name: 'Shortlisted' }))
    expect(headings()).toEqual(['Gappy'])
  })

  it('reads the filter from the URL and writes it back', async () => {
    renderAt(library, enhancedOff, '/series?filter=complete')
    expect(await screen.findByRole('heading', { name: 'Finished' })).toBeInTheDocument()
    expect(headings()).toEqual(['Finished', 'Excluded Tail'])

    fireEvent.click(screen.getByRole('button', { name: 'Missing books' }))
    expect(currentSearch).toBe('?filter=missing')
    fireEvent.click(screen.getByRole('button', { name: 'All' }))
    expect(currentSearch).toBe('')
  })

  it('combines the filter with the title search', async () => {
    renderAt(library, enhancedOff, '/series?filter=complete')
    expect(await screen.findByRole('heading', { name: 'Finished' })).toBeInTheDocument()
    const search = screen.getByRole('searchbox', { name: 'Search series…' })

    fireEvent.change(search, { target: { value: 'excluded' } })
    expect(headings()).toEqual(['Excluded Tail'])

    fireEvent.change(search, { target: { value: 'gappy' } })
    expect(headings()).toEqual([])
    expect(screen.getByRole('status')).toHaveTextContent('No series match "gappy" with this filter')

    fireEvent.change(search, { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'Shortlisted' }))
    fireEvent.click(screen.getByRole('button', { name: 'Missing books' }))
    expect(headings()).toEqual(['Gappy'])
  })

  // Missing scope (#2871): released counts books dated today or earlier, a
  // book with no date counts as upcoming. Dates sit far from today so the test
  // does not depend on the clock.
  describe('missing scope', () => {
    const PAST = '2001-05-01T00:00:00Z'
    const FUTURE = '2999-05-01T00:00:00Z'
    const dated = (b: Book, releaseDate?: string): Book => ({ ...b, releaseDate })
    const scoped = [
      // Its only gap is a book that is not out yet.
      series(1, 'Future Gap', [dated(book(11, 'imported'), PAST), dated(book(12, 'wanted'), FUTURE)]),
      // A gap that has been out for years, plus an undated working title.
      series(2, 'Released Gap', [dated(book(21, 'wanted'), PAST), dated(book(22, 'wanted'))]),
      // Only gap has no release date: a working title volume.
      series(3, 'Working Title', [dated(book(31, 'imported'), PAST), dated(book(32, 'wanted'))]),
      series(4, 'Finished', [dated(book(41, 'imported'), PAST)]),
    ]
    const scopeGroup = () => screen.getByRole('group', { name: 'Which missing books' })

    it('counts a series whose only gap is a future book as missing under all and not under released', async () => {
      renderAt(scoped, enhancedOff, '/series?filter=missing')
      expect(await screen.findByRole('heading', { name: 'Future Gap' })).toBeInTheDocument()
      expect(within(scopeGroup()).getByRole('button', { name: 'All missing' })).toHaveAttribute('aria-pressed', 'true')
      expect(headings()).toEqual(['Future Gap', 'Released Gap', 'Working Title'])

      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'Released' }))
      expect(currentSearch).toBe('?filter=missing&missing=released')
      expect(headings()).toEqual(['Released Gap'])
      // The badge follows the scope: the undated book is not counted.
      expect(screen.getByText('1 released missing')).toBeInTheDocument()

      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'Upcoming' }))
      expect(currentSearch).toBe('?filter=missing&missing=upcoming')
      expect(headings()).toEqual(['Future Gap', 'Released Gap', 'Working Title'])
      expect(screen.getAllByText('1 upcoming')).toHaveLength(3)

      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'All missing' }))
      expect(currentSearch).toBe('?filter=missing')
      expect(screen.getByText('2 missing')).toBeInTheDocument()

      expect(api.fillSeries).not.toHaveBeenCalled()
      expect(api.getSeriesHardcoverDiff).not.toHaveBeenCalled()
    })

    it('shows the scope only under Missing books and drops it when the filter changes', async () => {
      renderAt(scoped, enhancedOff, '/series?filter=missing&missing=released')
      expect(await screen.findByRole('heading', { name: 'Released Gap' })).toBeInTheDocument()
      expect(headings()).toEqual(['Released Gap'])

      fireEvent.click(screen.getByRole('button', { name: 'Complete' }))
      expect(currentSearch).toBe('?filter=complete')
      expect(screen.queryByRole('group', { name: 'Which missing books' })).not.toBeInTheDocument()
      // Complete is unscoped: a future gap is still a gap.
      expect(headings()).toEqual(['Finished'])
    })

    it('ignores a stray scope under another filter and an unknown scope value', async () => {
      const { unmount } = renderAt(scoped, enhancedOff, '/series?missing=released')
      expect(await screen.findByRole('heading', { name: 'Future Gap' })).toBeInTheDocument()
      expect(headings()).toHaveLength(4)
      expect(screen.queryByText('1 released missing')).not.toBeInTheDocument()
      await waitFor(() => expect(currentSearch).toBe(''))
      // Picking Missing books afterwards starts at All missing, not at the
      // scope that was sitting in the URL.
      fireEvent.click(screen.getByRole('button', { name: 'Missing books' }))
      expect(currentSearch).toBe('?filter=missing')
      expect(within(scopeGroup()).getByRole('button', { name: 'All missing' })).toHaveAttribute('aria-pressed', 'true')
      unmount()

      renderAt(scoped, enhancedOff, '/series?filter=missing&missing=bogus')
      expect(await screen.findByRole('heading', { name: 'Future Gap' })).toBeInTheDocument()
      expect(within(scopeGroup()).getByRole('button', { name: 'All missing' })).toHaveAttribute('aria-pressed', 'true')
      expect(headings()).toEqual(['Future Gap', 'Released Gap', 'Working Title'])
      await waitFor(() => expect(currentSearch).toBe('?filter=missing'))
    })

    it('counts a book dated today as released', async () => {
      vi.useFakeTimers({ toFake: ['Date'] })
      onTestFinished(() => { vi.useRealTimers() })
      vi.setSystemTime(new Date('2026-06-15T12:00:00Z'))
      renderAt([
        series(6, 'Out Today', [dated(book(61, 'imported'), PAST), dated(book(62, 'wanted'), '2026-06-15T00:00:00Z')]),
        series(7, 'Out Tomorrow', [dated(book(71, 'imported'), PAST), dated(book(72, 'wanted'), '2026-06-16T00:00:00Z')]),
      ], enhancedOff, '/series?filter=missing&missing=released')
      expect(await screen.findByRole('heading', { name: 'Out Today' })).toBeInTheDocument()
      expect(headings()).toEqual(['Out Today'])
      expect(screen.getByText('1 released missing')).toBeInTheDocument()
    })

    it('collapses the open card when the scope changes', async () => {
      renderAt([
        series(8, 'Old Gap', [dated(book(81, 'imported'), PAST), dated(book(82, 'wanted'), PAST)]),
        ...scoped,
      ], enhancedOff, '/series?filter=missing&missing=released')
      expect(await screen.findByRole('heading', { name: 'Old Gap' })).toBeInTheDocument()
      fireEvent.click(screen.getByRole('heading', { name: 'Old Gap' }))
      // While open the card stays listed, so a collapse is what lets Upcoming
      // drop it.
      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'Upcoming' }))
      expect(headings()).not.toContain('Old Gap')
      expect(headings()).toEqual(['Future Gap', 'Released Gap', 'Working Title'])
    })

    it('clears the scope with the filter when a Hardcover add reveals a hidden series', async () => {
      const hcLink = link(9, 1)
      const existing = series(9, 'Already Here', [dated(book(91, 'imported'), PAST)], { hardcoverLink: hcLink })
      vi.mocked(api.searchHardcoverSeries).mockResolvedValue([{
        foreignId: 'hc-series:9', providerId: '9', title: 'Already Here', authorName: 'Some Author', bookCount: 1, readersCount: 1, books: [],
      }])
      vi.mocked(api.createSeries).mockRejectedValue(new ApiError(409, { error: 'already', seriesId: 9 }, 'Conflict'))
      vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
        seriesId: 9, link: hcLink, present: [], missing: [], localOnly: [], uncertain: [], covered: [], presentCount: 1, missingCount: 0,
      })
      renderAt([...scoped, existing], enhancedOn, '/series?filter=missing&missing=released')
      expect(await screen.findByRole('heading', { name: 'Released Gap' })).toBeInTheDocument()
      expect(headings()).not.toContain('Already Here')

      fireEvent.click(screen.getByRole('button', { name: 'Add Series' }))
      const dialog = await screen.findByRole('dialog', { name: 'Add Series' })
      fireEvent.change(within(dialog).getByRole('searchbox', { name: 'Search Hardcover for a series' }), { target: { value: 'already' } })
      fireEvent.click(within(dialog).getByRole('button', { name: 'Search' }))
      await within(dialog).findByText('Some Author')
      fireEvent.click(within(dialog).getByRole('button', { name: 'Add Already Here' }))

      await waitFor(() => expect(currentSearch).toBe(''))
      expect(await screen.findByRole('heading', { name: 'Already Here' })).toBeInTheDocument()
    })

    it('leaves the undated Hardcover estimate out of the scoped counts until the diff brings dates', async () => {
      vi.mocked(api.getSeriesHardcoverDiff).mockResolvedValue({
        seriesId: 5,
        link: link(5, 4),
        present: [],
        missing: [
          { foreignBookId: 'hc:5a', providerId: '5a', title: 'Out Already', position: '2', releaseDate: PAST },
          { foreignBookId: 'hc:5b', providerId: '5b', title: 'Not Yet', position: '3', releaseDate: FUTURE },
          { foreignBookId: 'hc:5c', providerId: '5c', title: 'Untitled', position: '4' },
        ],
        localOnly: [], uncertain: [], covered: [], presentCount: 1, missingCount: 3,
      })
      renderAt([
        series(5, 'Hardcover Gap', [dated(book(51, 'imported'), PAST)], { hardcoverLink: link(5, 4) }),
      ], enhancedOn, '/series?filter=missing')
      expect(await screen.findByText('3 missing')).toBeInTheDocument()

      // Unopened, the estimate is a bare count with no dates: not guessed into
      // the released scope.
      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'Released' }))
      expect(headings()).toEqual([])

      // Opened (from the all scope), the diff's dates decide.
      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'All missing' }))
      fireEvent.click(screen.getByRole('heading', { name: 'Hardcover Gap' }))
      await waitFor(() => expect(api.getSeriesHardcoverDiff).toHaveBeenCalledWith(5))
      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'Released' }))
      expect(await screen.findByText('1 released missing')).toBeInTheDocument()
      fireEvent.click(within(scopeGroup()).getByRole('button', { name: 'Upcoming' }))
      expect(await screen.findByText('2 upcoming')).toBeInTheDocument()
    })
  })

  // Book count filter (#3317): computed from series.books.length alone.
  describe('size filter', () => {
    const sized = [
      series(1, 'Solo', [book(11, 'imported')]),
      series(2, 'Pair', [book(21, 'imported'), book(22, 'wanted')], { monitored: true }),
      series(3, 'Trio', [book(31, 'imported'), book(32, 'imported'), book(33, 'imported')]),
      series(4, 'Empty Shell', []),
    ]
    const sizeGroup = () => screen.getByRole('group', { name: 'Series size' })

    it('narrows to one book series and to series with two or more', async () => {
      renderAt(sized, enhancedOff)
      expect(await screen.findByRole('heading', { name: 'Solo' })).toBeInTheDocument()
      expect(within(sizeGroup()).getByRole('button', { name: 'Any size' })).toHaveAttribute('aria-pressed', 'true')

      fireEvent.click(within(sizeGroup()).getByRole('button', { name: '1 book' }))
      expect(headings()).toEqual(['Solo'])
      expect(within(sizeGroup()).getByRole('button', { name: '1 book' })).toHaveAttribute('aria-pressed', 'true')
      expect(currentSearch).toBe('?size=single')
      expect(screen.getByText('1 of 4 series')).toBeInTheDocument()

      fireEvent.click(within(sizeGroup()).getByRole('button', { name: '2+ books' }))
      expect(headings()).toEqual(['Pair', 'Trio'])
      expect(currentSearch).toBe('?size=multi')
      expect(screen.getByText('2 of 4 series')).toBeInTheDocument()

      fireEvent.click(within(sizeGroup()).getByRole('button', { name: 'Any size' }))
      expect(headings()).toHaveLength(4)
      expect(currentSearch).toBe('')
      expect(screen.getByText('4 series')).toBeInTheDocument()

      // Read only.
      expect(api.fillSeries).not.toHaveBeenCalled()
      expect(api.fillSeriesAll).not.toHaveBeenCalled()
      expect(api.monitorSeries).not.toHaveBeenCalled()
      expect(api.getSeriesHardcoverDiff).not.toHaveBeenCalled()
      expect(api.listSeries).toHaveBeenCalledTimes(1)
    })

    it('reads the size from the URL and ignores an unknown value', async () => {
      const { unmount } = renderAt(sized, enhancedOff, '/series?size=multi')
      expect(await screen.findByRole('heading', { name: 'Pair' })).toBeInTheDocument()
      expect(headings()).toEqual(['Pair', 'Trio'])
      unmount()

      renderAt(sized, enhancedOff, '/series?size=bogus')
      expect(await screen.findByRole('heading', { name: 'Solo' })).toBeInTheDocument()
      expect(headings()).toHaveLength(4)
      expect(within(sizeGroup()).getByRole('button', { name: 'Any size' })).toHaveAttribute('aria-pressed', 'true')
      expect(screen.getByText('4 series')).toBeInTheDocument()
    })

    it('combines with the status filter, keeping both params, and with the title search', async () => {
      renderAt(sized, enhancedOff, '/series?filter=missing')
      expect(await screen.findByRole('heading', { name: 'Pair' })).toBeInTheDocument()
      fireEvent.click(within(sizeGroup()).getByRole('button', { name: '1 book' }))
      expect(headings()).toEqual([])
      expect(screen.getByRole('status')).toHaveTextContent('No series match this filter')
      expect(currentSearch).toBe('?filter=missing&size=single')

      fireEvent.click(within(sizeGroup()).getByRole('button', { name: '2+ books' }))
      expect(headings()).toEqual(['Pair'])
      fireEvent.click(screen.getByRole('button', { name: 'All' }))
      expect(currentSearch).toBe('?size=multi')
      expect(headings()).toEqual(['Pair', 'Trio'])

      fireEvent.change(screen.getByRole('searchbox', { name: 'Search series…' }), { target: { value: 'tri' } })
      expect(headings()).toEqual(['Trio'])
      fireEvent.change(screen.getByRole('searchbox', { name: 'Search series…' }), { target: { value: 'solo' } })
      expect(headings()).toEqual([])
      expect(screen.getByRole('status')).toHaveTextContent('No series match "solo" with this filter')
    })

    it('treats a series that arrives without a books key as empty, in neither group', async () => {
      // The API omits `books` for an empty series (json omitempty).
      const noKey = { ...series(5, 'No Key', []), books: undefined } as unknown as Series
      const { unmount } = renderAt([...sized, noKey], enhancedOff, '/series?size=single')
      expect(await screen.findByRole('heading', { name: 'Solo' })).toBeInTheDocument()
      expect(headings()).toEqual(['Solo'])
      unmount()

      renderAt([...sized, noKey], enhancedOff, '/series?size=multi')
      expect(await screen.findByRole('heading', { name: 'Pair' })).toBeInTheDocument()
      expect(headings()).toEqual(['Pair', 'Trio'])
    })

    it('starts the list clean when the size changes, like the status filter', async () => {
      renderAt(sized, enhancedOff)
      expect(await screen.findByRole('heading', { name: 'Solo' })).toBeInTheDocument()
      fireEvent.click(screen.getByRole('heading', { name: 'Solo' }))
      // The open card is not kept past a change of size: the list starts clean.
      fireEvent.click(within(sizeGroup()).getByRole('button', { name: '2+ books' }))
      expect(headings()).toEqual(['Pair', 'Trio'])
    })
  })
})

// The heading, count, buttons and card labels were hardcoded English, so a
// translated locale still showed them in English (found translating #2994).
// Same defect class as #4659, found in its review: the shortlist switch was
// named for the action ("Add to shortlist" / "Remove from shortlist") while
// it showed "Shortlisted" / "Not shortlisted", and no card said which series
// it was. The name is now fixed, carries the series title, starts with the
// visible text, and aria-checked carries on or off.
describe('SeriesPage shortlist switch name', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.listAllBooks).mockResolvedValue([])
    vi.mocked(api.listAllAuthors).mockResolvedValue([])
    vi.mocked(api.getSeriesHardcoverLink).mockRejectedValue(new Error('not linked'))
  })

  it('names each switch after its series whatever the state', async () => {
    renderSeriesPage([
      { id: 1, foreignSeriesId: 'series-1', title: 'Mistborn', description: '', monitored: true, books: [] },
      { id: 2, foreignSeriesId: 'series-2', title: 'Dune', description: '', monitored: false, books: [] },
    ])
    await screen.findByRole('heading', { name: 'Mistborn' })
    const on = screen.getByRole('switch', { name: 'Shortlisted, Mistborn' })
    const off = screen.getByRole('switch', { name: 'Shortlisted, Dune' })
    expect(on).toHaveAttribute('aria-checked', 'true')
    expect(off).toHaveAttribute('aria-checked', 'false')
    expect(on).toHaveTextContent(/^Shortlisted$/)
    expect(off).toHaveTextContent(/^Shortlisted$/)
  })
})

describe('SeriesPage translations', () => {
  afterEach(async () => {
    await act(async () => { await i18n.changeLanguage('en') })
  })

  it('renders its labels from the active locale', async () => {
    i18n.addResourceBundle('de', 'translation', {
      series: {
        title: 'Serien',
        count_one: '{{count}} Serie',
        count_other: '{{count}} Serien',
        addSeries: 'Serie hinzufügen',
        rename: 'Umbenennen',
        bookCount_one: '{{count}} Buch',
        bookCount_other: '{{count}} Bücher',
        shortlist: { on: 'Vorgemerkt' },
      },
    }, true, true)
    await act(async () => { await i18n.changeLanguage('de') })
    renderSeriesPage([
      { id: 1, foreignSeriesId: 'series-1', title: 'Dune', description: '', monitored: false, books: [] },
      { id: 2, foreignSeriesId: 'series-2', title: 'Foundation', description: '', monitored: false, books: [] },
    ], { version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: false, hardcoverTokenConfigured: false })

    // The page heading renders before the list loads; wait for the cards.
    expect(await screen.findByRole('heading', { name: 'Dune' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { level: 2, name: 'Serien' })).toBeInTheDocument()
    expect(screen.getByText('2 Serien')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Serie hinzufügen' })).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Umbenennen' })).toHaveLength(2)
    expect(screen.getAllByText('0 Bücher')).toHaveLength(2)
    expect(screen.getAllByText('Vorgemerkt')).toHaveLength(2)
    expect(document.title).toBe('Serien · Bindery')
    expect(screen.queryByRole('heading', { level: 2, name: 'Series' })).not.toBeInTheDocument()
  })
})

describe('SeriesPage with modal history', () => {
  // #3052: opening a modal pushes a history entry with new state. The page
  // used to refetch and re-expand the series it was opened on whenever the
  // state object changed, so Add Book on series B collapsed B and expanded A.
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.listAllBooks).mockResolvedValue([])
    vi.mocked(api.listAllAuthors).mockResolvedValue([])
    vi.mocked(api.getSeriesHardcoverLink).mockRejectedValue(new Error('not linked'))
  })

  it('keeps the expanded series and does not refetch when a modal opens and closes', async () => {
    const make = (id: number, title: string): Series => ({
      id, foreignSeriesId: `manual:series:${id}`, title, description: '', monitored: false, books: [],
    } as Series)
    vi.mocked(api.listSeries).mockResolvedValue([make(30, 'Series A'), make(31, 'Series B')])
    vi.mocked(api.status).mockResolvedValue({ version: 'dev', commit: 'unknown', buildDate: '', enhancedHardcoverApi: true, hardcoverTokenConfigured: true })
    render(
      <MemoryRouter initialEntries={[{ pathname: '/series', state: { seriesId: 30 } }]}>
        <ModalHistoryProvider>
          <Routes><Route path="/series" element={<SeriesPage />} /></Routes>
        </ModalHistoryProvider>
      </MemoryRouter>,
    )
    // Arrived with seriesId 30, so A is expanded.
    expect(await screen.findByRole('button', { name: 'Add Book' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('heading', { name: 'Series B' }))
    fireEvent.click(screen.getByRole('button', { name: 'Add Book' }))
    expect(await screen.findByRole('dialog', { name: 'Add Book to Series Series B' })).toBeInTheDocument()
    await act(async () => { await Promise.resolve() })
    fireEvent.keyDown(document.body, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await act(async () => { await Promise.resolve() })
    // B is still the expanded one and the list was fetched once.
    fireEvent.click(screen.getByRole('button', { name: 'Add Book' }))
    expect(await screen.findByRole('dialog', { name: 'Add Book to Series Series B' })).toBeInTheDocument()
    expect(api.listSeries).toHaveBeenCalledTimes(1)
  })
})
