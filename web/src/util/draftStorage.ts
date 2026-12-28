import { useSyncExternalStore } from 'react'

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
  // Every draft left by anyone else goes now, not when a form next reads it:
  // the first owner known after a page load (a proxy sign in is a full
  // navigation, so nothing in memory remembers the previous user) and a
  // different user without a signed out status in between.
  removeDrafts(nextOwner)
  setOwner(nextOwner)
  locked = false
  return true
}

export function clearAllDrafts(): void {
  locked = true
  epoch++
  removeDrafts(null)
  setOwner(null)
}

// Forms follow the owner: one that was filled in by a previous owner must not
// save, and must not stay on screen, for the next.
const listeners = new Set<() => void>()

function setOwner(next: string | null): void {
  if (owner === next) return
  owner = next
  listeners.forEach(fn => fn())
}

function subscribe(fn: () => void): () => void {
  listeners.add(fn)
  return () => { listeners.delete(fn) }
}

export function useDraftOwner(): string | null {
  return useSyncExternalStore(subscribe, draftOwner)
}

function storedOwner(raw: string | null): unknown {
  try {
    const o: unknown = JSON.parse(raw ?? '')
    return o && typeof o === 'object' ? (o as Record<string, unknown>).owner : undefined
  } catch {
    return undefined
  }
}

// Removes every draft, or with `keep` every draft that does not name that owner.
function removeDrafts(keep: string | null): void {
  try {
    const keys: string[] = []
    for (let i = 0; i < sessionStorage.length; i++) {
      const k = sessionStorage.key(i)
      if (k && k.startsWith(DRAFT_PREFIX)) keys.push(k)
    }
    keys.forEach(k => {
      if (keep === null || storedOwner(sessionStorage.getItem(k)) !== keep) sessionStorage.removeItem(k)
    })
  } catch {
    // Storage unavailable: nothing was written, so nothing to clear.
  }
}
