import { expect, type Page } from '@playwright/test'

export interface TouchOptions {
  /** Limit the check to targets inside this selector. */
  within?: string
  /** The smallest allowed size in CSS pixels. WCAG 2.2 criterion 2.5.8 says 24. */
  min?: number
}

/**
 * WCAG 2.2 criterion 2.5.8, target size (minimum). Every visible, enabled
 * control must be at least 24 by 24 CSS pixels, with the criterion's own
 * exceptions:
 *
 *   inline      a link that sits inside a sentence
 *   spacing     an undersized control whose 24 pixel circle, centred on it,
 *               touches no other control and no other undersized control's circle
 *   hidden      controls that cannot be pointed at: display none, disabled,
 *               aria-hidden, or a 1 pixel clipped "screen reader only" element
 *
 * The size is the area that answers a tap, not the drawn box: a label around a
 * checkbox, or a ::before that grows a small icon button, count. The check
 * scrolls each undersized control into view and asks the browser what sits at
 * nine points of a 24 pixel square around its centre (document.elementFromPoint).
 */
export async function assertTouchTargets(page: Page, opts: TouchOptions = {}): Promise<void> {
  const min = opts.min ?? 24
  const failures = await page.evaluate(({ within, min }) => {
    const root = within ? document.querySelector(within) : document.body
    if (!root) return [`no element matches ${within}`]
    const selector = 'a[href], button, input:not([type=hidden]), select, textarea, summary, [role=button], [role=link], [role=checkbox], [role=radio], [role=switch], [role=tab], [role=menuitem], [role=option], [tabindex]:not([tabindex="-1"])'
    const visible = (el: Element) => {
      const style = getComputedStyle(el)
      if (style.display === 'none' || style.visibility === 'hidden' || style.pointerEvents === 'none') return false
      if (el.closest('[aria-hidden=true], [inert]')) return false
      if ((el as HTMLButtonElement).disabled || el.getAttribute('aria-disabled') === 'true') return false
      const box = el.getBoundingClientRect()
      return box.width > 1 && box.height > 1
    }
    const inline = (el: Element) => {
      if (el.tagName !== 'A' || getComputedStyle(el).display !== 'inline') return false
      const parent = el.parentElement
      if (!parent) return false
      const own = [...parent.childNodes].filter(n => n.nodeType === Node.TEXT_NODE).map(n => n.textContent ?? '').join('').trim()
      return own.length > 0
    }
    const all = [...document.querySelectorAll(selector)].filter(visible)
    const boxes = all.map(el => ({ el, box: el.getBoundingClientRect() }))
    const scroll = { x: window.scrollX, y: window.scrollY }
    // True when a 24 pixel square centred on el answers taps for el: every
    // sampled point lands on el, inside it, or on the label that drives it.
    const owns = (el: Element) => {
      ;(el as HTMLElement).scrollIntoView({ block: 'center', inline: 'center' })
      const box = el.getBoundingClientRect()
      const cx = box.left + box.width / 2, cy = box.top + box.height / 2
      const d = min / 2 - 1
      return [-d, 0, d].every(dx => [-d, 0, d].every(dy => {
        const hit = document.elementFromPoint(cx + dx, cy + dy)
        if (!hit) return false
        const label = hit.closest('label') as HTMLLabelElement | null
        return hit === el || el.contains(hit) || label?.control === el
      }))
    }
    const small = boxes.filter(({ el, box }) => (box.width < min - 0.5 || box.height < min - 0.5) && !inline(el) && root.contains(el) && !owns(el))
    const smallSet = new Set(small.map(s => s.el))
    const describe = (el: Element, box: DOMRect) => {
      const label = (el.getAttribute('aria-label') || el.textContent || el.getAttribute('title') || '').trim().replace(/\s+/g, ' ').slice(0, 30)
      return `${el.tagName.toLowerCase()}${label ? ` "${label}"` : ''} ${Math.round(box.width)}x${Math.round(box.height)} at ${Math.round(box.left)},${Math.round(box.top)}`
    }
    const radius = min / 2
    const circleHitsBox = (cx: number, cy: number, b: DOMRect) => {
      const nx = Math.max(b.left, Math.min(cx, b.right)), ny = Math.max(b.top, Math.min(cy, b.bottom))
      return (cx - nx) ** 2 + (cy - ny) ** 2 < radius ** 2
    }
    const out: string[] = []
    for (const { el, box } of small) {
      const cx = box.left + box.width / 2, cy = box.top + box.height / 2
      const crowded = boxes.some(o => {
        if (o.el === el || o.el.contains(el) || el.contains(o.el)) return false
        if (smallSet.has(o.el)) {
          const ox = o.box.left + o.box.width / 2, oy = o.box.top + o.box.height / 2
          return (cx - ox) ** 2 + (cy - oy) ** 2 < (radius * 2) ** 2
        }
        return circleHitsBox(cx, cy, o.box)
      })
      if (crowded) out.push(describe(el, box))
    }
    window.scrollTo(scroll.x, scroll.y)
    return out
  }, { within: opts.within, min })
  expect(failures, `controls smaller than ${min}x${min} CSS pixels with another control in reach (WCAG 2.5.8):\n${failures.join('\n')}`).toEqual([])
}
