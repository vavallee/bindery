// Wanted, Calendar and Discover: the pages a person checks to see what Bindery
// is waiting for, what is coming, and what it could suggest.
import type { Page } from '@playwright/test'
import { test, expect, gotoApp } from '../../lib/index.ts'

const monthLabel = (d: Date) => d.toLocaleString('en-US', { month: 'long', year: 'numeric', timeZone: 'UTC' })
const dayOffset = (now: Date, days: number) => new Date(now.getTime() + days * 86_400_000)

/** Step the calendar forward or back until it shows the month of `target`. */
async function showMonthOf(page: Page, now: Date, target: Date) {
  const want = monthLabel(target)
  for (let step = 0; step < 4; step++) {
    if (await page.getByText(want, { exact: true }).first().isVisible()) return
    const direction = target.getTime() > now.getTime() ? 'Next month' : 'Previous month'
    await page.getByRole('button', { name: direction }).click()
  }
  await expect(page.getByText(want, { exact: true }).first()).toBeVisible()
}

test.describe('wanted', () => {
  test('lists wanted books that are monitored and nothing else', async ({ appPage }) => {
    await gotoApp(appPage, '/wanted')
    const link = (name: string) => appPage.getByRole('link', { name, exact: true })
    await expect(link('Emma')).toBeVisible()
    await expect(link('Mistborn: The Final Empire')).toBeVisible()
    // In the library, skipped, excluded and unmonitored: none of these are wanted.
    await expect(link('Oathbringer')).toHaveCount(0)
    await expect(link('The Left Hand of Darkness')).toHaveCount(0)
    await expect(link('The Obelisk Gate')).toHaveCount(0)
    await expect(link('The Dispossessed')).toHaveCount(0)
  })

  test('the count in the heading area matches the rows and the Search this page button', async ({ appPage }) => {
    await gotoApp(appPage, '/wanted')
    const rows = await appPage.getByRole('checkbox', { name: /^Select (?!all)/ }).count()
    await expect(appPage.getByText(`${rows} books`)).toBeVisible()
    await expect(appPage.getByRole('button', { name: `Search this page (${rows})` })).toBeVisible()
  })

  test('searching narrows the list by title or by author', async ({ appPage }) => {
    await gotoApp(appPage, '/wanted')
    const box = appPage.getByRole('searchbox', { name: 'Search by title or author…' })
    await box.fill('Emma')
    await expect(appPage.getByRole('link', { name: 'Emma', exact: true })).toBeVisible()
    await expect(appPage.getByRole('link', { name: 'Mistborn: The Final Empire' })).toHaveCount(0)
    await box.fill('Sanderson')
    await expect(appPage.getByRole('link', { name: 'Mistborn: The Final Empire' })).toBeVisible()
    await expect(appPage.getByRole('link', { name: 'Emma', exact: true })).toHaveCount(0)
    await box.fill('nothing like this')
    await expect(appPage.getByText('No books match your search.')).toBeVisible()
  })

  test('unmonitoring a wanted book takes it off the list and it stays off after a reload', async ({ appPage }) => {
    await gotoApp(appPage, '/wanted')
    const rows = appPage.getByRole('checkbox', { name: /^Select (?!all)/ })
    await expect(rows.first()).toBeVisible()
    const before = await rows.count()
    expect(before).toBeGreaterThan(1)
    await appPage.getByRole('button', { name: 'Unmonitor book' }).first().click()
    const confirm = appPage.getByRole('dialog')
    if (await confirm.count()) await confirm.getByRole('button', { name: /^(Unmonitor|Confirm)/ }).last().click()
    await expect(rows).toHaveCount(before - 1)
    await appPage.reload()
    await expect(rows.first()).toBeVisible()
    await expect(rows).toHaveCount(before - 1)
  })
})

test.describe('wanted with an indexer', () => {
  test.use({ scenario: 'with-clients' })

  test('Search this page asks first, then searches the indexer for the books on the page', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/wanted')
    await appPage.getByRole('button', { name: /^Search this page/ }).click()
    const dialog = appPage.getByRole('dialog')
    await expect(dialog.getByText(/Search indexers for the \d+ books on this page\?/)).toBeVisible()
    expect(instance.torznab!.requests.filter(r => r.includes('t=search') || r.includes('t=book'))).toHaveLength(0)
    await dialog.getByRole('button', { name: /^Search/ }).last().click()
    await expect.poll(() => instance.torznab!.requests.some(r => r.includes('t=search') || r.includes('t=book'))).toBe(true)
  })

  test('cancelling Search this page sends nothing to the indexer', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/wanted')
    await appPage.getByRole('button', { name: /^Search this page/ }).click()
    await appPage.getByRole('dialog').getByRole('button', { name: 'Cancel' }).click()
    await expect(appPage.getByRole('dialog')).toHaveCount(0)
    expect(instance.torznab!.requests.filter(r => r.includes('t=search') || r.includes('t=book'))).toHaveLength(0)
  })
})

test.describe('calendar', () => {
  test('shows today\'s month with a book that releases today', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/calendar')
    await expect(appPage.getByText(monthLabel(instance.now), { exact: true }).first()).toBeVisible()
    await expect(appPage.getByText('Record of a Spaceborn Few').first()).toBeVisible()
  })

  test('only monitored books appear, so an unmonitored release is not listed', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/calendar')
    await showMonthOf(appPage, instance.now, dayOffset(instance.now, -3))
    await expect(appPage.getByText('The Dispossessed')).toHaveCount(0)
  })

  test('stepping to the next month and back returns to the same month', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/calendar')
    const here = monthLabel(instance.now)
    await appPage.getByRole('button', { name: 'Next month' }).click()
    await expect(appPage.getByText(here, { exact: true })).toHaveCount(0)
    await appPage.getByRole('button', { name: 'Previous month' }).click()
    await expect(appPage.getByText(here, { exact: true }).first()).toBeVisible()
  })

  test('a release a few weeks ahead shows when you step forward to its month', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/calendar')
    await showMonthOf(appPage, instance.now, dayOffset(instance.now, 21))
    await expect(appPage.getByText('Kafka on the Shore').first()).toBeVisible()
  })

  test('a month with no releases says so', async ({ appPage }) => {
    await gotoApp(appPage, '/calendar')
    for (let i = 0; i < 4; i++) await appPage.getByRole('button', { name: 'Next month' }).click()
    await expect(appPage.getByText('No monitored books releasing this month')).toBeVisible()
  })
})

test.describe('discover', () => {
  test('with recommendations off it says so and links to the setting that turns them on', async ({ appPage }) => {
    await gotoApp(appPage, '/discover')
    await expect(appPage.getByText(/Book recommendations are turned off/)).toBeVisible()
    await appPage.getByRole('link', { name: 'Go to book recommendations' }).click()
    await expect(appPage).toHaveURL(/\/settings\?tab=metadata/)
    await expect(appPage.getByRole('heading', { level: 3 }).first()).toBeVisible()
  })
})
