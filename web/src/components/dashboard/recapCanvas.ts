import type { YearCollection } from '../../api/stats'
import { graphemes } from '../coverPalette'

// Draws the "year in collecting" share image: 1080x1350, the portrait size
// social apps show without cropping. Everything is drawn in the browser from
// data the page already has and the proxied, same origin covers, so the
// canvas is never tainted and nothing leaves the device until the user
// saves the file.
//
// Colours come from the live CSS tokens (readRecapTheme), so the accent
// preset and the light or dark theme both carry into the image. Every figure
// is drawn as text next to its label; the month bars repeat numbers that are
// printed above them, so no value is told by colour alone.

export const RECAP_WIDTH = 1080
export const RECAP_HEIGHT = 1350

const PAD = 72
const MOSAIC_COLUMNS = 8
const MOSAIC_ROWS = 2
const MOSAIC_GAP = 12
export const RECAP_MAX_COVERS = MOSAIC_COLUMNS * MOSAIC_ROWS

export interface RecapTheme {
  surface: string
  fg: string
  muted: string
  accent: string
  font: string
}

export interface RecapLabels {
  headline: string
  acquired: string
  ebooks: string
  audiobooks: string
  seriesCompleted: string
  topAuthors: string
  // Twelve short month names, January first.
  months: string[]
  footer: string
}

// The subset of CanvasRenderingContext2D the recap uses, so a test can pass
// a plain mock (jsdom has no canvas).
export type RecapContext = Pick<
  CanvasRenderingContext2D,
  'fillStyle' | 'font' | 'textAlign' | 'textBaseline' | 'fillRect' | 'fillText' | 'drawImage' | 'measureText'
>

export interface RecapCover {
  image: CanvasImageSource
  width: number
  height: number
}

export interface RecapInput {
  year: YearCollection
  labels: RecapLabels
  theme: RecapTheme
  covers: RecapCover[]
  // The UI language, for the digits and separators of the figures; the
  // browser's own locale when absent.
  locale?: string
}

// formatCount writes a count the way the UI language does (1 234 in French,
// 1,234 in English), falling back to the browser's locale for a tag Intl
// does not accept.
export function formatCount(n: number, locale?: string): string {
  try {
    return n.toLocaleString(locale)
  } catch {
    return n.toLocaleString()
  }
}

function cssVar(styles: CSSStyleDeclaration, name: string): string {
  return styles.getPropertyValue(name).trim()
}

function isTransparent(colour: string): boolean {
  return colour === '' || colour === 'transparent' || /^rgba\(.*,\s*0\)$/.test(colour)
}

// readRecapTheme takes the card the recap is shown in, so the image uses the
// surface and text colour the user is looking at, and the tokens for the
// accent and secondary text. The fallbacks are CSS system colours, which a
// canvas accepts and which follow the browser's own light or dark scheme.
export function readRecapTheme(card: Element | null): RecapTheme {
  const root = getComputedStyle(document.documentElement)
  const own = card ? getComputedStyle(card) : null
  const surface = own && !isTransparent(own.backgroundColor) ? own.backgroundColor : root.backgroundColor
  return {
    surface: isTransparent(surface) ? 'Canvas' : surface,
    fg: own?.color || root.color || 'CanvasText',
    muted: cssVar(root, '--fg-muted') || 'GrayText',
    accent: cssVar(root, '--accent-fill') || 'Highlight',
    font: getComputedStyle(document.body).fontFamily || 'sans-serif',
  }
}

// sameOrigin keeps a cover that would taint the canvas out of the image.
export function sameOrigin(url: string): boolean {
  try {
    return new URL(url, window.location.href).origin === window.location.origin
  } catch {
    return false
  }
}

// loadRecapCovers loads every same origin cover it is given (the API sends
// up to 24) and resolves with the first RECAP_MAX_COVERS that loaded, in
// order. A failure or a timeout is skipped, never thrown, and a later cover
// takes its slot, so one dead cover does not leave a gap.
export function loadRecapCovers(urls: string[], timeoutMs = 8000): Promise<RecapCover[]> {
  const wanted = urls.filter(u => u && sameOrigin(u))
  return Promise.all(wanted.map(url => new Promise<RecapCover | null>(resolve => {
    const img = new Image()
    let settled = false
    const done = (value: RecapCover | null) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve(value)
    }
    const timer = setTimeout(() => done(null), timeoutMs)
    img.onload = () => done({ image: img, width: img.naturalWidth, height: img.naturalHeight })
    img.onerror = () => done(null)
    img.src = url
  }))).then(list => list.filter((c): c is RecapCover => c !== null).slice(0, RECAP_MAX_COVERS))
}

// fit shortens text with an ellipsis until it is at most width wide.
// It cuts between graphemes (Intl.Segmenter), so an emoji sequence or a
// letter with combining marks is never split, and by code point where the
// browser has no segmenter, never inside a surrogate pair.
export function fit(ctx: RecapContext, text: string, width: number): string {
  if (ctx.measureText(text).width <= width) return text
  const chars = graphemes(text)
  while (chars.length > 1 && ctx.measureText(`${chars.join('')}…`).width > width) chars.pop()
  return `${chars.join('').trimEnd()}…`
}

function drawCover(ctx: RecapContext, c: RecapCover, x: number, y: number, w: number, h: number) {
  // Crop to the slot's shape from the centre, as object-fit: cover does.
  if (c.width > 0 && c.height > 0) {
    const scale = Math.max(w / c.width, h / c.height)
    const sw = w / scale
    const sh = h / scale
    ctx.drawImage(c.image, (c.width - sw) / 2, (c.height - sh) / 2, sw, sh, x, y, w, h)
  } else {
    ctx.drawImage(c.image, x, y, w, h)
  }
}

// drawRecap paints the whole image onto ctx, which must be RECAP_WIDTH by
// RECAP_HEIGHT.
export function drawRecap(ctx: RecapContext, { year, labels, theme, covers, locale }: RecapInput): void {
  const font = (weight: number, size: number) => `${weight} ${size}px ${theme.font}`
  const inner = RECAP_WIDTH - PAD * 2

  ctx.fillStyle = theme.surface
  ctx.fillRect(0, 0, RECAP_WIDTH, RECAP_HEIGHT)
  ctx.fillStyle = theme.accent
  ctx.fillRect(0, 0, RECAP_WIDTH, 16)

  ctx.textBaseline = 'alphabetic'
  ctx.textAlign = 'left'
  ctx.fillStyle = theme.fg
  ctx.font = font(800, 72)
  ctx.fillText(fit(ctx, labels.headline, inner), PAD, 150)

  // Cover mosaic, oldest first, up to two rows.
  const slotW = (inner - MOSAIC_GAP * (MOSAIC_COLUMNS - 1)) / MOSAIC_COLUMNS
  const slotH = slotW * 1.5
  const mosaicTop = 200
  covers.slice(0, RECAP_MAX_COVERS).forEach((c, i) => {
    const col = i % MOSAIC_COLUMNS
    const row = Math.floor(i / MOSAIC_COLUMNS)
    drawCover(ctx, c, PAD + col * (slotW + MOSAIC_GAP), mosaicTop + row * (slotH + MOSAIC_GAP), slotW, slotH)
  })

  // Big numbers, each over its label.
  const figures: [number, string][] = [
    [year.acquired, labels.acquired],
    [year.byFormat.ebook, labels.ebooks],
    [year.byFormat.audiobook, labels.audiobooks],
    [year.seriesCompleted.count, labels.seriesCompleted],
  ]
  const figureW = inner / figures.length
  const figuresTop = mosaicTop + MOSAIC_ROWS * slotH + MOSAIC_GAP + 120
  figures.forEach(([value, label], i) => {
    const x = PAD + i * figureW
    ctx.fillStyle = theme.fg
    ctx.font = font(800, 88)
    ctx.fillText(fit(ctx, formatCount(value, locale), figureW - 16), x, figuresTop)
    ctx.fillStyle = theme.muted
    ctx.font = font(500, 28)
    ctx.fillText(fit(ctx, label, figureW - 16), x, figuresTop + 42)
  })

  // Month bars, the count printed over each non empty month.
  const barsTop = figuresTop + 110
  const barsHeight = 150
  const barGap = 14
  const barW = (inner - barGap * 11) / 12
  const peak = Math.max(1, ...year.byMonth.map(m => m.count))
  year.byMonth.slice(0, 12).forEach((m, i) => {
    const x = PAD + i * (barW + barGap)
    const h = m.count > 0 ? Math.max(6, (m.count / peak) * barsHeight) : 2
    const base = barsTop + 30 + barsHeight
    ctx.fillStyle = m.count > 0 ? theme.accent : theme.muted
    ctx.fillRect(x, base - h, barW, h)
    ctx.textAlign = 'center'
    if (m.count > 0) {
      ctx.fillStyle = theme.fg
      ctx.font = font(700, 22)
      ctx.fillText(formatCount(m.count, locale), x + barW / 2, base - h - 8)
    }
    ctx.fillStyle = theme.muted
    ctx.font = font(500, 22)
    ctx.fillText(labels.months[i] ?? '', x + barW / 2, base + 30)
    ctx.textAlign = 'left'
  })

  // Top authors.
  let y = barsTop + barsHeight + 120
  if (year.topAuthors.length > 0) {
    ctx.fillStyle = theme.fg
    ctx.font = font(700, 32)
    ctx.fillText(fit(ctx, labels.topAuthors, inner), PAD, y)
    ctx.font = font(500, 28)
    year.topAuthors.slice(0, 5).forEach((a, i) => {
      y += 40
      const count = formatCount(a.count, locale)
      ctx.fillStyle = theme.fg
      ctx.textAlign = 'right'
      ctx.fillText(count, RECAP_WIDTH - PAD, y)
      ctx.textAlign = 'left'
      ctx.fillText(fit(ctx, `${i + 1}. ${a.name}`, inner - 120), PAD, y)
    })
  }

  ctx.fillStyle = theme.muted
  ctx.font = font(700, 26)
  ctx.textAlign = 'right'
  ctx.fillText(labels.footer, RECAP_WIDTH - PAD, RECAP_HEIGHT - 40)
  ctx.textAlign = 'left'
}

// renderRecap draws onto a new canvas, or returns null when the browser has
// no 2D canvas.
export function renderRecap(input: RecapInput): HTMLCanvasElement | null {
  const canvas = document.createElement('canvas')
  canvas.width = RECAP_WIDTH
  canvas.height = RECAP_HEIGHT
  const ctx = canvas.getContext('2d')
  if (!ctx) return null
  drawRecap(ctx, input)
  return canvas
}
