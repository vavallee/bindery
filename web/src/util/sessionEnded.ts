// Remembers, across the full page navigation to /login, that a 401 ended the
// session, so the sign in page can say why. It is a sessionStorage flag rather
// than a query parameter: the address stays plain /login.
const KEY = 'bindery:session-ended'

export function markSessionEnded(): void {
  try { window.sessionStorage.setItem(KEY, '1') } catch { /* storage unavailable: no explanation, same as before */ }
}

export function sessionEndedPending(): boolean {
  try { return window.sessionStorage.getItem(KEY) === '1' } catch { return false }
}

export function clearSessionEnded(): void {
  try { window.sessionStorage.removeItem(KEY) } catch { /* nothing to clear */ }
}
