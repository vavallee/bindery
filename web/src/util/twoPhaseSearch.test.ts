import { describe, expect, it, vi } from 'vitest'
import type { SearchResult } from '../api/client'
import { beginSearch, runTwoPhaseSearch, type PhaseResponse, type SearchView } from './twoPhaseSearch'

const r = (guid: string): SearchResult => ({ guid, title: guid }) as SearchResult

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

function setup(fetchPhase: (s: 'defer' | 'only', signal: AbortSignal) => Promise<PhaseResponse>) {
  const ref = { current: null as AbortController | null }
  const slot = beginSearch(ref)
  const views: Array<[SearchView, 1 | 2]> = []
  const phases: string[] = []
  const onFailure = vi.fn()
  const done = runTwoPhaseSearch({
    fetchPhase, slot,
    onView: (v, s) => { views.push([v, s]) },
    onPhase: p => { phases.push(p) },
    onFailure,
  })
  return { ref, slot, views, phases, onFailure, done }
}

describe('runTwoPhaseSearch', () => {
  it('stops after phase 1 when nothing is pending', async () => {
    const fetchPhase = vi.fn().mockResolvedValue({ results: [r('a')] })
    const t = setup(fetchPhase)
    await t.done
    expect(fetchPhase).toHaveBeenCalledTimes(1)
    expect(fetchPhase).toHaveBeenCalledWith('defer', expect.any(AbortSignal))
    expect(t.views.map(([v, s]) => [v.results.map(x => x.guid), s])).toEqual([[['a'], 1]])
    expect(t.phases).toEqual([])
  })

  it('shows phase 1 before phase 2 answers and appends without reordering or duplicating', async () => {
    const two = deferred<PhaseResponse>()
    const fetchPhase = vi.fn((s: string) => s === 'defer'
      ? Promise.resolve({ results: [r('a'), r('b')], sourcesPending: true })
      : two.promise)
    const t = setup(fetchPhase)
    await vi.waitFor(() => expect(t.phases).toEqual(['pending']))
    expect(t.views).toHaveLength(1)
    two.resolve({ results: [r('b'), r('s1')] })
    await t.done
    expect(fetchPhase).toHaveBeenNthCalledWith(2, 'only', expect.any(AbortSignal))
    expect(t.views[1][1]).toBe(2)
    expect(t.views[1][0].results.map(x => x.guid)).toEqual(['a', 'b', 's1'])
    expect(t.phases).toEqual(['pending', 'idle'])
  })

  it('sums filteredTotal and appends filtered rows; leaves it undefined when neither phase has one', async () => {
    const t = setup(async s => s === 'defer'
      ? { results: [], filtered: [r('f1')], filteredTotal: 3, sourcesPending: true }
      : { results: [], filtered: [r('f2')], filteredTotal: 5 })
    await t.done
    expect(t.views[1][0].filteredTotal).toBe(8)
    expect(t.views[1][0].filtered.map(x => x.guid)).toEqual(['f1', 'f2'])

    const u = setup(async s => s === 'defer' ? { results: [], sourcesPending: true } : { results: [] })
    await u.done
    expect(u.views[1][0].filteredTotal).toBeUndefined()
    const w = setup(async s => s === 'defer' ? { results: [], sourcesPending: true } : { results: [], filteredTotal: 2 })
    await w.done
    expect(w.views[1][0].filteredTotal).toBe(2)
  })

  it('merges the Soulseek source row into the phase 1 debug block', async () => {
    const sources = [{ name: 'Soulseek', count: 1 }]
    const t = setup(async s => s === 'defer'
      ? { results: [], debug: { indexers: [{ name: 'X' }] } as never, sourcesPending: true }
      : { results: [], debug: { sources } as never })
    await t.done
    expect(t.views[1][0].debug).toEqual({ indexers: [{ name: 'X' }], sources })
  })

  it('reports error when a source row carries one, and idle otherwise', async () => {
    const bad = setup(async s => s === 'defer'
      ? { results: [], sourcesPending: true }
      : { results: [], debug: { sources: [{ name: 'Soulseek', error: 'timed out' }] } as never })
    await bad.done
    expect(bad.phases).toEqual(['pending', 'error'])
  })

  it('keeps phase 1 results and reports error when phase 2 rejects', async () => {
    const t = setup(async s => {
      if (s === 'only') throw new Error('boom')
      return { results: [r('a')], sourcesPending: true }
    })
    await t.done
    expect(t.views).toHaveLength(1)
    expect(t.phases).toEqual(['pending', 'error'])
    expect(t.onFailure).not.toHaveBeenCalled()
  })

  it('calls onFailure when phase 1 rejects', async () => {
    const t = setup(async () => { throw new Error('down') })
    await t.done
    expect(t.onFailure).toHaveBeenCalledWith(expect.objectContaining({ message: 'down' }))
    expect(t.views).toEqual([])
  })

  it('aborts mid phase 2 and drops the late answer and the late error', async () => {
    const two = deferred<PhaseResponse>()
    let signal: AbortSignal | undefined
    const t = setup(async (s, sig) => {
      if (s === 'defer') return { results: [r('a')], sourcesPending: true }
      signal = sig
      return two.promise
    })
    await vi.waitFor(() => expect(signal).toBeDefined())
    t.ref.current?.abort()
    expect(signal?.aborted).toBe(true)
    expect(t.slot.current()).toBe(false)
    two.resolve({ results: [r('late')] })
    await t.done
    expect(t.views).toHaveLength(1)
    expect(t.phases).toEqual(['pending'])

    const t2 = setup(async (s, sig) => {
      if (s === 'defer') return { results: [], sourcesPending: true }
      signal = sig
      throw new Error('aborted')
    })
    t2.ref.current?.abort()
    await t2.done
    expect(t2.phases).not.toContain('error')
  })

  it('drops a stale search when a newer one began', async () => {
    const one = deferred<PhaseResponse>()
    const ref = { current: null as AbortController | null }
    const old = beginSearch(ref)
    const views: string[][] = []
    const oldRun = runTwoPhaseSearch({
      fetchPhase: () => one.promise, slot: old,
      onView: v => views.push(v.results.map(x => x.guid)),
      onPhase: () => {}, onFailure: () => {},
    })
    const fresh = beginSearch(ref)
    expect(old.signal.aborted).toBe(true)
    expect(fresh.current()).toBe(true)
    one.resolve({ results: [r('stale')] })
    await oldRun
    expect(views).toEqual([])
  })
})
