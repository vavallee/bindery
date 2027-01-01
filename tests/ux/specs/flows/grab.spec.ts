// Finding a book and getting it: search the indexer from the book page, grab a
// release, watch it in the queue, let the download finish and see the book
// arrive in the library. The indexer and the download client are the mocks.
import fs from 'node:fs'
import path from 'node:path'
import type { Page } from '@playwright/test'
import type { Instance } from '../../lib/index.ts'
import { test, expect, gotoApp } from '../../lib/index.ts'
import { bookId } from '../../lib/flows.ts'
import { WRONG_AUTHOR, NARRATOR } from '../../mocks/torznab.ts'

test.use({ scenario: 'with-clients' })

const BOOK = 'Record of a Spaceborn Few'
const AUTHOR = 'Becky Chambers'
const CORRECT = `${AUTHOR} - ${BOOK} (2018) [EPUB]`
const WRONG = `${WRONG_AUTHOR} - ${BOOK} (2018) [EPUB]`
const NARRATED = `${NARRATOR} - ${BOOK} (2018) [EPUB]`

async function searchFromBookPage(page: Page, id: number) {
  await gotoApp(page, `/book/${id}`)
  await page.getByRole('button', { name: 'Search ebook indexers' }).click()
  await expect(page.getByRole('heading', { name: 'Results (1)' })).toBeVisible()
}

/**
 * Finish the torrent at the mock client, with a file big enough that the
 * importer takes it for a book (it refuses anything under 4096 bytes).
 */
function finishDownload(instance: Instance, hash: string, bytes = 8192) {
  const qbit = instance.qbittorrent!
  qbit.complete(hash)
  const torrent = qbit.torrents.get(hash.toLowerCase())!
  fs.writeFileSync(path.join(torrent.content_path, 'book.epub'), Buffer.alloc(bytes, 'bindery ux epub '))
}

const releaseRow = (page: Page, title: string) =>
  page.locator('div', { has: page.getByText(title, { exact: true }) }).filter({ has: page.getByRole('button', { name: 'Grab' }) }).last()

test.describe('manual search from a book', () => {
  test('shows the matching release and holds back the wrong author and the narrator credit', async ({ appPage, instance }) => {
    await searchFromBookPage(appPage, bookId(instance, BOOK))
    await expect(appPage.getByText(CORRECT, { exact: true })).toBeVisible()
    await expect(appPage.getByText(WRONG, { exact: true })).toHaveCount(0)
    await expect(appPage.getByText(NARRATED, { exact: true })).toHaveCount(0)
    await expect(appPage.getByRole('button', { name: 'Filtered (2)' })).toBeVisible()
  })

  test('opening Filtered lists the two releases that were held back, with a way to grab them', async ({ appPage, instance }) => {
    await searchFromBookPage(appPage, bookId(instance, BOOK))
    await appPage.getByRole('button', { name: 'Filtered (2)' }).click()
    await expect(appPage.getByText(WRONG, { exact: true })).toBeVisible()
    await expect(appPage.getByText(NARRATED, { exact: true })).toBeVisible()
    await expect(appPage.getByText(/Bindery's filters dropped these/)).toBeVisible()
  })

  test('a held back release can still be grabbed on purpose and reaches the download client', async ({ appPage, instance }) => {
    await searchFromBookPage(appPage, bookId(instance, BOOK))
    await appPage.getByRole('button', { name: 'Filtered (2)' }).click()
    await releaseRow(appPage, NARRATED).getByRole('button', { name: 'Grab' }).click()
    await expect.poll(() => [...instance.qbittorrent!.torrents.values()].map(t => t.name)).toEqual([expect.stringContaining(NARRATOR)])
  })

  test('a book the indexer has nothing for says so and points at the search details', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/book/${bookId(instance, 'Mistborn: The Final Empire')}`)
    await appPage.getByRole('button', { name: 'Search ebook indexers' }).click()
    await expect(appPage.getByText(/No results on any indexer/)).toBeVisible()
  })

  test('when the grab request fails the page says so and offers Grab again', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the grab was made to fail', status: 500, url: '/api/v1/queue/grab' })
    await appPage.route('**/api/v1/queue/grab', route => route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"download client is down"}' }))
    await searchFromBookPage(appPage, bookId(instance, BOOK))
    await releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' }).click()
    await expect(appPage.getByRole('alert').filter({ hasText: /Grab failed|download client is down|could not start/i })).toBeVisible()
    await expect(releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' })).toBeEnabled()
    expect(instance.qbittorrent!.torrents.size).toBe(0)
  })
})

test.describe('grab, download, import', () => {
  test('grabbing puts the release in the queue at the client\'s progress', async ({ appPage, instance }) => {
    await searchFromBookPage(appPage, bookId(instance, BOOK))
    await releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' }).click()
    await expect(appPage.getByText('Release grabbed')).toBeVisible()
    await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)

    await gotoApp(appPage, '/queue')
    await expect(appPage.getByRole('heading', { name: CORRECT })).toBeVisible()
    await expect(appPage.getByText('40.0%')).toBeVisible()
  })

  test('a finished download is imported and the book reads In library with the event in History', async ({ appPage, instance }) => {
    test.setTimeout(120_000)
    const id = bookId(instance, BOOK)
    await searchFromBookPage(appPage, id)
    await releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' }).click()
    await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)
    const [hash] = [...instance.qbittorrent!.torrents.keys()]
    finishDownload(instance, hash)

    await expect(async () => {
      await appPage.goto(`/book/${id}`)
      await expect(appPage.getByText('In library', { exact: true }).first()).toBeVisible({ timeout: 3000 })
    }).toPass({ timeout: 90_000, intervals: [2000] })
    await expect(appPage.getByText('No file on disk')).toHaveCount(0)

    await gotoApp(appPage, '/history')
    await expect(appPage.getByRole('row', { name: new RegExp(`Book Imported.*${BOOK}`) })).toBeVisible()
    await expect(appPage.getByRole('row', { name: new RegExp(`Grabbed.*${BOOK}`) })).toBeVisible()
  })

  test('after the import the book is no longer on the Wanted page', async ({ appPage, instance }) => {
    test.setTimeout(120_000)
    const id = bookId(instance, BOOK)
    await searchFromBookPage(appPage, id)
    await releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' }).click()
    await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)
    finishDownload(instance, [...instance.qbittorrent!.torrents.keys()][0])
    await expect(async () => {
      await appPage.goto('/wanted')
      await expect(appPage.getByRole('link', { name: BOOK, exact: true })).toHaveCount(0, { timeout: 3000 })
    }).toPass({ timeout: 90_000, intervals: [2000] })
  })

  test('a download too small to be a book is reported as an import failure with the reason', async ({ appPage, instance }) => {
    test.setTimeout(120_000)
    const id = bookId(instance, BOOK)
    await searchFromBookPage(appPage, id)
    await releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' }).click()
    await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)
    // Explicitly tiny: the mock's default file is big enough to import.
    finishDownload(instance, [...instance.qbittorrent!.torrents.keys()][0], 64)

    await expect(async () => {
      await appPage.goto(`/book/${id}`)
      await expect(appPage.getByText(/too small to be a book/)).toBeVisible({ timeout: 3000 })
    }).toPass({ timeout: 90_000, intervals: [2000] })
    await expect(appPage.getByText('Wanted', { exact: true }).first()).toBeVisible()
    await gotoApp(appPage, '/history')
    // The newest event comes first: the failed import was after the grab.
    // (Seeded events all carry the same timestamp, so only real events can show the order.)
    const mine = appPage.getByRole('row', { name: /Spaceborn/ })
    await expect(mine).toHaveCount(2)
    await expect(mine.first()).toContainText('Import Failed')
    await expect(mine.last()).toContainText('Grabbed')
  })

  test('a release grabbed through the page can be blocklisted from History and then shows on the blocklist', async ({ appPage, instance }) => {
    await searchFromBookPage(appPage, bookId(instance, BOOK))
    await releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' }).click()
    await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)

    await gotoApp(appPage, '/history')
    await appPage.getByRole('row', { name: new RegExp(`Grabbed.*${BOOK}`) }).getByRole('button', { name: 'Blocklist' }).click()
    await gotoApp(appPage, '/settings?tab=blocklist')
    await expect(appPage.getByText(CORRECT).first()).toBeVisible()
  })

  test('a download that fails at the client reads Failed and Retry download sends it again', async ({ appPage, instance }) => {
    test.setTimeout(120_000)
    await searchFromBookPage(appPage, bookId(instance, BOOK))
    await releaseRow(appPage, CORRECT).getByRole('button', { name: 'Grab' }).click()
    await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)
    const [hash] = [...instance.qbittorrent!.torrents.keys()]
    instance.qbittorrent!.torrents.get(hash)!.state = 'error'

    const row = () => appPage.locator('div', { has: appPage.getByRole('heading', { name: CORRECT, level: 3 }) }).filter({ has: appPage.getByRole('button', { name: 'Remove' }) }).last()
    await expect(async () => {
      await appPage.goto('/queue')
      await expect(row().getByText('Failed', { exact: true })).toBeVisible({ timeout: 3000 })
    }).toPass({ timeout: 90_000, intervals: [2000] })

    await row().getByRole('button', { name: 'Retry download' }).click()
    await expect(row().getByText('Failed', { exact: true })).toHaveCount(0)
  })
})

test.describe('automatic search', () => {
  test('the book page Automatic search picks the matching release and sends only that one', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/book/${bookId(instance, BOOK)}`)
    await appPage.getByRole('button', { name: 'Automatic search' }).click()
    await expect(appPage.getByText(/Automatic search started/)).toBeVisible()
    await expect.poll(() => [...instance.qbittorrent!.torrents.values()].map(t => t.name)).toEqual([expect.stringContaining(`${AUTHOR} - ${BOOK}`)])
  })

  test('Search on a row of the Wanted page asks the indexer about that book', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/wanted')
    const row = appPage.getByRole('row').filter({ has: appPage.getByRole('link', { name: BOOK, exact: true }) })
      .or(appPage.locator('div', { has: appPage.getByRole('link', { name: BOOK, exact: true }) }).filter({ has: appPage.getByRole('button', { name: 'Search', exact: true }) }).last())
    await row.first().getByRole('button', { name: 'Search', exact: true }).click()
    await expect.poll(() => instance.torznab!.requests.some(r => (r.includes('t=search') || r.includes('t=book')) && r.toLowerCase().includes('spaceborn'))).toBe(true)
  })
})
