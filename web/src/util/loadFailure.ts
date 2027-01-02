import { ApiError } from '../api/core'

// What a list page keeps when its load failed: the words to show, and whether
// asking again can help. A 403 is the server saying no, so Retry would only
// repeat it.
export interface LoadFailure {
  message: string
  retryable: boolean
}

export function loadFailure(err: unknown, fallback?: string): LoadFailure {
  return {
    message: err instanceof Error ? err.message : fallback ?? String(err),
    retryable: !(err instanceof ApiError && err.status === 403),
  }
}
