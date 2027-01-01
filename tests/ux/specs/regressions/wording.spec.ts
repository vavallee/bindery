// v1.58.1 wording regressions: Wanted and Import (#4664, #4665), Add to
// library (#4666), the ASIN placeholder (#4667), Settings storage (#4671) and
// the empty search and calendar states (#4668, #4670).
import { test, expect, gotoApp } from '../../lib/index.ts'
import { apiFor, updateBook, mockMetadataSearch, allowUnsetSettings } from '../../lib/regressions.ts'
import fs from 'node:fs'
import path from 'node:path'

test.use({ scenario: 'populated' })

test.describe('Wanted', () => {
  test('the row button says Unmonitor book, never a bare Unmonitor', async ({ appPage, instance }) => {
    const api = await apiFor(appPage)
    await updateBook(api, instance.manifest!.books['The Dispossessed'], { monitored: true })
    await gotoApp(appPage, '/wanted')
    // The row for an unmonitored author carries both the note and the button.
    await expect(appPage.getByText('Author not monitored')).toBeVisible()
    const buttons = appPage.getByRole('button', { name: 'Unmonitor book' })
    expect(await buttons.count()).toBeGreaterThan(1)
    await expect(appPage.getByRole('button', { name: 'Unmonitor', exact: true })).toHaveCount(0)
  })

  test('Unmonitor book takes only that book off the page', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/wanted')
    const before = await appPage.getByRole('button', { name: 'Unmonitor book' }).count()
    await appPage.getByRole('button', { name: 'Unmonitor book' }).first().click()
    await expect(appPage.getByRole('button', { name: 'Unmonitor book' })).toHaveCount(before - 1)
  })
})

test.describe('Add to library', () => {
  test('opened from Add Author it describes an author search, not titles or ISBNs', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    await mockMetadataSearch(appPage)
    await gotoApp(appPage, '/')
    await appPage.getByRole('button', { name: '+ Add Author' }).click()
    const dialog = appPage.getByRole('dialog')
    await expect(dialog.getByText('Search for an author by name, then pick one to monitor their catalogue.')).toBeVisible()
    await expect(dialog.getByText(/ISBN|ASIN/)).toHaveCount(0)
  })

  test('once a search shows Hardcover was not searched, it stops suggesting a Hardcover link', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    await mockMetadataSearch(appPage, { skipped: ['hardcover'] })
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: /Add Book|\+ Add/ }).first().click()
    const dialog = appPage.getByRole('dialog')
    // Before any search the dialog still offers the Hardcover link.
    await expect(dialog.getByText(/paste a Hardcover book link/)).toBeVisible()
    const input = dialog.getByRole('textbox').first()
    await input.fill('Dune')
    await input.press('Enter')
    await expect(dialog.getByText('Hardcover was not searched: no API token is set', { exact: false })).toBeVisible()
    await expect(dialog.getByText(/paste a Hardcover book link/)).toHaveCount(0)
  })
})

test('the ASIN field on an audiobook page reads as an example', async ({ appPage, instance }) => {
  await gotoApp(appPage, `/book/${instance.manifest!.books['Mort']}`)
  const asin = appPage.getByPlaceholder('for example, B08GB58KD5')
  await expect(asin).toBeVisible()
  await expect(asin).toHaveValue('')
  await expect(appPage.getByLabel('ASIN (Audible identifier)')).toBeVisible()
})

test.describe('Settings', () => {
  test('Storage says when the library directory is used and links to Root Folders', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    await gotoApp(appPage, '/settings?tab=storage')
    await expect(appPage.getByText('New ebook imports go here only when the author has no root folder and no default root folder is set. The library scan always reads this directory.')).toBeVisible()
    await appPage.getByRole('button', { name: 'Open Root Folders' }).click()
    await expect(appPage).toHaveURL(/tab=rootfolders/)
  })

  test('Root Folders says which folder ebooks and audiobooks use by default', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=rootfolders')
    await expect(appPage.getByText(/Audiobooks have their own default root folder\. Ebooks for authors without a root folder go to the default root folder, or to the library directory set at startup when no default is set/)).toBeVisible()
  })
})

test.describe('empty search results', () => {
  test('Authors: a search with no match offers to search metadata with the term filled in', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    const { searches } = await mockMetadataSearch(appPage)
    await gotoApp(appPage, '/')
    await appPage.getByPlaceholder('Search authors…').fill('Zzyzx Quimby')
    await expect(appPage.getByText('No authors match "Zzyzx Quimby"')).toBeVisible()
    await appPage.getByRole('button', { name: 'Search metadata for "Zzyzx Quimby"' }).click()
    const dialog = appPage.getByRole('dialog')
    await expect(dialog.getByRole('textbox').first()).toHaveValue('Zzyzx Quimby')
    await expect.poll(() => searches).toContain('Zzyzx Quimby')
  })

  test('Books: a search with no match offers the same', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    const { searches } = await mockMetadataSearch(appPage)
    await gotoApp(appPage, '/books')
    await appPage.getByPlaceholder('Search books or authors…').fill('Qwertyuiop Nonesuch')
    await expect(appPage.getByText('No books match your filters')).toBeVisible()
    await appPage.getByRole('button', { name: 'Search metadata for "Qwertyuiop Nonesuch"' }).click()
    await expect(appPage.getByRole('dialog').getByRole('textbox').first()).toHaveValue('Qwertyuiop Nonesuch')
    await expect.poll(() => searches).toContain('Qwertyuiop Nonesuch')
  })

  test('a search that matches shows no such button', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await appPage.getByPlaceholder('Search authors…').fill('Austen')
    await expect(appPage.getByRole('link', { name: /^Jane Austen/ })).toBeVisible()
    await expect(appPage.getByRole('button', { name: /^Search metadata for/ })).toHaveCount(0)
  })

  test('a non ASCII term is carried into the dialog unchanged', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    const { searches } = await mockMetadataSearch(appPage)
    await gotoApp(appPage, '/')
    await appPage.getByPlaceholder('Search authors…').fill('Ōe Kenzaburō')
    await appPage.getByRole('button', { name: 'Search metadata for "Ōe Kenzaburō"' }).click()
    await expect.poll(() => searches).toContain('Ōe Kenzaburō')
  })
})

test.describe('calendar with nothing releasing', () => {
  test('an empty month says the calendar only shows monitored books and links to unmonitored authors', async ({ appPage }) => {
    await gotoApp(appPage, '/calendar')
    const previous = appPage.getByRole('button', { name: 'Previous month' })
    await previous.click()
    await previous.click()
    await expect(appPage.getByText('No monitored books releasing this month')).toBeVisible()
    await expect(appPage.getByText('The calendar only shows monitored books.')).toBeVisible()
    await appPage.getByRole('link', { name: 'View unmonitored authors' }).click()
    await expect(appPage.getByRole('link', { name: /^Ursula K\. Le Guin/ })).toBeVisible()
    await expect(appPage.getByRole('link', { name: /^Jane Austen/ })).toHaveCount(0)
  })

  test('a month with releases shows no such note', async ({ appPage }) => {
    await gotoApp(appPage, '/calendar')
    await expect(appPage.getByText('The calendar only shows monitored books.')).toHaveCount(0)
  })
})

test.describe('Import', () => {
  test('a single book whose author is not in the library says so in the group wording', async ({ appPage, instance }) => {
    const folder = path.join(instance.dir, 'library', 'Zed Unknownson', 'A Lonely Title')
    fs.mkdirSync(folder, { recursive: true })
    fs.writeFileSync(path.join(folder, 'A Lonely Title.epub'), Buffer.alloc(300_000, 'x'))
    const api = await apiFor(appPage)
    await api.post('/library/scan')
    await gotoApp(appPage, '/import')
    await expect(appPage.getByText('Author not in your library yet')).toBeVisible()
  })
})

test.describe('published date on the book page (#4662)', () => {
  for (const [date, shown] of [
    ['1962-01-01', 'Published 1962'],
    ['1989-06-01', 'Published Jun 1, 1989'],
    ['1962-12-31', 'Published Dec 31, 1962'],
    ['1962-01-02', 'Published Jan 2, 1962'],
  ] as const) {
    test(`a release date of ${date} reads ${shown}`, async ({ appPage, instance }) => {
      const id = instance.manifest!.books['Emma']
      await updateBook(await apiFor(appPage), id, { releaseDate: date })
      await gotoApp(appPage, `/book/${id}`)
      await expect(appPage.getByText(shown, { exact: true })).toBeVisible()
    })
  }
})
