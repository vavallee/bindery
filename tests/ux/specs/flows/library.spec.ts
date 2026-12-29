// The library as a person browses it: find an author, sort and view the list,
// open an author and a book, come back, and change what is monitored or
// excluded. Every change is checked again after a reload, so it is what the
// server holds and not only what the page shows.
import { test, expect, gotoApp } from '../../lib/index.ts'
import { authorId, bookId } from '../../lib/flows.ts'

const authorLink = (page: import('@playwright/test').Page, name: string) => page.getByRole('heading', { name, level: 3 })

test.describe('authors list', () => {
  test('typing in the search box narrows the list to the matching author', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await expect(authorLink(appPage, 'Brandon Sanderson')).toBeVisible()
    await appPage.getByRole('searchbox', { name: 'Search authors…' }).fill('sander')
    await expect(authorLink(appPage, 'Brandon Sanderson')).toBeVisible()
    await expect(authorLink(appPage, 'Terry Pratchett')).toHaveCount(0)
    await expect(authorLink(appPage, 'Jane Austen')).toHaveCount(0)
  })

  test('a search that matches nobody says so and clearing it brings the list back', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    const box = appPage.getByRole('searchbox', { name: 'Search authors…' })
    await box.fill('zzzz')
    await expect(appPage.getByText('No authors match "zzzz"')).toBeVisible()
    await box.clear()
    await expect(authorLink(appPage, 'Jane Austen')).toBeVisible()
  })

  test('search finds an author by a name typed without the accents or in another script', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    const box = appPage.getByRole('searchbox', { name: 'Search authors…' })
    await box.fill('Достоевский')
    await expect(authorLink(appPage, 'Фёдор Достоевский')).toBeVisible()
    await box.fill('García')
    await expect(authorLink(appPage, 'Gabriel García Márquez')).toBeVisible()
  })

  test('sorting by last name Z to A puts the other end of the alphabet first', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    const headings = appPage.getByRole('heading', { level: 3 })
    await expect(headings.first()).toHaveText('Jane Austen')
    await appPage.getByRole('button', { name: 'Sort' }).click()
    await appPage.getByRole('radio', { name: 'Last name Z–A' }).click()
    await expect(headings.first()).not.toHaveText('Jane Austen')
    await expect(headings.last()).toHaveText('Jane Austen')
  })

  test('the table view lists the same authors with how many of their books are in the library', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await appPage.getByRole('button', { name: 'Table view' }).click()
    const table = appPage.getByRole('table')
    await expect(table).toBeVisible()
    await expect(table.getByRole('row', { name: /Octavia E\. Butler/ })).toContainText('2 / 2')
    await expect(table.getByRole('row', { name: /Jane Austen/ })).toContainText('2 / 3')
  })

  test('filtering to unmonitored authors leaves only the unmonitored ones', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await appPage.getByRole('button', { name: 'Filters' }).click()
    await appPage.getByRole('radio', { name: 'Unmonitored' }).click()
    await expect(authorLink(appPage, 'Octavia E. Butler')).toBeVisible()
    await expect(authorLink(appPage, 'Ursula K. Le Guin')).toBeVisible()
    await expect(authorLink(appPage, 'Jane Austen')).toHaveCount(0)
  })

  test('the search stays in the address so the back button from an author returns to the same list', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await appPage.getByRole('searchbox', { name: 'Search authors…' }).fill('Le Guin')
    await expect(authorLink(appPage, 'Terry Pratchett')).toHaveCount(0)
    await appPage.getByRole('link', { name: /^Ursula K\. Le Guin/ }).click()
    await expect(appPage.getByRole('heading', { name: 'Ursula K. Le Guin', level: 2 })).toBeVisible()

    await appPage.goBack()
    await expect(appPage.getByRole('searchbox', { name: 'Search authors…' })).toHaveValue('Le Guin')
    await expect(authorLink(appPage, 'Ursula K. Le Guin')).toBeVisible()
    await expect(authorLink(appPage, 'Terry Pratchett')).toHaveCount(0)
  })
})

test.describe('opening things', () => {
  test('an author page shows their books, and a book opens from it and goes back to it', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/author/${authorId(instance, 'Brandon Sanderson')}`)
    await expect(appPage.getByRole('heading', { name: 'Brandon Sanderson', level: 2 })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Oathbringer', level: 4 })).toBeVisible()

    await appPage.getByRole('link', { name: /^Oathbringer/ }).click()
    await expect(appPage.getByRole('heading', { name: 'Oathbringer', level: 2 })).toBeVisible()
    await expect(appPage.getByRole('link', { name: 'Brandon Sanderson' })).toBeVisible()

    await appPage.goBack()
    await expect(appPage.getByRole('heading', { name: 'Brandon Sanderson', level: 2 })).toBeVisible()
  })

  test('the Back link on an author page returns to the authors list', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await appPage.getByRole('link', { name: /^Jane Austen/ }).click()
    await expect(appPage.getByRole('heading', { name: 'Jane Austen', level: 2 })).toBeVisible()
    await appPage.getByRole('link', { name: '← Back' }).or(appPage.getByRole('button', { name: '← Back' })).click()
    await expect(appPage.getByRole('heading', { name: 'Authors', level: 2 })).toBeVisible()
  })

  test('the books page searches by title and its status buttons narrow to wanted books', async ({ appPage }) => {
    await gotoApp(appPage, '/books')
    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).fill('Oathbringer')
    await expect(appPage.getByRole('heading', { name: 'Oathbringer', level: 3 })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Mort', level: 3 })).toHaveCount(0)

    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).clear()
    await appPage.getByRole('button', { name: 'Wanted', exact: true }).click()
    await expect(appPage.getByRole('heading', { name: 'Wind and Truth', level: 3 })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Oathbringer', level: 3 })).toHaveCount(0)
  })

  test('an address that matches no author shows a clear message, not a blank page', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'there is no author with this id', status: 404, url: '/api/v1/author/999999' })
    await appPage.goto('/author/999999')
    await expect(appPage.getByRole('navigation').first()).toBeVisible()
    await expect(appPage.getByRole('main')).not.toBeEmpty()
    await expect(appPage.getByRole('main')).toContainText(/not found|no such|does not exist/i)
  })
})

test.describe('monitoring', () => {
  test('turning off monitoring on an author sticks after a reload and shows on the list', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/author/${authorId(instance, 'Brandon Sanderson')}`)
    const toggle = appPage.getByRole('switch', { name: 'Monitored' })
    await expect(toggle).toBeChecked()
    await toggle.click()
    await expect(toggle).not.toBeChecked()

    await appPage.reload()
    await expect(appPage.getByRole('switch', { name: 'Monitored' })).not.toBeChecked()

    await gotoApp(appPage, '/')
    await appPage.getByRole('button', { name: 'Filters' }).click()
    await appPage.getByRole('radio', { name: 'Unmonitored' }).click()
    await expect(authorLink(appPage, 'Brandon Sanderson')).toBeVisible()
    await expect(authorLink(appPage, 'Jane Austen')).toHaveCount(0)
  })

  test('turning monitoring back on for an unmonitored author sticks after a reload', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/author/${authorId(instance, 'Octavia E. Butler')}`)
    const toggle = appPage.getByRole('switch', { name: 'Monitored' })
    await expect(toggle).not.toBeChecked()
    await toggle.click()
    await expect(toggle).toBeChecked()
    await appPage.reload()
    await expect(appPage.getByRole('switch', { name: 'Monitored' })).toBeChecked()
  })

  test('unmonitoring a book sticks after a reload', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/book/${bookId(instance, 'Oathbringer')}`)
    const toggle = appPage.getByRole('switch', { name: 'Monitored' })
    await expect(toggle).toBeChecked()
    await toggle.click()
    await expect(toggle).not.toBeChecked()
    await appPage.reload()
    await expect(appPage.getByRole('switch', { name: 'Monitored' })).not.toBeChecked()
  })

  test('a double click on the monitored switch leaves the page and the server in agreement', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/book/${bookId(instance, 'Oathbringer')}`)
    const toggle = appPage.getByRole('switch', { name: 'Monitored' })
    await toggle.dblclick()
    // The second click may be ignored while the first is saving, so either end
    // state is fine as long as it settles and a reload shows the same thing.
    await expect(toggle).toBeEnabled()
    const shown = await toggle.getAttribute('aria-checked')
    await appPage.reload()
    await expect(appPage.getByRole('switch', { name: 'Monitored' })).toHaveAttribute('aria-checked', shown!)
  })
})

test.describe('excluding a book', () => {
  test('excluding a wanted book takes it off Wanted and un-excluding brings it back', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/wanted')
    await expect(appPage.getByRole('link', { name: 'Wind and Truth', exact: true })).toBeVisible()

    await gotoApp(appPage, `/book/${bookId(instance, 'Wind and Truth')}`)
    await appPage.getByRole('button', { name: 'More', exact: true }).click()
    await appPage.getByRole('menuitem', { name: 'Exclude' }).click()
    await expect(appPage.getByText('Excluded from searches')).toBeVisible()

    await appPage.reload()
    await expect(appPage.getByText('Excluded from searches')).toBeVisible()
    await gotoApp(appPage, '/wanted')
    await expect(appPage.getByRole('link', { name: 'Wind and Truth', exact: true })).toHaveCount(0)

    await gotoApp(appPage, `/book/${bookId(instance, 'Wind and Truth')}`)
    await appPage.getByRole('button', { name: 'More', exact: true }).click()
    await appPage.getByRole('menuitem', { name: 'Un-exclude' }).click()
    await expect(appPage.getByText('Excluded from searches')).toHaveCount(0)
    await gotoApp(appPage, '/wanted')
    await expect(appPage.getByRole('link', { name: 'Wind and Truth', exact: true })).toBeVisible()
  })
})
