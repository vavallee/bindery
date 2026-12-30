import '@testing-library/jest-dom'
import { configure } from '@testing-library/react'
import { afterAll, afterEach, beforeAll, beforeEach } from 'vitest'
import { server } from './test/msw'

// findBy* and waitFor give up after 1 s by default, which a loaded CI runner
// can spend on a single render (#3606). Three seconds still fails a query that
// will never match well inside the 15 s test timeout in vite.config.ts.
configure({ asyncUtilTimeout: 3000 })

const originalFetch = globalThis.fetch
let mswFetch = originalFetch
const apiOrigin = 'http://localhost'

function localApiURL(pathname: string, search = '', hash = '') {
  return new URL(`${pathname}${search}${hash}`, apiOrigin)
}

function resolveRelativeApiURL(input: RequestInfo | URL): RequestInfo | URL {
  if (typeof input === 'string' && input.startsWith('/api/')) {
    return new URL(input, apiOrigin).toString()
  }
  if (input instanceof URL && input.pathname.startsWith('/api/')) {
    return localApiURL(input.pathname, input.search, input.hash)
  }
  if (typeof Request !== 'undefined' && input instanceof Request) {
    const url = new URL(input.url)
    if (url.pathname.startsWith('/api/')) {
      return new Request(localApiURL(url.pathname, url.search, url.hash), input)
    }
  }
  return input
}

beforeAll(() => {
  // jsdom lacks native dialog methods. Model the open state for component
  // tests; browser checks cover focus trapping and Escape behavior.
  Object.defineProperties(HTMLDialogElement.prototype, {
    showModal: { configurable: true, value: function (this: HTMLDialogElement) { this.setAttribute('open', '') } },
    close: { configurable: true, value: function (this: HTMLDialogElement) { this.removeAttribute('open') } },
  })
  server.listen({ onUnhandledFrame: 'error' })
  mswFetch = globalThis.fetch

  const fetchWithRelativeApiURLs: typeof fetch = (input, init) =>
    mswFetch(resolveRelativeApiURL(input), init)

  globalThis.fetch = fetchWithRelativeApiURLs
  Object.defineProperty(window, 'fetch', { value: fetchWithRelativeApiURLs, configurable: true })
})

// Per-tab drafts (#4737) are written when a component unmounts, which can be
// after afterEach hooks run, so clear before each test instead.
beforeEach(() => {
  sessionStorage.clear()
})

afterEach(() => {
  server.resetHandlers()
})

afterAll(() => {
  server.close()
  globalThis.fetch = originalFetch
  Object.defineProperty(window, 'fetch', { value: originalFetch, configurable: true })
})
