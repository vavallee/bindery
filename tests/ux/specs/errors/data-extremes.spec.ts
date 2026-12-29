// Records a library can really hold, and a person may not expect: 300 character
// titles, emoji, right to left text, combining marks, HTML in a title, a
// prolific author, a long series, missing fields, a very long release name.
// Each is created through the app's own API inside the test. The page has to
// show them as plain text, nothing may run, and a phone must not scroll sideways.
import type { Page } from '@playwright/test'
import { test, expect, gotoApp, assertNoHorizontalScroll, viewport } from '../../lib/index.ts'
import { apiCall, watchDialogs } from '../../lib/errors.ts'
import type { Instance } from '../../lib/index.ts'

const known: Record<string, string> = {
  'an author named with 300 characters with no spaces reads as that exact name, fits a phone, and nothing runs':
    'a 300 character author name with no spaces runs off the right edge of the book page on a phone (document 2571px in 360px), #TBD',
}
function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

interface Made { id: number; authorId: number }

async function addBook(
  page: Page, instance: Instance,
  b: { title: string; authorName?: string; authorId?: number; seriesTitle?: string; seriesPosition?: string },
): Promise<Made> {
  const book = await apiCall<{ id: number; authorId: number }>(page, instance, 'POST', '/author/book/manual', {
    title: b.title, authorName: b.authorName, authorId: b.authorId, seriesTitle: b.seriesTitle, seriesPosition: b.seriesPosition, mediaType: 'ebook',
  })
  return { id: book.id, authorId: book.authorId }
}

/** What a page must never print for a missing or odd field. */
const RAW = /undefined|\bNaN\b|\[object Object\]|Invalid Date|\bnull\b|0001-01-01|1970/

const awkward: Array<[label: string, title: string]> = [
  ['300 characters of words', Array.from({ length: 43 }, (_, i) => `Chapter${i}`).join(' ').slice(0, 300)],
  ['300 characters with no spaces', 'W'.repeat(300)],
  ['only emoji', '\u{1F4DA}\u{1F4D6}\u{1F9D9}\u200D\u2640\uFE0F\u{1F409}\u{1F3F4}\u200D\u2620\uFE0F'],
  ['Arabic', 'كتاب الأمير الصغير: رحلة عبر الصحراء'],
  ['Hebrew', 'הנסיך הקטן: מסע במדבר'],
  ['mixed right to left and left to right', 'The كتاب of הספר (2024)'],
  ['combining marks', 'Z\u0361\u0346\u0303a\u0352\u0306l\u0300\u0301g\u0302\u0308o\u030A text'],
  ['HTML with an image that runs script', '<img src=x onerror="window.__pwned=1;alert(1)">'],
  ['HTML with a script tag and quotes', '"><script>window.__pwned=1;alert(2)</script> \'single\' "double" &amp; <b>bold</b>'],
]

test.describe('awkward titles', () => {
  test.use({ scenario: 'populated' })

  for (const [label, title] of awkward) {
    check(`a book titled ${label} reads as that exact text on the book page and in the list, and nothing runs`, async ({ appPage, instance }) => {
      const dialogs = watchDialogs(appPage)
      await gotoApp(appPage, '/')
      const made = await addBook(appPage, instance, { title, authorName: 'Edge Case Author' })

      await gotoApp(appPage, `/book/${made.id}`)
      await expect(appPage.getByRole('main').getByRole('heading').first()).toHaveText(title)
      expect(await appPage.evaluate(() => (window as unknown as { __pwned?: number }).__pwned), 'no script from the title ran').toBeUndefined()
      await expect(appPage.locator('main img[src="x"], main script, main b')).toHaveCount(0)

      await gotoApp(appPage, '/books')
      await expect(appPage.getByRole('link', { name: title }).first(), 'the list shows the title as text').toBeVisible()
      await gotoApp(appPage, `/author/${made.authorId}`)
      await expect(appPage.getByText(title, { exact: true }).first()).toBeVisible()

      expect(await appPage.evaluate(() => (window as unknown as { __pwned?: number }).__pwned)).toBeUndefined()
      expect(dialogs.messages, 'no dialog opened').toEqual([])
    })

    check(`a book titled ${label} fits a phone: no sideways scroll on the list, the book or the author`, async ({ appPage, instance }) => {
      await appPage.setViewportSize(viewport('phone-small'))
      await gotoApp(appPage, '/')
      const made = await addBook(appPage, instance, { title, authorName: 'Edge Case Author' })
      for (const path of ['/books', `/book/${made.id}`, `/author/${made.authorId}`, '/wanted']) {
        await gotoApp(appPage, path)
        await assertNoHorizontalScroll(appPage)
      }
    })
  }
})

test.describe('awkward author names', () => {
  test.use({ scenario: 'populated' })

  const names: Array<[string, string]> = [
    ['300 characters of words', Array.from({ length: 43 }, (_, i) => `Given${i}`).join(' ').slice(0, 300)],
    ['300 characters with no spaces', `Author${'Z'.repeat(294)}`],
    ['Arabic', 'جبران خليل جبران'],
    ['Hebrew', 'עמוס עוז'],
    ['letters with emoji', 'Ana \u{1F4DA} Reader'],
    ['combining marks', 'Zalgo\u0361\u0346\u0303 Writer\u0352\u0306'],
    ['HTML with an image that runs script', 'Eve <img src=x onerror="window.__pwned=1;alert(1)"> Hacker'],
  ]
  for (const [label, name] of names) {
    check(`an author named with ${label} reads as that exact name, fits a phone, and nothing runs`, async ({ appPage, instance }) => {
      const dialogs = watchDialogs(appPage)
      await appPage.setViewportSize(viewport('phone-small'))
      await gotoApp(appPage, '/')
      const made = await addBook(appPage, instance, { title: 'A Book By Them', authorName: name })

      await gotoApp(appPage, `/author/${made.authorId}`)
      await expect(appPage.getByRole('main').getByRole('heading').first()).toHaveText(name)
      await assertNoHorizontalScroll(appPage)
      for (const path of ['/', '/books', `/book/${made.id}`, '/wanted']) {
        await gotoApp(appPage, path)
        await assertNoHorizontalScroll(appPage)
      }
      expect(await appPage.evaluate(() => (window as unknown as { __pwned?: number }).__pwned)).toBeUndefined()
      await expect(appPage.locator('main img[src="x"]')).toHaveCount(0)
      expect(dialogs.messages).toEqual([])
    })
  }
})

test.describe('a lot of data', () => {
  test.use({ scenario: 'populated' })

  check('an author with 200 books lists them all, stays usable, and the books page pages through them', async ({ appPage, instance }) => {
    test.setTimeout(120_000)
    await gotoApp(appPage, '/')
    const first = await addBook(appPage, instance, { title: 'Volume 000', authorName: 'Prolific Pat' })
    for (let start = 1; start < 200; start += 20) {
      await Promise.all(Array.from({ length: Math.min(20, 200 - start) }, (_, k) =>
        addBook(appPage, instance, { title: `Volume ${String(start + k).padStart(3, '0')}`, authorId: first.authorId })))
    }

    await gotoApp(appPage, `/author/${first.authorId}`)
    await expect(appPage.getByRole('main').getByRole('heading').first()).toHaveText('Prolific Pat')
    await expect(appPage.getByText('Volume 199').first(), 'the last book is reachable').toBeVisible()
    await appPage.getByText('Volume 199').first().scrollIntoViewIfNeeded()
    // Typing still answers while 200 rows are on the page.
    await appPage.keyboard.press('End')
    await assertNoHorizontalScroll(appPage)

    await appPage.setViewportSize(viewport('phone'))
    await gotoApp(appPage, '/books?search=Volume')
    await expect(appPage.getByText('230 books')).toBeVisible()
    const next = appPage.getByRole('button', { name: /next/i }).first()
    await expect(next, 'the list is paged').toBeVisible()
    await next.click()
    await expect(appPage).toHaveURL(/page=2/)
    await expect(appPage.getByText(/Volume \d{3}/).first()).toBeVisible()
    await assertNoHorizontalScroll(appPage)
  })

  check('a series of 60 books opens on the series page with every volume listed', async ({ appPage, instance }) => {
    test.setTimeout(120_000)
    await gotoApp(appPage, '/')
    const first = await addBook(appPage, instance, { title: 'Saga One', authorName: 'Serial Sam', seriesTitle: 'The Sixty Volume Saga', seriesPosition: '1' })
    for (let n = 2; n <= 60; n += 20) {
      await Promise.all(Array.from({ length: Math.min(20, 61 - n) }, (_, k) =>
        addBook(appPage, instance, { title: `Saga ${n + k}`, authorId: first.authorId, seriesTitle: 'The Sixty Volume Saga', seriesPosition: String(n + k) })))
    }

    await gotoApp(appPage, '/series')
    const card = appPage.locator('div').filter({ has: appPage.getByRole('heading', { name: 'The Sixty Volume Saga' }) })
      .filter({ has: appPage.getByRole('button', { name: 'Fill gaps' }) }).last()
    await expect(card).toContainText('60 books')
    // The card opens on a click anywhere on its header.
    await card.getByRole('heading', { name: 'The Sixty Volume Saga' }).click()
    await expect(appPage.getByText('Saga 60').first()).toBeVisible()
    await expect(appPage.getByText('Saga One', { exact: true }).first()).toBeVisible()

    await appPage.setViewportSize(viewport('phone-small'))
    await gotoApp(appPage, '/series')
    await assertNoHorizontalScroll(appPage)
  })
})

test.describe('missing fields', () => {
  test.use({ scenario: 'populated' })

  check('a hand made book with no cover, description, date or sort name prints no raw placeholder values', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/')
    const made = await addBook(appPage, instance, { title: 'Bare Bones', authorName: 'Nobody Known' })
    for (const path of [`/book/${made.id}`, `/author/${made.authorId}`, '/books', '/wanted', '/']) {
      await gotoApp(appPage, path)
      const text = await appPage.getByRole('main').innerText()
      expect(text, `${path} prints a raw empty value`).not.toMatch(RAW)
    }
    await gotoApp(appPage, `/book/${made.id}`)
    await expect(appPage.getByRole('img').or(appPage.getByText(/no cover|bare bones/i)).first(), 'something stands in for the missing cover').toBeVisible()
  })
})

test.describe('very long release names', () => {
  test.use({ scenario: 'populated' })

  const releases: Array<[string, string]> = [
    ['500 characters with dots and no spaces', Array.from({ length: 50 }, (_, i) => `Word${i}x`.padEnd(10, 'y')).join('.').slice(0, 500)],
    ['500 characters of words', Array.from({ length: 90 }, () => 'Longer').join(' ').slice(0, 500)],
  ]
  for (const [label, release] of releases) {
    check(`a download named with ${label} shows on a phone without scrolling sideways, in the queue and in history`, async ({ appPage }) => {
      // The server never produced such a name in this library, so the first queue row and the first
      // history event are given one on the way to the page. What is under test is how the page draws it.
      await appPage.route('**/api/v1/queue', async route => {
        const res = await route.fetch()
        const body = await res.json() as { items: Array<{ title: string }> }
        body.items[0].title = release
        await route.fulfill({ response: res, json: body })
      })
      await appPage.route(/\/api\/v1\/history\?/, async route => {
        const res = await route.fetch()
        const body = await res.json() as { items: Array<{ sourceTitle: string }> }
        body.items[0].sourceTitle = release
        await route.fulfill({ response: res, json: body })
      })
      await appPage.setViewportSize(viewport('phone-small'))
      for (const path of ['/queue', '/history']) {
        await gotoApp(appPage, path)
        await expect(appPage.getByText(release.slice(0, 30)).locator('visible=true').first(), 'the long name is on the page').toBeVisible()
        await assertNoHorizontalScroll(appPage)
      }
    })
  }
})
