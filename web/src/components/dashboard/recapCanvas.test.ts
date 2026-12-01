import { afterEach, describe, expect, it, vi } from 'vitest'
import type { YearCollection } from '../../api/stats'
import { drawRecap, fit, formatCount, loadRecapCovers, type RecapContext, type RecapCover, type RecapLabels } from './recapCanvas'

// jsdom has no canvas, so drawRecap is checked against a recording mock.

function mockContext() {
  const ctx = {
    fillStyle: '',
    font: '',
    textAlign: 'left',
    textBaseline: 'alphabetic',
    fillRect: vi.fn(),
    fillText: vi.fn(),
    drawImage: vi.fn(),
    measureText: vi.fn((s: string) => ({ width: s.length * 10 })),
  }
  return ctx
}

const sampleYear: YearCollection = {
  year: 2026,
  firstYear: 2023,
  acquired: 137,
  byFormat: { ebook: 120, audiobook: 30 },
  byMonth: Array.from({ length: 12 }, (_, i) => ({ month: `2026-${String(i + 1).padStart(2, '0')}`, count: i === 2 ? 40 : i })),
  topAuthors: [
    { id: 1, name: 'Terry Pratchett', count: 12 },
    { id: 2, name: 'Ursula K. Le Guin', count: 7 },
  ],
  seriesCompleted: { count: 3, series: [{ id: 9, title: 'Earthsea' }] },
  covers: [
    { id: 1, title: 'A', imageUrl: '/api/v1/images?url=a' },
    { id: 2, title: 'B', imageUrl: '/api/v1/images?url=b' },
  ],
}

const labels: RecapLabels = {
  headline: 'My 2026 in books',
  acquired: 'books added',
  ebooks: 'ebooks',
  audiobooks: 'audiobooks',
  seriesCompleted: 'series completed',
  topAuthors: 'Most collected authors',
  months: ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'],
  footer: 'Bindery',
}

const theme = { surface: 'rgb(1, 1, 1)', fg: 'rgb(2, 2, 2)', muted: 'rgb(3, 3, 3)', accent: 'rgb(4, 4, 4)', font: 'sans-serif' }

function cover(): RecapCover {
  return { image: {} as CanvasImageSource, width: 200, height: 300 }
}

describe('drawRecap', () => {
  it('draws the headline with the year, the figures as text and the footer', () => {
    const ctx = mockContext()
    drawRecap(ctx as unknown as RecapContext, { year: sampleYear, labels, theme, covers: [] })
    const texts = ctx.fillText.mock.calls.map(c => String(c[0]))
    expect(texts).toContain('My 2026 in books')
    expect(texts).toContain((137).toLocaleString())
    expect(texts).toContain('books added')
    expect(texts).toContain((120).toLocaleString())
    expect(texts).toContain('3')
    expect(texts).toContain('1. Terry Pratchett')
    expect(texts).toContain('Mar')
    expect(texts).toContain('40')
    expect(texts).toContain('Bindery')
    // The page is filled with the theme's surface first.
    expect(ctx.fillRect).toHaveBeenNthCalledWith(1, 0, 0, 1080, 1350)
    expect(ctx.drawImage).not.toHaveBeenCalled()
  })

  it('draws one image per loaded cover, cropped from the centre', () => {
    const ctx = mockContext()
    drawRecap(ctx as unknown as RecapContext, { year: sampleYear, labels, theme, covers: [cover(), cover(), cover()] })
    expect(ctx.drawImage).toHaveBeenCalledTimes(3)
    expect(ctx.drawImage.mock.calls[0]).toHaveLength(9)
  })

  it('caps the mosaic at two rows', () => {
    const ctx = mockContext()
    drawRecap(ctx as unknown as RecapContext, { year: sampleYear, labels, theme, covers: Array.from({ length: 24 }, cover) })
    expect(ctx.drawImage).toHaveBeenCalledTimes(16)
  })

  it('shortens a name that would run off the image', () => {
    const ctx = mockContext()
    const long = { ...sampleYear, topAuthors: [{ id: 1, name: 'x'.repeat(200), count: 1 }] }
    drawRecap(ctx as unknown as RecapContext, { year: long, labels, theme, covers: [] })
    const line = ctx.fillText.mock.calls.map(c => String(c[0])).find(s => s.startsWith('1. '))!
    expect(line.endsWith('…')).toBe(true)
    expect(line.length * 10).toBeLessThanOrEqual(1080)
  })
})

describe('fit', () => {
  it('never cuts inside a surrogate pair', () => {
    const ctx = mockContext()
    const out = fit(ctx as unknown as RecapContext, '📚📚📚📚📚📚', 40)
    expect(out.endsWith('…')).toBe(true)
    // Every code unit before the ellipsis belongs to a whole emoji.
    expect(out.slice(0, -1).length % 2).toBe(0)
    expect(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])/.test(out)).toBe(false)
  })

  // A family emoji is five code points joined by zero width joiners, and an
  // accent can be a combining mark after its letter. Cutting by code point
  // left half a family or a bare letter before the ellipsis.
  const FAMILY = '\u{1F468}\u200D\u{1F469}\u200D\u{1F467}'
  it('never cuts inside a grapheme cluster', () => {
    const ctx = mockContext()
    for (const [text, unit] of [[FAMILY.repeat(6), FAMILY], ['e\u0301'.repeat(12), 'e\u0301']]) {
      const out = fit(ctx as unknown as RecapContext, text, 60)
      expect(out.endsWith('…')).toBe(true)
      const kept = out.slice(0, -1)
      expect(kept.length).toBeGreaterThan(0)
      expect(kept.split(unit).every(part => part === '')).toBe(true)
    }
  })

  it('falls back to code points where there is no Intl.Segmenter', () => {
    const intl = Intl as { Segmenter?: unknown }
    const saved = intl.Segmenter
    delete intl.Segmenter
    try {
      const ctx = mockContext()
      const out = fit(ctx as unknown as RecapContext, '📚📚📚📚📚📚', 40)
      expect(out.endsWith('…')).toBe(true)
      expect(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])/.test(out)).toBe(false)
    } finally {
      intl.Segmenter = saved
    }
  })
})

describe('formatCount', () => {
  it('writes a count in the given language, and in the browser\'s for a tag Intl rejects', () => {
    expect(formatCount(1234, 'en')).toBe('1,234')
    expect(formatCount(1234, 'de')).toBe('1.234')
    expect(formatCount(1234, 'not a locale!')).toBe((1234).toLocaleString())
  })

  it('is what drawRecap uses for the figures', () => {
    const ctx = mockContext()
    drawRecap(ctx as unknown as RecapContext, { year: { ...sampleYear, acquired: 1234 }, labels, theme, covers: [], locale: 'de' })
    expect(ctx.fillText.mock.calls.map(c => String(c[0]))).toContain('1.234')
  })
})

describe('loadRecapCovers', () => {
  const RealImage = globalThis.Image
  afterEach(() => { globalThis.Image = RealImage })

  it('waits for every cover, keeps the ones that loaded in order and skips failures and other origins', async () => {
    const created: string[] = []
    class FakeImage {
      onload: (() => void) | null = null
      onerror: (() => void) | null = null
      naturalWidth = 200
      naturalHeight = 300
      set src(url: string) {
        created.push(url)
        setTimeout(() => (url.includes('bad') ? this.onerror?.() : this.onload?.()), 0)
      }
    }
    globalThis.Image = FakeImage as unknown as typeof Image
    const got = await loadRecapCovers(['/c/1', '/c/bad', 'https://elsewhere.example/x.jpg', '/c/3', ''])
    expect(created).toEqual(['/c/1', '/c/bad', '/c/3'])
    expect(got).toHaveLength(2)
    expect(got.map(c => c.width)).toEqual([200, 200])
  })

  it('fills a failed cover\'s slot with a later one, up to 16', async () => {
    class FakeImage {
      onload: (() => void) | null = null
      onerror: (() => void) | null = null
      naturalWidth = 1
      naturalHeight = 1
      set src(url: string) {
        setTimeout(() => (url.endsWith('/0') ? this.onerror?.() : this.onload?.()), 0)
      }
    }
    globalThis.Image = FakeImage as unknown as typeof Image
    const got = await loadRecapCovers(Array.from({ length: 24 }, (_, i) => `/c/${i}`))
    expect(got).toHaveLength(16)
  })

  it('gives up on a cover that never answers', async () => {
    vi.useFakeTimers()
    class SilentImage { onload = null; onerror = null; naturalWidth = 0; naturalHeight = 0; set src(_: string) {} }
    globalThis.Image = SilentImage as unknown as typeof Image
    const pending = loadRecapCovers(['/c/1'], 50)
    vi.advanceTimersByTime(60)
    await expect(pending).resolves.toEqual([])
    vi.useRealTimers()
  })
})
