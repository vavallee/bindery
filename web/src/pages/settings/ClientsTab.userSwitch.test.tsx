import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { useState } from 'react'
import { Link, Route, Routes, MemoryRouter } from 'react-router'
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import ClientsTab from './ClientsTab'
import AuthGuard from '../../auth/AuthGuard'
import { AuthProvider, useAuth } from '../../auth/AuthContext'
import { api, type AuthStatus, type DownloadClient } from '../../api/client'
import { request, uploadFile } from '../../api/core'
import { apiUrl, server } from '../../test/msw'
import { makeAuthStatus } from '../../test-utils'
import { clearAllDrafts, draftOwner, draftsLocked, unlockDrafts } from '../../util/draftStorage'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: unknown) => typeof fallback === 'string' ? fallback : key,
    i18n: { changeLanguage: vi.fn() },
  }),
}))

// The add client draft with the real AuthProvider, AuthGuard and ClientsTab
// mounted together (#4737): who the draft belongs to when the user changes
// under an open form, and every way a session ends.

const KEY = 'bindery.draft.downloadClient.add'
const as = (username: string | undefined, o: Partial<AuthStatus> = {}) => makeAuthStatus({ authenticated: true, username, role: 'admin', ...o })
const raw = () => sessionStorage.getItem(KEY)
const stored = () => JSON.parse(raw() as string)
// Everything in the tab's storage, so a leak under any key is seen.
const everything = () => JSON.stringify(Object.entries(sessionStorage))
const sleep = (ms = 400) => act(async () => { await new Promise(r => setTimeout(r, ms)) })
const draftOf = (owner: string, o: object = {}) => JSON.stringify({ v: 2, owner, type: 'sabnzbd', name: 'Draft', host: 'draft-host', port: '8080', useSSL: false, urlBase: '', category: 'books', categoryAudiobook: '', enabledForBooks: true, enabledForAudiobooks: true, priority: '0', pathRemap: '', removeOnImport: false, ...o })

function Page() {
  const [clients, setClients] = useState<DownloadClient[]>([])
  const { logout, status } = useAuth()
  return (
    <div>
      <span data-testid="who">{status?.username ?? 'nobody'}</span>
      <button type="button" onClick={() => { void logout() }}>Sign out</button>
      {/* Like SettingsPage: the tab is for admins only. */}
      {status?.role === 'admin' ? <ClientsTab clients={clients} setClients={setClients} /> : <div>not admin</div>}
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

// Status answers are handed out by hand, so a test decides their order.
let pending: Array<(s: AuthStatus) => void> = []
const answer = async (i: number, s: AuthStatus) => { await act(async () => { pending[i](s); await Promise.resolve(); await Promise.resolve() }) }
const recheck = () => act(() => { document.dispatchEvent(new Event('visibilitychange')) })
const hostInput = () => screen.queryByPlaceholderText('Host') as HTMLInputElement | null
const typeHost = (v: string) => fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: v } })
const openAdd = async () => fireEvent.click(await screen.findByRole('button', { name: 'settings.clients.addButton' }))

async function openAs(s: AuthStatus, typed = 'internal-nas') {
  const r = mount()
  await waitFor(() => expect(pending).toHaveLength(1))
  await answer(0, s)
  await openAdd()
  typeHost(typed)
  return r
}

async function switchTo(s: AuthStatus) {
  const n = pending.length
  recheck()
  await waitFor(() => expect(pending).toHaveLength(n + 1))
  await answer(n, s)
}

let logoutStatus = 200
beforeEach(() => {
  pending = []
  logoutStatus = 200
  sessionStorage.clear()
  clearAllDrafts()
  vi.spyOn(api, 'authStatus').mockImplementation(() => new Promise<AuthStatus>(resolve => { pending.push(resolve) }))
  server.use(
    http.get(apiUrl('/auth/csrf'), () => HttpResponse.json({ csrfToken: 't' })),
    http.post(apiUrl('/auth/logout'), () => logoutStatus === 200 ? HttpResponse.json({ ok: true }) : HttpResponse.json({ error: 'boom' }, { status: logoutStatus })),
    http.get(apiUrl('/boom'), () => new HttpResponse(null, { status: 401 })),
    http.post(apiUrl('/upload'), () => new HttpResponse(null, { status: 401 })),
  )
})
afterEach(() => { vi.restoreAllMocks(); unlockDrafts('user:admin') })

describe('the user changes while the add form is open', () => {
  const alice = as('alice', { mode: 'proxy' })

  async function aliceTypes() {
    const r = await openAs(alice, 'alice-nas.lan')
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'alice-api-key' } })
    fireEvent.change(screen.getByPlaceholderText('books'), { target: { value: 'alice-cat' } })
    await sleep()
    expect(stored()).toMatchObject({ owner: 'user:alice', host: 'alice-nas.lan', category: 'alice-cat' })
    return r
  }

  it('to another admin: nothing of the first user stays on screen or is saved again', async () => {
    const r = await aliceTypes()
    await switchTo(as('bob', { mode: 'proxy' }))
    expect(screen.getByTestId('who')).toHaveTextContent('bob')

    // Gone from storage, and the form Alice filled in is not shown to Bob.
    expect(everything()).not.toMatch(/alice/)
    expect(hostInput()).toBeNull()
    expect(screen.queryByDisplayValue('alice-nas.lan')).toBeNull()
    expect(screen.queryByDisplayValue('alice-api-key')).toBeNull()
    expect(screen.queryByDisplayValue('alice-cat')).toBeNull()

    // Bob opens the form: it is a fresh one.
    await sleep()
    expect(everything()).not.toMatch(/alice/)
    await openAdd()
    expect(hostInput()?.value).toBe('')
    expect((screen.getByPlaceholderText('API Key') as HTMLInputElement).value).toBe('')
    expect((screen.getByPlaceholderText('books') as HTMLInputElement).value).toBe('books')

    // What Bob types is saved as Bob's, with nothing of Alice's in it.
    typeHost('bob-nas.lan')
    await sleep()
    expect(stored()).toMatchObject({ owner: 'user:bob', host: 'bob-nas.lan', category: 'books' })
    expect(everything()).not.toMatch(/alice/)
    r.unmount()
    expect(stored()).toMatchObject({ owner: 'user:bob', host: 'bob-nas.lan' })
    expect(everything()).not.toMatch(/alice/)
  })

  it('to another admin with the debounce timer still pending', async () => {
    const r = await openAs(alice, 'alice-nas.lan') // no wait: the 300 ms timer is armed
    await switchTo(as('bob', { mode: 'proxy' }))
    expect(everything()).not.toMatch(/alice/)
    await sleep()
    expect(everything()).not.toMatch(/alice/)
    r.unmount()
    expect(everything()).not.toMatch(/alice/)
    expect(raw()).toBeNull()
  })

  it('to a plain user: the tab unmounts and its flush writes nothing', async () => {
    const r = await aliceTypes()
    await switchTo(as('bob', { mode: 'proxy', role: 'user' }))
    expect(await screen.findByText('not admin')).toBeInTheDocument()
    expect(draftOwner()).toBe('user:bob')
    expect(raw()).toBeNull()
    expect(everything()).not.toMatch(/alice/)
    await sleep()
    r.unmount()
    expect(raw()).toBeNull()
    expect(everything()).not.toMatch(/alice/)
  })

  it('to a plain user with the debounce timer still pending', async () => {
    const r = await openAs(alice, 'alice-nas.lan')
    await switchTo(as('bob', { mode: 'proxy', role: 'user' }))
    expect(await screen.findByText('not admin')).toBeInTheDocument()
    await sleep()
    r.unmount()
    expect(raw()).toBeNull()
    expect(everything()).not.toMatch(/alice/)
  })

  it('from a tab with no user to a signed in user', async () => {
    const r = await openAs(as(undefined, { mode: 'local-only' }), 'open-nas.lan')
    await sleep()
    expect(stored()).toMatchObject({ owner: 'anonymous', host: 'open-nas.lan' })
    await switchTo(as('bob'))
    expect(everything()).not.toMatch(/open-nas/)
    expect(hostInput()).toBeNull()
    await sleep()
    r.unmount()
    expect(everything()).not.toMatch(/open-nas/)
  })

  it('and back again: the first user does not get the form back either', async () => {
    const r = await aliceTypes()
    await switchTo(as('bob', { mode: 'proxy' }))
    await switchTo(alice)
    expect(hostInput()).toBeNull()
    expect(raw()).toBeNull()
    await sleep()
    r.unmount()
    expect(raw()).toBeNull()
  })

  it('a check that names the same user leaves the open form and its draft alone', async () => {
    await aliceTypes()
    await switchTo(alice)
    expect(hostInput()?.value).toBe('alice-nas.lan')
    expect((screen.getByPlaceholderText('API Key') as HTMLInputElement).value).toBe('alice-api-key')
    typeHost('alice-nas-2.lan')
    await sleep()
    expect(stored()).toMatchObject({ owner: 'user:alice', host: 'alice-nas-2.lan' })
  })
})

describe('page load with a draft in storage', () => {
  it('first status answer overtaken by a second check: the draft is kept and the form restores', async () => {
    sessionStorage.setItem(KEY, draftOf('user:alice', { host: 'alice-nas.lan' }))
    mount()
    await waitFor(() => expect(pending).toHaveLength(1))
    recheck() // a second check goes out while the first is in flight
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(0, as('alice')) // not the newest: it ends loading but names no owner
    await screen.findByRole('button', { name: 'settings.clients.addButton' })
    expect(draftOwner()).toBeNull()
    expect(hostInput()).toBeNull()
    expect(stored()).toMatchObject({ owner: 'user:alice', host: 'alice-nas.lan' })

    await answer(1, as('alice'))
    expect(draftOwner()).toBe('user:alice')
    expect(hostInput()?.value).toBe('alice-nas.lan')
    expect(stored()).toMatchObject({ owner: 'user:alice', host: 'alice-nas.lan' })
  })

  it('first answer overtaken and the newest names someone else: removed, not restored', async () => {
    sessionStorage.setItem(KEY, draftOf('user:alice', { host: 'alice-nas.lan' }))
    mount()
    await waitFor(() => expect(pending).toHaveLength(1))
    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(0, as('alice'))
    await screen.findByRole('button', { name: 'settings.clients.addButton' })
    await answer(1, as('bob'))
    expect(raw()).toBeNull()
    expect(hostInput()).toBeNull()
  })

  it('a form opened by hand before the owner is known saves nothing and is replaced when it is', async () => {
    mount()
    await waitFor(() => expect(pending).toHaveLength(1))
    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(0, as('alice'))
    await openAdd()
    typeHost('early.lan')
    await sleep()
    expect(raw()).toBeNull()
    await answer(1, as('alice'))
    expect(hostInput()).toBeNull()
    await sleep()
    expect(raw()).toBeNull()
  })

  it('the same user gets the draft back and the form reopens', async () => {
    sessionStorage.setItem(KEY, draftOf('user:alice', { host: 'alice-nas.lan' }))
    mount()
    await waitFor(() => expect(pending).toHaveLength(1))
    await answer(0, as('alice'))
    await waitFor(() => expect(hostInput()?.value).toBe('alice-nas.lan'))
  })

  it('another admin does not: the key is gone before the tab reads it', async () => {
    sessionStorage.setItem(KEY, draftOf('user:alice', { host: 'alice-nas.lan' }))
    mount()
    await waitFor(() => expect(pending).toHaveLength(1))
    await answer(0, as('bob'))
    await screen.findByRole('button', { name: 'settings.clients.addButton' })
    expect(raw()).toBeNull()
    expect(hostInput()).toBeNull()
  })

  it('a plain user never opens the tab and the key is gone all the same', async () => {
    sessionStorage.setItem(KEY, draftOf('user:alice', { host: 'alice-nas.lan' }))
    mount()
    await waitFor(() => expect(pending).toHaveLength(1))
    await answer(0, as('bob', { role: 'user', mode: 'proxy' }))
    expect(await screen.findByText('not admin')).toBeInTheDocument()
    expect(raw()).toBeNull()
    expect(everything()).not.toMatch(/alice/)
  })
})

describe('every way a session ends, with the form open', () => {
  // After the wipe: keep typing if the form is still there, let the debounce
  // fire, then unmount. Nothing may come back.
  async function keepsNothing(r: ReturnType<typeof render>) {
    expect(raw()).toBeNull()
    if (hostInput()) typeHost('typed-after-wipe')
    await sleep()
    expect(raw()).toBeNull()
    r.unmount()
    expect(raw()).toBeNull()
  }

  it('baseline: the typed host is saved after the debounce', async () => {
    await openAs(as('admin'))
    await sleep()
    expect(stored()).toMatchObject({ v: 2, owner: 'user:admin', host: 'internal-nas' })
  })

  it('logout click', async () => {
    const r = await openAs(as('admin'))
    await sleep()
    expect(raw()).not.toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    await waitFor(() => expect(pending).toHaveLength(2))
    expect(raw()).toBeNull()
    await answer(1, makeAuthStatus())
    await keepsNothing(r)
    expect(draftsLocked()).toBe(true)
  })

  it('logout click, the server answers 500 and the status still says signed in', async () => {
    logoutStatus = 500
    const r = await openAs(as('admin'))
    await sleep()
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(1, as('admin'))
    expect(draftsLocked()).toBe(true)
    await keepsNothing(r)
  })

  it('401 from request()', async () => {
    const r = await openAs(as('admin'))
    await sleep()
    await act(async () => { await request('/boom').catch(() => {}) })
    expect(draftsLocked()).toBe(true)
    await keepsNothing(r)
  })

  it('401 from uploadFile()', async () => {
    const r = await openAs(as('admin'))
    await sleep()
    await act(async () => { await uploadFile('/upload', new FormData()).catch(() => {}) })
    expect(draftsLocked()).toBe(true)
    await keepsNothing(r)
  })

  it('the status flips to signed out', async () => {
    const r = await openAs(as('admin'))
    await sleep()
    await switchTo(makeAuthStatus())
    expect(await screen.findByText(/Login page/)).toBeInTheDocument()
    await keepsNothing(r)
  })

  it('a debounce timer armed just before the wipe does not write', async () => {
    const r = await openAs(as('admin'))
    await act(async () => { await request('/boom').catch(() => {}) })
    await keepsNothing(r)
  })

  it('a stale signed in answer after a 401 does not unlock', async () => {
    const r = await openAs(as('admin'))
    await sleep()
    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    await act(async () => { await request('/boom').catch(() => {}) })
    await answer(1, as('admin'))
    expect(draftsLocked()).toBe(true)
    expect(draftOwner()).toBeNull()
    await keepsNothing(r)
  })

  it('a stale signed in answer after the logout click does not unlock', async () => {
    const r = await openAs(as('admin'))
    await sleep()
    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    await waitFor(() => expect(pending).toHaveLength(3))
    await answer(1, as('admin'))
    expect(draftsLocked()).toBe(true)
    await sleep()
    expect(raw()).toBeNull()
    await answer(2, makeAuthStatus())
    await keepsNothing(r)
  })

  it('saving resumes after the next sign in, as whoever signs in', async () => {
    await openAs(as('admin'))
    await sleep()
    await switchTo(makeAuthStatus())
    await screen.findByText(/Login page/)
    expect(raw()).toBeNull()
    await switchTo(as('bob'))
    fireEvent.click(screen.getByRole('link', { name: 'Back' }))
    await openAdd()
    expect(hostInput()?.value).toBe('')
    typeHost('again')
    await sleep()
    expect(stored()).toMatchObject({ owner: 'user:bob', host: 'again' })
    expect(everything()).not.toMatch(/internal-nas/)
  })
})
