import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import UsersPage from './UsersPage'
import { ApiError } from '../api/core'
import { acceptConfirm, mockMatchMedia } from '../test-utils'

// #4400: an OIDC account's username can be a bare numeric subject ID, so every
// place that names a user has to show who that is.

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, opts?: { username?: string }) => (opts?.username ? `${key}:${opts.username}` : key),
  }),
}))

vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ isAdmin: true, status: { username: 'admin' } }),
}))

vi.mock('../api/client', () => ({
  api: { listUsers: vi.fn(), deleteUser: vi.fn(), resetUserPassword: vi.fn() },
}))

import { api } from '../api/client'

const base = { createdAt: '2026-01-01T00:00:00Z', autoApproveRequests: false }
const jane = 'Jane Doe (jane@example.com, 100200300)'
const sam = 'sam@example.com (400500600)'

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.listUsers).mockResolvedValue([
    { ...base, id: 1, username: 'admin', role: 'admin' },
    { ...base, id: 2, username: '100200300', role: 'requester', displayName: 'Jane Doe', email: 'jane@example.com' },
    { ...base, id: 3, username: '400500600', role: 'user', email: 'sam@example.com' },
  ])
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe.each([
  ['table', false, 'tr'],
  ['cards', true, 'li'],
])('UsersPage account names in the %s layout', (_layout, narrow, container) => {
  let restore: () => void = () => {}
  beforeEach(() => {
    restore = mockMatchMedia(q => narrow && q === '(width < 40rem)')
  })
  afterEach(() => restore())

  it('shows display name and email beside the username', async () => {
    render(<UsersPage />)
    const row = (await screen.findByText('Jane Doe')).closest(container) as HTMLElement
    expect(within(row).getByText('jane@example.com · 100200300')).toBeInTheDocument()
    const emailOnly = screen.getByText('sam@example.com').closest(container) as HTMLElement
    expect(within(emailOnly).getByText('400500600')).toBeInTheDocument()
    expect(screen.getByText('admin')).toBeInTheDocument()
  })
})

describe('UsersPage naming the account being acted on', () => {
  async function rowFor(username: RegExp): Promise<HTMLElement> {
    return (await screen.findByRole('combobox', { name: username })).closest('tr') as HTMLElement
  }

  it('labels the role and auto-approve selects', async () => {
    render(<UsersPage />)
    expect(await screen.findByRole('combobox', { name: `users.roleFor:${jane}` })).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: `users.autoApproveFor:${jane}` })).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: `users.roleFor:${sam}` })).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: 'users.roleFor:admin' })).toBeInTheDocument()
  })

  it('names the account in the password reset prompt', async () => {
    const prompt = vi.spyOn(window, 'prompt').mockReturnValue(null)
    render(<UsersPage />)
    const row = await rowFor(/^users\.roleFor:.*100200300/)
    fireEvent.click(within(row).getByRole('button', { name: 'users.resetPassword' }))
    expect(prompt).toHaveBeenCalledWith(`${jane}\nusers.resetPrompt`)
  })

  it('names the account in the delete confirm, the owned data dialog and the new owner list', async () => {
    vi.mocked(api.deleteUser).mockRejectedValueOnce(
      new ApiError(409, { counts: { authors: 1, books: 0, blocklist: 0 } }, 'Conflict'),
    )
    render(<UsersPage />)
    const row = await rowFor(/^users\.roleFor:.*400500600/)
    fireEvent.click(within(row).getByRole('button', { name: 'common.delete' }))
    expect(await screen.findByText(`users.deleteConfirm:${sam}`)).toBeInTheDocument()
    await acceptConfirm()

    await waitFor(() => expect(screen.getByText(`users.deleteTitle:${sam}`)).toBeInTheDocument())
    expect(screen.getByRole('option', { name: jane })).toBeInTheDocument()
  })
})
