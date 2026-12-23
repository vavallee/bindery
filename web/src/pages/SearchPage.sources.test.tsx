import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import SearchPage from './SearchPage'
import { api } from '../api/client'
import type { SearchResult } from '../api/client'
import en from '../i18n/locales/en.json'

// The two phase search (#4604): indexer results first, Soulseek results added
// below them when slskd answers.

vi.mock('react-i18next', () => {
  const t = (key: string, arg?: unknown) => {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    let node: any = en
    for (const part of key.split('.')) node = node && typeof node === 'object' ? node[part] : undefined
    return typeof node === 'string' ? node : typeof arg === 'string' ? arg : key
  }
  const translation = { t }
  return { useTranslation: () => translation }
})

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return { ...actual, api: { ...actual.api, searchIndexersPhase: vi.fn(), grab: vi.fn(), listIndexers: vi.fn() } }
})

const result = (guid: string, title: string, extra: Partial<SearchResult> = {}): SearchResult => ({
  guid, title, indexerId: 7, indexerName: 'Indexer', size: 1000, nzbUrl: 'https://x/' + guid, grabs: 0, pubDate: '', protocol: 'usenet', ...extra,
})

type Phase = { results: SearchResult[]; sourcesPending?: boolean }

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

function submit(q: string) {
  fireEvent.change(screen.getByPlaceholderText(en.search.placeholder), { target: { value: q } })
  fireEvent.submit(screen.getByPlaceholderText(en.search.placeholder).closest('form')!)
}

function rows() {
  return screen.getAllByRole('button', { name: en.search.grab }).map(b => b.closest('div.flex')!.textContent ?? '')
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.listIndexers).mockResolvedValue([])
})

function renderPage() {
  return render(<MemoryRouter><SearchPage /></MemoryRouter>)
}

describe('SearchPage Soulseek phase', () => {
  it('shows indexer results at once and a status line while Soulseek is still searching', async () => {
    const second = deferred<Phase>()
    vi.mocked(api.searchIndexersPhase).mockImplementation(async (_q, sources) =>
      sources === 'defer' ? { results: [result('u1', 'Usenet Dune')], sourcesPending: true } : second.promise)
    renderPage()
    submit('dune')

    expect(await screen.findByText('Usenet Dune')).toBeInTheDocument()
    const status = screen.getByTestId('sources-status')
    expect(status).toHaveAttribute('aria-live', 'polite')
    expect(within(status).getByText(en.searchSources.pending)).toBeInTheDocument()
    // The submit button is free again: only the Soulseek part is outstanding.
    expect(screen.getByRole('button', { name: en.search.submit })).toBeEnabled()
    expect(screen.queryByText(en.search.noResults)).not.toBeInTheDocument()
  })

  it('appends the Soulseek results after the rows already shown and clears the status', async () => {
    const second = deferred<Phase>()
    vi.mocked(api.searchIndexersPhase).mockImplementation(async (_q, sources) =>
      sources === 'defer' ? { results: [result('u1', 'Usenet A'), result('u2', 'Usenet B')], sourcesPending: true } : second.promise)
    renderPage()
    submit('dune')
    await screen.findByText('Usenet A')

    await act(async () => {
      second.resolve({ results: [result('slskd:1', 'Peer Dune', { protocol: 'soulseek', indexerId: null })] })
    })

    await screen.findByText('Peer Dune')
    const order = rows()
    expect(order[0]).toContain('Usenet A')
    expect(order[1]).toContain('Usenet B')
    expect(order[2]).toContain('Peer Dune')
    expect(within(screen.getByTestId('sources-status')).queryByText(en.searchSources.pending)).not.toBeInTheDocument()
  })

  it('shows an inline note when the Soulseek phase fails and keeps the indexer results', async () => {
    vi.mocked(api.searchIndexersPhase).mockImplementation(async (_q, sources) => {
      if (sources === 'defer') return { results: [result('u1', 'Usenet Dune')], sourcesPending: true }
      throw new Error('slskd down')
    })
    renderPage()
    submit('dune')

    expect(await within(await screen.findByTestId('sources-status')).findByText(en.searchSources.failed)).toBeInTheDocument()
    expect(screen.getByText('Usenet Dune')).toBeInTheDocument()
  })

  it('does not say there are no results while Soulseek is still searching', async () => {
    vi.mocked(api.searchIndexersPhase).mockImplementation(async (_q, sources) =>
      sources === 'defer' ? { results: [], sourcesPending: true } : new Promise<Phase>(() => {}))
    renderPage()
    submit('dune')
    await screen.findByText(en.searchSources.pending)
    expect(screen.queryByText(en.search.noResults)).not.toBeInTheDocument()
  })

  it('does not list a release twice when both phases return it', async () => {
    vi.mocked(api.searchIndexersPhase).mockImplementation(async (_q, sources) =>
      sources === 'defer'
        ? { results: [result('u1', 'Usenet Dune')], sourcesPending: true }
        : { results: [result('u1', 'Usenet Dune'), result('slskd:1', 'Peer Dune')] })
    renderPage()
    submit('dune')
    await screen.findByText('Peer Dune')
    expect(screen.getAllByText('Usenet Dune')).toHaveLength(1)
  })

  it('does not ask for a second phase when nothing is pending', async () => {
    vi.mocked(api.searchIndexersPhase).mockResolvedValue({ results: [result('u1', 'Usenet Dune')], sourcesPending: false })
    renderPage()
    submit('dune')
    await screen.findByText('Usenet Dune')
    expect(api.searchIndexersPhase).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId('sources-status')).toBeEmptyDOMElement()
  })

  it('aborts the old search when a new one starts and drops its late answer', async () => {
    const oldSecond = deferred<Phase>()
    const signals: AbortSignal[] = []
    vi.mocked(api.searchIndexersPhase).mockImplementation(async (q, sources, signal) => {
      if (signal) signals.push(signal)
      if (q === 'old') return sources === 'defer' ? { results: [result('o1', 'Old indexer')], sourcesPending: true } : oldSecond.promise
      return { results: [result('n1', 'New indexer')], sourcesPending: false }
    })
    renderPage()
    submit('old')
    await screen.findByText('Old indexer')
    await waitFor(() => expect(api.searchIndexersPhase).toHaveBeenCalledTimes(2))

    submit('new')
    await screen.findByText('New indexer')
    expect(signals[1].aborted).toBe(true)

    await act(async () => { oldSecond.resolve({ results: [result('slskd:old', 'Old peer')] }) })
    expect(screen.queryByText('Old peer')).not.toBeInTheDocument()
    expect(screen.queryByText('Old indexer')).not.toBeInTheDocument()
    expect(within(screen.getByTestId('sources-status')).queryByText(en.searchSources.pending)).not.toBeInTheDocument()
  })

  it('aborts the pending search when the page is left', async () => {
    const signals: AbortSignal[] = []
    vi.mocked(api.searchIndexersPhase).mockImplementation(async (_q, sources, signal) => {
      if (signal) signals.push(signal)
      return sources === 'defer' ? { results: [result('u1', 'Usenet Dune')], sourcesPending: true } : new Promise<Phase>(() => {})
    })
    const view = renderPage()
    submit('dune')
    await screen.findByText('Usenet Dune')
    await waitFor(() => expect(signals).toHaveLength(2))
    view.unmount()
    expect(signals.every(s => s.aborted)).toBe(true)
  })
})
