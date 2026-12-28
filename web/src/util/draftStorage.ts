// Per-tab form drafts live in sessionStorage under this prefix (#4737). They
// can hold internal hostnames and paths, and sessionStorage survives a
// same-tab navigation to /login, so every sign-out path wipes them all.
export const DRAFT_PREFIX = 'bindery.draft.'

// Set when the session ends. Clearing storage is not enough on its own: the
// guard unmounts a part-filled form right after the wipe, and a form that
// flushes its draft on unmount would write it straight back. While locked,
// nothing may write a draft. A successful sign-in unlocks.
let locked = false

// Who the drafts in this tab belong to: null until an auth status says, and
// again after every wipe. A draft records its owner and is only given back to
// the same one, because not every change of user shows this tab a signed out
// status (proxy sign in, or signing out and in again in another tab).
let owner: string | null = null

// Counts wipes. An unlock must name the count it saw before its status request
// went out, so an "authenticated" answer that was already in flight when the
// session ended cannot unlock.
let epoch = 0

// Owner when there is nobody to name: auth mode disabled, or a trusted bypass
// that signs nobody in. A user name is always prefixed, so no account can be
// called this.
export const NO_USER_OWNER = 'anonymous'

export function draftOwnerFor(username: string | undefined): string {
  return username ? `user:${username}` : NO_USER_OWNER
}

export function draftsLocked(): boolean {
  return locked
}

export function draftOwner(): string | null {
  return owner
}

export function draftEpoch(): number {
  return epoch
}

// Returns false, and changes nothing, when a wipe happened after `since` was read.
export function unlockDrafts(nextOwner: string, since: number = epoch): boolean {
  if (since !== epoch) return false
  // A different user without a signed out status in between.
  if (owner !== null && owner !== nextOwner) removeAll()
  owner = nextOwner
  locked = false
  return true
}

export function clearAllDrafts(): void {
  locked = true
  owner = null
  epoch++
  removeAll()
}

function removeAll(): void {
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
