import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import SearchPage from './SearchPage'
import { api } from '../api/client'
import type { Indexer, SearchResult } from '../api/client'
import en from '../i18n/locales/en.json'

// The page used to say nothing about whether any indexer was enabled until a
// search came back empty (#4542).

const auth = vi.hoisted(() => ({ isAdmin: true }))
vi.mock('../auth/AuthContext', () => ({
  useIsAdmin: () => auth.isAdmin,
  useAuth: () => ({ isAdmin: auth.isAdmin }),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, arg?: unknown) => {
      const count = arg && typeof arg === 'object' ? (arg as { count?: number }).count : undefined
      const pick = (k: string): string | undefined => {
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        let node: any = en
        for (const part of k.split('.')) {
          if (node && typeof node === 'object' && part in node) node = node[part]
          else return undefined
        }
        return typeof node === 'string' ? node : undefined
      }
      const suffixed = count === undefined ? undefined : pick(`${key}_${count === 1 ? 'one' : 'other'}`)
      return (suffixed ?? pick(key) ?? key).replace('{{count}}', String(count))
    },
  }),
}))

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return { ...actual, api: { ...actual.api, searchIndexers: vi.fn(), searchIndexersPhase: (q: string) => Promise.resolve((api.searchIndexers as unknown as (q: string) => Promise<SearchResult[] | undefined>)(q)).then(results => ({ results: results ?? [] })), grab: vi.fn(), listIndexers: vi.fn() } }
})

const indexer = (id: number, enabled: boolean): Indexer => ({ id, name: `idx ${id}`, enabled } as Indexer)

function renderPage() {
  return render(<MemoryRouter><SearchPage /></MemoryRouter>)
}

beforeEach(() => {
  vi.clearAllMocks()
  auth.isAdmin = true
})

describe('SearchPage enabled indexers line', () => {
  it('counts only the enabled indexers', async () => {
    vi.mocked(api.listIndexers).mockResolvedValue([indexer(1, true), indexer(2, true), indexer(3, false)])
    renderPage()
    expect(await screen.findByText('2 indexers enabled')).toBeInTheDocument()
  })

  it('uses the singular for one', async () => {
    vi.mocked(api.listIndexers).mockResolvedValue([indexer(1, true), indexer(2, false)])
    renderPage()
    expect(await screen.findByText('1 indexer enabled')).toBeInTheDocument()
  })

  it('warns with a link to Settings, Indexers when none is enabled', async () => {
    vi.mocked(api.listIndexers).mockResolvedValue([indexer(1, false)])
    renderPage()
    const alert = await screen.findByRole('status')
    expect(alert).toHaveTextContent('No indexer is enabled')
    expect(screen.getByRole('link', { name: en.search.noIndexers.action })).toHaveAttribute('href', '/settings?tab=indexers')
  })

  it('warns when there are no indexers at all', async () => {
    vi.mocked(api.listIndexers).mockResolvedValue([])
    renderPage()
    expect(await screen.findByText(/No indexer is enabled/)).toBeInTheDocument()
  })

  it('says nothing new to a non admin and never asks', async () => {
    auth.isAdmin = false
    renderPage()
    await screen.findByRole('heading', { name: en.search.heading })
    expect(api.listIndexers).not.toHaveBeenCalled()
    expect(screen.queryByText(/indexers? enabled/)).toBeNull()
    expect(screen.queryByText(/No indexer is enabled/)).toBeNull()
  })

  it('says nothing when the list cannot be read', async () => {
    vi.mocked(api.listIndexers).mockRejectedValue(new Error('boom'))
    renderPage()
    await waitFor(() => expect(api.listIndexers).toHaveBeenCalled())
    expect(screen.queryByText(/indexers? enabled/)).toBeNull()
    expect(screen.queryByText(/No indexer is enabled/)).toBeNull()
  })
})
