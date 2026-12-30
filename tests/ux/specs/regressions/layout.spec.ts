// v1.58.1 layout regressions: Wanted on narrow phones (#4738), the Authors
// page on a phone (#4669) and the Authors grid footers (#4744).
import { test, expect, gotoApp, assertNoHorizontalScroll, assertA11y } from '../../lib/index.ts'
import { apiFor, updateBook, narrowPhones } from '../../lib/regressions.ts'

test.use({ scenario: 'populated' })

for (const phone of narrowPhones) {
  test.describe(`on a ${phone.width} px wide phone`, () => {
    test.use({ viewport: { width: phone.width, height: phone.height }, hasTouch: true, isMobile: true })

    test('Wanted keeps Monitor authors inside its card and does not scroll sideways', async ({ appPage, instance }) => {
      const api = await apiFor(appPage)
      // Every author unmonitored while their wanted books stay monitored, so the
      // button names many authors, as it did when it ran off the screen.
      for (const id of Object.values(instance.manifest!.authors)) await api.put(`/author/${id}`, { monitored: false })
      await updateBook(api, instance.manifest!.books['The Dispossessed'], { monitored: true })
      await gotoApp(appPage, '/wanted')
      const button = appPage.getByRole('button', { name: /^Monitor \d{2,} authors on this page$/ })
      await expect(button).toBeVisible()
      const box = (await button.boundingBox())!
      expect(box.x).toBeGreaterThanOrEqual(0)
      expect(box.x + box.width, 'the button ends inside the screen').toBeLessThanOrEqual(phone.width)
      await assertNoHorizontalScroll(appPage)
    })

    test('the Authors page gives the next setup step its own readable line', async ({ appPage }) => {
      await gotoApp(appPage, '/')
      const next = appPage.getByText('Add an indexer', { exact: true })
      await expect(next).toBeVisible()
      const box = (await next.boundingBox())!
      // Squeezed down to a couple of letters it was under 40px wide and many lines tall.
      expect(box.width).toBeGreaterThan(80)
      expect(box.height).toBeLessThan(26)
      expect(box.x + box.width).toBeLessThanOrEqual(phone.width)
      await expect(appPage.getByRole('link', { name: 'Set up Indexers' }).last()).toBeVisible()
      await assertNoHorizontalScroll(appPage)
      await assertA11y(appPage)
    })

    test('the Authors table scrolls inside its own box, not the page', async ({ appPage }) => {
      await gotoApp(appPage, '/')
      await appPage.getByRole('button', { name: 'Table view' }).click()
      await expect(appPage.getByRole('switch', { name: 'Monitored, Jane Austen' })).toBeAttached()
      await assertNoHorizontalScroll(appPage)
    })
  })
}

test('on a phone the page itself cannot be dragged sideways on the Authors table', async ({ appPage }) => {
  await appPage.setViewportSize({ width: 390, height: 844 })
  await gotoApp(appPage, '/')
  await appPage.getByRole('button', { name: 'Table view' }).click()
  await expect(appPage.getByRole('switch', { name: 'Monitored, Jane Austen' })).toBeAttached()
  const scrollable = await appPage.evaluate(() => {
    window.scrollTo(200, 0)
    return window.scrollX
  })
  expect(scrollable).toBe(0)
})

test.describe('Authors grid footers', () => {
  test('cards with and without a biography keep their footers level within a row', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/')
    const rows = new Map<number, { name: string; y: number }[]>()
    for (const name of Object.keys(instance.manifest!.authors)) {
      const card = (await appPage.getByRole('link', { name: new RegExp(`^(\\p{L} )?${name.slice(0, 12).replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`, 'u') }).first().boundingBox())!
      const more = (await appPage.getByRole('button', { name: `More actions for ${name}` }).boundingBox())!
      const key = Math.round(card.y)
      rows.set(key, [...(rows.get(key) ?? []), { name, y: more.y }])
    }
    expect([...rows.values()].some(r => r.length > 1), 'a row holds more than one card').toBe(true)
    for (const row of rows.values()) {
      const ys = row.map(c => c.y)
      expect(Math.max(...ys) - Math.min(...ys), `footers in a row: ${JSON.stringify(row)}`).toBeLessThanOrEqual(1)
    }
  })
})
