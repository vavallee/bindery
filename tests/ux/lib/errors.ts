// Helpers for the error and data extreme specs: make the server fail on
// purpose, create awkward records through the API, and measure what a person
// would notice (layout shift, overlap, injected script).
import type { Page, Route, Request } from '@playwright/test'
import type { Guard } from './fixtures.ts'
import type { Instance } from './instance.ts'

/** How the server misbehaves. `network` drops the connection, `hang` never answers. */
export type Failure = '500' | '401' | '403' | '404' | '409' | '422' | 'network' | 'hang'

const API = '/api/v1'

/** The API path of a request, without the prefix and with the query string. */
export function apiPath(url: string): string {
  const u = new URL(url)
  return u.pathname.replace(new RegExp(`^${API}`), '') + u.search
}

export interface Fault {
  /** Stop failing: later requests reach the server again. */
  clear(): Promise<void>
  /** The requests that were answered with the fault, in order. */
  readonly hits: Request[]
}

/**
 * Answer matching API requests with a fault. `match` is tested against the API
 * path with its query string (`/author?limit=24`), `method` defaults to GET.
 * The guard is told the failure is expected, with the reason.
 */
export async function fail(
  page: Page, guard: Guard, match: RegExp | string, mode: Failure,
  opts: { method?: string; message?: string } = {},
): Promise<Fault> {
  const method = (opts.method ?? 'GET').toUpperCase()
  const test = (p: string) => (typeof match === 'string' ? p === match || p.startsWith(`${match}?`) : match.test(p))
  const hits: Request[] = []
  const handler = async (route: Route) => {
    hits.push(route.request())
    switch (mode) {
      case 'hang': return // never answered: the page has to cope
      case 'network': return route.abort('failed')
      default: {
        const status = Number(mode)
        const message = opts.message ?? (status === 500 ? 'internal server error' : `injected ${status}`)
        return route.fulfill({ status, contentType: 'application/json', body: JSON.stringify({ error: message }) })
      }
    }
  }
  const predicate = (url: URL) => url.pathname.startsWith(API) && test(apiPath(url.href))
  const wrapped = async (route: Route) => {
    if (route.request().method() !== method) return route.fallback()
    return handler(route)
  }
  await page.route(predicate, wrapped)

  const reason = `the test makes ${method} ${String(match)} answer ${mode}`
  if (/^\d+$/.test(mode)) guard.allowResponse({ reason, status: Number(mode), method })
  // A page that logs the failure it caught is doing its job; what it shows is asserted.
  // Only the text this fault produces is allowed: the server message injected above, or the
  // browser's text for a dropped connection. Any other console error still fails the test.
  if (mode === 'network') allowLoggedFailure(guard, reason, ['Failed to fetch'])
  else if (/^\d+$/.test(mode)) allowLoggedFailure(guard, reason, [opts.message ?? (mode === '500' ? 'internal server error' : `injected ${mode}`)])
  if (mode === 'network') guard.allowRequestFailed({ reason, method })

  return {
    hits,
    clear: () => page.unroute(predicate, wrapped),
  }
}

const ESCAPE = /[.*+?^${}()|[\]\\]/g

/**
 * Allow the console.error a page writes for one error it caught. `messages` are the exact texts
 * that error carries (the server's message, or the browser's "Failed to fetch"); a console error
 * with any other text still fails the test. At least one message is required.
 */
export function allowLoggedFailure(guard: Guard, reason: string, messages: string[]): void {
  const parts = messages.filter(Boolean).map(e => e.replace(ESCAPE, '\\$&'))
  if (!parts.length) throw new Error('allowLoggedFailure needs the message the page logs')
  guard.allowConsole({ reason, message: new RegExp(parts.join('|'), 'i') })
}

/** Text that a person reads on the page's main area, collapsed. */
export async function mainText(page: Page): Promise<string> {
  return (await page.locator('main').innerText()).replace(/\s+/g, ' ').trim()
}

/** What must never be the explanation of a failure. */
export const STACK_TRACE = /\bat [\w$.<>]+ \(|\.tsx?:\d+|TypeError|ReferenceError|Unexpected token|\[object Object\]|undefined|NaN/

/**
 * Start recording layout shifts. Returns a reader for the sum of the shift
 * values that did not follow recent input, which is the cumulative layout shift.
 */
export async function watchLayoutShift(page: Page): Promise<() => Promise<number>> {
  await page.addInitScript(() => {
    const w = window as unknown as { __cls: number }
    w.__cls = 0
    // The page footer sits under whatever the page lists, so it moves whenever the list grows.
    // That is the list growing, not the page jumping under a reader, so it is not measured.
    document.addEventListener('DOMContentLoaded', () => {
      const style = document.createElement('style')
      style.textContent = 'footer { display: none !important; }'
      document.head.appendChild(style)
    })
    try {
      new PerformanceObserver(list => {
        for (const e of list.getEntries() as unknown as Array<{ value: number; hadRecentInput: boolean }>) {
          if (!e.hadRecentInput) w.__cls += e.value
        }
      }).observe({ type: 'layout-shift', buffered: true })
    } catch { /* not supported */ }
  })
  return () => page.evaluate(() => (window as unknown as { __cls: number }).__cls)
}

/** Count of dialogs the page opened (alert, confirm, prompt). Script that runs shows up here. */
export function watchDialogs(page: Page): { messages: string[] } {
  const messages: string[] = []
  page.on('dialog', d => { messages.push(`${d.type()}: ${d.message()}`); void d.dismiss() })
  return { messages }
}

/** Create a record through the app's own API as the signed in admin. Throws on a non 2xx. */
export async function apiCall<T = unknown>(
  page: Page, instance: Instance, method: string, path: string, data?: unknown,
): Promise<T> {
  const csrf = await page.context().request.get(`${instance.baseURL}${API}/auth/csrf`, { headers: { 'X-Requested-With': 'bindery-ui' } })
  const token = ((await csrf.json()) as { csrfToken?: string }).csrfToken ?? ''
  const res = await page.context().request.fetch(`${instance.baseURL}${API}${path}`, {
    method,
    data,
    headers: { 'X-Requested-With': 'bindery-ui', 'X-CSRF-Token': token, 'Content-Type': 'application/json' },
  })
  if (!res.ok()) throw new Error(`${method} ${path}: ${res.status()} ${await res.text()}`)
  return (res.status() === 204 ? undefined : await res.json()) as T
}

/** Elements whose text spills over a neighbour on the page, as `a overlaps b`. */
export async function findOverflowingText(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const problems: string[] = []
    const vw = document.documentElement.clientWidth
    for (const el of Array.from(document.querySelectorAll<HTMLElement>('main *'))) {
      if (el.children.length) continue
      const text = el.textContent?.trim()
      if (!text) continue
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0) continue
      const style = getComputedStyle(el)
      // Text that is clipped on purpose (ellipsis, scroll container) is fine.
      if (r.right > vw + 1 && style.overflow === 'visible' && !el.closest('[class*="overflow-x"]')) {
        problems.push(`"${text.slice(0, 40)}" ends at ${Math.round(r.right)} of ${vw}`)
      }
    }
    return problems
  })
}
