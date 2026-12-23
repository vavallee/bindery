import { request } from './core'

// book and author ask for an add; book_removal asks for a library book to be
// taken out.
export type RequestKind = 'book' | 'author' | 'book_removal'
export type RequestStatus = 'pending' | 'approved' | 'declined'

// One request as the API returns it. username, the result ids and the
// created fields are present on the admin queue only.
export interface LibraryRequest {
  id: number
  kind: RequestKind
  foreignId: string
  mediaType: string
  // The language a book request asks for, an ISO 639-2/B code. Absent means
  // none was asked for.
  language?: string
  title: string
  authorName: string
  status: RequestStatus
  declineReason?: string
  createdAt: string
  decidedAt?: string
  fulfilled: boolean
  booksTotal?: number
  booksImported?: number
  username?: string
  resultBookId?: number
  resultAuthorId?: number
  // Set when the request was made for its owner with forUser: by the API key,
  // or by the admin named in createdBy.
  createdVia?: 'api_key' | 'admin'
  createdBy?: string
  // Admin only. On the approve response: a sentence saying the book was
  // already in the library and what the approval did about it. On a pending
  // book request in the queue: alreadyInLibrary is true when the library has
  // every requested format, so approving adds nothing.
  notice?: string
  alreadyInLibrary?: boolean
  // Admin queue only, on a pending removal request: the other accounts that
  // asked for the book.
  otherRequesters?: string[]
}

export interface LibraryRequestList {
  items: LibraryRequest[]
  total: number
  limit: number
  offset: number
}

// A library book as a requester may see it: a projection with no paths and
// no links into the admin library pages.
export interface RequesterLibraryBook {
  id: number
  title: string
  authorName: string
  series?: string
  seriesPosition?: string
  coverUrl?: string
  status: string
  formats: string[]
}

export interface RequesterLibraryPage {
  items: RequesterLibraryBook[]
  total: number
  limit: number
  offset: number
}

// The admin's choices when approving. The profile, root folder and monitor
// fields apply to author requests; a book request uses searchOnAdd, mediaType
// and language ('' clears what was asked for).
export interface ApproveRequestChoices {
  qualityProfileId?: number | null
  metadataProfileId?: number | null
  rootFolderId?: number | null
  monitorMode?: string
  monitorLatestCount?: number
  monitorNewItems?: string
  searchOnAdd?: boolean
  mediaType?: string
  language?: string
  // A removal request only: delete the book's files as well as its record.
  deleteFiles?: boolean
}

function pageQuery(params: Record<string, string | number | undefined>): string {
  const qs = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) {
    if (v !== undefined && v !== '') qs.set(k, String(v))
  }
  const s = qs.toString()
  return s ? `?${s}` : ''
}

export const requestsApi = {
  createRequest: (kind: RequestKind, foreignId: string, mediaType = '', language = '') =>
    request<LibraryRequest>('/requests', { method: 'POST', body: JSON.stringify({ kind, foreignId, mediaType, language: language || undefined }) }),
  // Asks for a library book to be removed. The answer is pending, or approved
  // when the removal went through at once.
  requestRemoval: (bookId: number) =>
    request<LibraryRequest>('/requests/removal', { method: 'POST', body: JSON.stringify({ bookId }) }),
  listMyRequests: (params: { limit?: number; offset?: number } = {}) =>
    request<LibraryRequestList>(`/requests${pageQuery(params)}`),
  withdrawRequest: (id: number) => request<void>(`/requests/${id}`, { method: 'DELETE' }),
  requesterLibrary: (params: { search?: string; limit?: number; offset?: number } = {}) =>
    request<RequesterLibraryPage>(`/requests/library${pageQuery(params)}`),
  listRequestQueue: (params: { status?: RequestStatus | 'all'; limit?: number; offset?: number } = {}) =>
    request<LibraryRequestList>(`/requests/queue${pageQuery(params)}`),
  pendingRequestCount: () => request<{ count: number }>('/requests/pending-count'),
  approveRequest: (id: number, choices: ApproveRequestChoices) =>
    request<LibraryRequest>(`/requests/${id}/approve`, { method: 'POST', body: JSON.stringify(choices) }),
  declineRequest: (id: number, reason: string) =>
    request<LibraryRequest>(`/requests/${id}/decline`, { method: 'POST', body: JSON.stringify({ reason }) }),
}
