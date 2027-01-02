import { createContext, useContext, useEffect, useRef, useState, ReactNode, useCallback } from 'react'
import { beginSignOut } from '../util/sessionEnded'
import { clearAllDrafts, draftEpoch, draftOwnerFor, unlockDrafts } from '../util/draftStorage'
import { forgetReturnPathForSignOut } from '../util/returnPath'
import { api, BINDERY_BASE, AuthStatus, initCSRF } from '../api/client'

// The three user roles the backend knows (internal/auth/roles.go).
export type UserRole = 'admin' | 'user' | 'requester'

interface AuthContextValue {
  status: AuthStatus | null
  loading: boolean
  isAdmin: boolean
  // role is null until the status has loaded, or when the backend reported
  // a role this build does not know.
  role: UserRole | null
  // A requester browses a read only library and asks for books; every other
  // screen is closed to them server side, so the UI does not offer it.
  isRequester: boolean
  // statusError is true when the last status check failed (a server error
  // or no answer). The previous status is kept: a failed check is not a
  // logout, and only an answer of authenticated=false (or a 401) signs out.
  statusError: boolean
  refresh: () => Promise<void>
  logout: () => Promise<void>
}

const AuthContext = createContext<AuthContextValue | null>(null)

function parseRole(role: string | undefined): UserRole | null {
  return role === 'admin' || role === 'user' || role === 'requester' ? role : null
}

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<AuthStatus | null>(null)
  const [loading, setLoading] = useState(true)
  const [statusError, setStatusError] = useState(false)

  const refreshSeq = useRef(0)

  const refresh = useCallback(async () => {
    const seq = ++refreshSeq.current
    const epoch = draftEpoch()
    try {
      const s = await api.authStatus()
      // Signed out (or session expired): the next person on this tab must not
      // see the previous one's form drafts. Auth mode 'disabled' has no sign-out.
      if (!s.authenticated && s.mode !== 'disabled') clearAllDrafts()
      // Only the answer to the newest check may unlock, and only if nothing
      // wiped the drafts while it was in flight (a logout click or a 401). The
      // drafts then belong to the user this answer names.
      else if (seq === refreshSeq.current) unlockDrafts(draftOwnerFor(s.username), epoch)
      setStatus(s)
      setStatusError(false)
      // Re-hydrate CSRF token after page reload: authLogin() calls initCSRF,
      // but a subsequent reload keeps the session cookie without the token
      // in JS memory, so mutating requests would 403 until the next login.
      if (s.authenticated) {
        await initCSRF()
      }
    } catch {
      // Keep whatever status we had. Clearing it here sent a signed in user
      // to the login page whenever one status check failed: a server error,
      // a dropped connection, or a request the browser aborted. A real
      // logout arrives as authenticated=false or a 401, which request()
      // already turns into a redirect.
      setStatusError(true)
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => { refresh() }, [refresh])

  useEffect(() => {
    const onVisible = () => { if (document.visibilityState === 'visible') refresh() }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [refresh])

  const logout = useCallback(async () => {
    beginSignOut()
    clearAllDrafts()
    forgetReturnPathForSignOut()
    try { await api.authLogout() } catch { /* ignore — we're clearing state anyway */ }
    await refresh()
    clearAllDrafts()
    window.location.href = `${BINDERY_BASE}/login`
  }, [refresh])

  const role = parseRole(status?.role)
  const isAdmin = role === 'admin'
  const isRequester = role === 'requester'

  return (
    <AuthContext.Provider value={{ status, loading, isAdmin, role, isRequester, statusError, refresh, logout }}>
      {children}
    </AuthContext.Provider>
  )
}

export function useAuth() {
  const ctx = useContext(AuthContext)
  if (!ctx) throw new Error('useAuth must be used inside <AuthProvider>')
  return ctx
}

// useIsAdmin gates controls whose endpoints are admin only, such as every
// series change (#468), so other users are not offered a button that answers
// 403. Like useIsRequester it also serves components rendered outside the
// provider (isolated tests), where the answer is true: the full controls they
// were written for. The server enforces the role either way.
export function useIsAdmin(): boolean {
  return useContext(AuthContext)?.isAdmin ?? true
}

// useIsRequester is for components that also render outside the provider
// (in isolated tests, for one): with no provider the answer is false, which
// keeps the full add flow they were written for.
export function useIsRequester(): boolean {
  return useContext(AuthContext)?.isRequester ?? false
}
