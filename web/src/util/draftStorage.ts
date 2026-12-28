// Per-tab form drafts live in sessionStorage under this prefix (#4737). They
// can hold internal hostnames and paths, and sessionStorage survives a
// same-tab navigation to /login, so every sign-out path wipes them all.
export const DRAFT_PREFIX = 'bindery.draft.'

// Set when the session ends. Clearing storage is not enough on its own: the
// guard unmounts a part-filled form right after the wipe, and a form that
// flushes its draft on unmount would write it straight back. While locked,
// nothing may write a draft. A successful sign-in unlocks.
let locked = false

export function draftsLocked(): boolean {
  return locked
}

export function unlockDrafts(): void {
  locked = false
}

export function clearAllDrafts(): void {
  locked = true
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
