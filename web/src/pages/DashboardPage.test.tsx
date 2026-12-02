import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { beforeAll, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router'
import i18n from '../i18n'
import DashboardPage from './DashboardPage'
import { apiUrl, server } from '../test/msw'
import type { CollectionStats } from '../api/client'

// Real i18n, so a key missing from en.json shows up as a raw key here.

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
})
