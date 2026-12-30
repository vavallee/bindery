// v1.58.1 regressions: what the app says about monitoring (#4734, #4742,
// #4659, #4674). Monitoring and wanted are separate facts, and a switch must
// say the same thing whichever page it is on.
import { test, expect, gotoApp } from '../../lib/index.ts'
import { apiFor, updateBook, mockMetadataSearch, allowUnsetSettings } from '../../lib/regressions.ts'

test.use({ scenario: 'populated' })

const NOTE = /Turning this on can search your indexers once, even though automatic searches are off for this author\./

test('a wanted book by an unmonitored author says that turning Monitored on can search once', async ({ appPage, instance }) => {
  // The Dispossessed is wanted and unmonitored, and Ursula K. Le Guin is not monitored.
  await gotoApp(appPage, `/book/${instance.manifest!.books['The Dispossessed']}`)
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).not.toBeChecked()
  await expect(appPage.getByText(NOTE)).toBeVisible()
})

test('the note goes away once the book is monitored', async ({ appPage, instance }) => {
  await gotoApp(appPage, `/book/${instance.manifest!.books['The Dispossessed']}`)
  await expect(appPage.getByText(NOTE)).toBeVisible()
  await appPage.getByRole('switch', { name: 'Monitored' }).click()
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).toBeChecked()
  await expect(appPage.getByText(NOTE)).toBeHidden()
})

test('no note when the author is monitored, even for an unmonitored wanted book', async ({ appPage, instance }) => {
  const api = await apiFor(appPage)
  const id = instance.manifest!.books['Mistborn: The Final Empire']
  await updateBook(api, id, { monitored: false })
  await gotoApp(appPage, `/book/${id}`)
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).not.toBeChecked()
  await expect(appPage.getByText(NOTE)).toBeHidden()
})

test('the Wanted banner for unmonitored authors says one search can still run, not that Bindery never searches', async ({ appPage, instance }) => {
  const api = await apiFor(appPage)
  await updateBook(api, instance.manifest!.books['The Dispossessed'], { monitored: true })
  await gotoApp(appPage, '/wanted')
  await expect(appPage.getByText('1 book on this page is for an unmonitored author')).toBeVisible()
  await expect(appPage.getByText(/Turning Monitored on for a book, or pressing Search, can still search once\./)).toBeVisible()
  await expect(appPage.getByText(/never searches/i)).toHaveCount(0)
  await expect(appPage.getByRole('button', { name: 'Monitor 1 author on this page' })).toBeVisible()
  await expect(appPage.getByText('Author not monitored')).toBeVisible()
})

test('every switch on the Authors table names its author and keeps its name when flipped', async ({ appPage, instance }) => {
  await gotoApp(appPage, '/')
  await appPage.getByRole('button', { name: 'Table view' }).click()
  const authors = Object.keys(instance.manifest!.authors)
  for (const name of authors) {
    await expect(appPage.getByRole('switch', { name: `Monitored, ${name}` }), name).toBeVisible()
  }
  // Nothing on the table is announced with the old bare wording.
  await expect(appPage.getByRole('switch', { name: 'Monitor', exact: true })).toHaveCount(0)
  await expect(appPage.getByRole('switch', { name: 'Stop monitoring', exact: true })).toHaveCount(0)

  const jane = appPage.getByRole('switch', { name: 'Monitored, Jane Austen' })
  await expect(jane).toBeChecked()
  await jane.click()
  await expect(jane).not.toBeChecked()
  await expect(appPage.getByRole('switch', { name: 'Monitored, Jane Austen' })).toBeVisible()
  await jane.click()
  await expect(jane).toBeChecked()
})

test('the author page switch is called Monitored whether it is on or off', async ({ appPage, instance }) => {
  const { authors } = instance.manifest!
  await gotoApp(appPage, `/author/${authors['Jane Austen']}`)
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).toBeChecked()
  await gotoApp(appPage, `/author/${authors['Ursula K. Le Guin']}`)
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).not.toBeChecked()
  await appPage.getByRole('switch', { name: 'Monitored' }).click()
  await expect(appPage.getByRole('switch', { name: 'Monitored' })).toBeChecked()
  await expect(appPage.getByRole('switch', { name: /^Unmonitored/ })).toHaveCount(0)
})

test('a monitored author with no monitored books reads Monitored (no books selected)', async ({ appPage, instance }) => {
  const { authors, books } = instance.manifest!
  const api = await apiFor(appPage)
  for (const title of ['Pride and Prejudice', 'Sense and Sensibility', 'Emma']) {
    await updateBook(api, books[title], { monitored: false })
  }
  await gotoApp(appPage, `/author/${authors['Jane Austen']}`)
  const sw = appPage.getByRole('switch', { name: 'Monitored (no books selected)' })
  await expect(sw).toBeVisible()
  await expect(sw).toBeChecked()
})

test('one monitored book is enough for the author switch to read plain Monitored', async ({ appPage, instance }) => {
  const { authors, books } = instance.manifest!
  const api = await apiFor(appPage)
  for (const title of ['Pride and Prejudice', 'Sense and Sensibility']) {
    await updateBook(api, books[title], { monitored: false })
  }
  await updateBook(api, books['Emma'], { monitored: true })
  await gotoApp(appPage, `/author/${authors['Jane Austen']}`)
  await expect(appPage.getByRole('switch', { name: 'Monitored', exact: true })).toBeChecked()
  await expect(appPage.getByRole('switch', { name: 'Monitored (no books selected)' })).toHaveCount(0)
})

test('the Series shortlist switch names its series and the Group by series switch keeps its name', async ({ appPage }) => {
  await gotoApp(appPage, '/series')
  const stormlight = appPage.getByRole('switch', { name: 'Shortlisted, The Stormlight Archive' })
  await expect(stormlight).toBeVisible()
  await expect(appPage.getByRole('switch', { name: 'Shortlisted, Discworld' })).toBeVisible()
  const before = await stormlight.getAttribute('aria-checked')
  await stormlight.click()
  await expect(stormlight).not.toHaveAttribute('aria-checked', before ?? '')
  await expect(appPage.getByRole('switch', { name: 'Shortlisted, The Stormlight Archive' })).toBeVisible()
})

test('Group by series on an author page keeps one name when flipped', async ({ appPage, instance }) => {
  await gotoApp(appPage, `/author/${instance.manifest!.authors['Terry Pratchett']}`)
  const group = appPage.getByRole('switch', { name: 'Group by series' })
  const before = await group.getAttribute('aria-checked')
  await group.click()
  await expect(group).not.toHaveAttribute('aria-checked', before ?? '')
  await expect(appPage.getByRole('switch', { name: 'Group by series' })).toBeVisible()
})

test.describe('Add author dialog', () => {
  const NOTE_MODE = 'The author stays monitored whichever mode you pick, so Bindery keeps refreshing their catalogue.'

  async function reachConfirm(page: import('@playwright/test').Page) {
    await mockMetadataSearch(page, { authors: [{ foreignAuthorId: 'OL9999A', authorName: 'Harper Lee' }] })
    await gotoApp(page, '/')
    await page.getByRole('button', { name: '+ Add Author' }).click()
    const dialog = page.getByRole('dialog')
    await dialog.getByPlaceholder('Search by author name…').fill('Harper Lee')
    await dialog.getByPlaceholder('Search by author name…').press('Enter')
    await dialog.getByRole('button', { name: 'Select Harper Lee' }).click()
    return dialog
  }

  test('explains that the author stays monitored whichever monitor mode is picked', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    const dialog = await reachConfirm(appPage)
    const mode = dialog.getByLabel('Monitor mode')
    await expect(mode).toBeVisible()
    const count = await mode.locator('option').count()
    expect(count).toBeGreaterThan(1)
    for (let i = 0; i < count; i++) {
      await mode.selectOption({ index: i })
      await expect(dialog.getByText(NOTE_MODE), `option ${i}`).toBeVisible()
    }
  })

  test('adding an author with monitor mode none shows a confirmation that links to the author', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    const dialog = await reachConfirm(appPage)
    await dialog.getByLabel('Monitor mode').selectOption('none')
    await dialog.getByRole('button', { name: 'Add author', exact: true }).click()
    await expect(appPage.getByRole('dialog')).toBeHidden()
    const toast = appPage.getByText('Harper Lee added')
    await expect(toast).toBeVisible()
    await appPage.getByRole('link', { name: 'View' }).click()
    await expect(appPage).toHaveURL(/\/author\/\d+$/)
    await expect(appPage.getByRole('heading', { name: 'Harper Lee', level: 2 })).toBeVisible()
    // Mode none still leaves the author monitored, and with no books yet the label stays plain.
    await expect(appPage.getByRole('switch', { name: 'Monitored', exact: true })).toBeChecked()
  })
})
