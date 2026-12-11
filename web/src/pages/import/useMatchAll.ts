import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../api/client'
import type { MatchAllItem, MatchAllStatus, MatchProposal } from '../../api/client'
import { errorText } from '../../util/errorText'

const POLL_MS = 1000
// A poll can fail once (a proxy restart) without the run being lost.
const MAX_POLL_FAILURES = 3

// useMatchAll runs the server's "Match all" job (#4200) and hands each batch of
// proposals to onProposals. The run only proposes; nothing is created. It is
// stopped when the page is left or a new scan starts. A run the page lost, to a
// reload, a closed tab or failed polls, is offered to resume or stop.
export function useMatchAll(onProposals: (proposals: MatchProposal[]) => void, failedText: string) {
  const [status, setStatus] = useState<MatchAllStatus | null>(null)
  const [offer, setOffer] = useState<MatchAllStatus | null>(null)
  const [starting, setStarting] = useState(false)
  const [error, setError] = useState('')
  // generation changes on every start, resume and reset, so a late answer from
  // an earlier one is dropped.
  const generation = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const active = useRef(false)
  // proposals is the attached run's latest list, for a scan that finishes
  // after the last poll.
  const proposals = useRef<MatchProposal[]>([])
  const apply = useRef(onProposals)
  useEffect(() => { apply.current = onProposals })

  const reset = useCallback(() => {
    generation.current++
    clearTimeout(timer.current)
    proposals.current = []
    if (active.current) {
      active.current = false
      api.cancelMatchAll().catch(() => {})
    }
    setStatus(null)
    setStarting(false)
    setError('')
  }, [])

  useEffect(() => reset, [reset])

  // Look for a run this page does not know about.
  useEffect(() => {
    const run = generation.current
    Promise.resolve()
      .then(() => api.matchAllStatus())
      .then(found => {
        if (run !== generation.current) return
        if (found.status === 'running' || (found.status !== 'idle' && found.proposals.length > 0)) setOffer(found)
      })
      .catch(() => {})
  }, [])

  const take = (run: number, next: MatchAllStatus, failures: number) => {
    proposals.current = next.proposals
    apply.current(next.proposals)
    setStatus(next)
    if (next.status === 'running') timer.current = setTimeout(() => void poll(run, failures, next), POLL_MS)
    else active.current = false
  }

  const poll = async (run: number, failures: number, last: MatchAllStatus) => {
    try {
      const next = await api.matchAllStatus()
      if (run !== generation.current) return
      take(run, next, 0)
    } catch (e) {
      if (run !== generation.current) return
      if (failures + 1 < MAX_POLL_FAILURES) {
        timer.current = setTimeout(() => void poll(run, failures + 1, last), POLL_MS)
        return
      }
      active.current = false
      setStatus(null)
      setOffer(last)
      setError(errorText(e, failedText))
    }
  }

  const start = async (folder: string, items: MatchAllItem[]) => {
    const run = ++generation.current
    setError('')
    setOffer(null)
    setStarting(true)
    try {
      const first = await api.startMatchAll(folder, items)
      if (run !== generation.current) {
        // Reset while the request was in flight: stop what it started.
        api.cancelMatchAll().catch(() => {})
        return
      }
      active.current = true
      take(run, first, 0)
    } catch (e) {
      if (run !== generation.current) return
      setError(errorText(e, failedText))
      // A refusal because a run is already going offers that run.
      const found = await api.matchAllStatus().catch(() => null)
      if (run === generation.current && found?.status === 'running') setOffer(found)
    } finally {
      if (run === generation.current) setStarting(false)
    }
  }

  // resume follows the offered run again. The caller scans its folder.
  const resume = () => {
    if (!offer) return
    const run = ++generation.current
    clearTimeout(timer.current)
    active.current = offer.status === 'running'
    setError('')
    setOffer(null)
    setStatus(offer)
    proposals.current = offer.proposals
    // Poll even a finished run: the offer may be older than its last rows.
    void poll(run, 0, offer)
  }

  // discard stops or forgets the offered run.
  const discard = () => {
    setOffer(null)
    setError('')
    api.cancelMatchAll().catch(() => {})
  }

  // stop keeps what was proposed so far; the next poll reports "cancelled".
  const stop = () => { api.cancelMatchAll().catch(() => {}) }

  const running = starting || status?.status === 'running'

  return { status, offer, running, error, proposals, start, resume, discard, stop, reset }
}
