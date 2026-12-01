import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router'
import i18n from '../../i18n'
import YearRecap, { defaultRecapYear } from './YearRecap'
import { apiUrl, server } from '../../test/msw'
import type { YearCollection } from '../../api/client'
import type { RecapCover } from './recapCanvas'

// loadRecapCovers runs for real unless a test holds it with coverGate.
const coverGate = vi.hoisted(() => ({ hold: null as Promise<RecapCover[]> | null, calls: 0 }))
vi.mock('./recapCanvas', async importOriginal => {
  const real = await importOriginal<typeof import('./recapCanvas')>()
  return {
    ...real,
    loadRecapCovers: (urls: string[], timeoutMs?: number) => {
      coverGate.calls++
      return coverGate.hold ?? real.loadRecapCovers(urls, timeoutMs)
    },
  }
})

function mockCanvas(dataUrl = 'data:image/png;base64,AAAA') {
  const ctx = {
    fillStyle: '', font: '', textAlign: 'left', textBaseline: 'alphabetic',
    fillRect: vi.fn(), fillText: vi.fn(), drawImage: vi.fn(), measureText: (s: string) => ({ width: s.length * 10 }),
  }
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(ctx as unknown as CanvasRenderingContext2D)
  vi.spyOn(HTMLCanvasElement.prototype, 'toDataURL').mockReturnValue(dataUrl)
  return ctx
}

// Real i18n, so a key missing from en.json shows up as a raw key here.

function yearBlock(year: number, over: Partial<YearCollection> = {}): YearCollection {
  return {
    year,
    firstYear: 2023,
    acquired: 137,
    byFormat: { ebook: 120, audiobook: 30 },
    byMonth: Array.from({ length: 12 }, (_, i) => ({ month: `${year}-${String(i + 1).padStart(2, '0')}`, count: i })),
    topAuthors: [{ id: 1, name: 'Terry Pratchett', count: 12 }],
    seriesCompleted: { count: 3, series: [{ id: 9, title: 'Earthsea' }] },
    covers: [],
    ...over,
  }
}

const requested: string[] = []

function serve(block: (year: number) => YearCollection) {
  requested.length = 0
  server.use(http.get(apiUrl('/stats/collection'), ({ request }) => {
    const y = Number(new URL(request.url).searchParams.get('year'))
    requested.push(String(y))
    return HttpResponse.json({ year: block(y) })
  }))
}

function renderRecap() {
  return render(<MemoryRouter><YearRecap /></MemoryRouter>)
}

beforeAll(async () => {
  await act(async () => { await i18n.changeLanguage('en') })
})

afterEach(() => {
  coverGate.hold = null
  coverGate.calls = 0
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('defaultRecapYear', () => {
  it('is the current year, or the one just ended during January', () => {
    expect(defaultRecapYear(new Date(2026, 5, 1))).toBe(2026)
    expect(defaultRecapYear(new Date(2026, 11, 31))).toBe(2026)
    expect(defaultRecapYear(new Date(2027, 0, 15))).toBe(2026)
    expect(defaultRecapYear(new Date(2027, 1, 1))).toBe(2027)
  })
})

describe('YearRecap', () => {
  it('shows the counts, the top authors, completed series and the privacy line', async () => {
    serve(y => yearBlock(y))
    renderRecap()
    expect(await screen.findByText('137')).toBeInTheDocument()
    expect(screen.getByText('books added')).toBeInTheDocument()
    expect(screen.getByText('120')).toBeInTheDocument()
    expect(screen.getByText('ebooks')).toBeInTheDocument()
    expect(screen.getByText('series completed')).toBeInTheDocument()
    expect(screen.getByText('Terry Pratchett')).toBeInTheDocument()
    expect(screen.getByText('Earthsea')).toBeInTheDocument()
    expect(screen.getByText('and 2 more')).toBeInTheDocument()
    expect(screen.getByText('Made on this device. Nothing is uploaded.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create image' })).toBeInTheDocument()
  })

  it('defaults to last year in January and offers every year back to the first acquisition', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date(2027, 0, 10, 12))
    serve(y => yearBlock(y, { firstYear: 2024 }))
    renderRecap()
    await screen.findByText('137')
    expect(requested[0]).toBe('2026')
    const select = screen.getByLabelText('Year') as HTMLSelectElement
    expect(select.value).toBe('2026')
    expect(Array.from(select.options).map(o => o.value)).toEqual(['2027', '2026', '2025', '2024'])

    fireEvent.change(select, { target: { value: '2024' } })
    await waitFor(() => expect(requested).toContain('2024'))
  })

  it('shows an empty state, not a blank image, for a year with nothing added', async () => {
    serve(y => yearBlock(y, { acquired: 0, byFormat: { ebook: 0, audiobook: 0 }, topAuthors: [], seriesCompleted: { count: 0, series: [] } }))
    renderRecap()
    const year = defaultRecapYear()
    expect(await screen.findByText(`Nothing was added to the library in ${year}.`)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Create image' })).toBeNull()
  })

  it('creates the image in the browser, previews it as a data URL and downloads it through a revoked blob link', async () => {
    serve(y => yearBlock(y))
    const ctx = mockCanvas()
    const blob = new Blob(['png'], { type: 'image/png' })
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(function (cb: BlobCallback) { cb(blob) })
    const create = vi.fn(() => 'blob:recap')
    const revoke = vi.fn()
    Object.assign(URL, { createObjectURL: create, revokeObjectURL: revoke })
    const clicks: HTMLAnchorElement[] = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) { clicks.push(this) })

    renderRecap()
    fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
    const year = defaultRecapYear()
    const preview = await screen.findByRole('img', { name: `Share image for ${year}: 137 books added` })
    expect(preview).toHaveAttribute('src', 'data:image/png;base64,AAAA')
    expect(ctx.fillText.mock.calls.map(c => c[0])).toContain(`My ${year} in books`)

    fireEvent.click(screen.getByRole('button', { name: 'Download image' }))
    expect(create).toHaveBeenCalledWith(blob)
    expect(clicks).toHaveLength(1)
    expect(clicks[0].download).toBe(`bindery-${year}.png`)
    expect(clicks[0].getAttribute('href')).toBe('blob:recap')
    // Not straight after the click, which cancels the save in some browsers.
    expect(revoke).not.toHaveBeenCalled()
    await waitFor(() => expect(revoke).toHaveBeenCalledWith('blob:recap'), { timeout: 2500 })
  })

  it('drops an image still being made when the year changes, so no year shows another year\'s picture', async () => {
    serve(y => yearBlock(y, { acquired: y === 2024 ? 5 : 137 }))
    mockCanvas('data:image/png;base64,STALE')
    let release: (c: RecapCover[]) => void = () => {}
    coverGate.hold = new Promise(resolve => { release = resolve })

    renderRecap()
    fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
    fireEvent.change(screen.getByLabelText('Year'), { target: { value: '2024' } })
    expect(await screen.findByText('5')).toBeInTheDocument()

    await act(async () => { release([]); await Promise.resolve() })
    await new Promise(r => setTimeout(r, 0))
    expect(screen.queryByRole('img', { name: /Share image/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Download image' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Create image' })).toBeEnabled()
  })

  it('writes nothing after unmount when an image was still being made', async () => {
    serve(y => yearBlock(y))
    mockCanvas()
    const errors = vi.spyOn(console, 'error')
    let release: (c: RecapCover[]) => void = () => {}
    coverGate.hold = new Promise(resolve => { release = resolve })
    const view = renderRecap()
    fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
    const toDataURL = vi.mocked(HTMLCanvasElement.prototype.toDataURL)
    view.unmount()
    await act(async () => { release([]); await Promise.resolve() })
    expect(toDataURL).not.toHaveBeenCalled()
    expect(errors).not.toHaveBeenCalled()
  })

  // The alt text used to say "1 books added"; it now has the card's plural.
  it('describes a one book image in the singular', async () => {
    serve(y => yearBlock(y, { acquired: 1, byFormat: { ebook: 1, audiobook: 0 } }))
    mockCanvas()
    renderRecap()
    fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
    const year = defaultRecapYear()
    expect(await screen.findByRole('img', { name: `Share image for ${year}: 1 book added` })).toBeInTheDocument()
  })

  // The preview lands below the buttons, often below the fold, and nothing
  // said it had appeared.
  describe('after an image is made', () => {
    const scrolls: ScrollIntoViewOptions[] = []
    const stubScroll = (reducedMotion: boolean) => {
      scrolls.length = 0
      Object.defineProperty(HTMLElement.prototype, 'scrollIntoView', {
        configurable: true,
        value: (opts: ScrollIntoViewOptions) => { scrolls.push(opts) },
      })
      vi.stubGlobal('matchMedia', (query: string) => ({ matches: reducedMotion && query.includes('reduce'), media: query }))
    }
    afterEach(() => {
      delete (HTMLElement.prototype as { scrollIntoView?: unknown }).scrollIntoView
      vi.unstubAllGlobals()
    })

    it('announces it, scrolls it into view once loaded, and makes Download the primary button', async () => {
      stubScroll(false)
      serve(y => yearBlock(y))
      mockCanvas()
      renderRecap()
      const create = await screen.findByRole('button', { name: 'Create image' })
      expect(create.className).toContain('bg-accent-fill')
      fireEvent.click(create)

      const preview = await screen.findByRole('img', { name: /Share image/ })
      expect(screen.getByTestId('year-recap-status')).toHaveTextContent('Image created. It is shown below, ready to download.')
      expect(scrolls).toEqual([])
      fireEvent.load(preview)
      expect(scrolls).toEqual([{ behavior: 'smooth', block: 'nearest' }])
      // A second load event (the same image redrawn) does not scroll again.
      fireEvent.load(preview)
      expect(scrolls).toHaveLength(1)

      const download = screen.getByRole('button', { name: 'Download image' })
      const regenerate = screen.getByRole('button', { name: 'Regenerate' })
      expect(download.className).toContain('bg-accent-fill')
      expect(regenerate.className).not.toContain('bg-accent-fill')
      // The button that was clicked is the same element, so it kept focus.
      expect(regenerate).toBe(create)
      expect(download.compareDocumentPosition(regenerate) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    })

    it('jumps rather than glides under prefers-reduced-motion', async () => {
      stubScroll(true)
      serve(y => yearBlock(y))
      mockCanvas()
      renderRecap()
      fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
      fireEvent.load(await screen.findByRole('img', { name: /Share image/ }))
      expect(scrolls).toEqual([{ behavior: 'auto', block: 'nearest' }])
    })
  })

  it('drops a failed download answer that arrives after the year changed, so no stale error shows', async () => {
    serve(y => yearBlock(y, { acquired: y === 2024 ? 5 : 137 }))
    mockCanvas()
    let answer: BlobCallback = () => {}
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(function (cb: BlobCallback) { answer = cb })
    renderRecap()
    fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Download image' }))
    fireEvent.change(screen.getByLabelText('Year'), { target: { value: '2024' } })
    expect(await screen.findByText('5')).toBeInTheDocument()

    act(() => { answer(null) })
    expect(screen.queryByRole('alert')).toBeNull()
  })

  // The year changed while toBlob was working: the image is still a good
  // image of the year it was made for, so it saves, under that year's name.
  it('still saves a good download answer that arrives after the year changed, under the original year', async () => {
    serve(y => yearBlock(y, { acquired: y === 2024 ? 5 : 137 }))
    mockCanvas()
    const blob = new Blob(['png'], { type: 'image/png' })
    let answer: BlobCallback = () => {}
    vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(function (cb: BlobCallback) { answer = cb })
    Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:recap'), revokeObjectURL: vi.fn() })
    const clicks: HTMLAnchorElement[] = []
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) { clicks.push(this) })
    renderRecap()
    const year = defaultRecapYear()
    fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Download image' }))
    fireEvent.change(screen.getByLabelText('Year'), { target: { value: '2024' } })
    expect(await screen.findByText('5')).toBeInTheDocument()

    act(() => { answer(blob) })
    expect(clicks).toHaveLength(1)
    expect(clicks[0].download).toBe(`bindery-${year}.png`)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  // disabled on the focused button sends focus back to the page, so a
  // keyboard user who pressed Create lost their place while it worked.
  it('keeps focus on the Create button while the image is made, and ignores a second press', async () => {
    serve(y => yearBlock(y))
    mockCanvas()
    let release: (c: RecapCover[]) => void = () => {}
    coverGate.hold = new Promise(resolve => { release = resolve })
    renderRecap()
    const create = await screen.findByRole('button', { name: 'Create image' })
    create.focus()
    fireEvent.click(create)

    const busy = await screen.findByRole('button', { name: 'Creating image…' })
    expect(busy).toBe(create)
    expect(busy).toBeEnabled()
    expect(busy).toHaveAttribute('aria-disabled', 'true')
    expect(document.activeElement).toBe(busy)
    fireEvent.click(busy)
    expect(coverGate.calls).toBe(1)

    await act(async () => { release([]); await Promise.resolve() })
    const regenerate = await screen.findByRole('button', { name: 'Regenerate' })
    expect(regenerate).toBe(create)
    expect(regenerate).not.toHaveAttribute('aria-disabled')
    expect(document.activeElement).toBe(regenerate)
  })

  it('writes the figures in the UI language', async () => {
    serve(y => yearBlock(y, { acquired: 1234 }))
    const ctx = mockCanvas()
    await act(async () => { await i18n.changeLanguage('fr') })
    try {
      renderRecap()
      // fr groups thousands with a narrow no-break space, which the query
      // matcher folds to a plain one; en would write 1,234.
      expect(await screen.findByText('1 234')).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: i18n.t('dashboard.year.create') }))
      await screen.findByRole('img')
      expect(ctx.fillText.mock.calls.map(c => String(c[0]))).toContain((1234).toLocaleString('fr'))
      expect((1234).toLocaleString('fr')).not.toBe('1,234')
    } finally {
      await act(async () => { await i18n.changeLanguage('en') })
    }
  })

  // The card and the words drawn into the image came from keys that only
  // en.json had, so a French reader got both in English.
  it('reads in French, on the card and in the image', async () => {
    serve(y => yearBlock(y, { acquired: 1 }))
    const ctx = mockCanvas()
    await act(async () => { await i18n.changeLanguage('fr') })
    try {
      renderRecap()
      expect(await screen.findByText('Votre année de collection')).toBeInTheDocument()
      expect(await screen.findByText('livre ajouté')).toBeInTheDocument()
      expect(screen.getByText("Créée sur cet appareil. Rien n'est envoyé.")).toBeInTheDocument()
      fireEvent.click(screen.getByRole('button', { name: "Créer l'image" }))
      const year = defaultRecapYear()
      expect(await screen.findByRole('img', { name: `Image à partager pour ${year} : 1 livre ajouté` })).toBeInTheDocument()
      expect(screen.getByRole('button', { name: "Télécharger l'image" })).toBeInTheDocument()
      expect(screen.getByRole('button', { name: 'Recréer' })).toBeInTheDocument()
      const drawn = ctx.fillText.mock.calls.map(c => String(c[0]))
      expect(drawn).toContain(`Mon année ${year} en livres`)
      expect(drawn).toContain('livre ajouté')
      expect(drawn).toContain('Auteurs les plus collectionnés')
    } finally {
      await act(async () => { await i18n.changeLanguage('en') })
    }
  })

  it('says so when the browser has no canvas', async () => {
    serve(y => yearBlock(y))
    vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
    renderRecap()
    fireEvent.click(await screen.findByRole('button', { name: 'Create image' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not create the image in this browser.')
  })
})
