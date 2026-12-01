import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import AccentPicker from './AccentPicker'
import { ACCENTS, ACCENT_STORAGE_KEY } from '../theme'
import enBundle from '../i18n/locales/en.json'
import frBundle from '../i18n/locales/fr.json'
import nbBundle from '../i18n/locales/nb.json'
import svBundle from '../i18n/locales/sv.json'

// Strings come from en.json, so a missing or renamed key fails here.
vi.mock('react-i18next', async () => {
  const en = (await import('../i18n/locales/en.json')).default as Record<string, unknown>
  const lookup = (key: string): unknown =>
    key.split('.').reduce<unknown>((n, p) => (n && typeof n === 'object' ? (n as Record<string, unknown>)[p] : undefined), en)
  return { useTranslation: () => ({ t: (k: string) => { const v = lookup(k); return typeof v === 'string' ? v : k } }) }
})

const root = () => document.documentElement

afterEach(() => {
  localStorage.clear()
  root().removeAttribute('data-accent')
})

describe('AccentPicker', () => {
  it('is a radio group with a named option per preset', () => {
    render(<AccentPicker />)
    expect(screen.getByRole('radiogroup')).toBeInTheDocument()
    const radios = screen.getAllByRole('radio')
    expect(radios).toHaveLength(ACCENTS.length)
    for (const name of ['Emerald', 'Blue', 'Violet', 'Fuchsia']) {
      expect(screen.getByRole('radio', { name })).toBeInTheDocument()
    }
    // Emerald is the default when nothing is stored.
    expect(screen.getByRole('radio', { name: 'Emerald' })).toBeChecked()
    expect(root().hasAttribute('data-accent')).toBe(false)
  })

  it('selecting a preset sets data-accent on <html> and stores it', () => {
    render(<AccentPicker />)
    fireEvent.click(screen.getByRole('radio', { name: 'Violet' }))
    expect(root().getAttribute('data-accent')).toBe('violet')
    expect(localStorage.getItem(ACCENT_STORAGE_KEY)).toBe('violet')
    expect(screen.getByRole('radio', { name: 'Violet' })).toBeChecked()
  })

  it('selecting emerald removes the attribute', () => {
    localStorage.setItem(ACCENT_STORAGE_KEY, 'fuchsia')
    render(<AccentPicker />)
    expect(root().getAttribute('data-accent')).toBe('fuchsia')
    expect(screen.getByRole('radio', { name: 'Fuchsia' })).toBeChecked()
    fireEvent.click(screen.getByRole('radio', { name: 'Emerald' }))
    expect(root().hasAttribute('data-accent')).toBe(false)
    expect(localStorage.getItem(ACCENT_STORAGE_KEY)).toBe('emerald')
  })

  it('ignores an unknown stored value', () => {
    localStorage.setItem(ACCENT_STORAGE_KEY, 'chartreuse')
    render(<AccentPicker />)
    expect(screen.getByRole('radio', { name: 'Emerald' })).toBeChecked()
    expect(root().hasAttribute('data-accent')).toBe(false)
  })

  it('keeps an in-session choice across a remount when storage is blocked', () => {
    const blocked = () => { throw new DOMException('blocked', 'SecurityError') }
    vi.spyOn(localStorage, 'getItem').mockImplementation(blocked)
    vi.spyOn(localStorage, 'setItem').mockImplementation(blocked)
    const first = render(<AccentPicker />)
    fireEvent.click(screen.getByRole('radio', { name: 'Blue' }))
    expect(root().getAttribute('data-accent')).toBe('blue')
    // Leaving Settings and coming back mounts a fresh picker.
    first.unmount()
    render(<AccentPicker />)
    expect(screen.getByRole('radio', { name: 'Blue' })).toBeChecked()
    expect(root().getAttribute('data-accent')).toBe('blue')
    vi.restoreAllMocks()
  })

  it('paints each swatch from its CSS variable, not a written colour', () => {
    render(<AccentPicker />)
    for (const accent of ACCENTS) {
      expect(screen.getByTestId(`accent-swatch-${accent}`).getAttribute('style')).toContain(`var(--accent-swatch-${accent})`)
    }
  })
})

// The picker's label, hint and preset names were keyed but missing from the
// other locales, so the block read in English inside a translated Settings.
describe('AccentPicker translations', () => {
  type Bundle = { settings: { general: Record<string, unknown> } }
  const KEYS = ['accent', 'accentHint', 'accentEmerald', 'accentBlue', 'accentViolet', 'accentFuchsia']
  const bundles: Array<[string, Bundle]> = [['fr', frBundle as Bundle], ['nb', nbBundle as Bundle], ['sv', svBundle as Bundle]]
  it.each(bundles)('%s translates every accent string', (locale, bundle) => {
    const en = enBundle as Bundle
    for (const key of KEYS) {
      expect(bundle.settings.general[key], `${locale} settings.general.${key}`).toBeTruthy()
    }
    // The label and hint are sentences, never the English left in place.
    expect(bundle.settings.general.accent).not.toBe(en.settings.general.accent)
    expect(bundle.settings.general.accentHint).not.toBe(en.settings.general.accentHint)
  })
})
