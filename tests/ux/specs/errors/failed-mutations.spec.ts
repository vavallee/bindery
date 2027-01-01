// A change the server refuses: the page says what failed, shows the server's
// reason when it gave one, does not show success, keeps what the person typed,
// and a double click sends one request, not two.
import type { Page } from '@playwright/test'
import { test, expect, gotoApp } from '../../lib/index.ts'
import { fail, type Failure } from '../../lib/errors.ts'

const FAILED = /failed|could not|couldn.t|unable to|went wrong|not saved/i

const known: Record<string, string> = {}
for (const mode of ['500', '409', '422']) {
  known[`queue: removing a download when the server answers ${mode} says why and keeps the item`] =
    'QueuePage confirmDelete only console.errors a failed delete: the dialog stays open and says nothing, #4808'
}
function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

/** The refusals worth testing: the server broke, and the server said why. */
const refusals: Array<{ mode: Failure; message: string }> = [
  { mode: '500', message: 'database is locked' },
  { mode: '409', message: 'this was changed by someone else, reload and try again' },
  { mode: '422', message: 'that value is not allowed' },
]

test.describe('monitored switches', () => {
  test.use({ scenario: 'populated' })

  for (const r of refusals) {
    check(`book: turning Monitored off when the server answers ${r.mode} says why and leaves the switch on`, async ({ appPage, instance, guard }) => {
      const id = instance.manifest!.books['Oathbringer']
      await gotoApp(appPage, `/book/${id}`)
      const monitored = appPage.getByRole('switch', { name: 'Monitored' })
      await expect(monitored).toBeChecked()

      const fault = await fail(appPage, guard, new RegExp(`^/book/${id}$`), r.mode, { method: 'PUT', message: r.message })
      await monitored.click()

      await expect.poll(() => fault.hits.length).toBe(1)
      await expect(appPage.getByRole('main').getByText(r.message).or(appPage.getByRole('main').getByText(FAILED)).first(), 'the page says what failed').toBeVisible()
      await expect(monitored, 'the switch still shows what the server holds').toBeChecked()
    })

    check(`author: turning Monitored off when the server answers ${r.mode} says why and leaves the switch on`, async ({ appPage, instance, guard }) => {
      const id = instance.manifest!.authors['Brandon Sanderson']
      await gotoApp(appPage, `/author/${id}`)
      const monitored = appPage.getByRole('switch', { name: /monitored/i }).first()
      await expect(monitored).toBeChecked()

      const fault = await fail(appPage, guard, new RegExp(`^/author/${id}$`), r.mode, { method: 'PUT', message: r.message })
      await monitored.click()

      // authorSaveError shows its own text for a 409, in the person's language, not the server's.
      await expect.poll(() => fault.hits.length).toBe(1)
      await expect(appPage.getByRole('main').getByText(r.mode === '409' ? /changed while you were saving/i : r.message).first(), 'the page says what failed').toBeVisible()
      await expect(monitored, 'the switch still shows what the server holds').toBeChecked()
    })
  }
})

test.describe('settings', () => {
  test.use({ scenario: 'populated' })

  for (const r of refusals) {
    check(`settings: choosing an import mode when the server answers ${r.mode} says the setting was not saved`, async ({ appPage, guard }) => {
      await gotoApp(appPage, '/settings?tab=naming')
      const group = appPage.getByRole('group', { name: 'Import Mode' })
      await expect(group).toBeVisible()

      const fault = await fail(appPage, guard, /^\/setting\/import\.mode$/, r.mode, { method: 'PUT', message: r.message })
      await group.getByRole('button', { name: /^Move/ }).click()

      await expect.poll(() => fault.hits.length).toBe(1)
      await expect(appPage.getByText(r.message).or(appPage.getByText(FAILED)).first(), 'a failed save is announced').toBeVisible()
      await expect(appPage.getByText(/Import Mode saved|Move saved|saved$/i), 'no success is shown for a refused save').toHaveCount(0)
    })
  }
})

test.describe('queue', () => {
  test.use({ scenario: 'populated' })

  // The failed Dispossessed download: a row with its own Remove button.
  const queueRow = (page: Page) => page.locator('div')
    .filter({ has: page.getByRole('heading', { name: 'The.Dispossessed.RETAIL.EPUB-UX' }) })
    .filter({ has: page.getByRole('button', { name: 'Remove', exact: true }) }).last()

  for (const r of refusals) {
    check(`queue: removing a download when the server answers ${r.mode} says why and keeps the item`, async ({ appPage, guard }) => {
      await gotoApp(appPage, '/queue')
      const row = queueRow(appPage)
      await expect(row).toBeVisible()
      await row.getByRole('button', { name: 'Remove', exact: true }).click()
      const dialog = appPage.getByRole('dialog')
      await expect(dialog).toBeVisible()

      const fault = await fail(appPage, guard, /^\/queue\/\d+/, r.mode, { method: 'DELETE', message: r.message })
      await dialog.getByRole('button', { name: 'Remove', exact: true }).click()

      await expect.poll(() => fault.hits.length).toBe(1)
      await expect(appPage.getByRole('dialog').getByText(r.message).or(appPage.getByRole('dialog').getByText(FAILED)).first(), 'the dialog says why the item stays').toBeVisible()
      await expect(queueRow(appPage), 'the item is still in the queue').toBeVisible()
    })
  }

  check('queue: double clicking Remove in the confirmation sends one delete', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await queueRow(appPage).getByRole('button', { name: 'Remove', exact: true }).click()
    const deletes: string[] = []
    appPage.on('request', q => { if (q.method() === 'DELETE' && q.url().includes('/api/v1/queue/')) deletes.push(q.url()) })
    await appPage.getByRole('dialog').getByRole('button', { name: 'Remove', exact: true }).dblclick()
    await expect(appPage.getByRole('dialog')).toHaveCount(0)
    expect(deletes, 'one request per confirmed removal').toHaveLength(1)
  })
})

test.describe('grabbing a release', () => {
  test.use({ scenario: 'with-clients' })

  async function search(page: Page) {
    await gotoApp(page, '/search')
    await page.getByPlaceholder('Title, author, or keyword…').fill('The Stone Sky')
    await page.getByRole('button', { name: 'Search', exact: true }).click()
    const release = 'N. K. Jemisin - The Stone Sky (2017) [EPUB]'
    const row = page.locator('div', { has: page.getByText(release, { exact: true }) })
      .filter({ has: page.getByRole('button', { name: 'Grab' }) }).last()
    await expect(row).toBeVisible()
    return row
  }

  for (const r of refusals) {
    check(`search: grabbing a release when the server answers ${r.mode} says why and does not mark it Grabbed`, async ({ appPage, guard }) => {
      const row = await search(appPage)
      const fault = await fail(appPage, guard, '/queue/grab', r.mode, { method: 'POST', message: r.message })
      await row.getByRole('button', { name: 'Grab' }).click()

      await expect.poll(() => fault.hits.length).toBe(1)
      await expect(appPage.getByText(r.message).or(appPage.getByText(FAILED)).first(), 'the page says the grab failed').toBeVisible()
      await expect(row.getByText('Grabbed'), 'no success is shown').toHaveCount(0)
      await expect(row.getByRole('button', { name: 'Grab' }), 'the person can try again').toBeEnabled()
    })
  }

  check('search: double clicking Grab sends one grab request', async ({ appPage, instance }) => {
    const row = await search(appPage)
    const grabs: string[] = []
    appPage.on('request', q => { if (q.method() === 'POST' && q.url().endsWith('/api/v1/queue/grab')) grabs.push(q.url()) })
    await row.getByRole('button', { name: 'Grab' }).dblclick()
    await expect(row.getByText('Grabbed')).toBeVisible()
    expect(grabs, 'one request per release').toHaveLength(1)
    await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)
  })
})
