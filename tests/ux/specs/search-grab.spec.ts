// The with-clients scenario: search the mock Torznab indexer, grab a release,
// and watch it reach the mock qBittorrent and the queue. No network is involved.
import { test, expect, gotoApp, assertNoHorizontalScroll, assertA11y } from '../lib/index.ts'
import { WRONG_AUTHOR, NARRATOR } from '../mocks/torznab.ts'

test.use({ scenario: 'with-clients' })

test('searching lists the correct release, the wrong author and the narrator credit', async ({ appPage, instance }) => {
  await gotoApp(appPage, '/search')
  await expect(appPage.getByText('1 indexer enabled')).toBeVisible()

  await appPage.getByPlaceholder('Title, author, or keyword…').fill('The Stone Sky')
  await appPage.getByRole('button', { name: 'Search', exact: true }).click()

  await expect(appPage.getByText('3 results')).toBeVisible()
  await expect(appPage.getByText('N. K. Jemisin - The Stone Sky (2017) [EPUB]')).toBeVisible()
  await expect(appPage.getByText(`${WRONG_AUTHOR} - The Stone Sky`)).toBeVisible()
  await expect(appPage.getByText(`${NARRATOR} - The Stone Sky`)).toBeVisible()
  expect(instance.torznab!.requests.some(r => r.includes('t=search') || r.includes('t=book'))).toBe(true)

  await assertNoHorizontalScroll(appPage)
  await assertA11y(appPage)
})

test('grabbing a release sends it to the download client and shows it in the queue', async ({ appPage, instance }) => {
  const release = 'N. K. Jemisin - The Stone Sky (2017) [EPUB]'
  await gotoApp(appPage, '/search')
  await appPage.getByPlaceholder('Title, author, or keyword…').fill('The Stone Sky')
  await appPage.getByRole('button', { name: 'Search', exact: true }).click()

  // The rows are plain divs. The deepest one holding both the release name and a
  // Grab button is the row itself.
  const row = appPage.locator('div', { has: appPage.getByText(release, { exact: true }) })
    .filter({ has: appPage.getByRole('button', { name: 'Grab' }) }).last()
  await expect(row).toBeVisible()
  await row.getByRole('button', { name: 'Grab' }).click()
  await expect(row.getByText('Grabbed')).toBeVisible()

  // The mock client got the magnet, and the queue shows the release.
  await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)
  await gotoApp(appPage, '/queue')
  await expect(appPage.getByText(release)).toBeVisible()
  await assertA11y(appPage)
})

test('a finished download is imported and the book shows as in library', async ({ appPage, instance }) => {
  test.setTimeout(180_000)
  const release = 'N. K. Jemisin - The Stone Sky (2017) [EPUB]'
  const bookId = instance.manifest!.books['The Stone Sky']
  await gotoApp(appPage, '/search')
  await appPage.getByPlaceholder('Title, author, or keyword…').fill('The Stone Sky')
  await appPage.getByRole('button', { name: 'Search', exact: true }).click()
  const row = appPage.locator('div', { has: appPage.getByText(release, { exact: true }) })
    .filter({ has: appPage.getByRole('button', { name: 'Grab' }) }).last()
  await row.getByRole('button', { name: 'Grab' }).click()
  await expect.poll(() => instance.qbittorrent!.torrents.size).toBe(1)

  // complete() writes an 8 KiB file: the importer refuses an ebook under 4096 bytes.
  const hash = [...instance.qbittorrent!.torrents.keys()][0]
  instance.qbittorrent!.complete(hash)

  // Bindery polls the client about every 15 seconds, then imports.
  await expect.poll(async () => {
    const res = await appPage.request.get(`/api/v1/book/${bookId}`)
    return ((await res.json()) as { status: string }).status
  }, { timeout: 120_000, intervals: [2_000] }).toBe('imported')

  await gotoApp(appPage, `/book/${bookId}`)
  await expect(appPage.getByText('In library').first()).toBeVisible()
})
