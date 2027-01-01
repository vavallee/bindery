// Addresses that point at nothing or at nonsense: ids that do not exist, are
// zero, negative, huge, fractional or not numbers, a book whose author is gone,
// routes that do not exist, and page numbers past the end. A person following a
// stale or mistyped link must land on a page that says so and offers a way out.
import { test, expect, gotoApp } from '../../lib/index.ts'
import { apiCall, allowLoggedFailure } from '../../lib/errors.ts'

const known: Record<string, string> = {}
function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

test.describe('author and book ids', () => {
  test.use({ scenario: 'populated' })

  const ids: Array<[label: string, id: string]> = [
    ['an id that does not exist', '999999'],
    ['zero', '0'],
    ['a negative number', '-5'],
    ['a number too big for a 64 bit integer', '99999999999999999999'],
    ['a fraction', '1.5'],
    ['letters', 'abc'],
    ['an id with a trailing slash and junk', '1abc'],
    ['an encoded script tag', encodeURIComponent('<script>alert(1)</script>')],
  ]

  for (const kind of ['author', 'book'] as const) {
    for (const [label, id] of ids) {
      check(`${kind}: ${label} shows ${kind} not found with a way back and keeps the navigation`, async ({ appPage, guard }) => {
        // A missing record is a 404 or 400 from the API. That is the right answer, not a defect.
        guard.allowResponse({ reason: 'the address names a record that does not exist', status: [400, 404], url: new RegExp(`/api/v1/${kind}/`) })
        allowLoggedFailure(guard, 'the failed lookup is logged', ['not found', 'invalid id', 'bad request'])
        const dialogs: string[] = []
        appPage.on('dialog', d => { dialogs.push(d.message()); void d.dismiss() })

        await appPage.goto(`/${kind}/${id}`)
        await expect(appPage.getByRole('main')).toContainText(new RegExp(`${kind} not found`, 'i'))
        await expect(appPage.getByRole('link', { name: kind === 'author' ? 'Back to Authors' : 'Back to Books' })).toBeVisible()
        await expect(appPage.getByRole('main')).not.toContainText(/undefined|NaN|\[object Object\]|TypeError/)
        await expect(appPage.getByRole('banner').getByRole('link', { name: 'Calendar', exact: true })).toBeVisible()

        await appPage.getByRole('link', { name: kind === 'author' ? 'Back to Authors' : 'Back to Books' }).click()
        await expect(appPage).toHaveURL(kind === 'author' ? /\/$/ : /\/books$/)
        expect(dialogs).toEqual([])
      })
    }
  }

  check('book: a book whose author was deleted either opens or says it is gone, never a blank page', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the book may be gone with its author', status: [404], url: /\/api\/v1\/(book|author)\/\d+/ })
    allowLoggedFailure(guard, 'the failed lookup is logged', ['not found'])
    const emma = instance.manifest!.books['Emma']
    const author = instance.manifest!.authors['Jane Austen']
    await appPage.goto('/')
    await apiCall(appPage, instance, 'DELETE', `/author/${author}`)

    await appPage.goto(`/book/${emma}`)
    const main = appPage.getByRole('main')
    await expect(main).toContainText(/Emma|Book not found/i)
    await expect(main).not.toContainText(/undefined|NaN|\[object Object\]|TypeError/)
    await expect(appPage.getByRole('banner').getByRole('link', { name: 'Calendar', exact: true })).toBeVisible()
  })

  check('author: opening an author that was deleted in another tab says it is gone and offers Back to Authors', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the author was deleted behind the page', status: [404], url: /\/api\/v1\/author\/\d+/ })
    allowLoggedFailure(guard, 'the failed lookup is logged', ['not found'])
    const austen = instance.manifest!.authors['Jane Austen']
    await gotoApp(appPage, '/')
    await apiCall(appPage, instance, 'DELETE', `/author/${austen}`)
    await appPage.goto(`/author/${austen}`)
    await expect(appPage.getByRole('main')).toContainText(/author not found/i)
    await expect(appPage.getByRole('link', { name: 'Back to Authors' })).toBeVisible()
  })
})

test.describe('routes that do not exist', () => {
  test.use({ scenario: 'populated' })

  const paths = [
    '/nothing-here',
    '/author',
    '/book',
    '/series/1',
    '/requests/abc',
    '/users/5',
    '/queue/1/details',
    '/settings/not-a-tab/extra',
    '/..%2f..%2fetc%2fpasswd',
    '/<script>alert(1)</script>',
  ]
  for (const path of paths) {
    check(`an admin opening ${path} sees Page not found, a link to Authors, and the navigation`, async ({ appPage }) => {
      const dialogs: string[] = []
      appPage.on('dialog', d => { dialogs.push(d.message()); void d.dismiss() })
      await appPage.goto(path)
      await expect(appPage.getByRole('main')).toContainText('Page not found')
      await expect(appPage.getByRole('link', { name: 'Go to Authors' })).toBeVisible()
      await expect(appPage.getByRole('banner').getByRole('link', { name: 'Calendar', exact: true })).toBeVisible()
      await appPage.getByRole('link', { name: 'Go to Authors' }).click()
      await expect(appPage).toHaveURL(/\/$/)
      await expect(appPage.getByText('11 authors')).toBeVisible()
      expect(dialogs).toEqual([])
    })
  }

  check('the not found page prints the path as text and runs nothing that is in it', async ({ appPage }) => {
    const dialogs: string[] = []
    appPage.on('dialog', d => { dialogs.push(d.message()); void d.dismiss() })
    await appPage.goto('/%3Cimg%20src=x%20onerror=alert(1)%3E')
    await expect(appPage.getByRole('main')).toContainText('Page not found')
    await expect(appPage.getByRole('main')).toContainText('There is nothing at')
    await expect(appPage.locator('main img[src="x"]')).toHaveCount(0)
    expect(dialogs).toEqual([])
  })

  check('an unknown settings tab opens General instead of an empty page', async ({ appPage }) => {
    await appPage.goto('/settings?tab=does-not-exist')
    await expect(appPage.getByRole('main')).toContainText('Settings')
    await expect(appPage.getByRole('heading', { name: 'Appearance' })).toBeVisible()
  })
})

test.describe('as a requester', () => {
  test.use({ scenario: 'populated', user: 'requester' })

  for (const path of ['/users', '/requests', '/settings', '/queue', '/author/1', '/nothing-here']) {
    check(`a requester opening ${path} lands on their own library`, async ({ appPage, guard }) => {
      guard.allowResponse({ reason: 'a requester may not read admin data', status: [401, 403, 404] })
      allowLoggedFailure(guard, 'the refused lookup is logged', ['forbidden', 'unauthorized', 'not found'])
      await appPage.goto(path)
      await expect(appPage.getByRole('main')).not.toBeEmpty()
      await expect(appPage.getByRole('link', { name: /my requests/i }).first()).toBeVisible()
      await expect(appPage.getByRole('main')).not.toContainText(/Users|Download clients|Indexers|Failed downloads/)
    })
  }
})

test.describe('page numbers', () => {
  test.use({ scenario: 'populated' })

  for (const [path, label, item] of [
    ['/books?page=999', 'past the last page', 'a[href*="/book/"]'],
    ['/books?page=0', 'zero', 'a[href*="/book/"]'],
    ['/books?page=-3', 'negative', 'a[href*="/book/"]'],
    ['/books?page=abc', 'letters', 'a[href*="/book/"]'],
    ['/?page=999', 'past the last page of authors', 'a[href*="/author/"]'],
    ['/history?page=999', 'past the last page of history', 'tbody tr, [role="row"]'],
    ['/wanted?page=999', 'past the last page of wanted', 'a[href*="/book/"], tbody tr'],
  ] as const) {
    check(`${path.split('?')[0]} with page ${label} shows items or a way back, not an empty page`, async ({ appPage, guard }) => {
      guard.allowResponse({ reason: 'a page number the API may refuse', status: [400, 404, 422], url: /\/api\/v1\/(book|author|history|wanted)/ })
      allowLoggedFailure(guard, 'the refused page is logged', ['bad request', 'invalid', 'not found'])
      await appPage.goto(path)
      const main = appPage.getByRole('main')
      await expect(main).not.toBeEmpty()
      // Either the page snaps to a real page and lists items, or it says the page is past the end.
      await expect(main.locator(item).first(), 'the page lists real items').toBeVisible()
      await expect(main).not.toContainText(/No (authors|books|wanted books)\b.*(yet|library)|undefined|NaN/i)
    })
  }
})
