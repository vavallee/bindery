import { ApiError } from '../api/client'

// True only for a genuine HTTP 404. A network failure or a 5xx is a different
// problem and must not read as "this record does not exist".
export function isNotFoundError(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404
}
