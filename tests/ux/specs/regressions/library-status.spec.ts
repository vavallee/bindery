// v1.58.1 regression #4759: an unmonitored book that already has one of its
// formats on disk says what is on disk, and says it is not monitored in a
// separate small tag. "Not monitored" alone hid the file.
import { test, expect, gotoApp, assertA11y } from '../../lib/index.ts'
import { apiFor, updateBook } from '../../lib/regressions.ts'

test.use({ scenario: 'populated' })

test('an unmonitored book with only its ebook on disk reads Partly in library on its author page', async ({ appPage, instance }) => {
  const { books, authors } = instance.manifest!
  await updateBook(await apiFor(appPage), books['Guards! Guards!'], { monitored: false })
  await gotoApp(appPage, `/author/${authors['Terry Pratchett']}`)
  const card = appPage.getByRole('link', { name: /^Guards! Guards!/ })
  await expect(card).toContainText('Partly in library')
  // Monitoring is still said, as a separate tag.
  await expect(card).toContainText('Not monitored')
  await assertA11y(appPage)
})

test('the description names the format that is on disk and the one that is missing', async ({ appPage, instance }) => {
  const { books, authors } = instance.manifest!
  await updateBook(await apiFor(appPage), books['Guards! Guards!'], { monitored: false })
  await gotoApp(appPage, `/author/${authors['Terry Pratchett']}`)
  const card = appPage.getByRole('link', { name: /^Guards! Guards!/ })
  await expect(card.getByText('Partly in library')).toHaveAttribute('title', /On disk: Ebook\. Missing: Audiobook\./)
})

test('an unmonitored book with only its audiobook on disk names the ebook as missing', async ({ appPage, instance }) => {
  const { books, authors } = instance.manifest!
  await updateBook(await apiFor(appPage), books['A Closed and Common Orbit'], { monitored: false })
  await gotoApp(appPage, `/author/${authors['Becky Chambers']}`)
  const card = appPage.getByRole('link', { name: /^A Closed and Common Orbit/ })
  await expect(card).toContainText('Partly in library')
  await expect(card.getByText('Partly in library')).toHaveAttribute('title', /On disk: Audiobook\. Missing: Ebook\./)
})

test('the book page leaves the Not monitored tag out, since the Monitored switch beside it says so', async ({ appPage, instance }) => {
  const { books } = instance.manifest!
  await updateBook(await apiFor(appPage), books['Guards! Guards!'], { monitored: false })
  await gotoApp(appPage, `/book/${books['Guards! Guards!']}`)
  await expect(appPage.getByText('Partly in library')).toBeVisible()
  await expect(appPage.getByText('Not monitored', { exact: true })).toHaveCount(0)
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).not.toBeChecked()
})

test('turning Monitored on turns Partly in library back into Wanted', async ({ appPage, instance }) => {
  const { books } = instance.manifest!
  await updateBook(await apiFor(appPage), books['Guards! Guards!'], { monitored: false })
  await gotoApp(appPage, `/book/${books['Guards! Guards!']}`)
  await expect(appPage.getByText('Partly in library')).toBeVisible()
  await appPage.getByRole('switch', { name: 'Monitored' }).click()
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).toBeChecked()
  await expect(appPage.getByText('Wanted', { exact: true })).toBeVisible()
  await expect(appPage.getByText('Partly in library')).toHaveCount(0)
})

test('a monitored book with a missing format still reads Wanted', async ({ appPage, instance }) => {
  const { authors } = instance.manifest!
  await gotoApp(appPage, `/author/${authors['Terry Pratchett']}`)
  await expect(appPage.getByRole('link', { name: /^Guards! Guards!/ })).toContainText('Wanted')
  await expect(appPage.getByRole('link', { name: /^Guards! Guards!/ })).not.toContainText('Partly in library')
})

test('an unmonitored book with nothing on disk keeps reading Not monitored', async ({ appPage, instance }) => {
  const { authors, books } = instance.manifest!
  await gotoApp(appPage, `/author/${authors['Ursula K. Le Guin']}`)
  const card = appPage.getByRole('link', { name: /^The Dispossessed/ })
  await expect(card).toContainText('Not monitored')
  await expect(card).not.toContainText('Partly in library')
  await gotoApp(appPage, `/book/${books['The Dispossessed']}`)
  await expect(appPage.getByText('Not monitored', { exact: true })).toBeVisible()
})

test('an unmonitored book with every format on disk reads In library with no tag', async ({ appPage, instance }) => {
  const { books, authors } = instance.manifest!
  await updateBook(await apiFor(appPage), books['Oathbringer'], { monitored: false })
  await gotoApp(appPage, `/author/${authors['Brandon Sanderson']}`)
  const card = appPage.getByRole('link', { name: /^Oathbringer/ })
  await expect(card).toContainText('In library')
  await expect(card).not.toContainText('Not monitored')
  await expect(card).not.toContainText('Partly in library')
})

test('the Books page carries the same wording', async ({ appPage, instance }) => {
  const { books } = instance.manifest!
  await updateBook(await apiFor(appPage), books['Guards! Guards!'], { monitored: false })
  await gotoApp(appPage, '/books')
  await appPage.getByPlaceholder('Search books or authors…').fill('Guards')
  // The status pill sits in the caption under the cover, next to the title heading, not inside the cover link.
  const card = appPage.getByRole('heading', { name: 'Guards! Guards!' }).locator('..')
  await expect(card).toContainText('Partly in library')
  await expect(card).toContainText('Not monitored')
})
