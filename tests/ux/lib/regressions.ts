// Helpers for the v1.58.1 regression specs: set up a state the seed lacks
// through the app's own API, from inside the signed in browser context.
import type { Page, APIRequestContext } from '@playwright/test'
import type { Guard } from './fixtures.ts'

export interface Api {
  get(path: string): Promise<any>
  post(path: string, data?: unknown): Promise<any>
  put(path: string, data?: unknown): Promise<any>
  del(path: string): Promise<void>
}

/**
 * An API client that shares the page's session cookie, so it acts as the same
 * signed in user. Mutations carry the CSRF token the way the web app does.
 */
export async function apiFor(page: Page): Promise<Api> {
  const request: APIRequestContext = page.request
  const res = await request.get('/api/v1/auth/csrf', { headers: { 'X-Requested-With': 'bindery-ui' } })
  if (!res.ok()) throw new Error(`csrf: ${res.status()}`)
  const csrf = ((await res.json()) as { csrfToken: string }).csrfToken
  const headers = { 'X-Requested-With': 'bindery-ui', 'X-CSRF-Token': csrf }
  const check = async (r: Awaited<ReturnType<APIRequestContext['get']>>, what: string) => {
    if (!r.ok()) throw new Error(`${what}: ${r.status()} ${await r.text()}`)
    const text = await r.text()
    return text ? JSON.parse(text) : undefined
  }
  return {
    get: async p => check(await request.get(`/api/v1${p}`, { headers }), `GET ${p}`),
    post: async (p, data) => check(await request.post(`/api/v1${p}`, { headers, data }), `POST ${p}`),
    put: async (p, data) => check(await request.put(`/api/v1${p}`, { headers, data }), `PUT ${p}`),
    del: async p => { await check(await request.delete(`/api/v1${p}`, { headers }), `DELETE ${p}`) },
  }
}

/** Change fields of a book. The handler reads only the fields it is sent. */
export function updateBook(api: Api, id: number, changes: Record<string, unknown>): Promise<any> {
  return api.put(`/book/${id}`, changes)
}

/**
 * Answer the two metadata searches the Add to library dialog makes, so the
 * dialog works with no provider reachable. `authors` are what the author
 * search returns; `skipped` names providers the book search reports as not
 * searched (for example 'hardcover').
 */
export async function mockMetadataSearch(
  page: Page,
  opts: { authors?: Array<{ foreignAuthorId: string; authorName: string }>; skipped?: string[] } = {},
): Promise<{ searches: string[] }> {
  const searches: string[] = []
  await page.route('**/api/v1/search/author?*', route => {
    searches.push(new URL(route.request().url()).searchParams.get('term') ?? '')
    return route.fulfill({
      json: (opts.authors ?? []).map((a, i) => ({
        id: 0, sortName: a.authorName, description: '', imageUrl: '', disambiguation: '', ratingsCount: 0,
        averageRating: 0, monitored: false, ...a, foreignAuthorId: a.foreignAuthorId || `OL${i}A`,
      })),
    })
  })
  await page.route('**/api/v1/search/book?*', route => route.fulfill({
    json: { results: [], providers: { answered: ['openlibrary'], failed: [], failedReasons: {}, skipped: opts.skipped ?? [] } },
  }))
  return { searches }
}

/** Widths where the earlier layout bugs showed. */
export const narrowPhones = [
  { name: 'phone-small', width: 360, height: 740 },
  { name: 'android-small', width: 375, height: 667 },
] as const

/**
 * A setting nobody has saved answers 404, and the Add to library dialog and
 * the Storage tab read several on a fresh install. The browser reports each as
 * a failed request. These are expected, so a spec that opens either says so.
 */
export function allowUnsetSettings(guard: Guard): void {
  guard.allowResponse({ reason: 'an unset setting is a 404 from the settings API on a fresh install', status: 404, url: '/api/v1/setting/', method: 'GET' })
  guard.allowResponse({ reason: 'a library that was never scanned has no scan status', status: 404, url: '/api/v1/library/scan/status', method: 'GET' })
}
