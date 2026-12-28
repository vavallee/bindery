// Draft of the "add download client" form, kept in sessionStorage so that
// navigating away and back does not throw away what was typed (#4737).
//
// Only plain text and toggle fields are stored. Anything that identifies or
// authenticates a user (API key, password, usernames, proxy credentials) is
// deliberately absent from the shape, so it can never be written by mistake and
// always comes back empty.

const STORAGE_KEY = 'bindery.draft.downloadClient.add'
const VERSION = 1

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

export function isPristine(d: ClientDraft): boolean {
  return (Object.keys(DEFAULT_DRAFT) as (keyof ClientDraft)[]).every(k => d[k] === DEFAULT_DRAFT[k])
}

export function loadClientDraft(): ClientDraft | null {
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY)
    if (!raw) return null
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object') return null
    const o = parsed as Record<string, unknown>
    if (o.v !== VERSION) return null
    const out: ClientDraft = { ...DEFAULT_DRAFT }
    if (!CLIENT_TYPES.includes(o.type as ClientType)) return null
    out.type = o.type as ClientType
    for (const k of STRING_KEYS) {
      if (typeof o[k] !== 'string') return null
      out[k] = o[k] as string
    }
    for (const k of BOOL_KEYS) {
      if (typeof o[k] !== 'boolean') return null
      out[k] = o[k] as boolean
    }
    return out
  } catch {
    // Blocked storage or corrupt JSON: behave as if there is no draft.
    return null
  }
}

export function saveClientDraft(d: ClientDraft): void {
  try {
    if (isPristine(d)) {
      sessionStorage.removeItem(STORAGE_KEY)
      return
    }
    const stored: Record<string, unknown> = { v: VERSION, type: d.type }
    for (const k of STRING_KEYS) stored[k] = d[k]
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
