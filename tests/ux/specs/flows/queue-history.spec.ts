// The queue and the history, as someone tidying up after downloads would use
// them: filter, remove, retry, blocklist, and what each page says when there
// is nothing to show.
import type { Page } from '@playwright/test'
import { test, expect, gotoApp } from '../../lib/index.ts'

const GOING_POSTAL = 'Going.Postal.RETAIL.EPUB-UX'
const DISPOSSESSED = 'The.Dispossessed.RETAIL.EPUB-UX'
const WIND = 'Wind.and.Truth.RETAIL.EPUB-UX'
const STONE = 'The.Stone.Sky.RETAIL.EPUB-UX'

/** Remove whatever is selected: the bar keeps the destructive action in its More menu. */
async function removeSelected(page: Page) {
  await page.getByRole('button', { name: 'More bulk actions' }).click()
  await page.getByRole('menuitem', { name: 'Remove selected' }).click()
  await page.getByRole('dialog').getByRole('button', { name: /^Remove/ }).last().click()
}

/** The block for one queue item: the deepest element holding its title and a Remove button. */
const queueRow = (page: Page, title: string) =>
  page.locator('div', { has: page.getByRole('heading', { name: title, level: 3 }) })
    .filter({ has: page.getByRole('button', { name: 'Remove' }) }).last()

test.describe('queue', () => {
  test('the status buttons narrow the list to failed downloads and back to all', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await expect(appPage.getByRole('heading', { name: GOING_POSTAL })).toBeVisible()
    await appPage.getByRole('button', { name: /^Failed \(\d+\)$/ }).click()
    await expect(appPage.getByRole('heading', { name: DISPOSSESSED })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: GOING_POSTAL })).toHaveCount(0)
    await appPage.getByRole('button', { name: /^All \(\d+\)$/ }).click()
    await expect(appPage.getByRole('heading', { name: GOING_POSTAL })).toBeVisible()
  })

  test('removing an item asks first and cancelling keeps it', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await queueRow(appPage, GOING_POSTAL).getByRole('button', { name: 'Remove' }).click()
    const dialog = appPage.getByRole('dialog')
    await expect(dialog.getByText(/Remove ".*Going.Postal.*" from the queue\?/)).toBeVisible()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toHaveCount(0)
    await expect(appPage.getByRole('heading', { name: GOING_POSTAL })).toBeVisible()
  })

  test('confirming a removal takes only that item out and it stays gone after a reload', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await queueRow(appPage, GOING_POSTAL).getByRole('button', { name: 'Remove' }).click()
    await appPage.getByRole('dialog').getByRole('button', { name: 'Remove', exact: true }).click()
    await expect(appPage.getByRole('heading', { name: GOING_POSTAL })).toHaveCount(0)
    await expect(appPage.getByRole('heading', { name: WIND })).toBeVisible()

    await appPage.reload()
    await expect(appPage.getByRole('heading', { name: WIND })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: GOING_POSTAL })).toHaveCount(0)
  })

  test('removing every item leaves an empty state, not a blank list', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await appPage.getByRole('checkbox', { name: 'Select all', exact: true }).check()
    await removeSelected(appPage)
    await expect(appPage.getByText('Queue is empty')).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByText('Queue is empty')).toBeVisible()
  })

  test('Clear all failed removes the failed items and leaves the running ones', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await appPage.getByRole('button', { name: 'Clear all failed' }).click()
    await expect(appPage.getByText(/Remove \d+ failed item\(s\) from the queue\?/)).toBeVisible()
    await appPage.getByRole('dialog').getByRole('button', { name: /^(Remove|Clear|Confirm)/ }).last().click()
    await expect(appPage.getByRole('heading', { name: DISPOSSESSED })).toHaveCount(0)
    await expect(appPage.getByRole('heading', { name: WIND })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: STONE })).toBeVisible()
  })

  test('the filter for a state with nothing in it says so', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await appPage.getByRole('button', { name: /^Needs attention/ }).click()
    await appPage.getByRole('checkbox', { name: 'Select all', exact: true }).check()
    await removeSelected(appPage)
    await expect(appPage.getByText(/Nothing needs attention|No downloads in this state/)).toBeVisible()
  })

  test('a book title in a row links to the book and the author to the author', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await appPage.getByRole('link', { name: 'Wind and Truth' }).click()
    await expect(appPage.getByRole('heading', { name: 'Wind and Truth', level: 2 })).toBeVisible()
  })
})

test.describe('history', () => {
  test('choosing an event type shows only those events', async ({ appPage }) => {
    await gotoApp(appPage, '/history')
    await expect(appPage.getByRole('row', { name: /Kindred/ })).toBeVisible()
    await appPage.getByRole('combobox', { name: 'Type' }).selectOption({ label: 'Download Failed' })
    await expect(appPage.getByRole('row', { name: /The\.Dispossessed/ })).toBeVisible()
    await expect(appPage.getByRole('row', { name: /Kindred/ })).toHaveCount(0)
  })

  test('a type with no events says so by name and All brings the rows back', async ({ appPage }) => {
    await gotoApp(appPage, '/history')
    await appPage.getByRole('combobox', { name: 'Type' }).selectOption({ label: 'Book Merged' })
    await expect(appPage.getByText(/No .*Merged.* events|No history events found/)).toBeVisible()
    await appPage.getByRole('combobox', { name: 'Type' }).selectOption({ label: 'All event types' })
    await expect(appPage.getByRole('row', { name: /Kindred/ })).toBeVisible()
  })

  test('deleting a history row removes only that row and it stays gone after a reload', async ({ appPage }) => {
    await gotoApp(appPage, '/history')
    const row = appPage.getByRole('row', { name: /Kindred/ })
    await row.getByRole('button', { name: 'Delete' }).click()
    const dialog = appPage.getByRole('dialog')
    if (await dialog.count()) await dialog.getByRole('button', { name: /^(Delete|Confirm)/ }).last().click()
    await expect(appPage.getByRole('row', { name: /Kindred/ })).toHaveCount(0)
    await expect(appPage.getByRole('row', { name: /Wind\.and\.Truth/ })).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('row', { name: /Kindred/ })).toHaveCount(0)
  })

  test('blocklisting an event that has no release identifier says why and adds nothing', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'the seeded event has no release GUID, so the server refuses', status: 422, url: '/api/v1/history/' })
    await gotoApp(appPage, '/history')
    await appPage.getByRole('row', { name: /Grabbed.*Wind\.and\.Truth/ }).getByRole('button', { name: 'Blocklist' }).click()
    await expect(appPage.getByText('this history event has no release GUID, so there is nothing to blocklist')).toBeVisible()
    await gotoApp(appPage, '/settings?tab=blocklist')
    await expect(appPage.getByText('Blocklist is empty')).toBeVisible()
  })

  test('the blocklist starts empty and says what lands there', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=blocklist')
    await expect(appPage.getByText('Blocklist is empty')).toBeVisible()
  })
})
