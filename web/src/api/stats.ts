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

// The year block of GET /stats/collection?year=YYYY: what the library
// acquired in one UTC calendar year, a book dated by its first file.
export interface YearCollection {
  year: number
  // The year of the earliest acquisition in scope; 0 when there is none.
  firstYear: number
  acquired: number
  // A book that gained both formats in the year counts under each, so
  // ebook + audiobook can exceed acquired.
  byFormat: { ebook: number; audiobook: number }
  // Twelve entries, "YYYY-MM", every month present.
  byMonth: CollectionMonth[]
  topAuthors: { id: number; name: string; count: number }[]
  seriesCompleted: { count: number; series: { id: number; title: string }[] }
  // Up to 24, oldest first, proxied so they are same origin.
  covers: { id: number; title: string; imageUrl: string }[]
}

export const statsApi = {
  collectionStats: () => request<CollectionStats>('/stats/collection'),
  collectionYear: (year: number) =>
    request<CollectionStats & { year?: YearCollection }>(`/stats/collection?year=${encodeURIComponent(String(year))}`),
}
