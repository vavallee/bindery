import { afterEach, describe, expect, it, vi } from 'vitest'
import { sessionEndedPending, clearSessionEnded } from '../util/sessionEnded'
import { NetworkError, RequestTimeoutError, request, uploadFile } from './core'

// A fetch that never answers but honours its AbortSignal, as the browser's does.
function hangingFetch() {
  return vi.fn((_url: unknown, init?: RequestInit) => new Promise<Response>((_resolve, reject) => {
    init?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
  }))
}

// The rejection of a promise that must reject, typed as an Error.
const failure = (p: Promise<unknown>) => p.then(() => { throw new Error('expected a rejection') }, (e: Error) => e)

function setOnline(value: boolean) {
  Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => value })
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  setOnline(true)
})

describe('request timeout (#4810)', () => {
  it('gives up on a read that never answers and says so', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', hangingFetch())
    const p = failure(request('/author'))
    await vi.advanceTimersByTimeAsync(30_001)
    const err = await p
    expect(err).toBeInstanceOf(RequestTimeoutError)
    expect(err.message).toMatch(/did not answer in time/)
  })

  it('says a timed out write may still have finished, and a read does not', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', hangingFetch())
    const w = failure(request('/indexer', { method: 'POST', body: '{}' }))
    const r = failure(request('/author'))
    await vi.advanceTimersByTimeAsync(121_000)
    expect((await w).message).toMatch(/may still have finished/)
    expect((await r).message).not.toMatch(/may still have finished/)
  })

  it.each(['/reorganize/preview?scope=library', '/series/4/fill'])('does not cut off %s at the ordinary budget', async path => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', hangingFetch())
    let settled = false
    const p = failure(request(path, { method: path.includes('fill') ? 'POST' : 'GET' })).finally(() => { settled = true })
    await vi.advanceTimersByTimeAsync(300_000)
    expect(settled).toBe(false)
    await vi.advanceTimersByTimeAsync(301_000)
    await p
  })

  it('waits longer for a write than for a read', async () => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', hangingFetch())
    let settled = false
    const p = failure(request('/indexer', { method: 'POST', body: '{}' })).finally(() => { settled = true })
    await vi.advanceTimersByTimeAsync(31_000)
    expect(settled).toBe(false)
    await vi.advanceTimersByTimeAsync(90_000)
    expect(await p).toBeInstanceOf(RequestTimeoutError)
  })

  it.each([
    '/indexer/search?q=dune',
    '/book/12/search',
    '/search/book?term=dune',
    '/queue/manual-import/scan?path=%2Fdata',
    '/reorganize/apply',
    '/backup',
    '/book/bulk',
  ])('does not cut off %s, which legitimately runs long', async path => {
    vi.useFakeTimers()
    vi.stubGlobal('fetch', hangingFetch())
    let settled = false
    const p = failure(request(path, { method: 'POST' })).finally(() => { settled = true })
    await vi.advanceTimersByTimeAsync(300_000)
    expect(settled).toBe(false)
    await vi.advanceTimersByTimeAsync(301_000)
    expect(await p).toBeInstanceOf(RequestTimeoutError)
  })

  it('leaves the caller able to cancel, and reports that as an abort, not a timeout', async () => {
    vi.stubGlobal('fetch', hangingFetch())
    const controller = new AbortController()
    const p = failure(request('/author', { signal: controller.signal }))
    controller.abort()
    const err = await p
    expect(err).not.toBeInstanceOf(RequestTimeoutError)
    expect(err).not.toBeInstanceOf(NetworkError)
    expect((err as Error).name).toBe('AbortError')
  })
})

describe('sign out and upload 401 (#4811)', () => {
  it('marks an upload that met a 401 as a session that ended', async () => {
    clearSessionEnded()
    const original = window.location
    Object.defineProperty(window, 'location', { configurable: true, value: { ...original, pathname: '/settings', href: '' } })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 401 })))
    try {
      await uploadFile('/upload', new FormData()).catch(() => {})
      expect(sessionEndedPending()).toBe(true)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: original })
      clearSessionEnded()
    }
  })
})

describe('network failures read in plain language (#4812)', () => {
  it('replaces "Failed to fetch" while offline', async () => {
    setOnline(false)
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    const err = await failure(request('/settings/x', { method: 'PUT', body: '{}' }))
    expect(err).toBeInstanceOf(NetworkError)
    expect(err.message).toMatch(/appear to be offline/)
    expect(err.message).not.toMatch(/Failed to fetch/)
  })

  it('says the server could not be reached when the browser thinks it is online', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    const err = await failure(request('/author'))
    expect(err).toBeInstanceOf(NetworkError)
    expect(err.message).toMatch(/Could not reach Bindery/)
  })

  it('does the same for uploads', async () => {
    setOnline(false)
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Load failed')))
    const err = await failure(uploadFile('/upload', new FormData()))
    expect(err.message).toMatch(/appear to be offline/)
  })
})

describe('a session that ended (#4811)', () => {
  it('sends the person to plain /login and marks the session as ended for the page to show', async () => {
    clearSessionEnded()
    const original = window.location
    const loc = { ...original, pathname: '/settings', href: '' }
    Object.defineProperty(window, 'location', { configurable: true, value: loc })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(null, { status: 401 })))
    try {
      await request('/downloadclient', { method: 'POST', body: '{}' }).catch(() => {})
      expect(loc.href).toMatch(/\/login$/)
      expect(sessionEndedPending()).toBe(true)
    } finally {
      Object.defineProperty(window, 'location', { configurable: true, value: original })
    }
  })
})
