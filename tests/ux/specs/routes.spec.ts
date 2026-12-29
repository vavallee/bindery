// Visits every route of the signed in app in the populated library and runs the
// shared checks on it: the page renders, it does not scroll sideways, it passes
// the accessibility scan, controls are big enough to touch on a phone, and a
// keyboard can walk it on a desktop.
//
// Two setups: a 390 pixel phone in the light theme, and a 1440 pixel desktop in
// the dark theme. Add a route to the lists below and every check covers it.
import type { Page } from '@playwright/test'
import {
  test, expect, gotoApp, assertNoHorizontalScroll, assertA11y, assertTouchTargets, tabThroughPage, viewport,
  type Instance, type UserKind,
} from '../lib/index.ts'

test.use({ scenario: 'populated' })

// A path, or a function for the routes that carry an id from the seed.
type Path = string | ((i: Instance) => string)

// The routes Shell serves to an administrator (web/src/App.tsx).
const adminRoutes: Array<[name: string, path: Path]> = [
  ['library', '/'],
  ['dashboard', '/dashboard'],
  ['books', '/books'],
  ['duplicates', '/books/duplicates'],
  ['wanted', '/wanted'],
  ['queue', '/queue'],
  ['import', '/import'],
  ['history', '/history'],
  ['series', '/series'],
  ['calendar', '/calendar'],
  ['discover', '/discover'],
  ['search', '/search'],
  ['settings', '/settings'],
  ['users', '/users'],
  ['requests', '/requests'],
  ['author with a biography and photo', i => `/author/${i.manifest!.authors['Brandon Sanderson']}`],
  ['author without a biography or photo', i => `/author/${i.manifest!.authors['Becky Chambers']}`],
  ['author with a non ASCII name', i => `/author/${i.manifest!.authors['Фёдор Достоевский']}`],
  ['author with a very long name', i => `/author/${i.manifest!.authors['Johannes Chrysostomus Wolfgangus Theophilus Mozart-Featherstonehaugh']}`],
  ['book on disk as ebook and audiobook', i => `/book/${i.manifest!.books['Oathbringer']}`],
  ['book wanted and downloading', i => `/book/${i.manifest!.books['Wind and Truth']}`],
  ['book with a very long title', i => `/book/${i.manifest!.books[Object.keys(i.manifest!.books).find(t => t.startsWith('The Extraordinarily'))!]}`],
  ['book with a colon in the title', i => `/book/${i.manifest!.books['Mistborn: The Final Empire']}`],
  ['unknown address', '/this-page-does-not-exist'],
]

// What a requester sees instead (the Shell's requester branch).
const requesterRoutes: Array<[name: string, path: Path]> = [
  ['requester library', '/'],
  ['request a book', '/request'],
  ['my requests', '/my-requests'],
]

// Real defects this suite found on main. The case is skipped, not weakened, and
// the key is `<route name>: <check>` as the test is titled. Remove an entry when
// its issue is fixed. Each reason ends with the issue that tracks it.
const known: Record<string, string> = {
  'wanted: passes the accessibility scan':
    'Author links (14px tall) and the "Upload EPUB" buttons (16px tall) sit 4px apart, failing WCAG 2.5.8 target size, #4782',
  'wanted: controls are big enough to touch':
    'Author links (14px tall) and the "Upload EPUB" buttons (16px tall) sit 4px apart, failing WCAG 2.5.8 target size, #4782',
}
type Body = (fixtures: { appPage: Page; instance: Instance }) => Promise<void>

// Declare one case. A known defect is declared test.fixme, with its reason as an
// annotation the report shows.
function check(title: string) {
  return (body: Body) => {
    const reason = known[title]
    if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
    else test(title, body)
  }
}

const setups = [
  { name: 'phone, light', viewport: viewport('phone'), theme: 'light' as const },
  { name: 'desktop, dark', viewport: viewport('desktop'), theme: 'dark' as const },
]

function cover(user: UserKind, routes: Array<[string, Path]>) {
  for (const setup of setups) {
    const phone = setup.viewport.width < 600
    test.describe(`${user}, ${setup.name}`, () => {
      // A phone is a touch screen: the app sizes controls for a coarse pointer.
      test.use({ user, viewport: setup.viewport, theme: setup.theme, hasTouch: phone, isMobile: phone })

      for (const [name, path] of routes) {
        const open = async (appPage: Page, instance: Instance) =>
          gotoApp(appPage, typeof path === 'function' ? path(instance) : path)

        check(`${name}: renders and fits the screen`)(async ({ appPage, instance }) => {
          await open(appPage, instance)
          await expect(appPage.locator('main')).not.toBeEmpty()
          await expect(appPage.getByRole('heading').first()).toBeVisible()
          await assertNoHorizontalScroll(appPage)
        })

        check(`${name}: passes the accessibility scan`)(async ({ appPage, instance }) => {
          await open(appPage, instance)
          await assertA11y(appPage)
        })

        if (phone) {
          check(`${name}: controls are big enough to touch`)(async ({ appPage, instance }) => {
            await open(appPage, instance)
            await assertTouchTargets(appPage)
          })
        } else {
          check(`${name}: the keyboard can walk the page`)(async ({ appPage, instance }) => {
            await open(appPage, instance)
            await tabThroughPage(appPage)
          })
        }
      }
    })
  }
}

cover('admin', adminRoutes)
cover('requester', requesterRoutes)
