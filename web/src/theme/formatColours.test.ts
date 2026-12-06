import { describe, it, expect, beforeAll } from 'vitest'
import postcss from 'postcss'
import tailwindcss from '@tailwindcss/postcss'
import dashboardSource from '../pages/DashboardPage.tsx?raw'

// The Dashboard's "Formats on disk" bar has three segments: ebook only,
// audiobook only, and both. They are categories, so they get fixed colours
// of their own (--format-* in index.css) rather than the accent: when the
// ebook segment was the accent fill, the blue preset made it the same blue
// as the "both" segment, rgb(20, 71, 230) for each.
//
// Measured here, from index.css as the build compiles it: the three stay
// apart from each other in both themes, also for the two common colour
// vision deficiencies; each is a visible shape on the page and on a card
// (3:1, WCAG 1.4.11; every value is also printed as text beside its
// swatch); and no accent preset can change one.

type Theme = 'light' | 'dark'
const FORMAT_TOKENS = ['format-ebook', 'format-audiobook', 'format-both'] as const
const SURFACES: Record<Theme, Array<[string, string]>> = {
  light: [['page', '#f8fafc'], ['card', '#f1f5f9']], // slate-50, slate-100
  dark: [['page', '#09090b'], ['card', '#18181b']], // zinc-950, zinc-900
}

// Raw declarations per block, so a var() reference is seen as one.
const BLOCKS: Record<Theme, Map<string, string>> = { light: new Map(), dark: new Map() }
const PRESETS: Array<{ name: string; decls: Map<string, string> }> = []

beforeAll(async () => {
  const { css } = await postcss([tailwindcss()]).process('@import "./index.css";', { from: 'src/formatColours.test.css' })
  const decls = (body = '') => new Map([...body.matchAll(/--([\w-]+):\s*([^;]+);/g)].map(m => [m[1], m[2].trim()]))
  BLOCKS.light = decls(css.match(/(?:^|[}\s]):root\s*\{([^}]*)\}/)?.[1])
  BLOCKS.dark = decls(css.match(/(?:^|[}\s])html\.dark\s*\{([^}]*)\}/)?.[1])
  for (const [, dark, name, body] of css.matchAll(/(?:^|[}\s])html(\.dark)?\[data-accent=["']?([\w-]+)["']?\]\s*\{([^}]*)\}/g)) {
    PRESETS.push({ name: `${name}${dark ? ' dark' : ''}`, decls: decls(body) })
  }
}, 60_000)

const hex = (theme: Theme, name: string) => BLOCKS[theme].get(name) ?? ''

function channels(h: string): number[] {
  return [0, 1, 2].map(i => parseInt(h.slice(1 + 2 * i, 3 + 2 * i), 16) / 255)
}
function toLinear(c: number): number {
  return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
}
function luminance(h: string): number {
  const [r, g, b] = channels(h).map(toLinear)
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

// OKLab from linear sRGB (Björn Ottosson's matrices). Euclidean distance in
// OKLab is a perceptual colour difference: about 0.02 is just noticeable.
function oklab([r, g, b]: number[]): number[] {
  const l = Math.cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b)
  const m = Math.cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
  const s = Math.cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
  return [
    0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s,
    1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s,
    0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s,
  ]
}

// Deuteranopia and protanopia at full severity (Machado, Oliveira and
// Fernandes 2009), applied to linear sRGB. Together they are most colour
// vision deficiency; ebook green against the two blue-violets is the pair
// they are most likely to merge.
const VISION: Record<string, number[][] | null> = {
  typical: null,
  deuteranopia: [[0.367322, 0.860646, -0.227968], [0.280085, 0.672501, 0.047413], [-0.01182, 0.04294, 0.968881]],
  protanopia: [[0.152286, 1.052583, -0.204868], [0.114503, 0.786281, 0.099216], [-0.003882, -0.048116, 1.051998]],
}
function seen(h: string, matrix: number[][] | null): number[] {
  const lin = channels(h).map(toLinear)
  const out = matrix ? matrix.map(row => Math.min(1, Math.max(0, row[0] * lin[0] + row[1] * lin[1] + row[2] * lin[2]))) : lin
  return oklab(out)
}
const distance = (a: number[], b: number[]) => Math.hypot(a[0] - b[0], a[1] - b[1], a[2] - b[2])

// Floors with room under the chosen values (typical 0.16, simulated 0.10 at
// the closest pair, the light theme's indigo and violet).
const MIN_DISTANCE: Record<string, number> = { typical: 0.12, deuteranopia: 0.08, protanopia: 0.08 }

describe('Dashboard format colours', () => {
  it('are defined as literal colours in both themes', () => {
    for (const theme of ['light', 'dark'] as const) {
      for (const name of FORMAT_TOKENS) expect(hex(theme, name), `--${name} ${theme}`).toMatch(/^#[0-9a-f]{6}$/i)
    }
  })

  for (const theme of ['light', 'dark'] as const) {
    for (const [vision, matrix] of Object.entries(VISION)) {
      it(`stay apart from each other in ${theme} for ${vision} vision`, () => {
        const close: string[] = []
        for (let i = 0; i < FORMAT_TOKENS.length; i++) {
          for (let j = i + 1; j < FORMAT_TOKENS.length; j++) {
            const [a, b] = [FORMAT_TOKENS[i], FORMAT_TOKENS[j]]
            const d = distance(seen(hex(theme, a), matrix), seen(hex(theme, b), matrix))
            if (!(d >= MIN_DISTANCE[vision])) close.push(`--${a} and --${b}: ${d.toFixed(3)}`)
          }
        }
        expect(close, close.join('\n')).toEqual([])
      })
    }

    it(`are each at least 3:1 on the page and on a card in ${theme}`, () => {
      for (const name of FORMAT_TOKENS) {
        for (const [surface, bg] of SURFACES[theme]) {
          expect(contrast(hex(theme, name), bg), `--${name} ${theme} on the ${surface}`).toBeGreaterThanOrEqual(3)
        }
      }
    })
  }

  it('do not depend on the accent: no preset sets one, and none is a reference to another token', () => {
    for (const { name, decls } of PRESETS) {
      expect([...decls.keys()].filter(k => k.startsWith('format-')), name).toEqual([])
    }
    for (const theme of ['light', 'dark'] as const) {
      for (const name of FORMAT_TOKENS) expect(hex(theme, name)).not.toMatch(/var\(/)
    }
  })

  it('are what the format bar and its legend use, with no accent class among them', () => {
    const parts = dashboardSource.match(/const formatParts = \[([\s\S]*?)\n {2}\]/)?.[1] ?? ''
    expect([...parts.matchAll(/cls: '([^']+)'/g)].map(m => m[1])).toEqual(['bg-format-ebook', 'bg-format-audiobook', 'bg-format-both'])
    expect(parts).not.toMatch(/accent/)
  })

  // The collision this replaced: the ebook segment was --accent-fill and
  // "both" was --progress-fill, and the blue preset sets the accent fill to
  // the progress fill's blue-700.
  it('regression: the blue accent fill equals the progress fill', () => {
    const blue = PRESETS.find(p => p.name === 'blue')
    if (!blue) return // the accent presets are not on this branch
    expect(blue.decls.get('accent-fill')?.toLowerCase()).toBe(hex('light', 'progress-fill').toLowerCase())
  })
})
