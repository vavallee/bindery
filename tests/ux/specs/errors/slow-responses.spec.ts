// A slow server: the page says it is loading, does not show an empty library in
// the meantime, does not jump when the data lands, and an answer that arrives
// after the person moved on does not paint over the page they moved to.
import type { Page, Route } from '@playwright/test'
import { test, expect, type Instance } from '../../lib/index.ts'
import { watchLayoutShift } from '../../lib/errors.ts'

test.use({ scenario: 'populated' })

const SLOW_MS = 3000

/** Hold answers back for SLOW_MS, then pass them to the server. The delay is the mock, not a test wait. */
async function slow(page: Page, match: RegExp) {
  const late: Array<Promise<void>> = []
  await page.route(url => url.pathname.startsWith('/api/v1') && match.test(url.pathname.replace('/api/v1', '') + url.search), async (route: Route) => {
    if (route.request().method() !== 'GET') return route.fallback()
    let done!: () => void
    late.push(new Promise(r => { done = r }))
    await new Promise(r => setTimeout(r, SLOW_MS))
    await route.fallback().catch(() => { /* the page closed first */ })
    done()
  })
  return { settled: () => Promise.all(late).then(() => undefined) }
}

/** Two animation frames: whatever the page does with an answer has been painted. */
const painted = (page: Page) => page.evaluate(() => new Promise<void>(r => requestAnimationFrame(() => requestAnimationFrame(() => r()))))

interface Slow {
  name: string
  path: (i: Instance) => string
  data: RegExp
  /** What an empty library reads like. It must not flash while the data is on its way. */
  empty?: RegExp
  /** Appears once the data is in. */
  loaded: (page: Page) => ReturnType<Page['locator']>
}

const cases: Slow[] = [
  { name: 'authors', path: () => '/', data: /^\/author\?/, empty: /No authors yet/i, loaded: p => p.getByText('Jane Austen').first() },
  { name: 'books', path: () => '/books', data: /^\/book\?/, empty: /No books in your library yet/i, loaded: p => p.getByText('Oathbringer').first() },
  { name: 'wanted', path: () => '/wanted', data: /^\/wanted\/missing/, empty: /No wanted books/i, loaded: p => p.getByText('A Closed and Common Orbit').first() },
  { name: 'queue', path: () => '/queue', data: /^\/queue(\?|$)/, empty: /Queue is empty/i, loaded: p => p.getByText(/The\.Extraordinarily/).first() },
  { name: 'history', path: () => '/history', data: /^\/history\?/, empty: /No history events/i, loaded: p => p.locator('main tbody tr').first() },
  { name: 'series', path: () => '/series', data: /^\/series$/, empty: /No series found/i, loaded: p => p.getByText('Discworld').first() },
  { name: 'dashboard', path: () => '/dashboard', data: /^\/stats\/collection$/, empty: /Your library is empty/i, loaded: p => p.getByText('Brandon Sanderson').first() },
  { name: 'author', path: i => `/author/${i.manifest!.authors['Brandon Sanderson']}`, data: /^\/author\/\d+$/, loaded: p => p.getByRole('heading', { name: 'Brandon Sanderson' }) },
  { name: 'book', path: i => `/book/${i.manifest!.books['Oathbringer']}`, data: /^\/book\/\d+$/, loaded: p => p.getByRole('heading', { name: 'Oathbringer' }) },
]

const known: Record<string, string> = {
  'dashboard: the page does not jump by more than a tenth of a screen when slow data arrives':
    'the dashboard content moves by a cumulative layout shift of about 0.15 when its data lands, #4814',
}
function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

for (const c of cases) {
  check(`${c.name}: while the data is 3 seconds away the page says it is loading and does not claim the library is empty`, async ({ appPage, instance }) => {
    const wait = await slow(appPage, c.data)
    await appPage.goto(c.path(instance))
    await expect(appPage.locator('main')).toBeVisible()

    // Skeleton rows have no text; a loading line, a busy region or a status all count.
    const loading = appPage.getByText(/loading|searching|fetching/i)
      .or(appPage.locator('main [aria-busy="true"], main [role="status"], main [role="progressbar"]'))
    await expect.soft(loading.first(), 'the page says it is loading').toBeVisible()
    if (c.empty) await expect.soft(appPage.getByRole('main'), 'an empty library must not flash before the data lands').not.toContainText(c.empty)

    await expect(c.loaded(appPage)).toBeVisible()
    await wait.settled()
  })

  check(`${c.name}: the page does not jump by more than a tenth of a screen when slow data arrives`, async ({ appPage, instance }) => {
    const shift = await watchLayoutShift(appPage)
    const wait = await slow(appPage, c.data)
    await appPage.goto(c.path(instance))
    await expect(c.loaded(appPage)).toBeVisible()
    await wait.settled()
    await appPage.evaluate(() => document.fonts.ready)
    await painted(appPage)
    expect(await shift(), 'cumulative layout shift').toBeLessThan(0.1)
  })
}

check('books: an answer for the books list that lands after moving to Authors does not paint over Authors', async ({ appPage }) => {
  const wait = await slow(appPage, /^\/book\?/)
  await appPage.goto('/books')
  await expect(appPage.locator('main')).toBeVisible()
  await appPage.getByRole('link', { name: 'Authors', exact: true }).first().click()
  await expect(appPage).toHaveURL(/\/$/)
  await expect(appPage.getByText('11 authors')).toBeVisible()

  await wait.settled()
  await painted(appPage)
  await expect(appPage.getByText('11 authors')).toBeVisible()
  await expect(appPage.getByText('30 books')).toHaveCount(0)
})

check('authors: an answer for the authors list that lands after moving to Books does not paint over Books', async ({ appPage }) => {
  const wait = await slow(appPage, /^\/author\?/)
  await appPage.goto('/')
  await expect(appPage.locator('main')).toBeVisible()
  await appPage.getByRole('link', { name: 'Books', exact: true }).first().click()
  await expect(appPage).toHaveURL(/\/books$/)
  await expect(appPage.getByText('30 books')).toBeVisible()

  await wait.settled()
  await painted(appPage)
  await expect(appPage.getByText('30 books')).toBeVisible()
  await expect(appPage.getByText('11 authors')).toHaveCount(0)
})

check('author: a slow author that answers after opening a different author does not replace that author', async ({ appPage, instance }) => {
  const first = instance.manifest!.authors['Brandon Sanderson']
  const second = instance.manifest!.authors['Jane Austen']
  // Only the first author is slow: the second answers at once and must stay on screen.
  const wait = await slow(appPage, new RegExp(`^/author/${first}$`))
  await appPage.goto('/')
  await appPage.getByRole('link', { name: /Brandon Sanderson/ }).first().click()
  await expect(appPage).toHaveURL(new RegExp(`/author/${first}$`))
  await appPage.goBack()
  await appPage.getByRole('link', { name: /Jane Austen/ }).first().click()
  await expect(appPage).toHaveURL(new RegExp(`/author/${second}$`))
  await expect(appPage.getByRole('heading', { name: 'Jane Austen' })).toBeVisible()

  await wait.settled()
  await painted(appPage)
  await expect(appPage.getByRole('heading', { name: 'Jane Austen' })).toBeVisible()
  await expect(appPage.getByRole('heading', { name: 'Brandon Sanderson' })).toHaveCount(0)
})

check('book: a slow book that answers after opening a different book does not replace that book', async ({ appPage, instance }) => {
  const first = instance.manifest!.books['Oathbringer']
  const second = instance.manifest!.books['Mort']
  const wait = await slow(appPage, new RegExp(`^/book/${first}$`))
  await appPage.goto('/books')
  await appPage.getByRole('link', { name: /Oathbringer/ }).first().click()
  await expect(appPage).toHaveURL(new RegExp(`/book/${first}$`))
  await appPage.goBack()
  await appPage.getByRole('link', { name: /^Mort/ }).first().click()
  await expect(appPage).toHaveURL(new RegExp(`/book/${second}$`))
  await expect(appPage.getByRole('heading', { name: 'Mort' })).toBeVisible()

  await wait.settled()
  await painted(appPage)
  await expect(appPage.getByRole('heading', { name: 'Mort' })).toBeVisible()
  await expect(appPage.getByRole('heading', { name: 'Oathbringer' })).toHaveCount(0)
})
