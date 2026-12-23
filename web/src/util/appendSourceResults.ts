import type { SearchResult } from '../api/client'

// Adds the results of the Soulseek phase of an interactive search (#4604) to
// the ones already on screen. The rule: rows already shown never move or
// disappear, because the reader may be about to click one. The Soulseek rows
// go after all of them, in the order the server ranked them among themselves
// (the server ranks each phase on its own, so the two lists are not merged by
// score). A guid already shown is not added twice.
export function appendSourceResults(shown: SearchResult[] | null, incoming: SearchResult[]): SearchResult[] {
  const base = shown ?? []
  const seen = new Set(base.map(r => r.guid))
  return [...base, ...incoming.filter(r => !seen.has(r.guid))]
}
