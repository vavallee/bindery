import { useSyncExternalStore } from 'react'

// Which optional nav entries this browser hides. It is a per browser choice,
// like the theme: it lives in localStorage, not on the account, so a phone and
// a desktop can differ. A hidden page stays reachable by its URL; only the
// link goes. Library, Activity, Settings and Users cannot be hidden, since
// they are how the rest of the app is reached.

export const NAV_HIDDEN_STORAGE_KEY = 'bindery.nav.hidden'

export const HIDABLE_NAV_KEYS = ['dashboard', 'import', 'calendar', 'discover'] as const
export type HidableNavKey = typeof HIDABLE_NAV_KEYS[number]

const CHANGE_EVENT = 'bindery:nav-hidden-change'

function isHidable(key: unknown): key is HidableNavKey {
  return typeof key === 'string' && (HIDABLE_NAV_KEYS as readonly string[]).includes(key)
}

function readRaw(): string {
  try {
    return localStorage.getItem(NAV_HIDDEN_STORAGE_KEY) ?? ''
  } catch {
    return ''
  }
}

// parseHidden reads the stored value, keeping only known hidable keys, so a
// stale or hand edited entry cannot hide Library or break the nav.
export function parseHidden(raw: string): Set<HidableNavKey> {
  if (!raw) return new Set()
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return new Set()
    return new Set(parsed.filter(isHidable))
  } catch {
    return new Set()
  }
}

export function getHiddenNavKeys(): Set<HidableNavKey> {
  return parseHidden(readRaw())
}

// setNavKeyHidden stores the choice and tells every subscriber, so the nav
// updates in place. Blocked storage is ignored; the event still fires, but
// the next read finds nothing stored and the nav stays as it was.
export function setNavKeyHidden(key: HidableNavKey, hidden: boolean): void {
  const next = getHiddenNavKeys()
  if (hidden) next.add(key)
  else next.delete(key)
  try {
    if (next.size === 0) localStorage.removeItem(NAV_HIDDEN_STORAGE_KEY)
    else localStorage.setItem(NAV_HIDDEN_STORAGE_KEY, JSON.stringify(HIDABLE_NAV_KEYS.filter(k => next.has(k))))
  } catch {
    // Private window or blocked site data: nothing to persist to.
  }
  window.dispatchEvent(new Event(CHANGE_EVENT))
}

function subscribe(onChange: () => void): () => void {
  // storage covers another tab of the same browser.
  const onStorage = (e: StorageEvent) => {
    if (e.key === null || e.key === NAV_HIDDEN_STORAGE_KEY) onChange()
  }
  window.addEventListener(CHANGE_EVENT, onChange)
  window.addEventListener('storage', onStorage)
  return () => {
    window.removeEventListener(CHANGE_EVENT, onChange)
    window.removeEventListener('storage', onStorage)
  }
}

// useHiddenNavKeys is the live hidden set. The snapshot is the raw stored
// string, which is stable between changes, and the set is parsed from it.
export function useHiddenNavKeys(): Set<HidableNavKey> {
  const raw = useSyncExternalStore(subscribe, readRaw, () => '')
  return parseHidden(raw)
}
