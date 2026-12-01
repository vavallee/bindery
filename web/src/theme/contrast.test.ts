import { describe, it, expect, beforeAll } from 'vitest'
import { COVER_COLORS, COVER_FG, coverColorFor } from '../components/coverPalette'
import { SELECTED_HOVER_DARK } from '../components/DataTable'
import { TOAST_FILL } from '../pages/settings/toastBus'
import { bookStatusBadge } from '../components/bookStatus'
import dataTableSource from '../components/DataTable.tsx?raw'
import postcss from 'postcss'
import tailwindcss from '@tailwindcss/postcss'
import { ACCENTS, DEFAULT_ACCENT } from '../theme'

// WCAG 2.1 relative-luminance + contrast ratio for sRGB hex colors.
function srgbToLinear(c: number): number {
  const cs = c / 255
  return cs <= 0.03928 ? cs / 12.92 : Math.pow((cs + 0.055) / 1.055, 2.4)
}
function luminance(hex: string): number {
  const h = hex.replace('#', '')
  const r = parseInt(h.slice(0, 2), 16)
  const g = parseInt(h.slice(2, 4), 16)
  const b = parseInt(h.slice(4, 6), 16)
  return 0.2126 * srgbToLinear(r) + 0.7152 * srgbToLinear(g) + 0.0722 * srgbToLinear(b)
}
function contrast(a: string, b: string): number {
  const la = luminance(a)
  const lb = luminance(b)
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
}

// Surfaces the tokens render on. Light: slate-50 page / slate-100 cards.
// Dark: zinc-950 page / zinc-900 cards.
const SURFACES = {
  lightPage: '#f8fafc',
  lightCard: '#f1f5f9',
  darkPage: '#09090b',
  darkCard: '#18181b',
}

// The semantic tokens, read from index.css as the production build compiles
// it rather than copied here, so a change there is what gets measured (#3084).
// Built through PostCSS like indexCss.test.ts: a ?raw import of a CSS file is
// empty under Vitest.
type Token = 'fg-muted' | 'accent-text'
type Theme = 'light' | 'dark'
const TOKEN_NAMES: Token[] = ['fg-muted', 'accent-text']
const TOKENS = new Map<Token, Record<Theme, string>>()
// Every `--name: #rrggbb` in each theme's block, for the status tokens (#3994).
const ALL_TOKENS: Record<Theme, Map<string, string>> = { light: new Map(), dark: new Map() }
const token = (name: Token, theme: Theme) => (theme === 'dark' ? TOKENS.get(name)?.dark : TOKENS.get(name)?.light) ?? ''
// The accent preset blocks, html[data-accent="blue"] and
// html.dark[data-accent="blue"], as written in index.css: only the tokens each
// block sets, keyed by preset name.
const PRESET_BLOCKS: Record<Theme, Map<string, Map<string, string>>> = { light: new Map(), dark: new Map() }

beforeAll(async () => {
  const { css } = await postcss([tailwindcss()]).process('@import "./index.css";', { from: 'src/contrast.test.css' })
  const values = (body = '') => new Map([...body.matchAll(/--([\w-]+):\s*(#[0-9a-fA-F]{6})/g)].map(m => [m[1], m[2]]))
  const light = values(css.match(/(?:^|[}\s]):root\s*\{([^}]*)\}/)?.[1])
  const dark = values(css.match(/(?:^|[}\s])html\.dark\s*\{([^}]*)\}/)?.[1])
  ALL_TOKENS.light = light
  ALL_TOKENS.dark = dark
  for (const [, dark, name, body] of css.matchAll(/(?:^|[}\s])html(\.dark)?\[data-accent=["']?([\w-]+)["']?\]\s*\{([^}]*)\}/g)) {
    PRESET_BLOCKS[dark ? 'dark' : 'light'].set(name, values(body))
  }
  for (const name of TOKEN_NAMES) {
    TOKENS.set(name, { light: light.get(name) ?? '', dark: dark.get(name) ?? '' })
  }
}, 60_000)

const AA_NORMAL = 4.5

describe('theme text tokens meet WCAG AA on app surfaces', () => {
  it('reads both tokens for both themes from index.css', () => {
    for (const name of TOKEN_NAMES) {
      expect(token(name, 'light')).toMatch(/^#[0-9a-f]{6}$/i)
      expect(token(name, 'dark')).toMatch(/^#[0-9a-f]{6}$/i)
    }
  })

  const cases: Array<[string, Token, Theme, string]> = [
    ['fg-muted light on slate-50', 'fg-muted', 'light', SURFACES.lightPage],
    ['fg-muted light on slate-100', 'fg-muted', 'light', SURFACES.lightCard],
    ['fg-muted dark on zinc-950', 'fg-muted', 'dark', SURFACES.darkPage],
    ['fg-muted dark on zinc-900', 'fg-muted', 'dark', SURFACES.darkCard],
    ['accent-text light on slate-50', 'accent-text', 'light', SURFACES.lightPage],
    ['accent-text light on slate-100', 'accent-text', 'light', SURFACES.lightCard],
    ['accent-text dark on zinc-950', 'accent-text', 'dark', SURFACES.darkPage],
    ['accent-text dark on zinc-900', 'accent-text', 'dark', SURFACES.darkCard],
  ]
  for (const [name, tokenName, theme, bg] of cases) {
    it(`${name} >= ${AA_NORMAL}:1`, () => {
      expect(contrast(token(tokenName, theme), bg)).toBeGreaterThanOrEqual(AA_NORMAL)
    })
  }

  it('regression: the old bare emerald-400 fails on light (why accent-text exists)', () => {
    expect(contrast('#34d399', SURFACES.lightCard)).toBeLessThan(AA_NORMAL)
  })
})

// The tokens are AA on the page and on cards, but not on every background a
// class string can put them on: fg-muted's zinc-400 is 4.08:1 on zinc-700.
// So every class string in the source that sets a token together with a
// slate, zinc or emerald background is measured, in each theme, against that
// background; a translucent one is mixed over the card of its theme, and one
// with no dark: variant counts for both themes. Emerald is here because
// accent-text sits on green tints: emerald-700 is 4.19:1 on emerald-500/20. A
// string that overrides the token's colour for a theme (dark:text-zinc-300)
// is measured with the override. A background set in a different string, as
// a ternary often does, is not seen: this guards the common badge shape.
// Tailwind v4 palette values, from tailwindcss/theme.css converted to sRGB.
const PALETTE = new Map([
  ['white', '#ffffff'],
  ['slate-50', '#f8fafc'],
  ['slate-100', '#f1f5f9'],
  ['slate-200', '#e2e8f0'],
  ['slate-300', '#cad5e2'],
  ['zinc-700', '#3f3f46'],
  ['zinc-800', '#27272a'],
  ['zinc-900', '#18181b'],
  ['zinc-950', '#09090b'],
  ['emerald-400', '#00d492'],
  ['emerald-500', '#00bc7d'],
])
const TEXT_OVERRIDE = new Map([
  ['zinc-200', '#e4e4e7'],
  ['zinc-300', '#d4d4d8'],
  ['slate-700', '#314158'],
  ['slate-800', '#1d293d'],
])
// A background, and an override of the token's colour, as each theme spells
// them, the colour in group 1. A background's opacity (bg-zinc-800/50) is
// split off before matching.
const CLASSES: Record<Theme, { bg: RegExp; text: RegExp }> = {
  light: { bg: /^bg-((?:slate|zinc|emerald)-\d+|white)$/, text: /^text-((?:slate|zinc)-\d+)$/ },
  dark: { bg: /^dark:bg-((?:slate|zinc|emerald)-\d+|white)$/, text: /^dark:text-((?:slate|zinc)-\d+)$/ },
}

function mix(fg: string, bg: string, alpha: number): string {
  const ch = (h: string, i: number) => parseInt(h.slice(1 + 2 * i, 3 + 2 * i), 16)
  return '#' + [0, 1, 2].map(i => Math.round(ch(fg, i) * alpha + ch(bg, i) * (1 - alpha)).toString(16).padStart(2, '0')).join('')
}

const sources = import.meta.glob('../**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>

describe('tokens on the backgrounds the source puts them on', () => {
  it('stay AA in both themes', () => {
    const failures: string[] = []
    let checked = 0
    for (const [file, source] of Object.entries(sources)) {
      if (/\.test\.tsx?$/.test(file)) continue
      for (const [, str] of source.matchAll(/["'`]([^"'`]*\btext-(?:fg-muted|accent-text)\b[^"'`]*)["'`]/g)) {
        const classes = str.split(/\s+/)
        // Every class that sets a token is measured, a variant one
        // (hover:text-accent-text) like a resting one: it sits on the same
        // background. A string that mentions a token but spells it in a form
        // this scan does not parse (an opacity, a template fragment) is a
        // failure rather than a silent skip, so nothing goes unmeasured.
        const tokenClasses = classes.filter(c => /^(?:[a-z-]+:)*text-(?:fg-muted|accent-text)$/.test(c))
        if (tokenClasses.length === 0) {
          failures.push(`${file}: a token class this scan cannot measure in "${str.trim()}"`)
          continue
        }
        for (const tokenClass of tokenClasses) {
          const variant = tokenClass.slice(0, tokenClass.lastIndexOf('text-'))
          const tokenName = tokenClass.slice(variant.length + 'text-'.length) as Token
          for (const theme of ['light', 'dark'] as const) {
            const { bg: bgPattern, text: textPattern } = theme === 'dark' ? CLASSES.dark : CLASSES.light
            const ownBg = classes.find(c => bgPattern.test(c.split('/')[0]))
            const sharedBg = theme === 'dark' && !classes.some(c => c.startsWith('dark:bg-'))
              ? classes.find(c => CLASSES.light.bg.test(c.split('/')[0]))
              : undefined
            const bgClass = ownBg ?? sharedBg
            const [bgBase, opacity] = bgClass?.split('/') ?? []
            const ground = bgBase && PALETTE.get(bgBase.match(ownBg ? bgPattern : CLASSES.light.bg)![1])
            if (!bgClass || !ground) continue
            const card = theme === 'dark' ? SURFACES.darkCard : SURFACES.lightCard
            const bg = opacity ? mix(ground, card, Number(opacity) / 100) : ground
            // An override of the resting colour (dark:text-zinc-300) applies to
            // the resting token only; a hover token keeps its own colour.
            const overrideMatch = variant && variant !== 'dark:' ? undefined : classes.map(c => c.match(textPattern)).find(m => m)
            const override = overrideMatch?.[0]
            const fg = overrideMatch ? TEXT_OVERRIDE.get(overrideMatch[1]) : token(tokenName, theme)
            if (!fg) continue
            checked++
            const ratio = contrast(fg, bg)
            if (ratio < AA_NORMAL) failures.push(`${file}: ${theme} ${override ?? tokenClass} on ${bgClass} is ${ratio.toFixed(2)}:1 in "${str.trim()}"`)
          }
        }
      }
    }
    expect(checked).toBeGreaterThan(20)
    expect(failures, failures.join('\n')).toEqual([])
  })

  // Why the green tints spell out emerald-800 for light rather than use
  // accent-text: the token is AA on surfaces, not on its own hue (#3084).
  it('regression: accent-text fails on the emerald-500/20 tint, emerald-800 passes', () => {
    const tint = mix(PALETTE.get('emerald-500')!, SURFACES.lightCard, 0.2)
    expect(contrast(token('accent-text', 'light'), tint)).toBeLessThan(AA_NORMAL)
    expect(contrast('#006045', tint)).toBeGreaterThanOrEqual(AA_NORMAL)
  })
})

// The tokens are not the only text colours: badges and chips set an explicit
// hue on a tint (bg-red-500/20 text-red-800), chosen per theme by hand. Every
// class string with both a text colour and a background is measured too, in
// each theme, with the dark: class where there is one and the shared class
// where there is not; a translucent background is mixed over the card. The
// palette is read from Tailwind's own theme, so any hue and shade can be
// measured (#3084).
const TAILWIND = new Map<string, string>([['white', '#ffffff'], ['black', '#000000']])

// OKLCH to sRGB hex, as the browser converts Tailwind v4's colours, clamped to
// the sRGB gamut.
function oklchToHex(l: number, c: number, h: number): string {
  const a = c * Math.cos((h * Math.PI) / 180)
  const b = c * Math.sin((h * Math.PI) / 180)
  const lp = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3
  const mp = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3
  const sp = (l - 0.0894841775 * a - 1.291485548 * b) ** 3
  const linear = [
    4.0767416621 * lp - 3.3077115913 * mp + 0.2309699292 * sp,
    -1.2684380046 * lp + 2.6097574011 * mp - 0.3413193965 * sp,
    -0.0041960863 * lp - 0.7034186147 * mp + 1.707614701 * sp,
  ]
  const encode = (x: number) => {
    const v = Math.min(Math.max(x, 0), 1)
    return v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055
  }
  return '#' + linear.map(x => Math.round(encode(x) * 255).toString(16).padStart(2, '0')).join('')
}

beforeAll(async () => {
  const { css } = await postcss([tailwindcss()]).process('@import "tailwindcss/theme.css" theme(static);', { from: 'src/contrast.test.css' })
  for (const [, name, l, c, h] of css.matchAll(/--color-([a-z]+-\d+):\s*oklch\(([\d.]+)% ([\d.]+) ([\d.]+)\)/g)) {
    TAILWIND.set(name, oklchToHex(Number(l) / 100, Number(c), Number(h)))
  }
}, 60_000)

// A text class also sets a checkbox's tick colour; that is not text.
const NOT_TEXT = new Set([
  '../components/CatalogueReconciliationModal.tsx text-red-600',
  // The recommendation card's stars are decoration beside the rating, which
  // is stated as text (#3396).
  '../components/RecommendationCard.tsx text-amber-500',
  // The upgrade checkboxes' tick (#3661).
  '../pages/settings/QualityTab.tsx text-emerald-600',
])

const GREYS = /^(?:slate|zinc|gray|neutral|stone)-/

const HUE_TEXT = /^(dark:)?text-([a-z]+-\d+|white|black)$/
const HUE_BG = /^(dark:)?bg-([a-z]+-\d+|white|black)$/

describe('explicit text colours on the background in the same string', () => {
  it('reads the Tailwind palette', () => {
    expect(TAILWIND.get('red-800')).toMatch(/^#[0-9a-f]{6}$/)
  })

  it('stay AA in both themes', () => {
    const failures: string[] = []
    let checked = 0
    for (const [file, source] of Object.entries(sources)) {
      if (/\.test\.tsx?$/.test(file)) continue
      for (const [, str] of source.matchAll(/["'`]([^"'`]*\btext-[a-z]+-\d+[^"'`]*)["'`]/g)) {
        const classes = str.split(/\s+/)
        for (const theme of ['light', 'dark'] as const) {
          // The dark: class when the string has one, else the shared class.
          // A background's opacity (bg-red-500/20) is split off before matching.
          const pick = (pattern: RegExp) => {
            const matches = classes.map(c => c.split('/')[0].match(pattern)).filter((m): m is RegExpMatchArray => m !== null)
            const own = matches.find(m => Boolean(m[1]) === (theme === 'dark'))
            return own ?? (theme === 'dark' ? matches.find(m => !m[1]) : undefined)
          }
          const text = pick(HUE_TEXT)
          const ground = pick(HUE_BG)
          if (!text || !ground || NOT_TEXT.has(`${file} ${text[0]}`)) continue
          const opacity = classes.find(c => c.split('/')[0] === ground[0])?.split('/')[1]
          const fg = TAILWIND.get(text[2])
          const base = TAILWIND.get(ground[2])
          if (!fg || !base) continue
          const card = theme === 'dark' ? SURFACES.darkCard : SURFACES.lightCard
          const bg = opacity ? mix(base, card, Number(opacity) / 100) : base
          checked++
          const ratio = contrast(fg, bg)
          const shown = opacity ? `${ground[0]}/${opacity}` : ground[0]
          if (ratio < AA_NORMAL) failures.push(`${file}: ${theme} ${text[0]} on ${shown} is ${ratio.toFixed(2)}:1`)
        }
      }
    }
    expect(checked).toBeGreaterThan(100)
    expect(failures, failures.join('\n')).toEqual([])
  })

  // The case above finds a string by its hued text class, so white text on a
  // fill (bg-amber-500 text-white, a banner or a pill) was never seen: white
  // is 2.1:1 on amber-500 and 3.7:1 on emerald-600. A hover fill is the
  // ground while the pointer is on it, so it is measured too, with the hover
  // text colour when the string sets one (hover:bg-emerald-600
  // hover:text-white). Picked per theme as above, the dark: class when the
  // string has one, else the shared class; text and fill opacity are mixed in.
  it('white and black text stay AA on the fill in the same string, resting and hovered', () => {
    const HOVER_TEXT = /^(dark:)?hover:text-([a-z]+-\d+|white|black)$/
    const HOVER_BG = /^(dark:)?hover:bg-([a-z]+-\d+|white|black)$/
    const failures: string[] = []
    let checked = 0
    for (const [file, source] of Object.entries(sources)) {
      if (/\.test\.tsx?$/.test(file)) continue
      const code = source.replace(/^\s*\/\/.*$/gm, '')
      for (const [, str] of code.matchAll(/["'`]([^"'`]*\btext-(?:white|black)\b[^"'`]*)["'`]/g)) {
        const classes = str.split(/\s+/)
        const opacityOf = (m: RegExpMatchArray) => classes.find(c => c.split('/')[0] === m[0])?.split('/')[1]
        for (const theme of ['light', 'dark'] as const) {
          const pick = (pattern: RegExp) => {
            const matches = classes.map(c => c.split('/')[0].match(pattern)).filter((m): m is RegExpMatchArray => m !== null)
            const own = matches.find(m => Boolean(m[1]) === (theme === 'dark'))
            return own ?? (theme === 'dark' ? matches.find(m => !m[1]) : undefined)
          }
          const restText = pick(HUE_TEXT)
          const restBg = pick(HUE_BG)
          const hoverText = pick(HOVER_TEXT) ?? restText
          const hoverBg = pick(HOVER_BG) ?? restBg
          const pairs: Array<[RegExpMatchArray | undefined, RegExpMatchArray | undefined]> = [[restText, restBg]]
          if (hoverText !== restText || hoverBg !== restBg) pairs.push([hoverText, hoverBg])
          const card = theme === 'dark' ? SURFACES.darkCard : SURFACES.lightCard
          for (const [text, ground] of pairs) {
            // Only white and black: a hued text colour is the case above.
            if (!text || !ground || (text[2] !== 'white' && text[2] !== 'black')) continue
            const fgBase = TAILWIND.get(text[2])
            const base = TAILWIND.get(ground[2])
            if (!fgBase || !base) continue
            const bgOpacity = opacityOf(ground)
            const bg = bgOpacity ? mix(base, card, Number(bgOpacity) / 100) : base
            const fgOpacity = opacityOf(text)
            const fg = fgOpacity ? mix(fgBase, bg, Number(fgOpacity) / 100) : fgBase
            checked++
            const ratio = contrast(fg, bg)
            const shown = (m: RegExpMatchArray, o?: string) => (o ? `${m[0]}/${o}` : m[0])
            if (ratio < AA_NORMAL) failures.push(`${file}: ${theme} ${shown(text, fgOpacity)} on ${shown(ground, bgOpacity)} is ${ratio.toFixed(2)}:1`)
          }
        }
      }
    }
    expect(checked).toBeGreaterThan(50)
    expect(failures, failures.join('\n')).toEqual([])
  })

  // Coloured text with no background of its own sits on whatever its parent
  // paints, which a string cannot show. It is measured on the page and on the
  // card of each theme, the two surfaces nearly all of it lands on: the dark:
  // class on dark when the string has one, else the one class it has, which
  // shows in both themes. Text opacity (dark:text-amber-500/90) is mixed in.
  // Greys are left to the tokens above.
  it('stay AA on the page and on cards when the string has no background', () => {
    const failures: string[] = []
    let checked = 0
    for (const [file, source] of Object.entries(sources)) {
      if (/\.test\.tsx?$/.test(file)) continue
      // Comments quote old class strings (buttons.ts does); skip them.
      const code = source.replace(/^\s*\/\/.*$/gm, '')
      for (const [, str] of code.matchAll(/["'`]([^"'`]*\btext-[a-z]+-\d+[^"'`]*)["'`]/g)) {
        const classes = str.split(/\s+/)
        if (classes.some(c => HUE_BG.test(c.split('/')[0]))) continue
        const texts = classes
          .map(c => ({ m: c.split('/')[0].match(HUE_TEXT), opacity: c.split('/')[1] }))
          .filter((t): t is { m: RegExpMatchArray, opacity: string } => t.m !== null)
        const light = texts.find(t => !t.m[1])
        const dark = texts.find(t => t.m[1]) ?? light
        for (const [theme, t] of [['light', light], ['dark', dark]] as const) {
          if (!t) continue
          const text = t.m
          if (GREYS.test(text[2]) || NOT_TEXT.has(`${file} ${text[0]}`)) continue
          const colour = TAILWIND.get(text[2])
          if (!colour) continue
          const grounds = theme === 'dark'
            ? [['the page', SURFACES.darkPage], ['a card', SURFACES.darkCard]]
            : [['the page', SURFACES.lightPage], ['a card', SURFACES.lightCard]]
          for (const [name, bg] of grounds) {
            checked++
            const fg = t.opacity ? mix(colour, bg, Number(t.opacity) / 100) : colour
            const ratio = contrast(fg, bg)
            if (ratio < AA_NORMAL) failures.push(`${file}: ${theme} ${text[0]} on ${name} is ${ratio.toFixed(2)}:1`)
          }
        }
      }
    }
    // 40 pairs are left after the move to the status tokens (#3994), the
    // indigo, violet and purple category colours and the
    // allowlisted files; this is the floor just under them.
    expect(checked).toBeGreaterThan(30)
    expect(failures, failures.join('\n')).toEqual([])
  })

  // The old hover and focus scan for raw hued text was removed in #3994: no
  // hued hover class is left (the raw status classes are barred by
  // semanticColourGuard.test.ts, and the others have no hover colour), so it
  // measured nothing. Hover is covered by the token scan below, which has its
  // own minimum.
})

// A grey text colour with no background in its string sits on the page or on a
// card, and the scans above cannot measure it because they need a background
// to compare against. This is the old secondary text, text-slate-400 or
// dark:text-zinc-500 (2.5:1 and 3.7:1), which slipped through for that reason.
// Every such string is measured against the page and the card of each theme,
// with the dark: class where there is one and the shared class where not
// (#3084).
const GREY_TEXT = /^(dark:)?text-((?:slate|zinc|gray|neutral|stone)-\d+)$/
// Strings whose surface is set somewhere else, or that are exempt from the
// contrast rule, each with the reason.
const GREY_EXEMPT: Array<[string, string]> = [
  // The clear button sits on the bar's own bg-slate-800 / dark:bg-zinc-950,
  // which is set on the wrapper, and slate-400 is 5.7:1 on it.
  ['../components/BulkActionBar.tsx', 'text-slate-400'],
  // A greyed-out token chip is an inactive control (WCAG 1.4.3 exempts it).
  ['../pages/settings/NamingTemplateField.tsx', 'text-slate-400'],
  // Empty stars and the empty-state illustration are decoration, not text.
  ['../components/RecommendationCard.tsx', 'text-slate-300'],
  ['../pages/DiscoverPage.tsx', 'text-slate-300'],
]

describe('grey text colours that have no background in their string', () => {
  it('stay AA on the page and the card in both themes', () => {
    const failures: string[] = []
    let checked = 0
    for (const [file, source] of Object.entries(sources)) {
      if (/\.test\.tsx?$/.test(file)) continue
      for (const [, str] of source.matchAll(/["'`]([^"'`]*\btext-(?:slate|zinc|gray|neutral|stone)-\d+[^"'`]*)["'`]/g)) {
        const classes = str.split(/\s+/)
        if (classes.some(c => /^(dark:)?bg-/.test(c))) continue
        if (GREY_EXEMPT.some(([f, c]) => f === file && str.includes(c))) continue
        for (const theme of ['light', 'dark'] as const) {
          const matches = classes.map(c => c.match(GREY_TEXT)).filter((m): m is RegExpMatchArray => m !== null)
          // A dark: text colour that is not a grey (dark:text-white) replaces
          // the shared class in dark mode, so there is nothing grey to measure.
          const darkOther = theme === 'dark' && classes.some(c => c.startsWith('dark:text-') && !GREY_TEXT.test(c))
          const text = matches.find(m => Boolean(m[1]) === (theme === 'dark')) ?? (theme === 'dark' && !darkOther ? matches.find(m => !m[1]) : undefined)
          const fg = text && TAILWIND.get(text[2])
          if (!text || !fg) continue
          for (const [surface, bg] of theme === 'dark' ? [['page', SURFACES.darkPage], ['card', SURFACES.darkCard]] : [['page', SURFACES.lightPage], ['card', SURFACES.lightCard]]) {
            checked++
            const ratio = contrast(fg, bg)
            if (ratio < AA_NORMAL) failures.push(`${file}: ${theme} ${text[0]} on the ${surface} is ${ratio.toFixed(2)}:1 in "${str.trim().slice(0, 90)}"`)
          }
        }
      }
    }
    expect(checked).toBeGreaterThan(100)
    expect(failures, failures.join('\n')).toEqual([])
  })

  // The BulkActionBar exemption above rests on the bar's own fill, so measure
  // it: if the bar moves to a lighter fill, the clear button has to follow.
  it('the bulk action bar clear button stays AA on the bar in both themes', () => {
    const bar = sources['../components/BulkActionBar.tsx']
    expect(bar).toContain('bg-slate-800 dark:bg-zinc-950')
    expect(bar).toMatch(/clearClass = '[^']*\btext-slate-400\b/)
    expect(contrast(TAILWIND.get('slate-400')!, TAILWIND.get('slate-800')!)).toBeGreaterThanOrEqual(AA_NORMAL)
    expect(contrast(TAILWIND.get('slate-400')!, TAILWIND.get('zinc-950')!)).toBeGreaterThanOrEqual(AA_NORMAL)
  })
})

// CoverPlaceholder paints its own ground, so its text contrast is
// theme-independent — but the tile still has to read as an object against both
// page surfaces, which is what pins the palette to the 700 level.
const AA_NON_TEXT = 3

describe('CoverPlaceholder palette', () => {
  for (const color of COVER_COLORS) {
    it(`${color.className}: white title >= ${AA_NORMAL}:1`, () => {
      expect(contrast(COVER_FG, color.bg)).toBeGreaterThanOrEqual(AA_NORMAL)
    })

    it(`${color.className}: tile edge >= ${AA_NON_TEXT}:1 on both page surfaces`, () => {
      expect(contrast(color.bg, SURFACES.lightPage)).toBeGreaterThanOrEqual(AA_NON_TEXT)
      expect(contrast(color.bg, SURFACES.darkPage)).toBeGreaterThanOrEqual(AA_NON_TEXT)
    })
  }

  it('regression: a 900-level ground dissolves into the dark page', () => {
    // Why the palette sits at 700 and not deeper. zinc-800 — what the old flat
    // placeholder used — is worse still.
    expect(contrast('#7f1d1d', SURFACES.darkPage)).toBeLessThan(AA_NON_TEXT)
    expect(contrast('#27272a', SURFACES.darkPage)).toBeLessThan(AA_NON_TEXT)
  })

  it('assigns a stable colour per id', () => {
    expect(coverColorFor(42)).toBe(coverColorFor(42))
    expect(coverColorFor(42)).toBe(coverColorFor('42'))
  })

  it('spreads ids across the whole palette', () => {
    const seen = new Set(Array.from({ length: 400 }, (_, i) => coverColorFor(i + 1).className))
    expect(seen.size).toBe(COVER_COLORS.length)
  })
})

// A selected table row under the pointer in dark mode. emerald-900 left the
// muted text at 3.8:1.
describe('DataTable selected row hover', () => {
  it('keeps muted text AA in dark mode', () => {
    // The row's colours are tokens now (#3994); the dark hover keeps its old value.
    expect(dataTableSource).toContain('bg-row-selected hover:bg-row-selected-hover')
    expect(tok('row-selected-hover', 'dark')).toBe(SELECTED_HOVER_DARK)
    expect(contrast(token('fg-muted', 'dark'), SELECTED_HOVER_DARK)).toBeGreaterThanOrEqual(AA_NORMAL)
  })

  it('keeps muted text AA on the selected row and its hover in both themes', () => {
    for (const theme of ['light', 'dark'] as const) {
      for (const name of ['row-selected', 'row-selected-hover']) {
        expect(contrast(token('fg-muted', theme), tok(name, theme)), `${name} ${theme}`).toBeGreaterThanOrEqual(AA_NORMAL)
      }
    }
    expect(tok('row-selected', 'light')).toBe(TAILWIND.get('emerald-50'))
    expect(tok('row-selected-hover', 'light')).toBe(TAILWIND.get('emerald-100'))
    expect(tok('row-selected', 'dark')).toBe(TAILWIND.get('emerald-950'))
  })
})

// The Settings save toast (#3991) sets white text on a red or emerald fill. The
// scanners above read a text colour and a fill out of one quoted string, and
// the toast's classes used to be split across a ternary where they saw
// neither, so the fills are named whole in toastBus.ts and measured here.
describe('Settings save toast', () => {
  // The toast now names token classes (#3994), measured in both themes.
  for (const [kind, status] of [['success', 'success'], ['error', 'danger']] as const) {
    for (const theme of ['light', 'dark'] as const) {
      it(`${kind}: on-fill text on its fill is at least ${AA_NORMAL}:1 in ${theme}`, () => {
        expect(TOAST_FILL[kind].split(/\s+/).sort()).toEqual([`bg-${status}-fill`, 'text-on-fill'])
        expect(contrast(tok('on-fill', theme), tok(`${status}-fill`, theme))).toBeGreaterThanOrEqual(AA_NORMAL)
      })
    }
  }

  // The fills keep the shades the toast had before the tokens: emerald-700
  // and red-600, 5.4:1 and 4.8:1 against white (#4070).
  it('keeps the measured fills', () => {
    expect(tok('success-fill', 'light')).toBe(TAILWIND.get('emerald-700'))
    expect(tok('danger-fill', 'light')).toBe(TAILWIND.get('red-600'))
    expect(contrast('#ffffff', TAILWIND.get('emerald-700')!)).toBeGreaterThanOrEqual(5.3)
    expect(contrast('#ffffff', TAILWIND.get('red-600')!)).toBeGreaterThanOrEqual(4.7)
  })
})

// Status colour tokens (#3994): success, warning, danger and info, each with
// text on a surface, text on its own tint, the tint and its border, a solid
// fill and its hover, and a marker for dots and bars. They replace the raw
// emerald, amber, red and sky classes, so each is pinned to the palette shade
// it replaced (no visual change) and measured here, in both themes, from the
// CSS as the build compiles it.
const STATUSES = { danger: 'red', warning: 'amber', success: 'emerald', info: 'sky', progress: 'blue', caution: 'orange' } as const
type Status = keyof typeof STATUSES
const STATUS_NAMES = Object.keys(STATUSES) as Status[]
const tok = (name: string, theme: Theme) => ALL_TOKENS[theme].get(name) ?? ''
const SURFACE_LIST = (theme: Theme): Array<[string, string]> =>
  theme === 'dark' ? [['page', SURFACES.darkPage], ['card', SURFACES.darkCard]] : [['page', SURFACES.lightPage], ['card', SURFACES.lightCard]]
const FILL_SHADE: Record<Status, [number, number]> = { danger: [600, 700], warning: [700, 800], success: [700, 800], info: [700, 800], progress: [700, 800], caution: [700, 800] }
// What each token's value was before it became a token: the palette shade of
// the raw class it replaced, per theme. The dark tint is the old
// dark:bg-red-900/30 mixed over the dark card, as an opaque colour.
function expectedShade(status: Status, kind: string, theme: Theme): string {
  const h = STATUSES[status]
  const light: Record<string, string> = { '': '700', strong: '800', subtle: '100', border: '300', fill: String(FILL_SHADE[status][0]), 'fill-hover': String(FILL_SHADE[status][1]), marker: '500', chip: '100' }
  const dark: Record<string, string> = { '': '400', strong: '300', border: '900', fill: String(FILL_SHADE[status][0]), 'fill-hover': String(FILL_SHADE[status][1]), marker: '500', chip: '950' }
  if (theme === 'dark' && kind === 'subtle') return mix(TAILWIND.get(`${h}-900`)!, SURFACES.darkCard, 0.3)
  return TAILWIND.get(`${h}-${(theme === 'dark' ? dark : light)[kind]}`)!
}
const KINDS = ['', 'strong', 'subtle', 'border', 'fill', 'fill-hover', 'marker', 'chip']
const nameOf = (status: Status, kind: string) => (kind ? `${status}-${kind}` : status)

describe('status colour tokens (#3994)', () => {
  it('reads every token for both themes from index.css', () => {
    for (const theme of ['light', 'dark'] as const) {
      for (const status of STATUS_NAMES) {
        for (const kind of KINDS) expect(tok(nameOf(status, kind), theme), `${nameOf(status, kind)} ${theme}`).toMatch(/^#[0-9a-f]{6}$/i)
      }
      for (const name of ['on-fill', 'accent-fill', 'accent-fill-hover', 'accent-ring']) expect(tok(name, theme), `${name} ${theme}`).toMatch(/^#[0-9a-f]{6}$/i)
    }
  })

  it('each equals the palette shade it replaced, so nothing changes on screen', () => {
    for (const theme of ['light', 'dark'] as const) {
      for (const status of STATUS_NAMES) {
        for (const kind of KINDS) {
          expect(tok(nameOf(status, kind), theme), `${nameOf(status, kind)} ${theme}`).toBe(expectedShade(status, kind, theme))
        }
      }
    }
    expect(tok('accent-fill', 'light')).toBe(TAILWIND.get('emerald-700'))
    expect(tok('accent-fill-hover', 'dark')).toBe(TAILWIND.get('emerald-800'))
    expect(tok('accent-ring', 'light')).toBe(TAILWIND.get('emerald-600'))
    expect(tok('accent-ring', 'dark')).toBe(TAILWIND.get('emerald-500'))
    expect(tok('link', 'light')).toBe(TAILWIND.get('blue-600'))
    expect(tok('link', 'dark')).toBe(TAILWIND.get('blue-400'))
    expect(tok('link-fill', 'dark')).toBe(TAILWIND.get('blue-600'))
    expect(tok('link-fill-hover', 'light')).toBe(TAILWIND.get('blue-700'))
  })

  // The link blue (text links, the sign in and setup buttons) and every
  // chip tint, measured like the rest.
  for (const theme of ['light', 'dark'] as const) {
    for (const [surface, bg] of SURFACE_LIST(theme)) {
      it(`text-link ${theme} on the ${surface} >= ${AA_NORMAL}:1`, () => {
        expect(contrast(tok('link', theme), bg)).toBeGreaterThanOrEqual(AA_NORMAL)
      })
    }
    for (const fill of ['link-fill', 'link-fill-hover']) {
      it(`on-fill ${theme} on ${fill} >= ${AA_NORMAL}:1`, () => {
        expect(contrast(tok('on-fill', theme), tok(fill, theme))).toBeGreaterThanOrEqual(AA_NORMAL)
      })
    }
    for (const status of STATUS_NAMES) {
      it(`text-${status}-strong ${theme} on ${status}-chip >= ${AA_NORMAL}:1`, () => {
        expect(contrast(tok(`${status}-strong`, theme), tok(`${status}-chip`, theme))).toBeGreaterThanOrEqual(AA_NORMAL)
      })
    }
  }

  for (const theme of ['light', 'dark'] as const) {
    for (const status of STATUS_NAMES) {
      for (const [surface, bg] of SURFACE_LIST(theme)) {
        for (const kind of ['', 'strong']) {
          it(`text-${nameOf(status, kind)} ${theme} on the ${surface} >= ${AA_NORMAL}:1`, () => {
            expect(contrast(tok(nameOf(status, kind), theme), bg)).toBeGreaterThanOrEqual(AA_NORMAL)
          })
        }
        // The tint is also drawn translucent (bg-danger-subtle/40) over the
        // surface, so the strong text is measured on each mix.
        for (const alpha of [1, 0.5, 0.4]) {
          it(`text-${status}-strong ${theme} on ${status}-subtle at ${alpha * 100}% over the ${surface} >= ${AA_NORMAL}:1`, () => {
            const ground = mix(tok(`${status}-subtle`, theme), bg, alpha)
            expect(contrast(tok(`${status}-strong`, theme), ground)).toBeGreaterThanOrEqual(AA_NORMAL)
          })
        }
      }
      for (const fill of ['fill', 'fill-hover']) {
        it(`on-fill ${theme} on ${status}-${fill} >= ${AA_NORMAL}:1`, () => {
          expect(contrast(tok('on-fill', theme), tok(`${status}-${fill}`, theme))).toBeGreaterThanOrEqual(AA_NORMAL)
        })
      }
    }
    for (const fill of ['accent-fill', 'accent-fill-hover']) {
      it(`on-fill ${theme} on ${fill} >= ${AA_NORMAL}:1`, () => {
        expect(contrast(tok('on-fill', theme), tok(fill, theme))).toBeGreaterThanOrEqual(AA_NORMAL)
      })
    }
    for (const [surface, bg] of SURFACE_LIST(theme)) {
      it(`accent-ring ${theme} on the ${surface} is a visible focus ring (>= ${AA_NON_TEXT}:1)`, () => {
        expect(contrast(tok('accent-ring', theme), bg)).toBeGreaterThanOrEqual(AA_NON_TEXT)
      })
    }
  }

  // Dots, bars and rings carry no text, and the colour is repeated in a
  // label beside them. They keep the contrast of the 500 shades they were, so
  // this pins them at that floor rather than at 3:1, which amber misses.
  it('markers keep at least the contrast of the 500 shades they replaced', () => {
    for (const theme of ['light', 'dark'] as const) {
      for (const status of STATUS_NAMES) {
        for (const [, bg] of SURFACE_LIST(theme)) {
          const old = contrast(TAILWIND.get(`${STATUSES[status]}-500`)!, bg)
          expect(contrast(tok(`${status}-marker`, theme), bg)).toBeGreaterThanOrEqual(old)
        }
      }
    }
  })

  // The class strings in the source. A token text colour is measured against
  // the background in the same string (a token or a palette grey, a
  // translucent one mixed over the card), resting and hovered, in each theme:
  // the pairing the checks above cannot see, such as text-danger on
  // bg-danger-subtle. A string with no background of its own is measured on the
  // page and on the card, where nearly all of it lands.
  //
  // The scan could lose coverage without failing, by a regex that stops
  // matching a family. So the family names come from one list, every token
  // class in the source has to be recognised, each family has to be measured at
  // least this many times, and so does the total. The floors sit just under the
  // counts today (1844 pairs, 112 hover, 40 with a hover text colour); they rise
  // when a family gains users, and fall only when users move on purpose. They
  // fell once: the link hovers that were hover:text-success, and the text links
  // that were text-link, moved to the accent (accentRoles.test.ts), whose
  // text-accent-text is measured by the first scan in this file. text-link has
  // no users left, so it has no floor; the scan still recognises it.
  const TEXT_FAMILIES = ['danger', 'warning', 'success', 'info', 'progress', 'caution', 'link'] as const
  const FAMILY_FLOOR: Record<string, number> = {
    danger: 725, warning: 510, success: 210, info: 70, progress: 19, caution: 3, 'on-fill': 185,
  }
  const TOTAL_FLOOR = 1750
  const HOVER_FLOOR = 110
  const HOVER_TEXT_FLOOR = 38
  const TEXT_RE = new RegExp(`^(?:hover:)?text-(?:(?:${TEXT_FAMILIES.join('|')})(?:-strong)?|on-fill)$`)
  const TEXT_IN_STRING = new RegExp(`\\b(?:hover:)?text-(?:${[...TEXT_FAMILIES, 'on-fill'].join('|')})`)
  const familyOf = (textClass: string) => textClass.replace(/^hover:/, '').replace(/^text-/, '').replace(/-strong$/, '')
  const isTokenName = (name: string) => ALL_TOKENS.light.has(name)
  const resolveBg = (cls: string, theme: Theme, card: string): string | undefined => {
    const [base, alpha] = cls.split('/')
    const name = base.replace(/^bg-/, '')
    const hex = isTokenName(name) ? tok(name, theme) : TAILWIND.get(name)
    return hex ? (alpha ? mix(hex, card, Number(alpha) / 100) : hex) : undefined
  }
  const SCAN_SOURCES = () => Object.entries(sources)
    .filter(([file]) => !/\.test\.tsx?$/.test(file))
    .map(([file, source]) => [file, source.replace(/^\s*\/\/.*$/gm, '')] as const)

  it('every token class in the source is one the scan recognises', () => {
    const unknown: string[] = []
    for (const [file, code] of SCAN_SOURCES()) {
      for (const m of code.matchAll(/(?<![\w-])((?:[a-z-]+:)*)(text|bg)-([a-z][a-z-]*)(?:\/\d+)?(?![\w-])/g)) {
        const util = m[2]
        const name = m[3]
        if (!isTokenName(name)) continue
        // fg-muted and accent-text are measured by the first scan, and a token
        // such as accent-ring is for rings and borders, not text.
        if (util === 'text' && !TEXT_RE.test(`text-${name}`) && !['fg-muted', 'accent-text'].includes(name)) unknown.push(`${file}: text-${name}`)
        if (util === 'bg' && !resolveBg(`bg-${name}`, 'light', SURFACES.lightCard)) unknown.push(`${file}: bg-${name}`)
      }
    }
    expect(unknown, 'a token class the contrast scan cannot read').toEqual([])
  })

  it('token text stays AA on the background in the same string, and no family loses coverage', () => {
    const failures: string[] = []
    const perFamily = new Map<string, number>()
    let checked = 0
    let hoverChecked = 0
    let hoverTextChecked = 0
    const count = (textClass: string) => {
      const family = textClass === 'text-on-fill' || textClass === 'hover:text-on-fill' ? 'on-fill' : familyOf(textClass)
      perFamily.set(family, (perFamily.get(family) ?? 0) + 1)
    }
    for (const [file, code] of SCAN_SOURCES()) {
      for (const [, str] of code.matchAll(new RegExp(`["'\`]([^"'\`]*${TEXT_IN_STRING.source}[^"'\`]*)["'\`]`, 'g'))) {
        const classes = str.split(/\s+/)
        const hasBg = classes.some(c => /^(?:dark:|hover:)*bg-/.test(c))
        for (const theme of ['light', 'dark'] as const) {
          const card = theme === 'dark' ? SURFACES.darkCard : SURFACES.lightCard
          const page = theme === 'dark' ? SURFACES.darkPage : SURFACES.lightPage
          // The dark: background wins in dark mode; else the shared one.
          const bgFor = (prefix: string) => {
            const own = theme === 'dark' ? classes.find(c => c.startsWith(`dark:${prefix}bg-`)) : undefined
            return own ? own.slice(5 + prefix.length) : classes.find(c => c.startsWith(`${prefix}bg-`))?.slice(prefix.length)
          }
          const rest = bgFor('')
          const hover = bgFor('hover:') ?? rest
          const restText = classes.find(c => TEXT_RE.test(c) && !c.startsWith('hover:'))
          const hoverText = classes.find(c => TEXT_RE.test(c) && c.startsWith('hover:')) ?? restText
          const grounds: Array<[string, string | undefined, string | undefined]> = hasBg
            ? [['rest', rest, restText], ['hover', hover, hoverText]]
            : [
              ['rest on a card', card, restText],
              ['rest on the page', page, restText],
              ['hover on a card', card, hoverText],
              ['hover on the page', page, hoverText],
            ]
          for (const [state, bgClass, textClass] of grounds) {
            if (!bgClass || !textClass) continue
            // White on a fill needs the fill; with none in the string it is set by a parent.
            if (!hasBg && familyOf(textClass) === 'on-fill') continue
            if (state.startsWith('hover') && hoverText === restText && !hasBg) continue
            const bg = hasBg ? resolveBg(bgClass, theme, card) : bgClass
            const fg = tok(textClass.replace(/^hover:text-/, '').replace(/^text-/, ''), theme)
            if (!bg || !fg) continue
            checked++
            count(textClass)
            if (state.startsWith('hover') && (hover !== rest || hoverText !== restText)) hoverChecked++
            if (state.startsWith('hover') && hoverText !== restText) hoverTextChecked++
            const ratio = contrast(fg, bg)
            if (ratio < AA_NORMAL) failures.push(`${file}: ${theme} ${state} ${textClass} on ${bgClass} is ${ratio.toFixed(2)}:1 in "${str.trim().slice(0, 90)}"`)
          }
        }
      }
    }
    expect(failures, failures.join('\n')).toEqual([])
    for (const [family, floor] of Object.entries(FAMILY_FLOOR)) {
      expect(perFamily.get(family) ?? 0, `pairs measured for ${family}`).toBeGreaterThan(floor)
    }
    expect(hoverChecked, 'hover pairs measured').toBeGreaterThan(HOVER_FLOOR)
    expect(hoverTextChecked, 'hover text colours measured').toBeGreaterThan(HOVER_TEXT_FLOOR)
    expect(checked, 'pairs measured').toBeGreaterThan(TOTAL_FLOOR)
  })
})

// The book status badges that stay on palette greys: skipped, wanted but not
// monitored, and an unknown status. Their classes are read from bookStatusBadge
// itself, so a shade change re-checks contrast: slate-600 on slate-300 is 5.10
// in light, zinc-300 on zinc-700 is 7.07 in dark (#3994 moved the coloured
// badges to tokens, and this was left without its explicit check).
describe('book status badges on greys', () => {
  const t = ((key: string) => key) as unknown as Parameters<typeof bookStatusBadge>[2]
  const cases: Array<[string, string, boolean]> = [['skipped', 'skipped', true], ['wanted but not monitored', 'wanted', false], ['unknown status', 'weird', true]]
  for (const [name, status, monitored] of cases) {
    for (const theme of ['light', 'dark'] as const) {
      it(`${name} passes AA in ${theme}`, () => {
        const classes = bookStatusBadge(status, monitored, t).colorClass.split(/\s+/)
        const prefix = theme === 'dark' ? 'dark:' : ''
        const bg = classes.find(c => c.startsWith(`${prefix}bg-`))?.slice(prefix.length + 3)
        const text = classes.find(c => c.startsWith(`${prefix}text-`))?.slice(prefix.length + 5)
        expect(bg && text, classes.join(' ')).toBeTruthy()
        const fg = TAILWIND.get(text!)
        const ground = TAILWIND.get(bg!)
        expect(fg && ground, `${text} on ${bg}`).toBeTruthy()
        expect(contrast(fg!, ground!)).toBeGreaterThanOrEqual(AA_NORMAL)
      })
    }
  }
})

// Accent presets (Settings → General → Appearance). Each one replaces the
// accent tokens and the selected row through a data-accent block in index.css,
// over the base theme blocks; emerald is the default and has no block. Every
// preset is measured in both themes with the same rules as the default: accent
// text AA on the page, the card and a selected row, white on-fill AA on the
// fill and its hover, the ring 3:1 on the page and card, and the row's own
// text (primary, muted) AA on the selected row and its hover.
describe('accent presets', () => {
  const ACCENT_TOKENS = ['accent-text', 'accent-fill', 'accent-fill-hover', 'accent-ring']
  const PRESET_TOKENS = [...ACCENT_TOKENS, 'row-selected', 'row-selected-hover']
  const ROW_TEXT: Record<Theme, string> = { light: '#1d293d', dark: '#e4e4e7' } // slate-800, zinc-200
  const presetNames = (theme: Theme) => [...PRESET_BLOCKS[theme].keys()].sort()
  const accentTokens = (accent: string, theme: Theme): Map<string, string> =>
    new Map([...ALL_TOKENS[theme], ...(PRESET_BLOCKS[theme].get(accent) ?? [])])

  it('the preset blocks in index.css are exactly ACCENTS in src/theme.ts, in both themes', () => {
    const expected = ACCENTS.filter(a => a !== DEFAULT_ACCENT).sort()
    expect(presetNames('light')).toEqual(expected)
    expect(presetNames('dark')).toEqual(expected)
    expect(ACCENTS).toContain(DEFAULT_ACCENT)
  })

  it('every preset block defines the four accent tokens and the selected row', () => {
    const missing: string[] = []
    for (const theme of ['light', 'dark'] as const) {
      for (const [accent, block] of PRESET_BLOCKS[theme]) {
        for (const name of PRESET_TOKENS) if (!/^#[0-9a-f]{6}$/i.test(block.get(name) ?? '')) missing.push(`${accent} ${theme}: --${name}`)
      }
    }
    expect(missing, 'a preset block without one of its tokens').toEqual([])
  })

  it('a preset sets nothing else: the success and other status tokens keep their colour', () => {
    for (const theme of ['light', 'dark'] as const) {
      for (const [accent, block] of PRESET_BLOCKS[theme]) {
        const extra = [...block.keys()].filter(name => !PRESET_TOKENS.includes(name))
        expect(extra, `${accent} ${theme}`).toEqual([])
      }
    }
  })

  it('each swatch in the picker is its preset\'s fill, in both themes', () => {
    for (const accent of ACCENTS) {
      for (const theme of ['light', 'dark'] as const) {
        expect(tok(`accent-swatch-${accent}`, 'light'), `${accent} ${theme}`).toBe(accentTokens(accent, theme).get('accent-fill'))
      }
    }
  })

  // An accent must not pass for a status. A primary button the colour of the
  // warning fill, or accent text the red of an error, says something it does
  // not mean (the first cut had amber, equal to the warning tokens, and rose,
  // 1.05:1 from danger). So the accent text, fills and ring of every preset, in both
  // themes, must differ from every danger, warning and caution token in either
  // theme, and sit at least 30 degrees of HSL hue away from each of them.
  // Thirty degrees is about the step between neighbouring Tailwind hue
  // families (red, orange, amber, yellow sit 15 to 25 degrees apart), so it
  // keeps an accent out of the warm status cluster without ruling out a hue
  // family of its own. Near grey tokens carry no usable hue and are skipped.
  function hsl(hex: string): { h: number; s: number } {
    const [r, g, b] = [0, 1, 2].map(i => parseInt(hex.slice(1 + 2 * i, 3 + 2 * i), 16) / 255)
    const max = Math.max(r, g, b)
    const min = Math.min(r, g, b)
    const d = max - min
    const l = (max + min) / 2
    if (d === 0) return { h: 0, s: 0 }
    const s = d / (1 - Math.abs(2 * l - 1))
    const h = max === r ? ((g - b) / d) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4
    return { h: (h * 60 + 360) % 360, s }
  }
  const hueGap = (a: number, b: number) => Math.min(Math.abs(a - b), 360 - Math.abs(a - b))
  const MIN_HUE_GAP = 30
  const STATUS_ROLES = /^(?:danger|warning|caution)(?:-|$)/

  it(`no preset's accent text, fill or ring matches or sits within ${MIN_HUE_GAP} degrees of hue of a danger, warning or caution token`, () => {
    const status = (['light', 'dark'] as const).flatMap(theme =>
      [...ALL_TOKENS[theme]].filter(([name]) => STATUS_ROLES.test(name)).map(([name, hex]) => ({ name: `${name} ${theme}`, hex })))
    expect(status.length).toBeGreaterThan(40)
    const clashes: string[] = []
    for (const accent of ACCENTS) {
      for (const theme of ['light', 'dark'] as const) {
        for (const name of ['accent-text', 'accent-fill', 'accent-fill-hover', 'accent-ring']) {
          const hex = accentTokens(accent, theme).get(name) ?? ''
          const own = hsl(hex)
          for (const st of status) {
            const other = hsl(st.hex)
            if (hex.toLowerCase() === st.hex.toLowerCase()) clashes.push(`${accent} ${theme} --${name} ${hex} equals --${st.name}`)
            else if (other.s >= 0.2 && hueGap(own.h, other.h) < MIN_HUE_GAP) clashes.push(`${accent} ${theme} --${name} ${hex} is ${hueGap(own.h, other.h).toFixed(0)} degrees from --${st.name} ${st.hex}`)
          }
        }
      }
    }
    expect(clashes, clashes.join('\n')).toEqual([])
  })

  it('regression: accent-fill as the done segment is under 3:1 from the dark track', () => {
    const track = TAILWIND.get('zinc-700')!
    const below = ACCENTS.filter(accent => contrast(accentTokens(accent, 'dark').get('accent-fill')!, track) < AA_NON_TEXT)
    expect(below).toEqual([...ACCENTS])
  })

  it('regression: the dropped amber preset would clash with the warning tokens', () => {
    const amberText = '#973c00' // amber-800, the old light accent-text
    expect(amberText).toBe(tok('warning-strong', 'light'))
    expect(hueGap(hsl(amberText).h, hsl(tok('caution', 'light')).h)).toBeLessThan(MIN_HUE_GAP)
  })

  for (const accent of ACCENTS) {
    for (const theme of ['light', 'dark'] as const) {
      const get = (name: string) => accentTokens(accent, theme).get(name) ?? ''
      it(`${accent} ${theme}: accent-text is AA on the page, the card and a selected row`, () => {
        const grounds: Array<[string, string]> = [
          ...SURFACE_LIST(theme),
          ['row-selected', get('row-selected')],
          ['row-selected-hover', get('row-selected-hover')],
        ]
        for (const [what, bg] of grounds) {
          expect(contrast(get('accent-text'), bg), `${accent} ${theme} accent-text on ${what}`).toBeGreaterThanOrEqual(AA_NORMAL)
        }
      })
      it(`${accent} ${theme}: on-fill is AA on accent-fill and accent-fill-hover`, () => {
        for (const fill of ['accent-fill', 'accent-fill-hover']) {
          expect(contrast(get('on-fill'), get(fill)), `${accent} ${theme} on-fill on ${fill}`).toBeGreaterThanOrEqual(AA_NORMAL)
        }
      })
      it(`${accent} ${theme}: accent-ring is a visible focus ring (>= ${AA_NON_TEXT}:1) on the page and card`, () => {
        for (const [surface, bg] of SURFACE_LIST(theme)) {
          expect(contrast(get('accent-ring'), bg), `${accent} ${theme} accent-ring on the ${surface}`).toBeGreaterThanOrEqual(AA_NON_TEXT)
        }
      })
      // The setup checklist's segmented bar: a done segment next to an undone
      // one is the only visual sign of progress, so the two are a non-text
      // pair (WCAG 1.4.11). The classes are read from the component.
      it(`${accent} ${theme}: the setup checklist's done and undone segments are >= ${AA_NON_TEXT}:1 apart`, () => {
        const source = sources['../components/SetupChecklist.tsx']
        const m = source.match(/progress\[step\.key\] \? 'bg-([\w-]+)' : 'bg-([\w-]+) dark:bg-([\w-]+)'/)
        expect(m, 'the segment classes in SetupChecklist.tsx').toBeTruthy()
        const [, doneToken, lightTrack, darkTrack] = m!
        const done = get(doneToken)
        const undone = TAILWIND.get(theme === 'dark' ? darkTrack : lightTrack) ?? ''
        expect(done, `--${doneToken}`).toMatch(/^#[0-9a-f]{6}$/i)
        expect(undone).toMatch(/^#[0-9a-f]{6}$/i)
        expect(contrast(done, undone), `${accent} ${theme} ${doneToken} ${done} on ${undone}`).toBeGreaterThanOrEqual(AA_NON_TEXT)
      })
      // DataTable's selected row (bg-row-selected hover:bg-row-selected-hover).
      it(`${accent} ${theme}: row text and muted text are AA on the selected row and its hover`, () => {
        for (const name of ['row-selected', 'row-selected-hover']) {
          expect(contrast(ROW_TEXT[theme], get(name)), `${accent} ${theme} row text on ${name}`).toBeGreaterThanOrEqual(AA_NORMAL)
          expect(contrast(get('fg-muted'), get(name)), `${accent} ${theme} fg-muted on ${name}`).toBeGreaterThanOrEqual(AA_NORMAL)
        }
      })
    }
  }
})
