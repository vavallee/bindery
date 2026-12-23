import { useCallback, useEffect, useRef, useState } from 'react'

const POLL_MS = 2000

interface ImportJob {
  status: 'idle' | 'running' | 'completed' | 'failed' | 'cancelled'
  otherRunning?: boolean
}

// useImportJob follows the caller's own background import: it reads the job on
// mount (so a reload picks it up) and polls while it, or another admin's, is
// running. fetchStatus must be stable. The error keys are i18n keys, so this
// need not depend on t.
export function useImportJob<S extends ImportJob>(
  fetchStatus: () => Promise<S>,
  errorKeys: { lost: string; failed: string },
) {
  const [status, setStatus] = useState<S | null>(null)
  // How a run ended badly, as an i18n key.
  const [runError, setRunError] = useState<string | null>(null)
  // Bumped by every action, so a poll answer that was asked for before it is
  // dropped instead of overwriting what the action did.
  const generation = useRef(0)
  const wasRunning = useRef(false)
  const { lost, failed } = errorKeys

  const running = status?.status === 'running'
  const otherRunning = status?.otherRunning === true

  const apply = useCallback((next: S | null) => {
    // A run that vanishes without this page cancelling it.
    if (wasRunning.current && next?.status === 'idle') setRunError(lost)
    else if (next?.status === 'failed') setRunError(failed)
    else if (next?.status !== 'idle') setRunError(null)
    wasRunning.current = next?.status === 'running'
    setStatus(next)
  }, [lost, failed])

  // A failed poll is tried again on the next tick.
  const load = useCallback(async () => {
    const asked = generation.current
    try {
      const next = await fetchStatus()
      if (asked === generation.current) apply(next)
    } catch {
      /* try again on the next poll */
    }
  }, [apply, fetchStatus])

  // Picks up a run or a finished one after a reload.
  useEffect(() => { void load() }, [load])

  useEffect(() => {
    if (!running && !otherRunning) return
    const id = setInterval(() => void load(), POLL_MS)
    return () => clearInterval(id)
  }, [running, otherRunning, load])

  // Shows the answer to an action, ahead of any poll still in flight.
  const replace = useCallback((next: S) => {
    generation.current++
    apply(next)
  }, [apply])

  // Forgets what is on screen and any poll still in flight.
  const reset = useCallback(() => {
    generation.current++
    setRunError(null)
    apply(null)
  }, [apply])

  return { status, running, otherRunning, runError, load, replace, reset }
}
