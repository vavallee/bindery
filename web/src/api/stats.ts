import { request } from './core'

// GET /stats/collection: the Dashboard page's figures. See docs/API.md,
// "Collection stats". Each total matches the list page it links to.
export interface CollectionTotals {
  authors: number
  monitoredAuthors: number
  booksInLibrary: number
  wanted: number
  // Every series the Series page lists; series.complete is a subset.
  seriesTracked: number
}

// Exclusive buckets: ebook only, audiobook only, and books with both.
export interface CollectionFormats {
  ebook: number
  audiobook: number
  both: number
}

export interface CollectionMonth {
  // "YYYY-MM", UTC.
  month: string
  count: number
}

export interface SeriesProgress {
  id: number
  title: string
  owned: number
  total: number
  missing: number
  coverUrl: string
}

export interface AuthorProgress {
  id: number
  name: string
  owned: number
  total: number
  imageUrl: string
}

export interface RecentBook {
  id: number
  title: string
  authorId: number
  authorName: string
  imageUrl: string
  mediaType: string
}

export interface CollectionStats {
  totals: CollectionTotals
  formats: CollectionFormats
  // The last 24 months, oldest first, every month present.
  growth: CollectionMonth[]
  series: { complete: number; nearlyComplete: SeriesProgress[] }
  authors: AuthorProgress[]
  recent: RecentBook[]
}

export const statsApi = {
  collectionStats: () => request<CollectionStats>('/stats/collection'),
}
