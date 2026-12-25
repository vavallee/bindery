import type { SearchDebug, SearchResult } from '../api/client'
import type { SourcesPhase } from '../components/SourcesStatus'
import { appendSourceResults } from './appendSourceResults'

// The two phase interactive search (#4604), shared by the book detail page,
// the Wanted page and the search page. Phase 1 asks the indexers only
// (sources=defer) and its results are shown at once. When the response says
// sourcesPending, phase 2 asks Soulseek only (sources=only) and its results
// are appended below the ones on screen.

// What both phases answer with. The free text search has no filtered list or
// debug block, so those are optional.
export interface PhaseResponse {
  results: SearchResult[]
  filtered?: SearchResult[]
  filteredTotal?: number
  debug?: SearchDebug | null
  sourcesPending?: boolean
}

// What is on screen after a phase.
export interface SearchView {
  results: SearchResult[]
  filtered: SearchResult[]
  filteredTotal: number | undefined
  debug: SearchDebug | null
}

// The search in flight for one owner (a page, or a hook). A new search, or the
// owner going away, aborts it, which also cancels the server's pending
// Soulseek search. current() is false once a newer search began or this one
// was aborted (also by the owner unmounting), and every late answer must be dropped on that.
export interface SearchSlot {
  signal: AbortSignal
  current: () => boolean
}

export function beginSearch(ref: { current: AbortController | null }): SearchSlot {
  ref.current?.abort()
  const ctl = new AbortController()
  ref.current = ctl
  return { signal: ctl.signal, current: () => ref.current === ctl && !ctl.signal.aborted }
}

export interface TwoPhaseOptions<R extends PhaseResponse> {
  fetchPhase: (sources: 'defer' | 'only', signal: AbortSignal) => Promise<R>
  slot: SearchSlot
  // Phase 1 answered (stage 1) or phase 2 answered and was merged (stage 2).
  // Never called for a search that is no longer current.
  onView: (view: SearchView, stage: 1 | 2) => void
  // Soulseek status line: 'pending' while phase 2 runs, then 'idle' or 'error'.
  onPhase: (phase: SourcesPhase) => void
  // Phase 1 failed. Never called for a search that is no longer current.
  onFailure: (e: unknown) => void
}

export async function runTwoPhaseSearch<R extends PhaseResponse>(opts: TwoPhaseOptions<R>): Promise<void> {
  const { fetchPhase, slot, onView, onPhase, onFailure } = opts
  let first: R
  try {
    first = await fetchPhase('defer', slot.signal)
  } catch (e) {
    if (slot.current()) onFailure(e)
    return
  }
  if (!slot.current()) return
  const firstView: SearchView = {
    results: first.results ?? [],
    filtered: first.filtered ?? [],
    filteredTotal: first.filteredTotal,
    debug: first.debug ?? null,
  }
  onView(firstView, 1)
  if (!first.sourcesPending) return
  onPhase('pending')
  try {
    const more = await fetchPhase('only', slot.signal)
    if (!slot.current()) return
    const sources = more.debug?.sources
    onView({
      results: appendSourceResults(firstView.results, more.results ?? []),
      filtered: appendSourceResults(firstView.filtered, more.filtered ?? []),
      filteredTotal: first.filteredTotal !== undefined || more.filteredTotal !== undefined
        ? (first.filteredTotal ?? 0) + (more.filteredTotal ?? 0)
        : undefined,
      debug: sources ? (firstView.debug ? { ...firstView.debug, sources } : more.debug ?? null) : firstView.debug,
    }, 2)
    // slskd failing or timing out is a 200 with an error on its source row.
    onPhase(sources?.some(s => s.error) ? 'error' : 'idle')
  } catch {
    if (slot.current()) onPhase('error')
  }
}
