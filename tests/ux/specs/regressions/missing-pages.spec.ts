// v1.58.1 regressions #4762 and #4763: a page for a record that is not there
// explains itself, a failed load does not claim the record is gone, and the
// sign in page has no empty gap above its button.
import { test, expect, gotoApp } from '../../lib/index.ts'

test.describe('author and book pages', () => {
  test.use({ scenario: 'populated' })

  for (const [kind, path, title, back, link, backUrl] of [
    ['author', '/author/987654', 'Author not found', 'Back to Authors', 'Authors', /\/$/],
    ['book', '/book/987654', 'Book not found', 'Back to Books', 'Books', /\/books$/],
  ] as const) {
    test(`a missing ${kind} shows a heading, an explanation and a way back`, async ({ appPage, guard }) => {
      guard.allowResponse({ reason: `the ${kind} does not exist`, status: 404 })
      await gotoApp(appPage, path)
      await expect(appPage.getByText(title, { exact: true })).toBeVisible()
      await expect(appPage.getByText('It may have been deleted, or the link may be wrong.')).toBeVisible()
      await appPage.getByRole('link', { name: back }).click()
      await expect(appPage).toHaveURL(backUrl)
      await expect(appPage.getByRole('heading', { name: link, level: 2 })).toBeVisible()
    })
  }

  for (const path of ['/author/abc', '/book/abc', '/book/1x', '/author/-5']) {
    test(`a malformed address ${path} gets the same explanation`, async ({ appPage, guard }) => {
      guard.allowResponse({ reason: 'the id is not a record', status: [400, 404] })
      await gotoApp(appPage, path)
      await expect(appPage.getByText('It may have been deleted, or the link may be wrong.')).toBeVisible()
      await expect(appPage.getByRole('link', { name: /^Back to (Authors|Books)$/ })).toBeVisible()
    })
  }

  test('a server error while loading an author says it could not be loaded, shows the reason and offers Retry', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the test makes the author endpoint fail', status: 500 })
    const id = instance.manifest!.authors['Jane Austen']
    let fail = true
    await appPage.route(new RegExp(`/api/v1/author/${id}$`), route =>
      fail ? route.fulfill({ status: 500, json: { error: 'the database is on fire' } }) : route.continue())
    await gotoApp(appPage, `/author/${id}`)
    await expect(appPage.getByText('Could not load this author', { exact: true })).toBeVisible()
    await expect(appPage.getByText('the database is on fire')).toBeVisible()
    await expect(appPage.getByText('Author not found')).toHaveCount(0)
    fail = false
    await appPage.getByRole('button', { name: 'Retry' }).click()
    await expect(appPage.getByRole('heading', { name: 'Jane Austen', level: 2 })).toBeVisible()
  })

  test('a server error while loading a book says it could not be loaded and Retry recovers', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the test makes the book endpoint fail', status: 500 })
    const id = instance.manifest!.books['Emma']
    let fail = true
    await appPage.route(new RegExp(`/api/v1/book/${id}$`), route =>
      fail ? route.fulfill({ status: 500, json: { error: 'disk read failed' } }) : route.continue())
    await gotoApp(appPage, `/book/${id}`)
    await expect(appPage.getByText('Could not load this book', { exact: true })).toBeVisible()
    await expect(appPage.getByText('disk read failed')).toBeVisible()
    await expect(appPage.getByText('Book not found')).toHaveCount(0)
    fail = false
    await appPage.getByRole('button', { name: 'Retry' }).click()
    await expect(appPage.getByRole('heading', { name: 'Emma', level: 2 })).toBeVisible()
  })

  test('while the server is slow to answer the page says loading, not that the author is missing', async ({ appPage, instance }) => {
    const id = instance.manifest!.authors['Jane Austen']
    let release: () => void = () => {}
    const gate = new Promise<void>(resolve => { release = resolve })
    await appPage.route(new RegExp(`/api/v1/author/${id}$`), async route => { await gate; await route.continue() })
    await appPage.goto(`/author/${id}`)
    await expect(appPage.getByText('Loading…')).toBeVisible()
    await expect(appPage.getByText('Author not found')).toHaveCount(0)
    await expect(appPage.getByText('Could not load this author')).toHaveCount(0)
    release()
    await expect(appPage.getByRole('heading', { name: 'Jane Austen', level: 2 })).toBeVisible()
  })
})

test.describe('sign in page', () => {
  test.use({ scenario: 'populated', user: 'anonymous' })

  test('the Sign in button sits close under the password field, with no empty gap', async ({ appPage }) => {
    await appPage.goto('/login')
    const user = appPage.getByLabel('Username')
    const pass = appPage.getByLabel('Password')
    const submit = appPage.getByRole('button', { name: 'Sign in', exact: true })
    await expect(submit).toBeVisible()
    const [u, p, s] = await Promise.all([user.boundingBox(), pass.boundingBox(), submit.boundingBox()])
    const fieldGap = p!.y - (u!.y + u!.height)
    // The remember me row sits between the password and the button, so allow
    // for it: the old gap was around 60px of nothing.
    const remember = appPage.getByText('Remember me on this device for 30 days')
    const r = (await remember.isVisible()) ? await remember.boundingBox() : null
    const above = r ? r.y + r.height : p!.y + p!.height
    const gap = s!.y - above
    expect(gap, `gap above the button ${gap}px, between fields ${fieldGap}px`).toBeLessThanOrEqual(Math.max(fieldGap, 16) + 16)
  })

  test('a wrong password shows its error without losing the button', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'a wrong password is refused', status: 401 })
    await appPage.goto('/login')
    await appPage.getByLabel('Username').fill(instance.admin.username)
    await appPage.getByLabel('Password').fill('not the password')
    await appPage.getByRole('button', { name: 'Sign in', exact: true }).click()
    await expect(appPage.getByRole('alert')).toBeVisible()
    await expect(appPage.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible()
  })
})
