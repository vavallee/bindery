import { expect, type Page } from '@playwright/test'

/**
 * Fail when the page scrolls sideways: the document is wider than the window.
 * The message names the widest elements that stick out, which is the fix.
 */
export async function assertNoHorizontalScroll(page: Page, tolerance = 1): Promise<void> {
  const result = await page.evaluate(() => {
    const root = document.documentElement
    const width = root.clientWidth
    const offenders = [...document.body.querySelectorAll('*')]
      .map(el => ({ el, box: el.getBoundingClientRect() }))
      .filter(({ box }) => box.width > 0 && box.right > width + 1)
      .sort((a, b) => b.box.right - a.box.right)
      .slice(0, 5)
      .map(({ el, box }) => `${el.tagName.toLowerCase()}${el.id ? '#' + el.id : ''}${typeof el.className === 'string' && el.className ? '.' + el.className.split(/\s+/).slice(0, 3).join('.') : ''} right=${Math.round(box.right)}`)
    return { scrollWidth: root.scrollWidth, clientWidth: width, offenders }
  })
  expect(
    result.scrollWidth,
    `the page scrolls sideways: document ${result.scrollWidth}px in a ${result.clientWidth}px window. Widest: ${result.offenders.join('; ') || 'none found'}`,
  ).toBeLessThanOrEqual(result.clientWidth + tolerance)
}
