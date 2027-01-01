// Shared API core: base-url logic, CSRF state, the request()/uploadFile()
// helpers, and the ApiError class. This is the private foundation the domain
// modules (books.ts, authors.ts, …) build on. client.ts re-exports the public
// pieces of this module (ApiError, BINDERY_BASE, isNoDownloadClientError,
// initCSRF) so the historical import surface is unchanged.

import { clearAllDrafts } from '../util/draftStorage'
import { rememberCurrentPage } from '../util/returnPath'

// Path prefix injected by the backend at serve time (empty for root-mounted
// deploys). Read once at module load so all API calls and redirects use a
// consistent value throughout the session.
export const BINDERY_BASE: string = (window as unknown as { __BINDERY_BASE__?: string }).__BINDERY_BASE__ ?? ''
const BASE = `${BINDERY_BASE}/api/v1`

// Pages that render before the user is authenticated — reaching /auth/status
// will 401 in enabled mode before setup, which is expected, and we must not
// try to redirect to /login from the login/setup pages themselves.
const PUBLIC_PATHS = new Set([`${BINDERY_BASE}/login`, `${BINDERY_BASE}/setup`])

// CSRF double-submit token, fetched once on init and refreshed after login.
// Held in this single module so request()/uploadFile() and the auth methods
// (which mutate it via setCSRFToken/clearCSRFToken) all share one source of
// truth — preserving the original module-closure behaviour after the split.
let csrfToken = ''

// Read from the bindery_csrf cookie (set by GET /auth/csrf).
function readCSRFCookie(): string {
  const m = document.cookie.match(/(?:^|;\s*)bindery_csrf=([^;]+)/)
  return m ? decodeURIComponent(m[1]) : ''
}

// CSRF mutator used by the auth domain module after logout.
export function clearCSRFToken(): void {
  csrfToken = ''
}

export async function initCSRF(): Promise<void> {
  try {
    const res = await fetch(`${BASE}/auth/csrf`, {
      credentials: 'include',
      headers: { 'X-Requested-With': 'bindery-ui' },
    })
    if (res.ok) {
      const data = await res.json()
      csrfToken = data.csrfToken || readCSRFCookie()
    }
  } catch {
    // Non-fatal — mutations will fail with 403 if still missing.
  }
}

// Absolute URL for an API path, for the few places that hand a URL to the
// browser itself (a download anchor) instead of going through request().
export function apiURL(path: string): string {
  return `${BASE}${path}`
}

const SAFE_METHODS = new Set(['GET', 'HEAD', 'OPTIONS'])

// Error thrown for any non-OK API response. Carries the HTTP status and the
// parsed JSON body so callers can branch on structured fields (e.g. a 409
// rebind conflict exposing `force_required`). Stays an `Error` subclass with a
// human-readable `.message`, so callers that only read `.message` are
// unaffected.
// The message of the error request() throws while it sends the browser to the
// login page. Callers use it to keep showing a loading state instead of a
// failure that is about to be replaced by the redirect.
export const UNAUTHORIZED_MESSAGE = 'unauthorized'

export function isUnauthorizedMessage(message: string | null | undefined): boolean {
  return message === UNAUTHORIZED_MESSAGE
}

// True for an API answer that means "there is no such record": a 404, or the
// 400 the server gives a malformed id. A network failure or a 5xx is a
// different problem and must not read as "this record does not exist".
export function isNotFoundError(err: unknown): boolean {
  return err instanceof ApiError && (err.status === 404 || err.status === 400)
}

export class ApiError extends Error {
  status: number
  body: { error?: string; message?: string; [key: string]: unknown }

  constructor(status: number, body: { error?: string; message?: string; [key: string]: unknown }, fallback: string) {
    // Some endpoints report failures under `message` instead of `error`
    // (e.g. POST /grimmory/test) — without this fallback the user sees the
    // bare HTTP status text ("Bad Gateway") instead of the diagnostic (#1431).
    // The message is never empty: statusText is always '' over HTTP/2 and 3, so
    // a proxy's HTML error page would otherwise leave nothing, and callers that
    // test the message for truth would take the failure for a success.
    super(body?.error || body?.message || fallback || `HTTP ${status}`)
    this.name = 'ApiError'
    this.status = status
    this.body = body ?? {}
  }
}

// The code the backend puts on a "no enabled download client" 400
// (internal/api/queue.go, codeNoDownloadClient).
const NO_DOWNLOAD_CLIENT_CODE = 'no_download_client'

// True when an error is the backend's "no enabled download client configured"
// failure from a grab attempt (#959 / internal/api/queue.go), so a missing
// download client surfaces a contextual setup nudge instead of a raw error,
// independent of whether the library is empty (#968). Classified from the
// response (a 400 carrying the no_download_client code), not from the message
// text: the message names the protocol and the clients the user has, and the
// backend no longer relays upstream text in grab errors, so it is free to
// change wording.
export function isNoDownloadClientError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 400 && err.body.code === NO_DOWNLOAD_CLIENT_CODE
}

// True when an error is the backend's "no enabled download client is
// eligible" failure (internal/api/queue.go's noEligibleMediaTypeError) —
// every enabled, protocol-matched client has opted out of this release's
// media type (book/audiobook eligibility checkboxes). Distinct from
// isNoDownloadClientError: the fix here is enabling an existing client for
// this media type, not adding a new one.
export function isNoEligibleClientError(err: unknown): boolean {
  const msg = err instanceof Error ? err.message : ''
  return msg.includes('no enabled download client is eligible for')
}

export async function request<T>(path: string, options?: RequestInit): Promise<T> {
  // Merge caller-supplied headers on top of the defaults so we can't lose
  // the CSRF header if a caller passes their own `headers`.
  const headers = new Headers({
    'Content-Type': 'application/json',
    'X-Requested-With': 'bindery-ui',
  })
  const method = (options?.method ?? 'GET').toUpperCase()
  if (!SAFE_METHODS.has(method) && csrfToken) {
    headers.set('X-CSRF-Token', csrfToken)
  }
  if (options?.headers) {
    new Headers(options.headers).forEach((v, k) => headers.set(k, v))
  }
  const res = await fetch(`${BASE}${path}`, {
    credentials: 'include', // send + accept the session cookie
    ...options,
    headers,
  })
  if (res.status === 401 && !PUBLIC_PATHS.has(window.location.pathname)) {
    // Session expired or missing — punt to login. The router there will
    // bounce to /setup if no user exists yet.
    clearAllDrafts()
    rememberCurrentPage(BINDERY_BASE)
    window.location.href = `${BINDERY_BASE}/login`
    throw new Error(UNAUTHORIZED_MESSAGE)
  }
  if (!res.ok) {
    const err = await res.json().catch(() => ({ error: res.statusText }))
    throw new ApiError(res.status, err, res.statusText)
  }
  if (res.status === 204) return undefined as unknown as T
  return res.json()
}

// Upload a file (multipart/form-data). Omits Content-Type so the browser
// sets the boundary automatically, but still injects the CSRF token.
export async function uploadFile<T>(path: string, body: FormData): Promise<T> {
  const headers = new Headers({
    'X-Requested-With': 'bindery-ui',
  })
  if (csrfToken) {
    headers.set('X-CSRF-Token', csrfToken)
  }
  const res = await fetch(`${BASE}${path}`, {
    method: 'POST',
    credentials: 'include',
    headers,
    body,
  })
  if (res.status === 401 && !PUBLIC_PATHS.has(window.location.pathname)) {
    clearAllDrafts()
    rememberCurrentPage(BINDERY_BASE)
    window.location.href = `${BINDERY_BASE}/login`
    return Promise.reject(new Error('unauthenticated'))
  }
  if (!res.ok) {
    const data = await res.json().catch(() => ({ error: res.statusText }))
    throw new ApiError(res.status, data, `HTTP ${res.status}`)
  }
  return res.json() as Promise<T>
}
