import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import { http, HttpResponse } from 'msw'
import { AuthProvider, useAuth } from './AuthContext'
import { api, type AuthStatus } from '../api/client'
import { apiUrl, server } from '../test/msw'
import { makeAuthStatus } from '../test-utils'
import { clearAllDrafts, draftsLocked, draftOwner, unlockDrafts } from '../util/draftStorage'
import { DEFAULT_DRAFT, loadClientDraft, saveClientDraft } from '../pages/settings/clientDraft'

// Who owns the form drafts, and which status answer may unlock them (#4737).

const KEY = 'bindery.draft.downloadClient.add'
const as = (username: string | undefined, o: Partial<AuthStatus> = {}) => makeAuthStatus({ authenticated: true, username, role: 'admin', ...o })

function Probe() {
  const { status, loading } = useAuth()
  return <div data-testid="who">{loading ? 'loading' : `${status?.authenticated ? 'in' : 'out'}:${status?.username ?? ''}`}</div>
}

// Status answers are handed out by hand, so a test decides the order in which
// checks that overlap are answered.
let pending: Array<(s: AuthStatus) => void> = []
const answer = async (i: number, s: AuthStatus) => { await act(async () => { pending[i](s); await Promise.resolve() }) }
const recheck = () => act(() => { document.dispatchEvent(new Event('visibilitychange')) })

async function mountAs(s: AuthStatus) {
  render(<AuthProvider><Probe /></AuthProvider>)
  await waitFor(() => expect(pending).toHaveLength(1))
  await answer(0, s)
  await waitFor(() => expect(screen.getByTestId('who')).not.toHaveTextContent('loading'))
}

beforeEach(() => {
  pending = []
  sessionStorage.clear()
  clearAllDrafts()
  vi.spyOn(api, 'authStatus').mockImplementation(() => new Promise<AuthStatus>(resolve => { pending.push(resolve) }))
  server.use(http.get(apiUrl('/auth/csrf'), () => HttpResponse.json({ csrfToken: 't' })))
})
afterEach(() => { vi.restoreAllMocks(); unlockDrafts('user:admin') })

describe('draft lock and status answers that arrive late', () => {
  it('a status answer in flight before a wipe does not unlock', async () => {
    await mountAs(as('alice'))
    expect(draftsLocked()).toBe(false)

    recheck() // goes out while Alice is still signed in
    await waitFor(() => expect(pending).toHaveLength(2))
    clearAllDrafts() // then the session ends: a 401, or the logout click
    await answer(1, as('alice')) // the answer from before arrives after

    expect(draftsLocked()).toBe(true)
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'late.lan' }, draftOwner())
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('an older answer that arrives after a signed out answer does not unlock', async () => {
    await mountAs(as('alice'))
    recheck()
    recheck()
    await waitFor(() => expect(pending).toHaveLength(3))
    await answer(2, makeAuthStatus()) // newest: signed out
    expect(draftsLocked()).toBe(true)
    await answer(1, as('alice')) // older: still signed in
    expect(draftsLocked()).toBe(true)
  })

  it('an older answer does not take the drafts back from the newest user', async () => {
    await mountAs(as('alice'))
    recheck()
    recheck()
    await waitFor(() => expect(pending).toHaveLength(3))
    await answer(2, as('bob', { mode: 'proxy' }))
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'bob-nas.lan' }, draftOwner())
    await answer(1, as('alice'))
    expect(JSON.parse(sessionStorage.getItem(KEY) as string).owner).toBe('user:bob')
    expect(loadClientDraft()?.host).toBe('bob-nas.lan')
  })

  it('the next check after a wipe unlocks again', async () => {
    await mountAs(as('alice'))
    clearAllDrafts()
    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(1, as('alice'))
    expect(draftsLocked()).toBe(false)
  })
})

describe('draft owner follows the auth status', () => {
  it('a new user with no signed out status in between does not get the draft', async () => {
    await mountAs(as('alice', { mode: 'proxy' }))
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'alice-nas.lan', pathRemap: '/alice:/mnt' }, draftOwner())
    expect(loadClientDraft()?.host).toBe('alice-nas.lan')

    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(1, as('bob', { mode: 'proxy', role: 'user' }))

    expect(screen.getByTestId('who')).toHaveTextContent('in:bob')
    expect(sessionStorage.getItem(KEY)).toBeNull()
    expect(loadClientDraft()).toBeNull()
  })

  it('keeps the draft across checks that name the same user', async () => {
    await mountAs(as('alice'))
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'alice-nas.lan' }, draftOwner())
    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(1, as('alice'))
    expect(loadClientDraft()?.host).toBe('alice-nas.lan')
  })

  it('drafts work with auth disabled, where no user is named', async () => {
    await mountAs(makeAuthStatus({ authenticated: false, mode: 'disabled' }))
    expect(draftsLocked()).toBe(false)
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'open.lan' }, draftOwner())
    expect(JSON.parse(sessionStorage.getItem(KEY) as string).owner).toBe('anonymous')
    expect(loadClientDraft()?.host).toBe('open.lan')
  })

  it('a draft from a tab with no user is not given to a signed in user', async () => {
    await mountAs(as(undefined, { mode: 'local-only' }))
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'open.lan' }, draftOwner())
    recheck()
    await waitFor(() => expect(pending).toHaveLength(2))
    await answer(1, as('alice'))
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('saves and loads nothing before any status has loaded', async () => {
    // Fresh modules, as after a page load: not locked, and no owner yet. The
    // lock cannot be what stops the save here.
    vi.resetModules()
    const ds = await import('../util/draftStorage')
    const cd = await import('../pages/settings/clientDraft')
    expect(ds.draftsLocked()).toBe(false)
    expect(ds.draftOwner()).toBeNull()
    cd.saveClientDraft({ ...cd.DEFAULT_DRAFT, host: 'early.lan' }, ds.draftOwner())
    cd.saveClientDraft({ ...cd.DEFAULT_DRAFT, host: 'early.lan' }, 'user:alice')
    expect(sessionStorage.getItem(KEY)).toBeNull()

    // A draft already there is not handed out, and not deleted either: its
    // owner may be about to be named.
    const mine = JSON.stringify({ v: 2, owner: 'user:alice', type: 'sabnzbd', name: 'Draft', host: 'alice-nas.lan', port: '8080', useSSL: false, urlBase: '', category: 'books', categoryAudiobook: '', enabledForBooks: true, enabledForAudiobooks: true, priority: '0', pathRemap: '', removeOnImport: false })
    sessionStorage.setItem(KEY, mine)
    expect(cd.loadClientDraft()).toBeNull()
    expect(sessionStorage.getItem(KEY)).toBe(mine)
    ds.unlockDrafts('user:alice')
    expect(cd.loadClientDraft()?.host).toBe('alice-nas.lan')
  })

  it('removes every draft that names someone else as soon as the owner is known', async () => {
    vi.resetModules()
    const ds = await import('../util/draftStorage')
    sessionStorage.setItem(KEY, JSON.stringify({ v: 2, owner: 'user:alice', host: 'alice-nas.lan' }))
    sessionStorage.setItem('bindery.draft.other', 'not json')
    sessionStorage.setItem('bindery.draft.noowner', '{"host":"x"}')
    sessionStorage.setItem('bindery.draft.bobs', '{"owner":"user:bob"}')
    sessionStorage.setItem('bindery.filter', 'kept')
    ds.unlockDrafts('user:bob')
    expect(Object.keys(sessionStorage).sort()).toEqual(['bindery.draft.bobs', 'bindery.filter'])
  })
})
