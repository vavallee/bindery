import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import SetupChecklist from './SetupChecklist'
import { api } from '../api/client'
import type { SetupState } from '../api/client'

// #4669: below the sm breakpoint the collapsed row kept the title, the
// count, "Next:", the action link and Dismiss on one line, and the step name
// was the only part allowed to shrink. At 390px it shrank to nothing (seen in
// headless Chromium: clientWidth 0 of 94). jsdom has no layout, so these
// tests pin the classes that let the row wrap there.

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return { ...actual, api: { ...actual.api, setupState: vi.fn() } }
})

vi.mock('../auth/AuthContext', () => ({ useIsAdmin: () => true }))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, fallback?: string) => fallback ?? key }),
}))

const state: SetupState = {
  hasIndexer: false, hasClient: false, hasAuthor: true, hasGrab: false, hasImport: false,
  complete: false, hasLibraryFolder: true,
}

const classes = (el: Element | null) => (el?.getAttribute('class') ?? '').split(/\s+/)

async function renderRow() {
  vi.mocked(api.setupState).mockResolvedValue(state)
  render(<MemoryRouter><SetupChecklist /></MemoryRouter>)
  const step = await screen.findByText('Add an indexer')
  const next = screen.getByText('Next:').parentElement!
  const row = next.parentElement!
  return { step, next, row }
}

describe('SetupChecklist at phone width (#4669)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  it('lets the row wrap', async () => {
    const { row } = await renderRow()
    expect(classes(row)).toContain('flex-wrap')
  })

  it('puts the next step on its own full width line below sm', async () => {
    const { next } = await renderRow()
    expect(classes(next)).toContain('basis-full')
    expect(classes(next)).toContain('sm:basis-auto')
  })

  it('only truncates the next step from sm up', async () => {
    const { step, next } = await renderRow()
    for (const el of [step, next]) {
      expect(classes(el)).not.toContain('truncate')
      expect(classes(el)).toContain('sm:truncate')
    }
  })

  it('keeps the step name, its action and Dismiss in the row', async () => {
    const { row } = await renderRow()
    expect(row).toHaveTextContent('Add an indexer')
    expect(screen.getByRole('link', { name: 'Set up Indexers' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Dismiss' })).toHaveClass('touch-target')
  })
})
