import { useEffect, useState } from 'react'
import { api } from '../api/client'
import { useIsAdmin } from '../auth/AuthContext'

// True only when the server has positively said no download client is enabled.
// It reads the same setup-state answer the setup checklist and the dashboard
// health check are built on (hasClient is enabled-only), so the search buttons
// and the "No download client is enabled" warning cannot disagree.
//
// Fails open on purpose: while the answer is loading, if the request fails, or
// for anyone who is not an admin (they cannot add a client, so a prompt to do
// so is no use to them), this is false and the buttons stay as they were.
export function useNoDownloadClient(): boolean {
  const isAdmin = useIsAdmin()
  const [none, setNone] = useState(false)

  useEffect(() => {
    if (!isAdmin) return
    let cancelled = false
    try {
      api.setupState()
        .then(s => { if (!cancelled) setNone(s?.hasClient === false) })
        .catch(() => { /* unknown: leave the buttons alone */ })
    } catch {
      /* unknown: leave the buttons alone */
    }
    return () => { cancelled = true }
  }, [isAdmin])

  return isAdmin && none
}
