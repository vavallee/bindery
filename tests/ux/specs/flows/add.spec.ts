// Adding to the library: an author found by search, a book found by ISBN, a
// book typed in by hand. The metadata providers are on the internet, which
// the suite cannot reach, so the search answers are replaced in the browser;
// the add itself is the real one, sent to the real server.
import type { Page } from '@playwright/test'
import { test, expect, gotoApp } from '../../lib/index.ts'
import { apiAs, allAuthors, allowUnsetSettings } from '../../lib/flows.ts'

const NEW_AUTHOR = {
  id: 0,
  foreignAuthorId: 'OL999001A',
  authorName: 'Ada Lindgren-Ström',
  sortName: 'Lindgren-Ström, Ada',
  description: 'A made up author for the add flow.',
  imageUrl: '',
  disambiguation: '',
  ratingsCount: 0,
  averageRating: 0,
  monitored: false,
}

const NEW_BOOK = {
  id: 0,
  foreignBookId: 'OL999002W',
  authorId: 0,
  title: 'The Lighthouse Ledger',
  description: '',
  imageUrl: '',
  genres: [],
  monitored: false,
  status: 'wanted',
  filePath: '',
  mediaType: 'ebook',
  ebookFilePath: '',
  audiobookFilePath: '',
  excluded: false,
  author: { id: 0, foreignAuthorId: 'OL999001A', authorName: 'Ada Lindgren-Ström', sortName: 'Lindgren-Ström, Ada' },
}

/** Answer the metadata searches the dialog makes, so nothing needs the internet. */
test.beforeEach(({ guard }) => allowUnsetSettings(guard))

async function answerSearches(page: Page) {
  const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
  await page.route('**/api/v1/search/author?*', route => route.fulfill(json([NEW_AUTHOR])))
  await page.route('**/api/v1/search/book?*', route => route.fulfill(json({ results: [], providers: { searched: ['openlibrary'], skipped: [], failed: [] } })))
  await page.route('**/api/v1/book/lookup?*', route => route.fulfill(json(NEW_BOOK)))
}

async function openAddAuthor(page: Page) {
  await gotoApp(page, '/')
  await page.getByRole('button', { name: '+ Add Author' }).click()
  await expect(page.getByRole('dialog', { name: 'Add to library' })).toBeVisible()
}

test.describe('add an author', () => {
  test('searching, picking the author and confirming adds them and offers a link to them', async ({ appPage }) => {
    await answerSearches(appPage)
    await openAddAuthor(appPage)
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: 'Search by author name…' }).fill('Lindgren')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await dialog.getByRole('button', { name: `Select ${NEW_AUTHOR.authorName}` }).click()

    await expect(dialog.getByLabel('Monitor mode', { exact: true })).toBeVisible()
    await dialog.getByRole('button', { name: 'Add author' }).click()

    await expect(dialog).toHaveCount(0)
    const toast = appPage.getByText(`${NEW_AUTHOR.authorName} added`)
    await expect(toast).toBeVisible()
    await appPage.getByRole('link', { name: 'View' }).click()
    await expect(appPage.getByRole('heading', { name: NEW_AUTHOR.authorName, level: 2 })).toBeVisible()
  })

  test('the monitor options explain what adding will do before it is done', async ({ appPage }) => {
    await answerSearches(appPage)
    await openAddAuthor(appPage)
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: 'Search by author name…' }).fill('Lindgren')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await dialog.getByRole('button', { name: `Select ${NEW_AUTHOR.authorName}` }).click()

    await expect(dialog.getByText(/Adds (up to \d+ books|the whole catalogue) and searches for/)).toBeVisible()
    await dialog.getByLabel('Monitor mode', { exact: true }).selectOption('none')
    await expect(dialog.getByText(/searches for none of/)).toBeVisible()
  })

  test('adding with the monitor mode set to none leaves the new author monitored with no wanted books', async ({ appPage, instance }) => {
    await answerSearches(appPage)
    await openAddAuthor(appPage)
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: 'Search by author name…' }).fill('Lindgren')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await dialog.getByRole('button', { name: `Select ${NEW_AUTHOR.authorName}` }).click()
    await dialog.getByLabel('Monitor mode', { exact: true }).selectOption('none')
    await dialog.getByRole('button', { name: 'Add author' }).click()
    await expect(appPage.getByText(`${NEW_AUTHOR.authorName} added`)).toBeVisible()

    const api = await apiAs(instance)
    const authors = await allAuthors(api)
    await api.dispose()
    const added = authors.find(a => a.authorName === NEW_AUTHOR.authorName)
    expect(added?.monitored).toBe(true)
    expect(added?.monitorMode).toBe('none')
  })

  test('cancelling the dialog after picking an author adds nothing', async ({ appPage, instance }) => {
    await answerSearches(appPage)
    await openAddAuthor(appPage)
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: 'Search by author name…' }).fill('Lindgren')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await dialog.getByRole('button', { name: `Select ${NEW_AUTHOR.authorName}` }).click()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toHaveCount(0)

    await expect(appPage.getByText(`${NEW_AUTHOR.authorName} added`)).toHaveCount(0)
    await appPage.reload()
    await expect(appPage.getByRole('heading', { name: NEW_AUTHOR.authorName, level: 3 })).toHaveCount(0)
    const api = await apiAs(instance)
    const authors = await allAuthors(api)
    await api.dispose()
    expect(authors.map(a => a.authorName)).not.toContain(NEW_AUTHOR.authorName)
  })

  test('Escape closes the dialog and focus returns to the button that opened it', async ({ appPage }) => {
    await answerSearches(appPage)
    await openAddAuthor(appPage)
    await appPage.keyboard.press('Escape')
    await expect(appPage.getByRole('dialog', { name: 'Add to library' })).toHaveCount(0)
    await expect(appPage.getByRole('button', { name: '+ Add Author' })).toBeFocused()
  })

  test('adding an author who is already in the library is handled without a second copy', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the server answers 409 for an author that is already there', status: 409, url: '/api/v1/author' })
    const existing = { ...NEW_AUTHOR, foreignAuthorId: 'OL999001A', authorName: 'Ada Lindgren-Ström' }
    const api = await apiAs(instance)
    await api.post('/author', { foreignAuthorId: existing.foreignAuthorId, authorName: existing.authorName, monitored: true })

    await answerSearches(appPage)
    await openAddAuthor(appPage)
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: 'Search by author name…' }).fill('Lindgren')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await dialog.getByRole('button', { name: `Select ${existing.authorName}` }).click()
    await dialog.getByRole('button', { name: 'Add author' }).click()

    // The server refuses the second add, so the person sees an error and the
    // dialog stays open on it. That answer arrives only after the click.
    await expect(dialog.getByText(/author already exists/i).first()).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Add author' })).toBeEnabled()
    expect((await allAuthors(api)).filter(a => a.authorName === existing.authorName)).toHaveLength(1)
    await api.dispose()
  })

  test('a provider that cannot be reached shows an error in the dialog and the dialog stays usable', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'the metadata provider is down', status: 502, url: '/api/v1/search/' })
    await appPage.route('**/api/v1/search/author?*', route => route.fulfill({ status: 502, contentType: 'application/json', body: '{"error":"provider unreachable"}' }))
    await appPage.route('**/api/v1/search/book?*', route => route.fulfill({ status: 502, contentType: 'application/json', body: '{"error":"provider unreachable"}' }))
    await openAddAuthor(appPage)
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: 'Search by author name…' }).fill('Lindgren')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await expect(dialog.getByText(/provider unreachable|Could not reach/)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Search' })).toBeEnabled()
  })
})

test.describe('add a book', () => {
  test('a book typed in by hand is added under a new author and can be opened', async ({ appPage }) => {
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('button', { name: 'Add by hand' }).click()
    await expect(dialog.getByRole('heading', { name: 'Add a book by hand' })).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Add book' })).toBeDisabled()

    await dialog.getByLabel('Title').fill('Pamphlet of the Tides')
    await dialog.getByLabel('Author', { exact: true }).fill('Marit Okonkwo-Haas')
    await dialog.getByRole('button', { name: 'Add book' }).click()
    await expect(dialog).toHaveCount(0)

    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).fill('Pamphlet')
    // The list refilters after the box settles; a click during the refilter can land on a card
    // that is replaced a moment later, so wait for the filtered list before clicking.
    await expect(appPage.getByText(/^\d+ books?$/)).toHaveText('1 book')
    await appPage.getByRole('link', { name: 'Pamphlet of the Tides' }).click()
    await expect(appPage.getByRole('heading', { name: 'Pamphlet of the Tides', level: 2 })).toBeVisible()
    await expect(appPage.getByRole('link', { name: 'Marit Okonkwo-Haas' })).toBeVisible()
  })

  test('adding the same book by hand twice says it is already in the library', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the server answers 409 for a book that is already there', status: 409, url: '/api/v1/author/book/manual' })
    const api = await apiAs(instance)
    await api.post('/author/book/manual', { title: 'Pamphlet of the Tides', authorName: 'Marit Okonkwo-Haas' })
    await api.dispose()

    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('button', { name: 'Add by hand' }).click()
    await dialog.getByLabel('Title').fill('Pamphlet of the Tides')
    await dialog.getByLabel('Author', { exact: true }).fill('Marit Okonkwo-Haas')
    await dialog.getByRole('button', { name: 'Add book' }).click()
    await expect(dialog.getByText('This author already has a book with this title in your library.')).toBeVisible()
    await expect(dialog.getByRole('link', { name: 'Open existing book' })).toBeVisible()
  })

  test('cancelling the by hand form adds nothing', async ({ appPage }) => {
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('button', { name: 'Add by hand' }).click()
    await dialog.getByLabel('Title').fill('Pamphlet of the Tides')
    await dialog.getByLabel('Author', { exact: true }).fill('Marit Okonkwo-Haas')
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toHaveCount(0)
    await appPage.reload()
    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).fill('Pamphlet')
    await expect(appPage.getByRole('heading', { name: 'Pamphlet of the Tides', level: 3 })).toHaveCount(0)
  })

  test('a title and author in other scripts are kept exactly as typed', async ({ appPage }) => {
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('button', { name: 'Add by hand' }).click()
    await dialog.getByLabel('Title').fill('Преступление без наказания 🐙')
    await dialog.getByLabel('Author', { exact: true }).fill('Мария Ёжикова')
    await dialog.getByRole('button', { name: 'Add book' }).click()
    await expect(dialog).toHaveCount(0)
    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).fill('Преступление')
    await expect(appPage.getByRole('heading', { name: 'Преступление без наказания 🐙', level: 3 })).toBeVisible()
  })

  test('looking a book up by ISBN shows the book, its author and the ISBN that was searched, and cancelling adds nothing', async ({ appPage }) => {
    await answerSearches(appPage)
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: /Title, ISBN, or ASIN/ }).fill('9780441478125')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await dialog.getByRole('button', { name: `Select ${NEW_BOOK.title}` }).click()
    await expect(dialog.getByRole('heading', { name: NEW_BOOK.title })).toBeVisible()
    await expect(dialog.getByText('9780441478125')).toBeVisible()
    await expect(dialog.getByText(NEW_AUTHOR.authorName)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Add book' })).toBeEnabled()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toHaveCount(0)
    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).fill('Lighthouse')
    await expect(appPage.getByRole('heading', { name: NEW_BOOK.title, level: 3 })).toHaveCount(0)
  })

  test('an ISBN the provider has no book for says so', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'the lookup finds nothing', status: 404, url: '/api/v1/book/lookup' })
    await appPage.route('**/api/v1/book/lookup?*', route => route.fulfill({ status: 404, contentType: 'application/json', body: '{"error":"not found"}' }))
    await appPage.route('**/api/v1/search/book?*', route => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ results: [], providers: { searched: ['openlibrary'], skipped: [], failed: [] } }) }))
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox', { name: /Title, ISBN, or ASIN/ }).fill('9780441478125')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await expect(dialog.getByText(/No results found|not found|Could not reach/)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Search' })).toBeEnabled()
  })
})
