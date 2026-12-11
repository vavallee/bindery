import type { Book, MatchProposal, ScanItem } from '../../api/client'

// Shared by FolderImportView and FolderImportRow.

// RowState is the per-unit resolution the user is building, keyed by unit path.
export interface RowState {
  // chosen is the catalogue book the unit will import against (a confident
  // match, a picked candidate, or a searched existing book). null until resolved.
  chosen: Book | null
  // format override: '' = auto-detect, or 'ebook' / 'audiobook'. Defaults to the
  // scan's detected format.
  format: string
  // selected marks the unit for the next bulk import. Only meaningful when chosen.
  selected: boolean
  // proposal is what "Match all" suggested (#4200). Without chosen, importing
  // the row adds the proposed book.
  proposal?: MatchProposal | null
  // cleared marks a proposal the person removed, so a running match does not
  // put it back.
  cleared?: boolean
  // autoTick is whether a proposal may be ticked without the person picking the
  // row: by arriving, or by Select all.
  autoTick?: boolean
}

// untickSharedTargets leaves proposals unticked when rows that would import
// into one book are not the audio tracks of one folder: different files would
// be merged into that book. Only groups holding a newly added proposal are
// touched, so a tick the person set later stays.
export function untickSharedTargets(rows: Record<string, RowState>, added: Set<string>, tracks: Map<string, string[]>) {
  const byTarget = new Map<string, string[]>()
  for (const [path, r] of Object.entries(rows)) {
    const key = targetKey(r)
    if (!key) continue
    const group = byTarget.get(key)
    if (group) group.push(path)
    else byTarget.set(key, [path])
  }
  for (const group of byTarget.values()) {
    if (group.length < 2 || !group.some(p => added.has(p))) continue
    const folder = tracks.get(group[0])
    if (folder && group.every(p => folder.includes(p))) continue
    for (const p of group) {
      if (rows[p].proposal) rows[p] = { ...rows[p], selected: false, autoTick: false }
    }
  }
}

// resolved reports whether a row has something to import into.
export function resolved(r: RowState | undefined): boolean {
  return Boolean(r?.chosen || r?.proposal)
}

// targetKey names the book a row would import into, or '' for none.
export function targetKey(r: RowState | undefined): string {
  if (r?.chosen) return `book:${r.chosen.id}`
  return r?.proposal ? `new:${r.proposal.foreignBookId}` : ''
}

// MAX_NEW_BOOKS_PER_REQUEST matches the server's limit, which keeps a request
// that adds books inside the browser's patience.
export const MAX_NEW_BOOKS_PER_REQUEST = 5

// importChunks splits a batch into requests. Rows for books already in the
// library go together; rows that add a book go a few books at a time, with all
// of one book's rows in the same request.
export function importChunks<T extends { bookId?: number; proposal?: { foreignBookId: string } }>(batch: T[]): T[][] {
  const known = batch.filter(b => !b.proposal)
  const byBook = new Map<string, T[]>()
  for (const b of batch) {
    if (!b.proposal) continue
    const group = byBook.get(b.proposal.foreignBookId)
    if (group) group.push(b)
    else byBook.set(b.proposal.foreignBookId, [b])
  }
  const chunks = known.length > 0 ? [known] : []
  const groups = [...byBook.values()]
  for (let i = 0; i < groups.length; i += MAX_NEW_BOOKS_PER_REQUEST) {
    chunks.push(groups.slice(i, i + MAX_NEW_BOOKS_PER_REQUEST).flat())
  }
  return chunks
}

export function groupHeading(match: ScanItem['match']): string {
  switch (match) {
    case 'confident': return 'Matched'
    case 'ambiguous': return 'Needs a choice'
    default: return 'Unmatched'
  }
}

// AUDIO_FILE matches the audio extensions the importer treats as audiobook
// tracks (internal/importer/mediatype.go).
const AUDIO_FILE = /\.(mp3|m4a|m4b|aac|flac|ogg|opus)$/i

function parentDir(path: string): string {
  const cut = Math.max(path.lastIndexOf('/'), path.lastIndexOf('\\'))
  return cut < 0 ? '' : path.slice(0, cut)
}

// trackFolders maps every audio file row to all the audio file rows in its
// folder, itself included: the tracks of one audiobook when the scan was
// pointed at the audiobook's own folder and listed each track as a row
// (#2935). Rows that are not audio files are absent.
export function trackFolders(items: ScanItem[]): Map<string, string[]> {
  const byDir = new Map<string, string[]>()
  for (const it of items) {
    if (!AUDIO_FILE.test(it.path)) continue
    const dir = parentDir(it.path)
    const group = byDir.get(dir)
    if (group) group.push(it.path)
    else byDir.set(dir, [it.path])
  }
  const out = new Map<string, string[]>()
  for (const group of byDir.values()) {
    for (const p of group) out.set(p, group)
  }
  return out
}
