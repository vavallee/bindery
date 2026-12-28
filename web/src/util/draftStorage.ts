// Per-tab form drafts live in sessionStorage under this prefix (#4737). They
// can hold internal hostnames and paths, and sessionStorage survives a
// same-tab navigation to /login, so every sign-out path wipes them all.
export const DRAFT_PREFIX = 'bindery.draft.'

export function clearAllDrafts(): void {
  try {
    const keys: string[] = []
    for (let i = 0; i < sessionStorage.length; i++) {
      const k = sessionStorage.key(i)
      if (k && k.startsWith(DRAFT_PREFIX)) keys.push(k)
    }
    keys.forEach(k => sessionStorage.removeItem(k))
  } catch {
    // Storage unavailable: nothing was written, so nothing to clear.
  }
}
