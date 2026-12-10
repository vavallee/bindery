import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../api/client'
import type { MatchAllItem, MatchAllStatus, MatchProposal } from '../../api/client'
import { errorText } from '../../util/errorText'

const POLL_MS = 1000
// A poll can fail once (a proxy restart) without the run being lost.
const MAX_POLL_FAILURES = 3

// useMatchAll runs the server's "Match all" job (#4200) and hands each batch of
// proposals to onProposals. The run only proposes; nothing is created. It is
// stopped when the page is left or reset.
export function useMatchAll(onProposals: (proposals: MatchProposal[]) => void, failedText: string) {
  const [status, setStatus] = useState<MatchAllStatus | null>(null)
  const [starting, setStarting] = useState(false)
  const [error, setError] = useState('')
  // generation changes on every start and reset, so a late answer from an
  // earlier run is dropped.
  const generation = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const active = useRef(false)
  const apply = useRef(onProposals)
  useEffect(() => { apply.current = onProposals })

  const reset = useCallback(() => {
    generation.current++
    clearTimeout(timer.current)
    if (active.current) {
      active.current = false
      api.cancelMatchAll().catch(() => {})
    }
    setStatus(null)
    setStarting(false)
    setError('')
  }, [])

  useEffect(() => reset, [reset])

  const start = async (items: MatchAllItem[]) => {
    const run = ++generation.current
    setError('')
    setStarting(true)
    let failures = 0
    const take = (next: MatchAllStatus) => {
      apply.current(next.proposals)
      setStatus(next)
      if (next.status === 'running') timer.current = setTimeout(poll, POLL_MS)
      else active.current = false
    }
    const poll = async () => {
      try {
        const next = await api.matchAllStatus()
        if (run !== generation.current) return
        failures = 0
        take(next)
      } catch (e) {
        if (run !== generation.current) return
        if (++failures < MAX_POLL_FAILURES) {
          timer.current = setTimeout(poll, POLL_MS)
          return
        }
        setStatus(null)
        setError(errorText(e, failedText))
      }
    }
    try {
      const first = await api.startMatchAll(items)
      if (run !== generation.current) {
        // Reset while the request was in flight: stop what it started.
        api.cancelMatchAll().catch(() => {})
        return
      }
      active.current = true
      take(first)
    } catch (e) {
      if (run === generation.current) setError(errorText(e, failedText))
    } finally {
      if (run === generation.current) setStarting(false)
    }
  }

  // stop keeps what was proposed so far; the next poll reports "cancelled".
  const stop = () => { api.cancelMatchAll().catch(() => {}) }

  const running = starting || status?.status === 'running'

  return { status, running, error, start, stop, reset }
}
