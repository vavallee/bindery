import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { useState } from 'react'
import { Link, Route, Routes } from 'react-router'
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { http, HttpResponse } from 'msw'
import ClientsTab from './ClientsTab'
import AuthGuard from '../../auth/AuthGuard'
import { AuthProvider, useAuth } from '../../auth/AuthContext'
import { apiUrl, server } from '../../test/msw'
import { makeAuthStatus } from '../../test-utils'
import { unlockDrafts } from '../../util/draftStorage'
import type { DownloadClient } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: unknown) => typeof fallback === 'string' ? fallback : key,
    i18n: { changeLanguage: vi.fn() },
  }),
}))

const KEY = 'bindery.draft.downloadClient.add'
const signedIn = makeAuthStatus({ authenticated: true, username: 'admin', role: 'admin' })

function Page() {
  const [clients, setClients] = useState<DownloadClient[]>([])
  const { logout } = useAuth()
  return (
    <div>
      <button type="button" onClick={() => { void logout() }}>Sign out</button>
      <ClientsTab clients={clients} setClients={setClients} />
    </div>
  )
}

function mount() {
  return render(
    <MemoryRouter initialEntries={['/']}>
      <AuthProvider>
        <Routes>
          <Route path="/" element={<AuthGuard><Page /></AuthGuard>} />
          <Route path="/login" element={<div>Login page <Link to="/">Back</Link></div>} />
        </Routes>
      </AuthProvider>
    </MemoryRouter>,
  )
}

// What the form does when the session ends while it is open (#4737): the wipe
// runs, the guard swaps in the login route, the form unmounts and its cleanup
// must not write the draft back.
describe('add client draft across sign out', () => {
  let status = signedIn
  beforeEach(() => {
    status = signedIn
    unlockDrafts('user:admin')
    server.use(
      http.get(apiUrl('/auth/status'), () => HttpResponse.json(status)),
      http.get(apiUrl('/auth/csrf'), () => HttpResponse.json({ csrfToken: 't' })),
      http.post(apiUrl('/auth/logout'), () => { status = makeAuthStatus(); return HttpResponse.json({ ok: true }) }),
    )
  })
  afterEach(() => { unlockDrafts('user:admin') })

  async function openAndType() {
    mount()
    fireEvent.click(await screen.findByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'internal-nas' } })
  }

  it('does not write the draft back when the session expires', async () => {
    await openAndType()
    status = makeAuthStatus()
    document.dispatchEvent(new Event('visibilitychange'))
    expect(await screen.findByText(/Login page/)).toBeInTheDocument()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('does not write the draft back on logout', async () => {
    await openAndType()
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(await screen.findByText(/Login page/)).toBeInTheDocument()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('saves drafts again after the next sign in', async () => {
    await openAndType()
    status = makeAuthStatus()
    document.dispatchEvent(new Event('visibilitychange'))
    await screen.findByText(/Login page/)
    status = signedIn
    sessionStorage.clear()
    // A fresh page after signing in again: the status check unlocks.
    document.dispatchEvent(new Event('visibilitychange'))
    await waitFor(() => expect(screen.getByRole('link', { name: 'Back' })).toBeInTheDocument())
    fireEvent.click(screen.getByRole('link', { name: 'Back' }))
    fireEvent.click(await screen.findByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'again' } })
    await act(async () => { await new Promise(r => setTimeout(r, 400)) })
    expect(JSON.parse(sessionStorage.getItem(KEY) as string).host).toBe('again')
  })
})
