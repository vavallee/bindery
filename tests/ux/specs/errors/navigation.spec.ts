// Moving around the way people do: back and forward, reload, a new tab, and a
// browser that refuses to store anything.
import type { Page } from '@playwright/test'
import { test, expect, gotoApp, type Instance } from '../../lib/index.ts'

test.use({ scenario: 'populated' })

const known: Record<string, string> = {}
function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

const routes: Array<[string, (i: Instance) => string]> = [
  ['/', () => '/'],
  ['/dashboard', () => '/dashboard'],
  ['/books', () => '/books'],
  ['/books/duplicates', () => '/books/duplicates'],
  ['/wanted', () => '/wanted'],
  ['/queue', () => '/queue'],
  ['/import', () => '/import'],
  ['/history', () => '/history'],
  ['/series', () => '/series'],
  ['/calendar', () => '/calendar'],
  ['/discover', () => '/discover'],
  ['/search', () => '/search'],
  ['/settings', () => '/settings'],
  ['/settings?tab=clients', () => '/settings?tab=clients'],
  ['/users', () => '/users'],
  ['/requests', () => '/requests'],
  ['an author', i => `/author/${i.manifest!.authors['Brandon Sanderson']}`],
  ['a book', i => `/book/${i.manifest!.books['Oathbringer']}`],
]

for (const [name, path] of routes) {
  check(`reloading ${name} opens the same page, signed in, with no 404`, async ({ appPage, instance }) => {
    const p = path(instance)
    const response = await appPage.goto(p)
    expect(response?.status(), 'the server answers a deep link with the app').toBe(200)
    await expect(appPage.locator('main')).toBeVisible()
    const before = new URL(appPage.url())
    await appPage.reload()
    await expect(appPage.locator('main')).toBeVisible()
    const after = new URL(appPage.url())
    expect(after.pathname + after.search).toBe(before.pathname + before.search)
    // Wait for something the signed in page shows, then look for the not found page itself.
    // Not the text "404": the History rows legitimately say "tracker returned 404".
    await expect(appPage.getByRole('banner').getByRole('link', { name: 'Calendar', exact: true })).toBeVisible()
    await appPage.waitForLoadState('networkidle')
    await expect(appPage.getByRole('heading', { name: 'Page not found' })).toHaveCount(0)
    await expect(appPage).not.toHaveURL(/\/login/)
  })
}

async function clickLink(page: Page, name: string) {
  await page.getByRole('link', { name, exact: true }).first().click()
}

check('back and forward through five pages return to each page in order', async ({ appPage }) => {
  await gotoApp(appPage, '/')
  await clickLink(appPage, 'Books'); await expect(appPage).toHaveURL(/\/books$/)
  await clickLink(appPage, 'Series'); await expect(appPage).toHaveURL(/\/series$/)
  await appPage.getByRole('banner').getByRole('link', { name: /^Activity/ }).click(); await expect(appPage).toHaveURL(/\/wanted$/)
  await clickLink(appPage, 'Queue 2 failed downloads'); await expect(appPage).toHaveURL(/\/queue$/)

  const back = ['/series', '/books', '/'].map(p => p === '/' ? /\/$/ : new RegExp(`${p}$`))
  for (const url of [/\/wanted$/, ...back]) {
    await appPage.goBack()
    await expect(appPage).toHaveURL(url)
    await expect(appPage.getByRole('main')).not.toBeEmpty()
  }
  for (const url of [/\/books$/, /\/series$/, /\/wanted$/, /\/queue$/]) {
    await appPage.goForward()
    await expect(appPage).toHaveURL(url)
    await expect(appPage.getByRole('main')).not.toBeEmpty()
  }
  await expect(appPage.getByText(/The\.Extraordinarily/).first()).toBeVisible()
})

check('a search typed on the Books page is still there after going to a book and back', async ({ appPage, instance }) => {
  await gotoApp(appPage, '/books')
  const search = appPage.getByRole('main').getByPlaceholder('Search books or authors…')
  await search.fill('Mort')
  await expect(appPage).toHaveURL(/search=Mort|q=Mort/)
  await expect(appPage.getByText(/^\d+ books?$/)).toHaveText('1 book')
  await appPage.getByRole('link', { name: 'Mort', exact: true }).first().click()
  await expect(appPage).toHaveURL(new RegExp(`/book/${instance.manifest!.books['Mort']}$`))
  await appPage.goBack()
  await expect(search).toHaveValue('Mort')
  await expect(appPage.getByText(/^\d+ books?$/)).toHaveText('1 book')
})

check('the Books page returns to where it was scrolled after opening a book and going back', async ({ appPage }) => {
  await appPage.setViewportSize({ width: 390, height: 700 })
  await gotoApp(appPage, '/books')
  await appPage.evaluate(() => window.scrollTo(0, 1200))
  // A book whose card is on screen now, so the click does not scroll the page by itself.
  const handle = await appPage.evaluateHandle(() => Array.from(document.querySelectorAll<HTMLAnchorElement>('main a[href^="/book/"]'))
    .find(a => { const r = a.getBoundingClientRect(); return r.top > 80 && r.bottom < window.innerHeight }))
  const link = handle.asElement()!
  const before = await appPage.evaluate(() => window.scrollY)
  expect(before, 'the page is long enough to scroll').toBeGreaterThan(800)
  await link.click()
  await expect(appPage).toHaveURL(/\/book\//)
  await appPage.goBack()
  await expect(appPage).toHaveURL(/\/books/)
  await expect.poll(() => appPage.evaluate(() => window.scrollY), 'the list is back where it was').toBeGreaterThan(before - 150)
})

check('a book link opened in a new tab of a signed in session opens the book, not the sign in page', async ({ appPage, context, instance }) => {
  await gotoApp(appPage, '/books')
  const id = instance.manifest!.books['Mort']
  const tab = await context.newPage()
  await tab.goto(`/book/${id}`)
  await expect(tab.getByRole('main').getByRole('heading').first()).toHaveText('Mort')
  await expect(tab).not.toHaveURL(/\/login/)
  // The first tab is unaffected.
  await expect(appPage.getByText('30 books')).toBeVisible()
})

for (const store of ['localStorage', 'sessionStorage'] as const) {
  check(`the app works when ${store} throws on every use`, async ({ appPage, instance }) => {
    await appPage.addInitScript(name => {
      const refuse = () => { throw new DOMException('The operation is insecure.', 'SecurityError') }
      Object.defineProperty(window, name, { get: refuse, configurable: true })
    }, store)
    const problems: string[] = []
    appPage.on('pageerror', e => problems.push(e.message))
    for (const path of ['/', '/books', '/queue', '/settings', `/book/${instance.manifest!.books['Oathbringer']}`]) {
      await appPage.goto(path)
      await expect(appPage.locator('main')).toBeVisible()
      await expect(appPage.getByRole('main')).not.toContainText(/Something went wrong/)
      await expect(appPage.getByRole('main')).not.toBeEmpty()
    }
    expect(problems, 'no uncaught error').toEqual([])
  })

  check(`the app works when ${store} is full and every write throws`, async ({ appPage }) => {
    await appPage.addInitScript(name => {
      // Only the store under test is full; the other one keeps working.
      const target = window[name as 'localStorage' | 'sessionStorage']
      const original = Storage.prototype.setItem
      Storage.prototype.setItem = function (this: Storage, ...args: [string, string]) {
        if (this === target) throw new DOMException('quota', 'QuotaExceededError')
        return original.apply(this, args)
      }
    }, store)
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: /filters/i }).first().click()
    await expect(appPage.getByRole('main')).not.toContainText(/Something went wrong/)
    await expect(appPage.getByText('30 books')).toBeVisible()
  })
}
