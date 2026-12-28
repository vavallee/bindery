import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import ClientAwareSearchButton from './ClientAwareSearchButton'
import { api } from '../api/client'

// #4760: with no download client enabled the search buttons stop looking like
// the main action and say why. Anything short of a positive "none" leaves them
// alone.

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return { ...actual, api: { ...actual.api, setupState: vi.fn() } }
})

let admin = true
vi.mock('../auth/AuthContext', () => ({ useIsAdmin: () => admin }))

const state = (hasClient: boolean) => ({
  hasIndexer: true, hasClient, hasAuthor: true, hasGrab: true, hasImport: true, complete: hasClient,
})

function renderButton(onClick = vi.fn()) {
  render(
    <MemoryRouter>
      <ClientAwareSearchButton onClick={onClick} className="sz" title="Search it">Search 3 wanted</ClientAwareSearchButton>
    </MemoryRouter>,
  )
  return onClick
}

const reason = 'Add a download client to download results'

describe('ClientAwareSearchButton', () => {
  beforeEach(() => { admin = true; vi.mocked(api.setupState).mockReset() })

  it('goes aria-disabled, secondary, with a visible linked reason when no client is enabled', async () => {
    vi.mocked(api.setupState).mockResolvedValue(state(false))
    const onClick = renderButton()
    const link = await screen.findByRole('link', { name: reason })
    expect(link).toHaveAttribute('href', '/settings?tab=clients')
    const btn = screen.getByRole('button', { name: 'Search 3 wanted' })
    expect(btn).toHaveAttribute('aria-disabled', 'true')
    expect(btn).toHaveAttribute('aria-describedby', link.id)
    expect(btn.className).toContain('bg-slate-200')
    fireEvent.click(btn)
    expect(onClick).not.toHaveBeenCalled()
  })

  it('is the ordinary primary button when a client is enabled', async () => {
    vi.mocked(api.setupState).mockResolvedValue(state(true))
    const onClick = renderButton()
    await waitFor(() => expect(api.setupState).toHaveBeenCalled())
    const btn = screen.getByRole('button', { name: 'Search 3 wanted' })
    expect(btn).not.toHaveAttribute('aria-disabled')
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
    expect(btn).toHaveAttribute('title', 'Search it')
    fireEvent.click(btn)
    expect(onClick).toHaveBeenCalledTimes(1)
  })

  it('stays as it is while the answer is loading', () => {
    vi.mocked(api.setupState).mockReturnValue(new Promise(() => {}))
    const onClick = renderButton()
    const btn = screen.getByRole('button', { name: 'Search 3 wanted' })
    expect(btn).not.toHaveAttribute('aria-disabled')
    fireEvent.click(btn)
    expect(onClick).toHaveBeenCalledTimes(1)
  })

  it('stays as it is when the request fails', async () => {
    vi.mocked(api.setupState).mockRejectedValue(new Error('boom'))
    renderButton()
    await waitFor(() => expect(api.setupState).toHaveBeenCalled())
    expect(screen.getByRole('button', { name: 'Search 3 wanted' })).not.toHaveAttribute('aria-disabled')
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })

  it('stays as it is for a non-admin, without even asking', async () => {
    admin = false
    vi.mocked(api.setupState).mockResolvedValue(state(false))
    renderButton()
    expect(screen.getByRole('button', { name: 'Search 3 wanted' })).not.toHaveAttribute('aria-disabled')
    expect(api.setupState).not.toHaveBeenCalled()
  })
})
