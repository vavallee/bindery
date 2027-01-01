import { StrictMode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { BrowserRouter, Route, Routes, useLocation } from 'react-router'
import { http, HttpResponse } from 'msw'
import { AuthProvider, useAuth } from './AuthContext'
import AuthGuard from './AuthGuard'
import PublicOnlyRoute from './PublicOnlyRoute'
import LoginPage from '../pages/LoginPage'
import { request, uploadFile } from '../api/core'
import { apiUrl, server } from '../test/msw'
import { makeAuthStatus } from '../test-utils'
import '../i18n'

const KEY = 'bindery.returnTo'
let signedIn = false

function Where() {
  const { pathname, search, hash } = useLocation()
  const { logout } = useAuth()
  return (
    <>
      <div data-testid="where">{pathname + search + hash}</div>
      <button type="button" onClick={() => { void logout() }}>Leave</button>
    </>
  )
}

// The nesting App uses, with the real provider, guards and sign in page.
function open(path: string, state?: unknown) {
  window.history.replaceState(state === undefined ? null : { usr: state, key: 'k', idx: 0 }, '', path)
  return render(
    <StrictMode>
      <BrowserRouter>
        <AuthProvider>
          <Routes>
            <Route path="/login" element={<PublicOnlyRoute mode="login"><LoginPage /></PublicOnlyRoute>} />
            <Route path="/*" element={<AuthGuard><Where /></AuthGuard>} />
          </Routes>
        </AuthProvider>
      </BrowserRouter>
    </StrictMode>,
  )
}

async function landedOn(path: string) {
  await waitFor(() => expect(screen.getByTestId('where').textContent).toBe(path))
}

async function signIn() {
  fireEvent.change(await screen.findByLabelText('Username'), { target: { value: 'alice' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'secret' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
}

function recheck() {
  act(() => { document.dispatchEvent(new Event('visibilitychange')) })
}

async function leaveForSso(name = 'Sign in with Corp') {
  const link = await screen.findByRole('link', { name })
  link.addEventListener('click', e => e.preventDefault())
  fireEvent.click(link)
}

const unauthorized = () => new HttpResponse(null, { status: 401 })

beforeEach(() => {
  signedIn = false
  server.use(
    http.get(apiUrl('/auth/status'), () => HttpResponse.json(
      signedIn ? makeAuthStatus({ authenticated: true, username: 'alice', role: 'admin' }) : makeAuthStatus(),
    )),
    http.post(apiUrl('/auth/login'), () => {
      signedIn = true
      return HttpResponse.json({ ok: true, username: 'alice' })
    }),
    http.get(apiUrl('/auth/csrf'), () => HttpResponse.json({ csrfToken: 't' })),
    http.get(apiUrl('/auth/oidc/providers'), () => HttpResponse.json([
      { id: 'corp', name: 'Corp' },
      { id: 'down', name: 'Down', status: { state: 'failed' } },
    ])),
    http.all(apiUrl('/anything'), unauthorized),
  )
})

afterEach(() => {
  vi.restoreAllMocks()
  window.history.replaceState(null, '', '/')
})

describe('returning to the requested page after sign in (#4790)', () => {
  it('opens the deep link, with its query and fragment', async () => {
    open('/settings?tab=indexers#top')
    await signIn()
    await landedOn('/settings?tab=indexers#top')
  })

  it('opens the deep link from the form without the outer route guard', async () => {
    window.history.replaceState({ usr: { returnTo: '/queue' }, key: 'k', idx: 0 }, '', '/login')
    render(
      <BrowserRouter>
        <AuthProvider>
          <Routes>
            <Route path="/login" element={<LoginPage />} />
            <Route path="/*" element={<Where />} />
          </Routes>
        </AuthProvider>
      </BrowserRouter>,
    )
    await signIn()
    await landedOn('/queue')
  })

  it('opens the library after signing in at /login itself', async () => {
    open('/login')
    await signIn()
    await landedOn('/')
  })

  it('returns to the page when a status check finds the session ended', async () => {
    signedIn = true
    open('/book/12')
    await landedOn('/book/12')
    signedIn = false
    recheck()
    await signIn()
    await landedOn('/book/12')
  })

  it('returns to the page when the session comes back without the form', async () => {
    open('/queue')
    await screen.findByLabelText('Username')
    signedIn = true
    recheck()
    await landedOn('/queue')
  })

  it.each([
    ['request', () => request('/anything')],
    ['upload', () => uploadFile('/anything', new FormData())],
  ])('returns once to the page after a 401 on a %s', async (_name, call) => {
    window.history.replaceState(null, '', '/books?q=weir#list')
    await expect(call()).rejects.toThrow()

    // The redirect loads a new page, so /login starts without router state.
    const view = open('/login')
    await signIn()
    await landedOn('/books?q=weir#list')
    view.unmount()

    open('/login')
    await landedOn('/')
  })

  it('prefers the page just asked for over an older stored one', async () => {
    window.history.replaceState(null, '', '/books')
    await expect(request('/anything')).rejects.toThrow()
    open('/')
    await signIn()
    await landedOn('/')
  })

  it('returns to the page after the round trip through an OIDC provider', async () => {
    const view = open('/series?q=dune')
    await leaveForSso()
    view.unmount()

    // The callback redirects to the root.
    signedIn = true
    const back = open('/')
    await landedOn('/series?q=dune')
    back.unmount()

    open('/')
    await landedOn('/')
  })

  it('keeps the page when the OIDC provider turns out to be unreachable', async () => {
    const view = open('/wanted')
    await leaveForSso('Try again with Down')
    view.unmount()

    open('/login?sso=unavailable')
    await signIn()
    await landedOn('/wanted')
  })

  it('ignores an abandoned OIDC sign in', async () => {
    sessionStorage.setItem(KEY, JSON.stringify({ path: '/queue', ssoAt: Date.now() - 11 * 60 * 1000 }))
    signedIn = true
    open('/')
    await landedOn('/')
  })

  it('stays on another page opened directly after leaving for OIDC', async () => {
    sessionStorage.setItem(KEY, JSON.stringify({ path: '/queue', ssoAt: Date.now() }))
    signedIn = true
    open('/history')
    await landedOn('/history')
    await waitFor(() => expect(sessionStorage.getItem(KEY)).toBeNull())
  })

  it('still follows a deep link when storage is unavailable', async () => {
    for (const method of ['getItem', 'setItem', 'removeItem'] as const) {
      vi.spyOn(Storage.prototype, method).mockImplementation(() => { throw new Error('blocked') })
    }
    window.history.replaceState(null, '', '/books')
    await expect(request('/anything')).rejects.toThrow('unauthorized')
    open('/queue')
    await signIn()
    await landedOn('/queue')
  })

  // Last in this block: signing out holds until the next page load.
  it('does not remember the page after a deliberate sign out', async () => {
    signedIn = true
    open('/users')
    await landedOn('/users')
    server.use(http.post(apiUrl('/auth/logout'), () => {
      signedIn = false
      return unauthorized()
    }))
    fireEvent.click(screen.getByRole('button', { name: 'Leave' }))
    await signIn()
    await landedOn('/')
  })
})

describe('return paths that are refused (#4790)', () => {
  it.each([
    'https://evil.example/',
    '//evil.example/path',
    '/\\evil.example',
    '/\t/evil.example',
    '/\n/evil.example',
    '/.//evil.example',
    '/books/..//evil.example',
    '/%2Fevil.example',
    '/%5Cevil.example',
    '/%E0%A4%A',
    'javascript:alert(1)',
    'queue',
    '/login',
    '/Login/',
    '/%6Cogin',
    '/setup?x=1',
    '/api/v1/auth/oidc/corp/login',
  ])('refuses %j in router state and in storage', async (path) => {
    signedIn = true
    let view = open('/login', { returnTo: path })
    await landedOn('/')
    view.unmount()

    for (const entry of ['/login', '/']) {
      sessionStorage.setItem(KEY, JSON.stringify({ path, ssoAt: Date.now() }))
      view = open(entry)
      await landedOn('/')
      view.unmount()
    }
  })

  it.each([42, { pathname: '//evil.example' }])('refuses %j, which is not a string', async (returnTo) => {
    signedIn = true
    open('/login', { returnTo })
    await landedOn('/')
  })

  it('ignores stored data it cannot read', async () => {
    signedIn = true
    sessionStorage.setItem(KEY, 'not json')
    open('/login')
    await landedOn('/')
  })

  it('refuses another site after signing in with the form', async () => {
    open('/login', { returnTo: '//evil.example' })
    await signIn()
    await landedOn('/')
  })
})
