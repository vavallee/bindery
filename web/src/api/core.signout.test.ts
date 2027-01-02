import { afterEach, describe, expect, it, vi } from 'vitest'
import { beginSignOut, clearSessionEnded, sessionEndedPending } from '../util/sessionEnded'
import { request } from './core'

// Own file so the sign out flag, which lasts for the page's life, stays out of
// the other tests.
afterEach(() => vi.unstubAllGlobals())

describe('sign out (#4811)', () => {
  it('does not mark a 401 that lands after a deliberate sign out', async () => {
    clearSessionEnded()
    beginSignOut()
    const original = window.location
    Object.defineProperty(window, 'location', { configurable: true, value: { ...original, pathname: '/queue', href: '' } })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 401 })))
    try {
      await request('/queue').catch(() => {})
      expect(sessionEndedPending()).toBe(false)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: original })
    }
  })
})
