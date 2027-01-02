import { DRAFT_PREFIX, draftOwner, draftsLocked } from '../../util/draftStorage'

// Draft of the "add download client" form, kept in sessionStorage so that
// navigating away and back does not throw away what was typed (#4737).
//
// Only plain text and toggle fields are stored. The credential fields (API
// key, password, usernames, proxy credentials) are deliberately absent from the
// shape, so they can never be written by mistake and always come back empty.

const STORAGE_KEY = `${DRAFT_PREFIX}downloadClient.add`
// 2: fields pass an allowlist and the draft names its owner. Anything written
// by version 1 is discarded on load.
const VERSION = 2

export const CLIENT_TYPES = ['sabnzbd', 'nzbget', 'qbittorrent', 'transmission', 'deluge', 'rtorrent', 'slskd'] as const
export type ClientType = (typeof CLIENT_TYPES)[number]

export interface ClientDraft {
  name: string
  type: ClientType
  host: string
  port: string
  useSSL: boolean
  urlBase: string
  category: string
  categoryAudiobook: string
  enabledForBooks: boolean
  enabledForAudiobooks: boolean
  priority: string
  pathRemap: string
  removeOnImport: boolean
}

export const DEFAULT_DRAFT: ClientDraft = {
  name: 'SABnzbd',
  type: 'sabnzbd',
  host: '',
  port: '8080',
  useSSL: false,
  urlBase: '',
  category: 'books',
  categoryAudiobook: '',
  enabledForBooks: true,
  enabledForAudiobooks: true,
  priority: '0',
  pathRemap: '',
  removeOnImport: false,
}

const STRING_KEYS = ['name', 'host', 'port', 'urlBase', 'category', 'categoryAudiobook', 'priority', 'pathRemap'] as const
const BOOL_KEYS = ['useSSL', 'enabledForBooks', 'enabledForAudiobooks', 'removeOnImport'] as const

export const TYPE_DEFAULTS: Record<ClientType, { name: string; port: string }> = {
  sabnzbd: { name: 'SABnzbd', port: '8080' },
  nzbget: { name: 'NZBGet', port: '6789' },
  qbittorrent: { name: 'qBittorrent', port: '8080' },
  transmission: { name: 'Transmission', port: '9091' },
  deluge: { name: 'Deluge', port: '8112' },
  rtorrent: { name: 'rTorrent', port: '8080' },
  slskd: { name: 'slskd', port: '5030' },
}

// A draft only counts when something differs from a fresh form of the SAME
// type. Picking a type rewrites the name and port, which is not work worth
// keeping or reopening the form for, but any typed name, host, port, category
// or other change is.
export function isPristine(d: ClientDraft): boolean {
  const base: ClientDraft = { ...DEFAULT_DRAFT, type: d.type, ...TYPE_DEFAULTS[d.type] }
  return (Object.keys(base) as (keyof ClientDraft)[]).every(k => k === 'type' || d[k] === base[k])
}

// What may be written to storage (#4737). Earlier versions tried to cut
// credentials out of typed text by parsing it, and every review found another
// shape that survived. Nothing is parsed or repaired here: a field is stored
// only when the whole value passes an allowlist, and is stored as "" when it
// does not. A dropped field simply comes back empty.

// No field of this form needs more than a few dozen characters.
export const MAX_FIELD_LENGTH = 300

// A plain address: optional http:// or https://, a host name (ASCII letters,
// digits, dots, hyphens, underscores) or a bracketed IPv6 literal with an
// optional %zone, an optional :port of 1 to 5 digits, an optional path of
// unreserved characters. No "@", "?", "#",
// backslash, whitespace or second scheme can match, and "http://admin:S3cr3t"
// does not either, because what follows the colon must be digits. Every
// character has exactly one place it can match, so the test is linear. The
// classes are spelled out rather than using the i flag so that no non ASCII
// letter can fold into them.
export const PLAIN_ADDRESS = /^(?:[Hh][Tt][Tt][Pp][Ss]?:\/\/)?(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+(?:%[A-Za-z0-9._-]+)?\])(?::[0-9]{1,5})?(?:\/[A-Za-z0-9._~%/-]*)?$/

// URL base may also be only a path: "/sabnzbd", "sab/api", "my_sab".
export const PLAIN_PATH = /^[A-Za-z0-9._~%/-]+$/

const DIGITS = /^[0-9]*$/

function hasControlChar(v: string): boolean {
  for (let i = 0; i < v.length; i++) {
    const c = v.charCodeAt(i)
    if (c < 0x20 || (c >= 0x7f && c <= 0x9f)) return true
  }
  return false
}

type StringKey = (typeof STRING_KEYS)[number]

// The value to store for one text field: the value itself (trimmed, for the
// two address fields) or "".
export function storableField(key: StringKey, value: string): string {
  if (value.length > MAX_FIELD_LENGTH) return ''
  if (key === 'host' || key === 'urlBase') {
    const v = value.trim()
    if (PLAIN_ADDRESS.test(v)) return v
    return key === 'urlBase' && PLAIN_PATH.test(v) ? v : ''
  }
  if (key === 'port' || key === 'priority') return DIGITS.test(value) ? value : ''
  // Free text. An "@" or a URL scheme is how a pasted login looks, and "?" or
  // "#" is how a pasted API URL looks.
  if (value.includes('@') || value.includes('://') || value.includes('?') || value.includes('#')) return ''
  return hasControlChar(value) ? '' : value
}

export function loadClientDraft(): ClientDraft | null {
  try {
    // Nobody to give a draft to yet. It is not removed for that: the status
    // check that names the owner may simply not have answered, and that
    // answer removes whatever belongs to someone else.
    const owner = draftOwner()
    if (owner === null) return null
    const raw = sessionStorage.getItem(STORAGE_KEY)
    if (!raw) return null
    const out = parseDraft(raw, owner)
    // A draft from an older build, for another user, or unreadable is of no
    // use to anyone: remove it instead of leaving it in the tab.
    if (!out) sessionStorage.removeItem(STORAGE_KEY)
    return out
  } catch {
    // Blocked storage: behave as if there is no draft.
    return null
  }
}

function parseDraft(raw: string, owner: string): ClientDraft | null {
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return null
  }
  if (!parsed || typeof parsed !== 'object') return null
  const o = parsed as Record<string, unknown>
  if (o.v !== VERSION) return null
  // The draft belongs to whoever typed it.
  if (o.owner !== owner) return null
  const out: ClientDraft = { ...DEFAULT_DRAFT }
  if (!CLIENT_TYPES.includes(o.type as ClientType)) return null
  out.type = o.type as ClientType
  for (const k of STRING_KEYS) {
    const v = o[k]
    if (typeof v !== 'string') return null
    // The same rule on the way out, so storage edited by hand restores nothing
    // the form would not have stored.
    out[k] = storableField(k, v)
  }
  for (const k of BOOL_KEYS) {
    if (typeof o[k] !== 'boolean') return null
    out[k] = o[k] as boolean
  }
  return out
}

// `formOwner` is the draft owner the form saw when it mounted. The values in
// `d` were typed for that owner, so nothing is written once the owner is
// someone else, or while there is none.
export function saveClientDraft(d: ClientDraft, formOwner: string | null): void {
  try {
    if (draftsLocked()) return
    if (formOwner === null || draftOwner() !== formOwner) return
    const kept: ClientDraft = { ...d }
    for (const k of STRING_KEYS) kept[k] = storableField(k, d[k])
    // Pristine before or after the allowlist: nothing worth keeping.
    if (isPristine(d) || isPristine(kept)) {
      sessionStorage.removeItem(STORAGE_KEY)
      return
    }
    const stored: Record<string, unknown> = { v: VERSION, owner: formOwner, type: d.type }
    for (const k of STRING_KEYS) stored[k] = kept[k]
    for (const k of BOOL_KEYS) stored[k] = d[k]
    sessionStorage.setItem(STORAGE_KEY, JSON.stringify(stored))
  } catch {
    // Quota exceeded or storage blocked. The draft is a convenience only.
  }
}

export function clearClientDraft(): void {
  try {
    sessionStorage.removeItem(STORAGE_KEY)
  } catch {
    // Nothing to clear if storage is unavailable.
  }
}
