// Where to go after signing in (#4790): the page that was asked for, or the
// one that was open when the session ended.
//
// Paths here are router paths, without BINDERY_URL_BASE. They are only ever
// handed to the router, which puts the base back in front, and never to
// window.location. Every path is checked again when it is read, because
// history state and sessionStorage are not trusted input.
//
// AuthGuard carries the path in router state. The two redirects that load a
// whole new page, a 401 from the API and the round trip through an OIDC
// provider, keep it in sessionStorage instead.

const KEY_PREFIX = 'bindery.returnTo'

// As long as the server keeps an OIDC sign in open (oidcFlowMaxAge).
const SSO_MAX_AGE_MS = 10 * 60 * 1000

// First path segments that are no place to return to: the sign in pages
// themselves and the server's own endpoints.
const NOT_A_PAGE = new Set(['login', 'setup', 'api', 'opds'])

interface StoredReturn {
  path: string
  // Set when the user left for an OIDC provider.
  ssoAt?: number
}

// A deliberate sign out must not send the next person to the page the last
// one was on. Stays set until the page load that ends the sign out.
let signingOut = false

// Two installs on one origin share sessionStorage, so each base has its key.
function storageKey(): string {
  const base = (window as unknown as { __BINDERY_BASE__?: string }).__BINDERY_BASE__ ?? ''
  return KEY_PREFIX + base
}

function hasControlChar(s: string): boolean {
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i)
    if (c < 0x20 || c === 0x7f) return true
  }
  return false
}

// safeReturnPath returns `value` as a path inside this app, or null when it
// could lead anywhere else or back to the sign in pages.
export function safeReturnPath(value: unknown): string | null {
  if (typeof value !== 'string' || !value.startsWith('/')) return null
  // Browsers drop tabs and newlines from a URL and read a backslash as a
  // slash, so "/\t/host" and "/\host" both mean "//host".
  if (value.includes('\\') || value.includes(' ') || hasControlChar(value)) return null

  let url: URL
  let decoded: string
  try {
    url = new URL(value, window.location.origin)
    decoded = decodeURIComponent(url.pathname)
  } catch {
    return null
  }
  if (url.origin !== window.location.origin) return null
  // "/.//host" resolves to the path "//host", which leaves the origin once
  // it is used on its own.
  if (decoded.startsWith('//') || decoded.includes('\\') || hasControlChar(decoded)) return null
  if (NOT_A_PAGE.has(decoded.split('/')[1].toLowerCase())) return null

  return url.pathname + url.search + url.hash
}

export function pathOf(location: { pathname: string; search: string; hash: string }): string {
  return location.pathname + location.search + location.hash
}

// The router state AuthGuard sends along to /login. Always present, so an
// older path left in storage cannot win over this one.
export function returnState(location: { pathname: string; search: string; hash: string }): { returnTo: string } {
  return { returnTo: signingOut ? '/' : (safeReturnPath(pathOf(location)) ?? '/') }
}

function readStored(): StoredReturn | null {
  try {
    const raw: unknown = JSON.parse(sessionStorage.getItem(storageKey()) ?? 'null')
    if (!raw || typeof raw !== 'object') return null
    const { path, ssoAt } = raw as Record<string, unknown>
    const safe = safeReturnPath(path)
    if (!safe || safe === '/') return null
    return typeof ssoAt === 'number' ? { path: safe, ssoAt } : { path: safe }
  } catch {
    return null
  }
}

function store(path: string | null, ssoAt?: number): void {
  try {
    const safe = signingOut ? null : safeReturnPath(path)
    if (!safe || safe === '/') sessionStorage.removeItem(storageKey())
    else sessionStorage.setItem(storageKey(), JSON.stringify({ path: safe, ssoAt }))
  } catch {
    // Storage unavailable: signing in opens the library, as it used to.
  }
}

// Where the sign in page sends the user once they are signed in.
export function returnPathFor(state: unknown): string {
  if (state && typeof state === 'object' && 'returnTo' in state) {
    return safeReturnPath((state as { returnTo: unknown }).returnTo) ?? '/'
  }
  return readStored()?.path ?? '/'
}

// Called before a 401 loads the sign in page. `base` is BINDERY_URL_BASE.
export function rememberCurrentPage(base: string): void {
  const { pathname, search, hash } = window.location
  if (base && pathname !== base && !pathname.startsWith(`${base}/`)) {
    store(null)
    return
  }
  store((pathname.slice(base.length) || '/') + search + hash)
}

// Called when the user leaves for an OIDC provider, whose callback lands on
// the root of the app.
export function rememberForSso(path: string): void {
  store(path, Date.now())
}

// The page to continue to after coming back from an OIDC provider.
export function ssoReturnPath(): string | null {
  const stored = readStored()
  if (stored?.ssoAt === undefined) return null
  const age = Date.now() - stored.ssoAt
  return age >= 0 && age <= SSO_MAX_AGE_MS ? stored.path : null
}

// The user is inside the app, so nothing is left to return to.
export function forgetReturnPath(): void {
  store(null)
}

export function forgetReturnPathForSignOut(): void {
  signingOut = true
  store(null)
}
