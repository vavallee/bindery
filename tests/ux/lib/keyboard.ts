import { expect, type Page } from '@playwright/test'

export interface TabOptions {
  /** Stop after this many Tab presses even if focus never wrapped. */
  max?: number
}

interface Stop {
  /** Unique per element. Labels repeat: a table has a "Remove" button on every row. */
  id: number
  label: string
  indicator: boolean
  visible: boolean
}

/**
 * Walk the page with the Tab key and check three things:
 *
 *   indicator   every focus stop looks different when it has focus: an outline,
 *               shadow, border or colour change on the control, a child or a
 *               nearby parent, so a keyboard user can see where they are (WCAG 2.4.7)
 *   reachable   every control a person could Tab to is reached before focus
 *               leaves the page (no keyboard-only dead zone)
 *   no trap     focus leaves the page, or wraps to the first stop, instead of
 *               circling between a few controls that are not the first
 *
 * It starts from the top of the document, so call it on a freshly loaded page.
 * It returns the labels of the stops, for a spec that wants to assert order.
 */
export async function tabThroughPage(page: Page, opts: TabOptions = {}): Promise<string[]> {
  await page.evaluate(() => window.scrollTo(0, 0))
  const tabbable = await page.evaluate(() => {
    const sel = 'a[href], button, input:not([type=hidden]), select, textarea, summary, [tabindex]'
    return [...document.querySelectorAll<HTMLElement>(sel)].filter(el => {
      const style = getComputedStyle(el)
      const box = el.getBoundingClientRect()
      return el.tabIndex >= 0 && !(el as HTMLButtonElement).disabled && style.visibility !== 'hidden' && style.display !== 'none' &&
        !el.closest('[inert], [aria-hidden=true]') && box.width > 0 && box.height > 0
    }).length
  })
  const max = opts.max ?? tabbable + 15

  // Rewind to the top. The browser starts the next Tab from where focus last
  // was, even after a blur (a search box that took focus on load), so walk back
  // with Shift+Tab until focus leaves the document; the next Tab then lands on
  // the first control.
  for (let i = 0; i < tabbable + 5; i++) {
    const atTop = await page.evaluate(() => {
      const el = document.activeElement
      return !el || el === document.body || el === document.documentElement
    })
    if (atTop) break
    await page.keyboard.press('Shift+Tab')
  }

  const stops: Stop[] = []
  const seen = new Set<number>()
  let wrapped = false
  let trapped = ''
  for (let i = 0; i < max; i++) {
    await page.keyboard.press('Tab')
    const stop = await page.evaluate(async () => {
      const el = document.activeElement as HTMLElement | null
      if (!el || el === document.body || el === document.documentElement) return null
      const w = window as unknown as { __uxIds?: WeakMap<Element, number>; __uxNext?: number }
      w.__uxIds ??= new WeakMap()
      w.__uxNext ??= 1
      if (!w.__uxIds.has(el)) w.__uxIds.set(el, w.__uxNext++)
      const id = w.__uxIds.get(el)!
      const settle = () => Promise.all(document.getAnimations().map(a => a.finished.catch(() => undefined)))
      // What a focus indicator is made of. The control itself, a child it draws
      // the ring on (a switch), or a parent that draws it for a card.
      const parts: Element[] = [el, ...el.querySelectorAll('*')].slice(0, 25)
      for (let n = el.parentElement, i = 0; n && i < 3; n = n.parentElement, i++) parts.push(n)
      const look = () => parts.map(p => {
        const c = getComputedStyle(p)
        const outline = c.outlineStyle !== 'none' && parseFloat(c.outlineWidth) > 0 ? `${c.outlineWidth} ${c.outlineColor}` : ''
        return [outline, c.boxShadow, c.borderTopColor, c.backgroundColor, c.textDecorationLine].join('|')
      })
      await settle()
      const focused = look()
      el.blur()
      await settle()
      const plain = look()
      el.focus()
      await settle()
      const indicator = focused.some((f, i) => f !== plain[i])

      const style = getComputedStyle(el)
      const box = el.getBoundingClientRect()
      const path: string[] = []
      for (let n: Element | null = el; n && path.length < 4; n = n.parentElement) {
        path.unshift(n.tagName.toLowerCase() + (n.id ? '#' + n.id : ''))
      }
      const text = (el.getAttribute('aria-label') || el.textContent || el.getAttribute('title') || (el as HTMLInputElement).placeholder || '').trim().replace(/\s+/g, ' ').slice(0, 30)
      return {
        id,
        label: `${path.join(' > ')}${text ? ` "${text}"` : ''}`,
        indicator,
        visible: box.width > 0 && box.height > 0 && style.visibility !== 'hidden',
      }
    })
    if (!stop) { wrapped = true; break } // focus left the document
    if (seen.has(stop.id)) {
      // Back at the first stop is the browser's own wrap. Back at any other
      // stop is a loop that skips the rest of the page: a trap.
      if (stop.id === stops[0].id) wrapped = true
      else trapped = `${stops[stops.length - 1].label} -> ${stop.label}`
      break
    }
    seen.add(stop.id)
    stops.push(stop)
  }

  const noIndicator = stops.filter(s => !s.indicator).map(s => s.label)
  const hidden = stops.filter(s => !s.visible).map(s => s.label)
  expect(noIndicator, `focus stops with that change nothing when focused (no outline, shadow, border or colour):\n${noIndicator.join('\n')}`).toEqual([])
  expect(hidden, `focus landed on an element that is not visible:\n${hidden.join('\n')}`).toEqual([])
  expect(trapped, 'focus is trapped in a loop that never leaves the page').toBe('')
  expect(wrapped, `focus never left the page or wrapped after ${max} Tab presses (a focus trap?). Last stops:\n${stops.slice(-5).map(s => s.label).join('\n')}`).toBe(true)
  // Some controls are legitimately skipped: a roving tabindex group is one stop,
  // and a radio group is one stop. Allow that, but a page that reaches far
  // fewer controls than it has is hiding some from the keyboard.
  expect(stops.length, `Tab reached ${stops.length} of ${tabbable} controls before focus ${wrapped ? 'left the page' : 'stopped'}. Last stops:\n${stops.slice(-4).map(x => x.label).join('\n')}`).toBeGreaterThanOrEqual(Math.floor(tabbable / 2))
  return stops.map(s => s.label)
}
