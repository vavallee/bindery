// What every page that loads data does when the server fails it: answers 500,
// 403, drops the connection, never answers, or says the session ended (401).
// A page that goes blank, shows an empty library for a failed load, or has no
// way to try again is a defect a user reports as "my books are gone".
import type { Page } from '@playwright/test'
import { test, expect, type Instance } from '../../lib/index.ts'
import { fail, mainText, STACK_TRACE } from '../../lib/errors.ts'

test.use({ scenario: 'populated' })

// Words a person reads as "this did not load".
// "failed" alone is not enough: the Activity tabs say "2 failed downloads" on a healthy page.
const EXPLAINS = /could not|couldn.t|can.t load|cannot load|failed to load|\bload failed|unable to|went wrong|not reachable/i

// The message the server sends with an injected 500. It is not in EXPLAINS, so a page that prints
// only the raw server message does not pass as one that names the failure.
const RAW = 'upstream exploded'

// What is left on a page that loaded after a retry must not say any of this.
const LOAD_FAILED = /\b(could not|couldn.t|can.t) load|failed to load|\bload failed/i

interface PageCase {
  name: string
  path: (i: Instance) => string
  /** The data request, as an API path with its query string. */
  data: RegExp
  /** What an empty library would say: it must not be shown for a failed load. */
  empty?: RegExp
  /** Something only a loaded page shows. */
  loaded?: (page: Page) => ReturnType<Page['locator']>
}

const pages: PageCase[] = [
  { name: 'authors', path: () => '/', data: /^\/author\?/, empty: /No authors yet/i, loaded: p => p.getByText('Jane Austen').first() },
  { name: 'books', path: () => '/books', data: /^\/book\?/, empty: /No books in your library yet/i, loaded: p => p.getByText('Oathbringer').first() },
  { name: 'wanted', path: () => '/wanted', data: /^\/wanted\/missing/, empty: /No wanted books/i, loaded: p => p.getByText('A Closed and Common Orbit').first() },
  { name: 'queue', path: () => '/queue', data: /^\/queue(\?|$)/, empty: /Queue is empty/i, loaded: p => p.getByText(/The\.Extraordinarily/).first() },
  { name: 'history', path: () => '/history', data: /^\/history\?/, empty: /No history events/i, loaded: p => p.locator('main tbody tr').first() },
  { name: 'series', path: () => '/series', data: /^\/series$/, empty: /No series found/i, loaded: p => p.getByText('Discworld').first() },
  { name: 'calendar', path: () => '/calendar', data: /^\/book\?.*releaseFrom/ },
  { name: 'dashboard', path: () => '/dashboard', data: /^\/stats\/collection$/, empty: /Your library is empty/i, loaded: p => p.getByText('Brandon Sanderson').first() },
  { name: 'discover', path: () => '/discover', data: /^\/recommendations/ },
  { name: 'duplicates', path: () => '/books/duplicates', data: /^\/library\/duplicate-candidates/, empty: /No duplicate titles found/i },
  { name: 'import', path: () => '/import', data: /^\/library\/unmatched\?/, empty: /Every book in your library is matched|Nothing needs a decision/i },
  { name: 'users', path: () => '/users', data: /^\/auth\/users$/, loaded: p => p.getByText('requester').first() },
  { name: 'requests', path: () => '/requests', data: /^\/requests\/queue/, empty: /No requests are waiting/i, loaded: p => p.getByText('The Requested Book') },
  { name: 'author', path: i => `/author/${i.manifest!.authors['Brandon Sanderson']}`, data: /^\/author\/\d+$/, loaded: p => p.getByRole('heading', { name: 'Brandon Sanderson' }) },
  { name: 'book', path: i => `/book/${i.manifest!.books['Oathbringer']}`, data: /^\/book\/\d+$/, loaded: p => p.getByRole('heading', { name: 'Oathbringer' }) },
]

// Real defects found by this suite. The key is the test title. Each reason ends
// with the issue that tracks it. A defect is declared test.fixme, never skipped.
const known: Record<string, string> = {}

// A failed load that reads as an empty library, with no error and no Retry.
const silent: Record<string, string> = {
  authors: 'the list shows "0 authors" and "No authors yet"',
  books: 'the list shows an empty Books page',
  wanted: 'the list shows "No wanted books. Add an author to start tracking."',
  queue: 'the page shows "Queue is empty"',
  calendar: 'the page shows "No monitored books releasing this month"',
  discover: 'the page shows "Book recommendations are turned off"',
}
for (const [name, shows] of Object.entries(silent)) {
  const why = `a failed load is swallowed (console.error only): ${shows}, with no error text and no Retry, #4807`
  for (const title of [
    `${name}: a 500 on the data says the page did not load and keeps the navigation`,
    `${name}: a dropped connection says the page did not load`,
    `${name}: Retry after a 500 loads the page once the server answers again`,
    `${name}: a 403 on the data says the page did not load`,
  ]) known[title] = why
}
// Pages that print the bare server message or the browser's own "Failed to fetch", and give no Retry.
for (const name of ['users', 'requests']) {
  known[`${name}: Retry after a 500 loads the page once the server answers again`] = 'the failed load shows only the raw server message, with no heading and no Retry button, #4809'
}
for (const name of ['users', 'requests', 'duplicates']) {
  known[`${name}: a 500 on the data says the page did not load and keeps the navigation`] = 'the failed load shows only the raw server message, with no heading and no Retry button, #4809'
  known[`${name}: a dropped connection says the page did not load`] = 'a dropped connection prints the browser text "Failed to fetch" and nothing else, #4809'
}
known['authors: a request that never answers eventually tells the person something is wrong'] =
  'a request that never answers leaves the page waiting for ever: the app sets no timeout and shows no message, #4810'

function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

// goto without gotoApp: a hung request keeps the network from going quiet.
async function open(page: Page, path: string) {
  await page.goto(path)
  await expect(page.locator('main')).toBeVisible()
}

async function expectShellStillWorks(page: Page) {
  // Calendar and Dashboard load different data than the page under test.
  const here = new URL(page.url()).pathname
  const target = here === '/calendar' ? 'Dashboard' : 'Calendar'
  const link = page.getByRole('banner').getByRole('link', { name: target, exact: true })
  await expect.soft(link, 'the navigation survives the failure').toBeVisible()
  await link.click()
  await expect.soft(page, 'the navigation still moves between pages').toHaveURL(target === 'Calendar' ? /\/calendar$/ : /\/dashboard$/)
}

for (const c of pages) {
  check(`${c.name}: a 500 on the data says the page did not load and keeps the navigation`, async ({ appPage, guard, instance }) => {
    await fail(appPage, guard, c.data, '500', { message: RAW })
    await open(appPage, c.path(instance))

    const main = appPage.getByRole('main')
    await expect.soft(main, 'the page names the failure').toContainText(EXPLAINS)
    if (c.empty) await expect.soft(main, 'a failed load must not read as an empty library').not.toContainText(c.empty)
    expect.soft(await mainText(appPage), 'no stack trace or raw value in the message').not.toMatch(STACK_TRACE)
    await expectShellStillWorks(appPage)
  })

  if (c.loaded) {
    check(`${c.name}: Retry after a 500 loads the page once the server answers again`, async ({ appPage, guard, instance }) => {
      const fault = await fail(appPage, guard, c.data, '500', { message: RAW })
      await open(appPage, c.path(instance))
      const retry = appPage.getByRole('main').getByRole('button', { name: /^retry/i })
      await expect(retry, 'a failed load offers Retry').toBeVisible()

      await fault.clear()
      await retry.click()
      await expect(c.loaded!(appPage)).toBeVisible()
      await expect(appPage.getByRole('main')).not.toContainText(LOAD_FAILED)
    })
  }

  check(`${c.name}: a dropped connection says the page did not load`, async ({ appPage, guard, instance }) => {
    await fail(appPage, guard, c.data, 'network')
    await open(appPage, c.path(instance))
    const main = appPage.getByRole('main')
    await expect.soft(main).toContainText(EXPLAINS)
    if (c.empty) await expect.soft(main, 'a failed load must not read as an empty library').not.toContainText(c.empty)
    expect.soft(await mainText(appPage)).not.toMatch(STACK_TRACE)
    await expectShellStillWorks(appPage)
  })

  check(`${c.name}: a request that never answers leaves the page and the navigation usable`, async ({ appPage, guard, instance }) => {
    await fail(appPage, guard, c.data, 'hang')
    await open(appPage, c.path(instance))
    await expect.soft(appPage.getByRole('main'), 'the page is not blank while it waits').not.toBeEmpty()
    await expectShellStillWorks(appPage)
  })
}

for (const name of ['authors', 'queue', 'history', 'book']) {
  const c = pages.find(p => p.name === name)!
  check(`${c.name}: a 403 on the data says the page did not load`, async ({ appPage, guard, instance }) => {
    await fail(appPage, guard, c.data, '403')
    await open(appPage, c.path(instance))
    await expect.soft(appPage.getByRole('main')).toContainText(EXPLAINS)
    if (c.empty) await expect.soft(appPage.getByRole('main')).not.toContainText(c.empty)
    expect.soft(await mainText(appPage)).not.toMatch(STACK_TRACE)
    await expectShellStillWorks(appPage)
  })
}

check('authors: a request that never answers eventually tells the person something is wrong', async ({ appPage, guard }) => {
  await fail(appPage, guard, /^\/author\?/, 'hang')
  await open(appPage, '/')
  // The browser never gives up on its own; the page has to.
  await expect(appPage.getByRole('main')).toContainText(/taking (too )?long|not responding|timed out|still waiting|could not|couldn.t/i, { timeout: 40_000 })
})
