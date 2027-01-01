import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { BrowserRouter, Route, Routes } from 'react-router'
import { AuthProvider } from './AuthContext'
import AuthGuard from './AuthGuard'
import PublicOnlyRoute from './PublicOnlyRoute'
import LoginPage from '../pages/LoginPage'
import { BINDERY_BASE, request } from '../api/core'
import { makeAuthStatus } from '../test-utils'
import '../i18n'

// The base is read when the API module loads.
vi.hoisted(() => {
  ;(window as unknown as { __BINDERY_BASE__?: string }).__BINDERY_BASE__ = '/bindery'
})

let signedIn = false

const json = (body: unknown) => new Response(JSON.stringify(body), { headers: { 'Content-Type': 'application/json' } })

// The shared test setup only routes unprefixed /api/ calls to msw.
async function fakeFetch(input: RequestInfo | URL): Promise<Response> {
  switch (String(input).replace('/bindery/api/v1', '')) {
    case '/auth/status':
      return json(signedIn ? makeAuthStatus({ authenticated: true, username: 'alice', role: 'admin' }) : makeAuthStatus())
    case '/auth/login':
      signedIn = true
      return json({ ok: true, username: 'alice' })
    case '/auth/csrf':
      return json({ csrfToken: 't' })
    case '/auth/oidc/providers':
      return json([{ id: 'corp', name: 'Corp' }])
    default:
      return new Response(null, { status: 401 })
  }
}

function open(path: string, state?: unknown) {
  window.history.replaceState(state === undefined ? null : { usr: state, key: 'k', idx: 0 }, '', path)
  return render(
    <BrowserRouter basename={BINDERY_BASE}>
      <AuthProvider>
        <Routes>
          <Route path="/login" element={<PublicOnlyRoute mode="login"><LoginPage /></PublicOnlyRoute>} />
          <Route path="/*" element={<AuthGuard><div data-testid="app" /></AuthGuard>} />
        </Routes>
      </AuthProvider>
    </BrowserRouter>,
  )
}

async function landedOn(path: string) {
  await screen.findByTestId('app')
  await waitFor(() => {
    const { pathname, search } = window.location
    expect(pathname + search).toBe(path)
  })
}

async function signIn() {
  fireEvent.change(await screen.findByLabelText('Username'), { target: { value: 'alice' } })
  expect(window.location.pathname).toBe('/bindery/login')
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'secret' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
}

beforeEach(() => {
  signedIn = false
  vi.spyOn(globalThis, 'fetch').mockImplementation(fakeFetch)
})

afterEach(() => {
  vi.restoreAllMocks()
  window.history.replaceState(null, '', '/')
})

describe('returning after sign in under a base path (#4790)', () => {
  it('keeps a deep link under the base', async () => {
    open('/bindery/settings?tab=indexers')
    await signIn()
    await landedOn('/bindery/settings?tab=indexers')
  })

  it('keeps the page under the base after a 401', async () => {
    window.history.replaceState(null, '', '/bindery/queue?x=1')
    await expect(request('/anything')).rejects.toThrow()
    open('/bindery/login')
    await signIn()
    await landedOn('/bindery/queue?x=1')
  })

  it('keeps the page under the base after OIDC', async () => {
    const view = open('/bindery/queue')
    const link = await screen.findByRole('link', { name: 'Sign in with Corp' })
    expect(link).toHaveAttribute('href', '/bindery/api/v1/auth/oidc/corp/login')
    link.addEventListener('click', e => e.preventDefault())
    fireEvent.click(link)
    view.unmount()

    signedIn = true
    open('/bindery/')
    await landedOn('/bindery/queue')
  })

  it('remembers nothing from outside the base or from another install', async () => {
    window.history.replaceState(null, '', '/binderyother/queue')
    await expect(request('/anything')).rejects.toThrow()
    sessionStorage.setItem('bindery.returnTo', JSON.stringify({ path: '/queue' }))
    open('/bindery/login')
    await signIn()
    await screen.findByTestId('app')
    expect(window.location.pathname).toMatch(/^\/bindery\/?$/)
  })

  it.each(['//evil.example', '/../other', 'https://evil.example/bindery/queue'])('never leaves the base for %j', async (returnTo) => {
    signedIn = true
    open('/bindery/login', { returnTo })
    await screen.findByTestId('app')
    expect(window.location.origin).toBe('http://localhost')
    expect(window.location.pathname).toMatch(/^\/bindery(\/|$)/)
  })
})
