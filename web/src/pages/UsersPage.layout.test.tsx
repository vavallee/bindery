import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import UsersPage from './UsersPage'

// The table used to sit in a 672px column, wrapped identities in the middle of
// a word, and left Auto-approve empty for accounts it does not apply to.
// jsdom does no layout, so these read the classes that decide the layout.

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, opts?: unknown) => {
      const vars = (opts && typeof opts === 'object' ? opts : {}) as Record<string, unknown>
      return `${key}${vars.username ? `:${String(vars.username)}` : ''}`
    },
  }),
}))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ isAdmin: true, status: { username: 'admin' } }),
}))
vi.mock('../api/client', () => ({
  api: { listUsers: vi.fn(), setUserRole: vi.fn(), setUserAutoApprove: vi.fn(), createUser: vi.fn() },
}))

import { api } from '../api/client'

const at = '2026-01-01T00:00:00Z'

describe('UsersPage layout', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.listUsers).mockResolvedValue([
      { id: 1, username: 'admin', role: 'admin', createdAt: at, autoApproveRequests: null },
      { id: 2, username: 'reader', role: 'user', createdAt: at, autoApproveRequests: null },
      // An explicit value is honoured on any role, so it must stay visible.
      { id: 3, username: 'seerr', role: 'admin', createdAt: at, autoApproveRequests: true, autoApproveEffective: true },
      { id: 4, username: 'guest', role: 'requester', createdAt: at, autoApproveRequests: null, autoApproveEffective: false },
    ])
  })

  it('uses more than the 672px column for the table', async () => {
    const { container } = render(<UsersPage />)
    await screen.findByRole('table')
    const page = container.firstElementChild as HTMLElement
    expect(page.className).not.toContain('max-w-2xl')
    expect(page.className).toContain('max-w-4xl')
  })

  it('keeps the add user form at its own width', async () => {
    render(<UsersPage />)
    await screen.findByRole('table')
    const card = screen.getByRole('heading', { name: 'users.addHeading' }).parentElement!
    expect(card.className).toContain('max-w-2xl')
  })

  it('does not break an identity mid word in the table', async () => {
    render(<UsersPage />)
    const table = await screen.findByRole('table')
    const cell = within(table).getByText('reader').closest('td')!
    expect(cell.className).not.toContain('overflow-wrap:anywhere')
  })

  it('says why Auto-approve is empty for an account with no value of its own', async () => {
    render(<UsersPage />)
    const table = await screen.findByRole('table')
    const rows = within(table).getAllByRole('row')
    for (const name of ['admin', 'reader']) {
      const row = rows.find(r => within(r).queryByText(name))!
      const note = row.querySelector('[title="users.autoApproveRequestersOnly"]')
      expect(note).not.toBeNull()
      expect(note).toHaveTextContent('—')
      expect(within(row).queryByRole('combobox', { name: `users.autoApproveFor:${name}` })).toBeNull()
    }
  })

  it('still shows the control for an admin that has its own value', async () => {
    render(<UsersPage />)
    const table = await screen.findByRole('table')
    expect(within(table).getByRole('combobox', { name: 'users.autoApproveFor:seerr' })).toHaveValue('always')
  })

  it('shows no dash for a requester', async () => {
    render(<UsersPage />)
    const table = await screen.findByRole('table')
    const row = within(table).getAllByRole('row').find(r => within(r).queryByText('guest'))!
    expect(row.querySelector('[title="users.autoApproveRequestersOnly"]')).toBeNull()
    expect(within(row).getByRole('combobox', { name: 'users.autoApproveFor:guest' })).toBeInTheDocument()
  })
})
