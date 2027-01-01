import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router'
import i18n from '../i18n'
import DashboardPage from './DashboardPage'
import { apiUrl, server } from '../test/msw'
import type { CollectionStats } from '../api/client'

// Real i18n, so a key missing from en.json shows up as a raw key here.

const role = vi.hoisted(() => ({ admin: true }))
vi.mock('../auth/AuthContext', () => ({ useIsAdmin: () => role.admin }))

function months(): CollectionStats['growth'] {
  const out: CollectionStats['growth'] = []
  for (let i = 0; i < 24; i++) {
    const d = new Date(Date.UTC(2024, 11 + i, 1))
    out.push({ month: `${d.getUTCFullYear()}-${String(d.getUTCMonth() + 1).padStart(2, '0')}`, count: 0 })
  }
  out[23].count = 7
  out[20].count = 3
  return out
}

const populated: CollectionStats = {
  totals: { authors: 12, monitoredAuthors: 9, booksInLibrary: 340, wanted: 41, seriesTracked: 30 },
  formats: { ebook: 200, audiobook: 100, both: 40 },
  growth: months(),
  series: {
    complete: 18,
    nearlyComplete: [
      { id: 5, title: 'The Expanse', owned: 8, total: 9, missing: 1, coverUrl: '' },
      { id: 6, title: 'Discworld', owned: 38, total: 41, missing: 3, coverUrl: '' },
    ],
  },
  authors: [{ id: 3, name: 'Terry Pratchett', owned: 38, total: 41, imageUrl: '' }],
  recent: [{ id: 77, title: 'Leviathan Wakes', authorId: 4, authorName: 'James S. A. Corey', imageUrl: '', mediaType: 'ebook' }],
}

const empty: CollectionStats = {
  totals: { authors: 0, monitoredAuthors: 0, booksInLibrary: 0, wanted: 0, seriesTracked: 0 },
  formats: { ebook: 0, audiobook: 0, both: 0 },
  growth: months().map(m => ({ ...m, count: 0 })),
  series: { complete: 0, nearlyComplete: [] },
  authors: [],
  recent: [],
}

function renderPage() {
  return render(
    <MemoryRouter initialEntries={['/dashboard']}>
      <DashboardPage />
    </MemoryRouter>,
  )
}

beforeAll(async () => {
  await act(async () => { await i18n.changeLanguage('en') })
})

let healthCalls = 0
beforeEach(() => {
  role.admin = true
  healthCalls = 0
  server.use(http.get(apiUrl('/system/health'), () => {
    healthCalls++
    return HttpResponse.json({ checks: [], passing: 4, total: 4 })
  }))
})

describe('DashboardPage', () => {
  it('shows every figure as text, each tile linking to its list', async () => {
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)))
    renderPage()

    const inLibrary = (await screen.findByText('In library')).closest('a')!
    expect(inLibrary).toHaveAttribute('href', '/books?status=imported')
    expect(within(inLibrary).getByText('340')).toBeInTheDocument()
    expect(within(screen.getByText('Wanted').closest('a')!).getByText('41')).toBeInTheDocument()
    expect(screen.getByText('Wanted').closest('a')).toHaveAttribute('href', '/wanted')
    const series = screen.getByText('Series complete').closest('a')!
    expect(series).toHaveAttribute('href', '/series?filter=complete')
    expect(within(series).getByText('18')).toBeInTheDocument()
    expect(within(series).getByText('of 30 series')).toBeInTheDocument()
    expect(screen.getByText('Authors').closest('a')).toHaveAttribute('href', '/')

    // Formats: values and shares in text, beside the bar.
    expect(screen.getByText('Ebook only').parentElement).toHaveTextContent('200')
    expect(screen.getByText('Audiobook only').parentElement).toHaveTextContent('29%')

    // Growth: a hidden table carries every month's value.
    const table = screen.getByRole('table', { name: 'Added per month' })
    expect(within(table).getAllByRole('row')).toHaveLength(25)
    expect(screen.getByText('10 books in 24 months')).toBeInTheDocument()

    // Nearly complete series: missing count as text and a labelled bar.
    expect(screen.getByText('1 missing')).toBeInTheDocument()
    expect(screen.getByText('3 missing')).toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: 'The Expanse: 8 of 9 books' })).toHaveAttribute('aria-valuenow', '8')

    expect(screen.getByText('Terry Pratchett').closest('a')).toHaveAttribute('href', '/author/3')
    expect(screen.getByText('Leviathan Wakes').closest('a')).toHaveAttribute('href', '/book/77')
  })

  it('points a new install at adding an author', async () => {
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(empty)))
    renderPage()

    expect(await screen.findByText('Your library is empty')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Add an author' })).toHaveAttribute('href', '/')
    expect(screen.queryByText('In library')).not.toBeInTheDocument()
  })

  // The three format segments are categories with fixed colours of their
  // own; the ebook one used to be the accent, which the blue preset made the
  // same blue as "both".
  it('colours the format bar and its legend with the fixed format colours, not the accent', async () => {
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)))
    renderPage()

    await screen.findByText('Ebook only')
    const segments = [...screen.getByTestId('format-bar').children].map(el => el.className)
    expect(segments).toEqual(['bg-format-ebook', 'bg-format-audiobook', 'bg-format-both'])
    for (const label of ['Ebook only', 'Audiobook only', 'Ebook and audiobook']) {
      const swatch = screen.getByText(label).previousElementSibling!
      expect(swatch.className).toMatch(/\bbg-format-(ebook|audiobook|both)\b/)
      expect(swatch.className).not.toMatch(/accent|progress|info/)
    }
  })

  // Other pages name themselves in the tab ("Authors · Bindery"); the
  // Dashboard left it at "Bindery".
  it('names itself in the document title and gives it back on leaving', async () => {
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)))
    const view = renderPage()
    await screen.findByText('In library')
    expect(document.title).toBe('Dashboard · Bindery')
    view.unmount()
    expect(document.title).toBe('Bindery')
  })

  // "View all" is a link, so it takes the accent link colour like the
  // others, not the fixed link blue that ignored the accent preset.
  it('draws View all in the accent link colour', async () => {
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)))
    renderPage()
    const viewAll = await screen.findByRole('link', { name: 'View all' })
    expect(viewAll).toHaveAttribute('href', '/books?status=imported')
    expect(viewAll.className).toContain('text-accent-text')
    expect(viewAll.className).not.toMatch(/\btext-link\b/)
  })

  // The page's strings were all keyed but missing from every locale but
  // en.json, so a French reader got the Dashboard in English.
  it('reads in French, tab title included', async () => {
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)))
    await act(async () => { await i18n.changeLanguage('fr') })
    try {
      renderPage()
      expect(await screen.findByText('En bibliothèque')).toBeInTheDocument()
      expect(screen.getByRole('heading', { name: 'Tableau de bord' })).toBeInTheDocument()
      expect(document.title).toBe('Tableau de bord · Bindery')
      for (const text of ['Formats sur le disque', 'Ajouts par mois', 'Séries presque complètes', 'Auteurs principaux', 'Ajouts récents', 'Livre numérique seul']) {
        expect(screen.getAllByText(text).length).toBeGreaterThan(0)
      }
      expect(screen.getByRole('link', { name: 'Tout voir' })).toBeInTheDocument()
    } finally {
      await act(async () => { await i18n.changeLanguage('en') })
    }
  })

  it('says when loading fails and retries', async () => {
    let calls = 0
    server.use(http.get(apiUrl('/stats/collection'), ({ request }) => {
      // The year card asks the same route with ?year= once the page is up;
      // only the page's own requests are counted.
      if (new URL(request.url).searchParams.has('year')) return HttpResponse.json(populated)
      calls++
      if (calls === 1) return HttpResponse.json({ error: 'boom' }, { status: 500 })
      return HttpResponse.json(populated)
    }))
    renderPage()

    expect(await screen.findByText('Could not load the dashboard')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await screen.findByText('In library')).toBeInTheDocument()
    expect(calls).toBe(2)
  })

  it('shows the health line above the tiles for an admin', async () => {
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)))
    renderPage()

    const passing = await screen.findByText('All 4 checks passing')
    const tile = await screen.findByText('In library')
    expect(passing.compareDocumentPosition(tile) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(healthCalls).toBe(1)
  })

  // #4814: the health list is as tall as its alerts, so content already drawn
  // under it jumped down by that much when it arrived late.
  it('draws nothing under the health strip until the health list has answered', async () => {
    let release!: () => void
    const gate = new Promise<void>(r => { release = r })
    server.use(
      http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)),
      http.get(apiUrl('/system/health'), async () => {
        await gate
        return HttpResponse.json({ checks: [], passing: 4, total: 4 })
      }),
    )
    renderPage()

    expect(await screen.findByTestId('health-loading')).toBeInTheDocument()
    // The stats have had time to land; the tiles and the skeleton stay away.
    await new Promise(r => setTimeout(r, 100))
    expect(screen.queryByText('In library')).not.toBeInTheDocument()
    expect(screen.queryByText('Loading the dashboard')).not.toBeInTheDocument()

    release()
    expect(await screen.findByText('In library')).toBeInTheDocument()
    expect(screen.queryByTestId('health-loading')).not.toBeInTheDocument()
  })

  it('does not wait for the health list forever when it fails', async () => {
    server.use(
      http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)),
      http.get(apiUrl('/system/health'), () => HttpResponse.json({ error: 'boom' }, { status: 500 })),
    )
    renderPage()

    expect(await screen.findByText('In library')).toBeInTheDocument()
    expect(screen.getByTestId('health-load-failed')).toBeInTheDocument()
  })

  it('draws the stats after a short wait when the health list never answers', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      server.use(
        http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)),
        http.get(apiUrl('/system/health'), () => {
          healthCalls++
          return new Promise<Response>(() => {})
        }),
      )
      renderPage()
      expect(await screen.findByTestId('health-loading')).toBeInTheDocument()
      expect(screen.queryByText('In library')).not.toBeInTheDocument()

      await act(async () => { await vi.advanceTimersByTimeAsync(3100) })
      expect(await screen.findByText('In library')).toBeInTheDocument()
      expect(healthCalls).toBe(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('neither renders nor requests the health list for a non admin', async () => {
    role.admin = false
    server.use(http.get(apiUrl('/stats/collection'), () => HttpResponse.json(populated)))
    renderPage()

    expect(await screen.findByText('In library')).toBeInTheDocument()
    expect(screen.queryByTestId('health-passing')).not.toBeInTheDocument()
    expect(screen.queryByText(/checks passing/)).not.toBeInTheDocument()
    expect(healthCalls).toBe(0)
  })
})
