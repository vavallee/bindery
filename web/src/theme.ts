import { useEffect, useState } from 'react'

export type Theme = 'light' | 'dark'

const STORAGE_KEY = 'bindery.theme'

function readInitial(): Theme {
  if (typeof window === 'undefined') return 'dark'
  let saved: Theme | null = null
  try {
    saved = localStorage.getItem(STORAGE_KEY) as Theme | null
  } catch {
    // Private mode or blocked storage. Fall through to the OS preference
    // rather than throwing out of a useState initializer, which would take
    // the whole app down at boot.
  }
  if (saved === 'light' || saved === 'dark') return saved
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light'
}

// Browser chrome colours, matching the page background in each theme. These
// agree with the two theme-color metas in index.html.
export const THEME_COLORS: Record<Theme, string> = { light: '#f8fafc', dark: '#09090b' }

function apply(theme: Theme) {
  if (typeof document === 'undefined') return
  document.documentElement.classList.toggle('dark', theme === 'dark')
  // index.html ships one theme-color meta per OS colour scheme. The in-app
  // toggle can override the OS, so point every one of them at the chosen
  // theme; whichever media query matches then carries the right colour.
  document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]').forEach(meta => {
    meta.content = THEME_COLORS[theme]
  })
}

/**
 * useTheme returns the current theme and a setter. It persists to
 * localStorage and toggles the `dark` class on <html>.
 *
 * The initial state is read synchronously, so the React tree's first render
 * already reflects the stored theme. The `dark` class is NOT applied that
 * early: it lands in the effect below, after the first paint. The inline
 * bootstrap in index.html is what sets the class before the browser paints,
 * and it has to keep agreeing with readInitial() above; theme.bootstrap.test.ts
 * fails if the two drift.
 */
export function useTheme() {
  const [theme, setThemeState] = useState<Theme>(readInitial)

  useEffect(() => {
    apply(theme)
  }, [theme])

  const setTheme = (next: Theme) => {
    try {
      localStorage.setItem(STORAGE_KEY, next)
    } catch {
      // ignore quota / privacy-mode errors
    }
    setThemeState(next)
  }

  return { theme, setTheme }
}

// Accent presets. Emerald is the default and sets no attribute; each other
// preset sets data-accent on <html>, which index.css maps to the four accent
// tokens. contrast.test.ts fails if this list and the CSS blocks drift.
export const ACCENTS = ['emerald', 'blue', 'violet', 'fuchsia'] as const
export type Accent = (typeof ACCENTS)[number]
export const DEFAULT_ACCENT: Accent = 'emerald'
export const ACCENT_STORAGE_KEY = 'bindery.accent'

export function isAccent(value: unknown): value is Accent {
  return typeof value === 'string' && (ACCENTS as readonly string[]).includes(value)
}

export function readInitialAccent(): Accent {
  if (typeof window === 'undefined') return DEFAULT_ACCENT
  let saved: string | null = null
  try {
    saved = localStorage.getItem(ACCENT_STORAGE_KEY)
  } catch {
    // Blocked storage: fall through rather than throw at boot.
  }
  if (isAccent(saved)) return saved
  // Nothing usable stored. With blocked storage a choice made this session
  // lives only in the attribute, so a remount (leaving and reopening
  // Settings) reads it back instead of resetting to the default.
  const current = typeof document === 'undefined' ? null : document.documentElement.getAttribute('data-accent')
  return isAccent(current) ? current : DEFAULT_ACCENT
}

export function applyAccent(accent: Accent) {
  if (typeof document === 'undefined') return
  if (accent === DEFAULT_ACCENT) document.documentElement.removeAttribute('data-accent')
  else document.documentElement.setAttribute('data-accent', accent)
}

/**
 * useAccent returns the current accent preset and a setter. Like useTheme it
 * persists to localStorage and applies from an effect; public/theme-bootstrap.js
 * sets the attribute before the first paint and theme.bootstrap.test.ts keeps
 * it agreeing with readInitialAccent().
 */
export function useAccent() {
  const [accent, setAccentState] = useState<Accent>(readInitialAccent)

  useEffect(() => {
    applyAccent(accent)
  }, [accent])

  const setAccent = (next: Accent) => {
    try {
      localStorage.setItem(ACCENT_STORAGE_KEY, next)
    } catch {
      // ignore quota / privacy-mode errors
    }
    setAccentState(next)
  }

  return { accent, setAccent }
}
