// v1.58.1 regressions: moving around. The back button on a book page (#4663),
// the letter that stands in for a missing author photo (#4660), Escape on the
// narrow menu (#4661) and Enter in the header search (#4735).
import { test, expect, gotoApp } from '../../lib/index.ts'
import { mockMetadataSearch, allowUnsetSettings } from '../../lib/regressions.ts'

test.use({ scenario: 'populated' })

test.describe('back button on a book page', () => {
  test('a book opened in a fresh tab says Books and goes to the library', async ({ appPage, instance }) => {
    await gotoApp(appPage, `/book/${instance.manifest!.books['Oathbringer']}`)
    await expect(appPage.getByRole('button', { name: /Back/ })).toHaveCount(0)
    await appPage.getByRole('link', { name: '← Books' }).click()
    await expect(appPage).toHaveURL(/\/books$/)
  })

  test('a book opened from an author page says Back and returns to that author', async ({ appPage, instance }) => {
    const author = instance.manifest!.authors['Terry Pratchett']
    await gotoApp(appPage, `/author/${author}`)
    await appPage.getByRole('link', { name: /^Mort\b/ }).first().click()
    await expect(appPage).toHaveURL(/\/book\/\d+$/)
    await expect(appPage.getByRole('link', { name: '← Books' })).toHaveCount(0)
    await appPage.getByRole('button', { name: '← Back' }).click()
    await expect(appPage).toHaveURL(new RegExp(`/author/${author}$`))
  })

  test('after stepping to the next book, Back still returns to the list it came from', async ({ appPage, instance }) => {
    const author = instance.manifest!.authors['Terry Pratchett']
    await gotoApp(appPage, `/author/${author}`)
    await appPage.getByRole('link', { name: /^The Colour of Magic\b/ }).first().click()
    await expect(appPage.getByRole('heading', { name: 'The Colour of Magic', level: 2 })).toBeVisible()
    await appPage.getByRole('link', { name: 'Next book' }).click()
    await expect(appPage.getByRole('heading', { level: 2 })).not.toHaveText('The Colour of Magic')
    await appPage.getByRole('button', { name: '← Back' }).click()
    await expect(appPage).toHaveURL(new RegExp(`/author/${author}$`))
  })

  test('a book opened from the Books list says Back and returns to the list', async ({ appPage }) => {
    await gotoApp(appPage, '/books')
    await appPage.getByRole('link', { name: /^Emma\b/ }).first().click()
    await expect(appPage.getByRole('heading', { name: 'Emma', level: 2 })).toBeVisible()
    await appPage.getByRole('button', { name: '← Back' }).click()
    await expect(appPage).toHaveURL(/\/books$/)
  })
})

test.describe('author links', () => {
  test('an author without a photo is not announced with a stray letter, in the grid and the table', async ({ appPage, instance }) => {
    const names = Object.keys(instance.manifest!.authors)
    await gotoApp(appPage, '/')
    for (const view of ['Grid view', 'Table view']) {
      await appPage.getByRole('button', { name: view }).click()
      for (const name of names) {
        const first = name[0]
        await expect(appPage.getByRole('link', { name: new RegExp(`^${first} ${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}`) }), `${view}: ${name}`).toHaveCount(0)
      }
      await expect(appPage.getByRole('link', { name: /^Becky Chambers/ })).toBeVisible()
    }
  })

  test('an author card with a photo reads the name once', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await expect(appPage.getByRole('link', { name: /^Brandon Sanderson/ })).toBeVisible()
    await expect(appPage.getByRole('link', { name: /Brandon Sanderson.*Brandon Sanderson/ })).toHaveCount(0)
    await expect(appPage.getByRole('link', { name: /Jane Austen.*Jane Austen/ })).toHaveCount(0)
  })
})

test.describe('menu on a narrow screen', () => {
  test.use({ viewport: { width: 390, height: 844 } })

  test('Escape closes the menu and puts focus back on the menu button', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    const toggle = appPage.getByRole('button', { name: 'Toggle menu' })
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await toggle.click()
    await expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await expect(appPage.getByRole('link', { name: 'Calendar' })).toBeVisible()
    // Move focus into the menu so Escape is not pressed on the button itself.
    await appPage.getByRole('link', { name: 'Calendar' }).focus()
    await appPage.keyboard.press('Escape')
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await expect(appPage.getByRole('link', { name: 'Calendar' })).toBeHidden()
    await expect(toggle).toBeFocused()
  })

  test('Escape in the menu search first closes the results, and only then the menu', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    const toggle = appPage.getByRole('button', { name: 'Toggle menu' })
    await toggle.click()
    const search = appPage.getByRole('combobox', { name: 'Search library' })
    await search.fill('kafka')
    await expect(appPage.getByRole('option', { name: /Kafka on the Shore/ })).toBeVisible()
    await appPage.keyboard.press('Escape')
    await expect(appPage.getByRole('option', { name: /Kafka on the Shore/ })).toBeHidden()
    await expect(toggle).toHaveAttribute('aria-expanded', 'true')
    // The next Escapes clear the query and then close the menu.
    for (let i = 0; i < 3 && (await toggle.getAttribute('aria-expanded')) === 'true'; i++) {
      await appPage.keyboard.press('Escape')
    }
    await expect(toggle).toHaveAttribute('aria-expanded', 'false')
  })
})

test.describe('Enter in the header search', () => {
  test('opens the first library match when nothing is highlighted', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/')
    const search = appPage.getByRole('combobox', { name: 'Search library' })
    await search.fill('kafka')
    await expect(appPage.getByRole('option', { name: /Kafka on the Shore/ })).toBeVisible()
    await search.press('Enter')
    await expect(appPage).toHaveURL(new RegExp(`/book/${instance.manifest!.books['Kafka on the Shore']}$`))
  })

  test('opens an author match before its books', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/')
    const search = appPage.getByRole('combobox', { name: 'Search library' })
    await search.fill('sanderson')
    await expect(appPage.getByRole('option', { name: 'Brandon Sanderson', exact: true })).toBeVisible()
    await search.press('Enter')
    await expect(appPage).toHaveURL(new RegExp(`/author/${instance.manifest!.authors['Brandon Sanderson']}$`))
  })

  test('goes to Add to library only when nothing in the library matches', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    await mockMetadataSearch(appPage)
    await gotoApp(appPage, '/')
    const search = appPage.getByRole('combobox', { name: 'Search library' })
    await search.fill('zqxjv unlikely title')
    await expect(appPage.getByText('Nothing in your library matches')).toBeVisible()
    await search.press('Enter')
    await expect(appPage.getByRole('dialog', { name: 'Add to library' })).toBeVisible()
  })
})
