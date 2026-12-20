import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import SkipLink, { MAIN_CONTENT_ID } from './SkipLink'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => (key === 'nav.skipToContent' ? 'Skip to content' : key) }),
}))

// The class strings of the two <main> elements are read from source, the way
// mobileFollowups.test.ts does: jsdom applies no CSS, so a rendered check could
// not tell outline-hidden from nothing.
const sources = import.meta.glob(['../App.tsx', '../pages/LoginPage.tsx'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

describe('SkipLink', () => {
  it('cancels the click so the address and the history stay as they were', () => {
    render(
      <>
        <SkipLink />
        <main id={MAIN_CONTENT_ID} tabIndex={-1} />
      </>,
    )
    const hashBefore = window.location.hash
    const historyBefore = window.history.length

    // fireEvent returns false when a listener called preventDefault.
    const notCancelled = fireEvent.click(screen.getByRole('link', { name: 'Skip to content' }))

    expect(notCancelled).toBe(false)
    expect(screen.getByRole('main')).toHaveFocus()
    expect(window.location.hash).toBe(hashBefore)
    expect(window.history.length).toBe(historyBefore)
  })

  it('lets the browser follow the link when there is no main region to focus', () => {
    render(<SkipLink />)
    expect(fireEvent.click(screen.getByRole('link', { name: 'Skip to content' }))).toBe(true)
  })

  it('is hidden until it has focus', () => {
    render(<SkipLink />)
    const cls = screen.getByRole('link', { name: 'Skip to content' }).className.split(/\s+/)
    expect(cls).toContain('sr-only')
    expect(cls).toContain('focus:not-sr-only')
  })

  it.each(['../App.tsx', '../pages/LoginPage.tsx'])('the main region in %s keeps a visible focus outline in forced colours', file => {
    const s = sources[file]
    const at = s.indexOf('id={MAIN_CONTENT_ID}')
    expect(at).toBeGreaterThan(-1)
    expect(s.slice(at, at + 200)).toMatch(/className="[^"]*\bfocus:outline-hidden\b[^"]*"/)
  })
})
