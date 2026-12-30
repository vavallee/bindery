// Helpers for the flows specs: arranging state through the API, so a test can
// start from a known place and then drive the real interface from there.
//
// Reads and writes go through the same session cookie and CSRF token a browser
// would use. A test uses these to set something up or to check what the server
// holds; what a person does is done through the page.
import { request, type APIRequestContext, type Browser, type Page } from '@playwright/test'
import type { Guard } from './fixtures.ts'
import type { Credentials, Instance } from './instance.ts'

export interface Api {
  get<T = unknown>(path: string): Promise<T>
  post<T = unknown>(path: string, data?: unknown): Promise<T>
  put<T = unknown>(path: string, data?: unknown): Promise<T>
  del(path: string): Promise<void>
  dispose(): Promise<void>
}

const HEADERS = { 'X-Requested-With': 'bindery-ui' }

/** Sign in over the API as the given account and return a small client. */
export async function apiAs(instance: Instance, who: 'admin' | 'requester' | Credentials = 'admin'): Promise<Api> {
  const credentials = who === 'admin' ? instance.admin : who === 'requester' ? instance.requester : who
  const ctx: APIRequestContext = await request.newContext({ baseURL: instance.baseURL, extraHTTPHeaders: HEADERS })
  const login = await ctx.post('/api/v1/auth/login', { data: credentials })
  if (!login.ok()) throw new Error(`sign in as ${credentials.username}: ${login.status()} ${await login.text()}`)
  const csrf = await ctx.get('/api/v1/auth/csrf')
  const token = ((await csrf.json()) as { csrfToken?: string }).csrfToken ?? ''
  const headers = { ...HEADERS, 'X-CSRF-Token': token }

  async function check(res: Awaited<ReturnType<APIRequestContext['get']>>, what: string) {
    if (!res.ok()) throw new Error(`${what}: ${res.status()} ${await res.text()}`)
    const text = await res.text()
    return text ? JSON.parse(text) : undefined
  }
  return {
    get: async path => check(await ctx.get(`/api/v1${path}`), `GET ${path}`),
    post: async (path, data) => check(await ctx.post(`/api/v1${path}`, { data, headers }), `POST ${path}`),
    put: async (path, data) => check(await ctx.put(`/api/v1${path}`, { data, headers }), `PUT ${path}`),
    del: async path => { await check(await ctx.delete(`/api/v1${path}`, { headers }), `DELETE ${path}`) },
    dispose: () => ctx.dispose(),
  }
}

/** Sign in through the sign in page, as a person would. */
export async function signInThroughPage(page: Page, credentials: Credentials): Promise<void> {
  await page.getByLabel('Username').fill(credentials.username)
  await page.getByLabel('Password').fill(credentials.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
}

/** The id of a seeded author or book, by the name the seed gave it. */
export function authorId(instance: Instance, name: string): number {
  const id = instance.manifest?.authors[name]
  if (id === undefined) throw new Error(`no seeded author called ${name}`)
  return id
}

export function bookId(instance: Instance, title: string): number {
  const id = instance.manifest?.books[title]
  if (id === undefined) throw new Error(`no seeded book called ${title}`)
  return id
}

/**
 * A page in a browser of its own, signed in through the sign in page. The test
 * runner gives `browser.newContext()` the same stored session as the test's own
 * page, so this one starts from an empty session on purpose.
 */
export async function personAs(browser: Browser, instance: Instance, who: Credentials): Promise<Page> {
  const context = await browser.newContext({ baseURL: instance.baseURL, storageState: { cookies: [], origins: [] }, colorScheme: 'light' })
  const page = await context.newPage()
  await page.goto('/login')
  await signInThroughPage(page, who)
  await page.getByRole('navigation').first().waitFor()
  return page
}

/** An empty browser, not signed in, for tests that watch what the app remembers. */
export async function freshBrowser(browser: Browser, instance: Instance): Promise<Page> {
  const context = await browser.newContext({ baseURL: instance.baseURL, storageState: { cookies: [], origins: [] }, colorScheme: 'light' })
  return context.newPage()
}

/**
 * The add dialog reads nine settings that a new install has never saved, and
 * the server answers each with 404. The page treats that as "unset", so the
 * 404s are expected noise from the dialog, allowed here with the reason.
 */
export function allowUnsetSettings(guard: Guard): void {
  guard.allowResponse({ reason: 'the add dialog reads settings a new install has not saved; 404 means unset', status: 404, url: /\/api\/v1\/setting\// })
}

/** Every author, whatever shape the list endpoint answers in. */
export async function allAuthors(api: Api): Promise<Array<{ id: number; authorName: string; monitored: boolean; monitorMode?: string }>> {
  const res = await api.get<unknown>('/author?limit=500')
  return Array.isArray(res) ? res : ((res as { items: never[] }).items ?? [])
}
