// The edges of being signed in: the server that cannot be reached at start, a
// session that ends in the middle of a form, a requester knocking on admin
// pages, and someone signed out opening API addresses in the browser.
import { test, expect, gotoApp } from '../../lib/index.ts'
import { fail, mainText, allowLoggedFailure } from '../../lib/errors.ts'

const known: Record<string, string> = {
  'saving a download client after the session ended sends the person to sign in and says why':
    'a form saved after the session ended throws away what was typed and lands on a sign in page that does not say the session ended, #4811',
}
function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

test.describe('the server is not answering when the app starts', () => {
  test.use({ scenario: 'populated' })

  for (const mode of ['500', 'network'] as const) {
    check(`a ${mode === '500' ? '500' : 'dropped connection'} on the sign in check says Bindery is not answering, not the sign in page, and Retry recovers`, async ({ appPage, guard }) => {
      const fault = await fail(appPage, guard, '/auth/status', mode)
      await appPage.goto('/')
      await expect(appPage.getByText(/not answering|unavailable|could not reach/i)).toBeVisible()
      await expect(appPage).not.toHaveURL(/\/login/)
      expect(await appPage.locator('body').innerText()).not.toMatch(/TypeError|undefined|\[object Object\]/)

      // The guard also retries by itself after 2 s. The click must send the next request at once,
      // well before that timer could: a Retry button that does nothing leaves the count as it was.
      const retry = appPage.getByRole('button', { name: /^retry/i })
      const before = fault.hits.length
      await retry.click()
      await expect.poll(() => fault.hits.length, { message: 'Retry sends a new sign in check', timeout: 1500 }).toBeGreaterThan(before)

      await fault.clear()
      await retry.click()
      await expect(appPage.getByText('11 authors')).toBeVisible()
    })
  }

  check('a sign in check that never answers shows a loading line, not a blank page', async ({ appPage, guard }) => {
    await fail(appPage, guard, '/auth/status', 'hang')
    await appPage.goto('/')
    await expect(appPage.getByText(/loading/i)).toBeVisible()
  })
})

test.describe('the session ends', () => {
  test.use({ scenario: 'populated' })

  async function openAddClientForm(page: import('@playwright/test').Page) {
    await gotoApp(page, '/settings?tab=clients')
    await page.getByRole('button', { name: '+ Add Client' }).click()
    await page.getByRole('textbox', { name: 'Name' }).fill('Typed client')
    await page.getByRole('textbox', { name: 'Connection' }).fill('qbit.example.test')
  }

  check('saving a download client after the session ended sends the person to sign in and says why', async ({ appPage, context, guard }) => {
    guard.allowResponse({ reason: 'the session was ended on purpose', status: 401 })
    await openAddClientForm(appPage)
    await context.clearCookies()
    await appPage.getByRole('button', { name: 'Save', exact: true }).click()

    await expect(appPage).toHaveURL(/\/login/)
    await expect(appPage.getByRole('button', { name: 'Sign in' })).toBeVisible()
    await expect(appPage.getByText(/session|signed out|sign in again|expired/i).first(), 'the person is told why they are back at sign in').toBeVisible()
  })

  for (const [name, path] of [['authors', '/'], ['books', '/books'], ['the queue', '/queue'], ['the dashboard', '/dashboard']] as const) {
    check(`moving to another page from ${name} after the session ended shows the sign in page and none of the library`, async ({ appPage, context, guard }) => {
      guard.allowResponse({ reason: 'the session was ended on purpose', status: 401 })
      allowLoggedFailure(guard, 'the refused request is logged', ['unauthorized'])
      await gotoApp(appPage, path)
      await context.clearCookies()
      await appPage.getByRole('banner').getByRole('link', { name: path === '/dashboard' ? 'Calendar' : 'Dashboard', exact: true }).click()

      await expect(appPage).toHaveURL(/\/login/)
      await expect(appPage.getByRole('button', { name: 'Sign in' })).toBeVisible()
      await expect(appPage.getByRole('banner').getByRole('link', { name: 'Calendar' }), 'the signed in navigation is gone').toHaveCount(0)
    })
  }
})

test.describe('saving a download client', () => {
  test.use({ scenario: 'populated' })

  async function openForm(page: import('@playwright/test').Page) {
    await gotoApp(page, '/settings?tab=clients')
    await page.getByRole('button', { name: '+ Add Client' }).click()
    await page.getByRole('textbox', { name: 'Name' }).fill('Typed client')
    await page.getByRole('textbox', { name: 'Connection' }).fill('qbit.example.test')
  }

  for (const [mode, message] of [['500', 'database is locked'], ['403', 'forbidden: admin only'], ['409', 'a client with this name exists'], ['422', 'host must not be a URL']] as const) {
    check(`a ${mode} on saving a download client keeps the form and what was typed, and shows the reason`, async ({ appPage, guard }) => {
      await openForm(appPage)
      const fault = await fail(appPage, guard, '/downloadclient', mode, { method: 'POST', message })
      await appPage.getByRole('button', { name: 'Save', exact: true }).click()
      await expect.poll(() => fault.hits.length).toBe(1)

      await expect(appPage.getByText(message).first()).toBeVisible()
      await expect(appPage.getByRole('textbox', { name: 'Name' })).toHaveValue('Typed client')
      await expect(appPage.getByRole('textbox', { name: 'Connection' })).toHaveValue('qbit.example.test')
    })
  }

  check('double clicking Save on a new download client sends one create request', async ({ appPage }) => {
    await openForm(appPage)
    const posts: string[] = []
    await appPage.route('**/api/v1/downloadclient', async route => {
      if (route.request().method() !== 'POST') return route.fallback()
      posts.push(route.request().url())
      await route.fulfill({
        status: 201, contentType: 'application/json',
        body: JSON.stringify({ id: 77, name: 'Typed client', type: 'sabnzbd', host: 'qbit.example.test', port: 8080, enabled: true, category: 'books', priority: 0 }),
      })
    })
    await appPage.getByRole('button', { name: 'Save', exact: true }).dblclick()
    await expect(appPage.getByRole('button', { name: '+ Add Client' })).toBeVisible()
    expect(posts, 'one request for one form').toHaveLength(1)
  })
})

test.describe('a requester', () => {
  test.use({ scenario: 'populated', user: 'requester' })

  for (const path of ['/auth/users', '/setting', '/indexer', '/downloadclient', '/queue', '/system/storage']) {
    check(`opening /api/v1${path} in the browser is refused with a short JSON answer that carries no settings`, async ({ appPage, guard }) => {
      guard.allowResponse({ reason: 'a requester may not read this', status: [401, 403, 404] })
      const response = await appPage.goto(`/api/v1${path}`)
      expect([401, 403, 404]).toContain(response!.status())
      const body = await appPage.locator('body').innerText()
      expect(body).not.toMatch(/apiKey|api_key|password|secret|token/i)
      expect(body).not.toMatch(/<html|goroutine|panic|\.go:\d+/i)
    })
  }

  check('a requester who types an admin address lands on their own page, with no admin links in the navigation', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'admin data is refused to a requester', status: [401, 403, 404] })
    allowLoggedFailure(guard, 'the refused lookup is logged', ['forbidden', 'unauthorized', 'not found'])
    await appPage.goto('/users')
    await expect(appPage, 'the admin address sends a requester to the library').toHaveURL(/\/$/)
    await expect(appPage.getByRole('main')).toContainText(/library/i)
    for (const name of ['Users', 'Settings', 'Queue', 'Wanted', 'Indexers']) {
      await expect(appPage.getByRole('link', { name, exact: true }), `${name} is not offered`).toHaveCount(0)
    }
  })
})

test.describe('signed out', () => {
  test.use({ scenario: 'populated', user: 'anonymous' })

  for (const path of ['/author', '/book', '/queue', '/setting', '/auth/users', '/history', '/system/status', '/stats/collection']) {
    check(`opening /api/v1${path} in the browser answers 401 with short JSON and nothing from the library`, async ({ appPage, guard }) => {
      guard.allowResponse({ reason: 'a signed out visitor may not read this', status: [401, 403] })
      const response = await appPage.goto(`/api/v1${path}`)
      expect([401, 403]).toContain(response!.status())
      const body = await appPage.locator('body').innerText()
      expect(body).not.toMatch(/Brandon Sanderson|Oathbringer|apiKey/)
      expect(body).not.toMatch(/<html|goroutine|panic|\.go:\d+/i)
      expect(body.length).toBeLessThan(300)
    })
  }

  check('the health address answers without signing in and shows no library data', async ({ appPage }) => {
    const response = await appPage.goto('/api/v1/health')
    expect(response!.status()).toBe(200)
    expect(await appPage.locator('body').innerText()).not.toMatch(/Brandon|Oathbringer/)
  })

  for (const path of ['/queue', '/settings', '/book/1', '/users']) {
    check(`opening ${path} signed out shows the sign in page and none of the page's data`, async ({ appPage }) => {
      await appPage.goto(path)
      await expect(appPage).toHaveURL(/\/login/)
      await expect(appPage.getByRole('button', { name: /sign in|log in/i })).toBeVisible()
      expect(await mainText(appPage)).not.toMatch(/Oathbringer|Brandon Sanderson|Extraordinarily/)
    })
  }
})
