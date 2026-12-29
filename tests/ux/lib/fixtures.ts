// The test object every spec imports:
//
//   import { test, expect } from '../lib/index.ts'
//   test.use({ scenario: 'populated' })
//
// Each test gets its own Bindery (see instance.ts), signed in as the user the
// spec asks for, with a guard that fails the test on anything a person would
// call broken: a console error, an uncaught exception, a failed request, an
// API error nobody expected, or a request to a host that is not the instance.
import { test as base, expect, type Page, type TestInfo } from '@playwright/test'
import { startInstance, type Instance, type Scenario } from './instance.ts'
import type { Theme } from './viewports.ts'

export type UserKind = 'admin' | 'requester' | 'anonymous'

export interface AllowResponse {
  /** Why this error is expected. Required: an allowance without a reason is a hole. */
  reason: string
  status?: number | number[]
  /** Matched against the full URL. A string must be contained in it. */
  url?: string | RegExp
  method?: string
}

export interface AllowConsole {
  reason: string
  message: string | RegExp
}

/** Records what went wrong in the browser. Reached as the `guard` fixture. */
export interface AllowRequestFailed {
  reason: string
  url?: string | RegExp
  method?: string
  /** The browser's error text, such as "net::ERR_FAILED" or "net::ERR_INTERNET_DISCONNECTED". A substring. */
  error?: string
}

export class Guard {
  readonly violations: string[] = []
  private readonly responses: AllowResponse[] = []
  private readonly consoles: AllowConsole[] = []
  private readonly failures: AllowRequestFailed[] = []

  /** Expect a dropped connection: a route.abort(), or context.setOffline(true). */
  allowRequestFailed(rule: AllowRequestFailed): void {
    if (!rule.reason) throw new Error('allowRequestFailed needs a reason')
    this.failures.push(rule)
  }

  /** @internal */
  failureAllowed(url: string, method: string, error: string): boolean {
    return this.failures.some(r =>
      (r.url === undefined || (typeof r.url === 'string' ? url.includes(r.url) : r.url.test(url))) &&
      (!r.method || r.method.toUpperCase() === method) && (!r.error || error.includes(r.error)))
  }

  /** Expect a failing response, such as the 403 a requester gets from an admin API. */
  allowResponse(rule: AllowResponse): void {
    if (!rule.reason) throw new Error('allowResponse needs a reason')
    this.responses.push(rule)
  }

  /** Expect a console error. Prefer allowResponse for a failed request. */
  allowConsole(rule: AllowConsole): void {
    if (!rule.reason) throw new Error('allowConsole needs a reason')
    this.consoles.push(rule)
  }

  /** @internal */
  responseAllowed(status: number, url: string, method: string): boolean {
    return this.responses.some(r => {
      const statuses = r.status === undefined ? undefined : [r.status].flat()
      const urlOk = r.url === undefined || (typeof r.url === 'string' ? url.includes(r.url) : r.url.test(url))
      return (!statuses || statuses.includes(status)) && urlOk && (!r.method || r.method.toUpperCase() === method)
    })
  }

  /** @internal */
  consoleAllowed(text: string): boolean {
    return this.consoles.some(c => (typeof c.message === 'string' ? text.includes(c.message) : c.message.test(text)))
  }
}

interface Options {
  /** Which library the instance starts with. */
  scenario: Scenario
  /** Who is signed in. The empty scenario has no accounts, so it is anonymous. */
  user: UserKind
  theme: Theme
}

interface Fixtures {
  instance: Instance
  guard: Guard
  /** The page to drive. Signed in, themed, guarded. */
  appPage: Page
}

// The image proxy would fetch the real cover from the provider. Answer it here
// with a drawn placeholder, so a page with covers renders and nothing leaves.
function placeholder(title: string, by: string): string {
  const esc = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;')
  return `<svg xmlns="http://www.w3.org/2000/svg" width="400" height="600" viewBox="0 0 400 600"><rect width="400" height="600" fill="#2f6f5e"/>` +
    `<text x="200" y="300" font-size="32" fill="#fff" text-anchor="middle" font-family="Georgia,serif">${esc(title.slice(0, 18))}</text>` +
    `<text x="200" y="540" font-size="20" fill="#fff" text-anchor="middle" font-family="Helvetica,Arial,sans-serif">${esc(by.slice(0, 24))}</text></svg>`
}

export const test = base.extend<Options & Fixtures>({
  scenario: ['populated', { option: true }],
  user: ['admin', { option: true }],
  theme: ['light', { option: true }],

  instance: async ({ scenario }, use, testInfo: TestInfo) => {
    const instance = await startInstance(scenario)
    await use(instance)
    if (testInfo.status !== testInfo.expectedStatus) {
      await testInfo.attach('bindery.log', { body: instance.log() || '(no output)', contentType: 'text/plain' })
    }
    await instance.stop()
  },

  baseURL: async ({ instance }, use) => use(instance.baseURL),
  colorScheme: async ({ theme }, use) => use(theme),

  storageState: async ({ instance, user, playwright }, use) => {
    if (user === 'anonymous' || instance.scenario === 'empty') return use(undefined)
    const api = await playwright.request.newContext({ baseURL: instance.baseURL })
    const credentials = user === 'admin' ? instance.admin : instance.requester
    const res = await api.post('/api/v1/auth/login', { data: credentials })
    if (!res.ok()) throw new Error(`sign in as ${user}: ${res.status()} ${await res.text()}`)
    const state = await api.storageState()
    await api.dispose()
    await use(state)
  },

  guard: [async ({ context, instance, theme }, use) => {
    const guard = new Guard()
    const external = new Set<string>()

    // Only when nothing is stored, so a theme the test picks in the UI survives a reload.
    // The script also runs in frames with an opaque origin, where storage throws.
    await context.addInitScript(t => { try { if (localStorage.getItem('bindery.theme') === null) localStorage.setItem('bindery.theme', t) } catch { /* no storage here */ } }, theme)

    // Nothing but the instance is reachable. Abort the request, remember it.
    await context.route(url => /^https?:$/.test(url.protocol) && url.origin !== instance.origin, route => {
      const url = route.request().url()
      external.add(url)
      guard.violations.push(`request to an external host: ${route.request().method()} ${url}`)
      return route.abort('blockedbyclient')
    })
    await context.route('**/api/v1/images?*', route => {
      const inner = new URL(new URL(route.request().url()).searchParams.get('url') ?? 'http://x.invalid/?')
      return route.fulfill({
        contentType: 'image/svg+xml',
        body: placeholder(inner.searchParams.get('title') ?? '', inner.searchParams.get('by') ?? ''),
      })
    })

    context.on('console', msg => {
      if (msg.type() !== 'error') return
      const text = msg.text()
      // The browser logs one of these for every failed load; the response and
      // requestfailed handlers below already count it, with the URL.
      if (text.startsWith('Failed to load resource')) return
      if (guard.consoleAllowed(text)) return
      guard.violations.push(`console.error on ${msg.page()?.url() ?? '?'}: ${text}`)
    })
    context.on('weberror', err => guard.violations.push(`uncaught exception: ${err.error().message}`))
    context.on('requestfailed', request => {
      const reason = request.failure()?.errorText ?? 'failed'
      // A navigation or a route change cancels what was in flight; that is the
      // browser tidying up, not a broken request.
      if (reason.includes('ERR_ABORTED') || external.has(request.url())) return
      if (guard.failureAllowed(request.url(), request.method(), reason)) return
      guard.violations.push(`request failed: ${request.method()} ${request.url()} (${reason})`)
    })
    context.on('response', response => {
      const status = response.status()
      if (status < 400) return
      const request = response.request()
      if (guard.responseAllowed(status, response.url(), request.method())) return
      guard.violations.push(`${status} from ${request.method()} ${response.url()}`)
    })

    await use(guard)
    expect(guard.violations, 'the browser reported errors (see the guard in tests/ux/lib/fixtures.ts)').toEqual([])
  }, { auto: true }],

  appPage: async ({ page }, use) => use(page),
})

export { expect }
