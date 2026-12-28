import { DRAFT_PREFIX, draftsLocked } from '../../util/draftStorage'

// Draft of the "add download client" form, kept in sessionStorage so that
// navigating away and back does not throw away what was typed (#4737).
//
// Only plain text and toggle fields are stored. Anything that identifies or
// authenticates a user (API key, password, usernames, proxy credentials) is
// deliberately absent from the shape, so it can never be written by mistake and
// always comes back empty.

const STORAGE_KEY = `${DRAFT_PREFIX}downloadClient.add`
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

const TYPE_DEFAULTS: Record<ClientType, { name: string; port: string }> = {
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

function hasControlChar(v: string): boolean {
  for (let i = 0; i < v.length; i++) {
    const c = v.charCodeAt(i)
    if (c < 0x20 || c === 0x7f) return true
  }
  return false
}
// host, host:port, [v6] or [v6]:port; the port, if any, must be digits.
const HOST_PORT = /^(\[[^\]]*\]|[^:[\]]*)(:\d*)?$/

// Make a host or URL base safe to store. Userinfo ("user:pass@") is removed
// ("http://u:p@h" becomes "http://h", "u:p@h:8080" becomes "h:8080"). Only the
// authority is touched: an "@" after the first "/", "?" or "#" is ordinary
// text. When the value cannot be parsed with confidence and has an "@", or has
// a control character, it returns "" so the field is not persisted at all.
export function sanitizeUrlish(v: string): string {
  if (hasControlChar(v)) return ''
  if (!v.includes('@')) return v
  const m = /^\s*(?:[a-z][a-z0-9+.-]*:[/\\]+|\/\/)|^\s*/i.exec(v) as RegExpExecArray
  const prefix = m[0]
  const rest = v.slice(prefix.length)
  const end = rest.search(/[/\\?#\s]/)
  const authority = end === -1 ? rest : rest.slice(0, end)
  const tail = end === -1 ? '' : rest.slice(end)
  if (/^\s/.test(tail) && tail.includes('@')) return ''
  const at = authority.lastIndexOf('@')
  const hostPort = at === -1 ? authority : authority.slice(at + 1)
  if (!HOST_PORT.test(hostPort)) return ''
  return prefix + hostPort + tail
}

// Free text fields only lose an "@" that sits inside a scheme://user:pass@
// pattern. Ordinary text is left alone.
export function stripSchemeUserinfo(v: string): string {
  return v.replace(/([a-z][a-z0-9+.-]*:\/\/)[^/?#\s]*@/gi, '$1')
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
    if (draftsLocked()) return
    if (isPristine(d)) {
      sessionStorage.removeItem(STORAGE_KEY)
      return
    }
    const stored: Record<string, unknown> = { v: VERSION, type: d.type }
    for (const k of STRING_KEYS) stored[k] = k === 'host' || k === 'urlBase' ? sanitizeUrlish(d[k]) : stripSchemeUserinfo(d[k])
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
