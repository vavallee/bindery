import { afterEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import AccentPicker from './AccentPicker'
import { ACCENTS, ACCENT_STORAGE_KEY } from '../theme'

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
