// v1.58.1 regressions around download clients: the add form keeps what was
// typed (#4737), requires a name and host (#4739), the missing client warning
// shows once (#4743), and the search buttons say so when nothing could be
// downloaded (#4760).
import { test, expect, gotoApp, signOut } from '../../lib/index.ts'
import { apiFor } from '../../lib/regressions.ts'
import type { Page } from '@playwright/test'

async function openAddForm(page: Page) {
  await gotoApp(page, '/settings?tab=clients')
  await page.getByRole('button', { name: '+ Add Client' }).click()
  await expect(page.getByLabel('Name', { exact: true })).toBeVisible()
}

/** Leave Settings by the header links and come back to Download Clients, as a person would. */
async function leaveAndReturn(page: Page) {
  await page.getByRole('link', { name: 'Calendar' }).click()
  await expect(page).toHaveURL(/\/calendar$/)
  await page.getByRole('link', { name: 'Settings' }).click()
  await page.getByRole('link', { name: 'Download Clients' }).click()
  await expect(page).toHaveURL(/tab=clients/)
}

test.describe('add form draft', () => {
  test.use({ scenario: 'populated' })

  test('a part filled form is still there after leaving Settings and coming back', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('Seedbox')
    await appPage.getByLabel('Connection').fill('seedbox.home.arpa')
    await appPage.getByPlaceholder('Port').fill('9091')
    await leaveAndReturn(appPage)
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('Seedbox')
    await expect(appPage.getByLabel('Connection')).toHaveValue('seedbox.home.arpa')
    await expect(appPage.getByPlaceholder('Port')).toHaveValue('9091')
  })

  test('the API key is never kept', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('Keyed')
    await appPage.getByLabel('Connection').fill('keyed.home.arpa')
    await appPage.getByLabel('API Key').fill('s3cr3t-value-123')
    await leaveAndReturn(appPage)
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('Keyed')
    await expect(appPage.getByLabel('API Key')).toHaveValue('')
    // And it is not in the browser tab's storage either.
    const stored = await appPage.evaluate(() => JSON.stringify({ ...sessionStorage }) + JSON.stringify({ ...localStorage }))
    expect(stored).not.toContain('s3cr3t-value-123')
  })

  test('the user name and password of a password client are never kept', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Client Type').selectOption('transmission')
    await appPage.getByLabel('Name', { exact: true }).fill('Trans')
    await appPage.getByLabel('Connection').fill('trans.home.arpa')
    await appPage.getByLabel('Username').fill('someone')
    await appPage.getByLabel('Password').fill('hunter2-secret')
    await leaveAndReturn(appPage)
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('Trans')
    await expect(appPage.getByLabel('Username')).toHaveValue('')
    await expect(appPage.getByLabel('Password')).toHaveValue('')
    const stored = await appPage.evaluate(() => JSON.stringify({ ...sessionStorage }))
    expect(stored).not.toContain('hunter2-secret')
    expect(stored).not.toContain('someone')
  })

  for (const [label, value] of [
    ['an @', 'me@work'],
    ['a ://', 'see https://x.example'],
    ['a ?', 'what?'],
    ['a #', 'tag#1'],
  ] as const) {
    test(`a name containing ${label} comes back empty while the host is kept`, async ({ appPage }) => {
      await openAddForm(appPage)
      await appPage.getByLabel('Name', { exact: true }).fill(value)
      await appPage.getByLabel('Connection').fill('plain.home.arpa')
      await leaveAndReturn(appPage)
      await expect(appPage.getByLabel('Connection')).toHaveValue('plain.home.arpa')
      await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('')
    })
  }

  test('a host carrying credentials comes back empty', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('Creds')
    await appPage.getByLabel('Connection').fill('http://user:pass@host.home.arpa')
    await leaveAndReturn(appPage)
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('Creds')
    await expect(appPage.getByLabel('Connection')).toHaveValue('')
  })

  test('a port that is not digits comes back empty', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('Ports')
    await appPage.getByLabel('Connection').fill('ports.home.arpa')
    await appPage.getByPlaceholder('Port').fill('80a')
    await leaveAndReturn(appPage)
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('Ports')
    await expect(appPage.getByPlaceholder('Port')).not.toHaveValue('80a')
  })

  test('text over 300 characters comes back empty', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('x'.repeat(301))
    await appPage.getByLabel('Connection').fill('long.home.arpa')
    await leaveAndReturn(appPage)
    await expect(appPage.getByLabel('Connection')).toHaveValue('long.home.arpa')
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('')
  })

  test('non ASCII text is kept as typed', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('Торрент Ünïcode 書')
    await appPage.getByLabel('Connection').fill('seedbox.home.arpa')
    await leaveAndReturn(appPage)
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveValue('Торрент Ünïcode 書')
  })

  test('cancelling the form throws the draft away', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('Discarded')
    await appPage.getByLabel('Connection').fill('gone.home.arpa')
    await appPage.getByRole('button', { name: 'Cancel' }).click()
    await leaveAndReturn(appPage)
    await expect(appPage.getByRole('button', { name: '+ Add Client' })).toBeVisible()
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveCount(0)
  })

  test('a form nobody typed in does not reopen by itself', async ({ appPage }) => {
    await openAddForm(appPage)
    await leaveAndReturn(appPage)
    await expect(appPage.getByRole('button', { name: '+ Add Client' })).toBeVisible()
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveCount(0)
  })

  test('signing out wipes the draft, so the next sign in finds no form', async ({ appPage, instance }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('Private')
    await appPage.getByLabel('Connection').fill('internal.corp.example')
    await signOut(appPage)
    await expect(appPage.getByRole('button', { name: 'Sign in', exact: true })).toBeVisible()
    const left = await appPage.evaluate(() => Object.keys(sessionStorage).filter(k => k.startsWith('bindery.draft.')))
    expect(left).toEqual([])
    await appPage.getByLabel('Username').fill(instance.admin.username)
    await appPage.getByLabel('Password').fill(instance.admin.password)
    await appPage.getByRole('button', { name: 'Sign in' }).click()
    await appPage.waitForURL(url => !url.pathname.includes('/login'))
    await gotoApp(appPage, '/settings?tab=clients')
    await expect(appPage.getByRole('button', { name: '+ Add Client' })).toBeVisible()
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveCount(0)
  })
})

test.describe('required fields', () => {
  test.use({ scenario: 'populated' })

  test('saving the add form with no host marks the field, says why and sends nothing', async ({ appPage }) => {
    const posts: string[] = []
    appPage.on('request', r => { if (r.method() === 'POST' && r.url().includes('/downloadclient')) posts.push(r.url()) })
    await openAddForm(appPage)
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('alert').filter({ hasText: 'Host is required.' })).toBeVisible()
    const host = appPage.getByLabel('Connection')
    await expect(host).toHaveAttribute('aria-invalid', 'true')
    await expect(host).toHaveAttribute('aria-required', 'true')
    await expect(host).toBeFocused()
    expect(posts).toEqual([])
  })

  test('a host of only spaces counts as empty', async ({ appPage }) => {
    const posts: string[] = []
    appPage.on('request', r => { if (r.method() === 'POST' && r.url().includes('/downloadclient')) posts.push(r.url()) })
    await openAddForm(appPage)
    await appPage.getByLabel('Connection').fill('    ')
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('alert').filter({ hasText: 'Host is required.' })).toBeVisible()
    expect(posts).toEqual([])
  })

  test('an empty name and an empty host are both named, and the name field takes focus', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('')
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('alert').filter({ hasText: 'Name and host are required.' })).toBeVisible()
    await expect(appPage.getByLabel('Name', { exact: true })).toBeFocused()
    await expect(appPage.getByLabel('Name', { exact: true })).toHaveAttribute('aria-invalid', 'true')
  })

  test('only the name missing says so', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Name', { exact: true }).fill('   ')
    await appPage.getByLabel('Connection').fill('somewhere.home.arpa')
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('alert').filter({ hasText: 'Name is required.' })).toBeVisible()
  })

  test('the Test button is off while the host is only spaces', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByLabel('Connection').fill('   ')
    await expect(appPage.getByRole('button', { name: 'Test', exact: true })).toBeDisabled()
    await appPage.getByLabel('Connection').fill('real.home.arpa')
    await expect(appPage.getByRole('button', { name: 'Test', exact: true })).toBeEnabled()
  })

  test('filling the host after the error clears it and saves the client', async ({ appPage }) => {
    await openAddForm(appPage)
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('alert').filter({ hasText: 'Host is required.' })).toBeVisible()
    await appPage.getByLabel('Connection').fill('127.0.0.1')
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByText(/127\.0\.0\.1:8080/)).toBeVisible()
    await expect(appPage.getByRole('alert').filter({ hasText: 'required' })).toHaveCount(0)
  })

  test.describe('editing a saved client', () => {
    test.use({ scenario: 'with-clients' })

    test('clearing the host and saving names the host and sends no update', async ({ appPage }) => {
      const puts: string[] = []
      appPage.on('request', r => { if (r.method() === 'PUT' && r.url().includes('/downloadclient/')) puts.push(r.url()) })
      await gotoApp(appPage, '/settings?tab=clients')
      await appPage.getByRole('button', { name: /^Edit/ }).first().click()
      const host = appPage.getByLabel('Connection')
      await expect(host).not.toHaveValue('')
      await host.fill('')
      await appPage.getByRole('button', { name: 'Save' }).click()
      await expect(appPage.getByRole('alert').filter({ hasText: 'Host is required.' })).toBeVisible()
      await expect(host).toHaveAttribute('aria-invalid', 'true')
      expect(puts).toEqual([])
    })
  })
})

test.describe('one missing client warning', () => {
  test.use({ scenario: 'with-clients' })

  async function removeClients(page: Page) {
    const api = await apiFor(page)
    for (const c of await api.get('/downloadclient')) await api.del(`/downloadclient/${c.id}`)
  }

  test('Settings, Download Clients shows the warning once and no link to itself', async ({ appPage }) => {
    await removeClients(appPage)
    await gotoApp(appPage, '/settings?tab=clients')
    await expect(appPage.getByText(/A Torznab indexer is enabled but no torrent download client/)).toHaveCount(1)
    await expect(appPage.getByRole('button', { name: 'Set up Download Clients' })).toHaveCount(0)
    await expect(appPage.getByRole('link', { name: 'Set up Download Clients' })).toHaveCount(0)
    await expect(appPage.getByText(/Finish setting up/)).toHaveCount(0)
  })

  test('from the Indexers tab the same warning still links to Download Clients', async ({ appPage }) => {
    await removeClients(appPage)
    await gotoApp(appPage, '/settings?tab=indexers')
    await expect(appPage.getByText(/A Torznab indexer is enabled but no torrent download client/)).toBeVisible()
    await appPage.getByRole('button', { name: 'Set up Download Clients' }).click()
    await expect(appPage).toHaveURL(/tab=clients/)
  })
})

test.describe('search buttons with no download client', () => {
  const reason = 'Add a download client to download results'

  test.describe('none configured', () => {
    test.use({ scenario: 'populated' })

    test('Wanted: Search this page is marked unavailable, links to Download Clients and does nothing', async ({ appPage }) => {
      const posts: string[] = []
      await gotoApp(appPage, '/wanted')
      appPage.on('request', r => { if (r.method() !== 'GET') posts.push(`${r.method()} ${r.url()}`) })
      const button = appPage.getByRole('button', { name: /^Search this page/ })
      await expect(button).toHaveAttribute('aria-disabled', 'true')
      await expect(button).toHaveAccessibleDescription(reason)
      await button.click({ force: true })
      expect(posts).toEqual([])
      await appPage.getByRole('link', { name: reason }).click()
      await expect(appPage).toHaveURL(/\/settings\?tab=clients/)
    })

    test('author page: Search N wanted says so', async ({ appPage, instance }) => {
      await gotoApp(appPage, `/author/${instance.manifest!.authors['Brandon Sanderson']}`)
      const button = appPage.getByRole('button', { name: /^Search \d+ wanted/ })
      await expect(button).toHaveAttribute('aria-disabled', 'true')
      await expect(appPage.getByRole('link', { name: reason })).toHaveAttribute('href', /settings\?tab=clients/)
    })

    test('book page: Automatic search says so while manual search stays available', async ({ appPage, instance }) => {
      await gotoApp(appPage, `/book/${instance.manifest!.books['The Stone Sky']}`)
      await expect(appPage.getByRole('button', { name: 'Automatic search' })).toHaveAttribute('aria-disabled', 'true')
      await expect(appPage.getByRole('link', { name: reason })).toBeVisible()
      await expect(appPage.getByRole('button', { name: /^Search .*indexers/ })).toBeEnabled()
    })

    test('adding a client puts the buttons back to normal', async ({ appPage, instance }) => {
      const api = await apiFor(appPage)
      await api.post('/downloadclient', {
        name: 'qBittorrent', type: 'qbittorrent', host: '127.0.0.1', port: 8080, enabled: true, category: 'bindery',
        apiKey: '', username: 'a', password: 'b', priority: 1,
      })
      await gotoApp(appPage, '/wanted')
      await expect(appPage.getByRole('button', { name: /^Search this page/ })).toBeVisible()
      await expect(appPage.getByRole('button', { name: /^Search this page/ })).not.toHaveAttribute('aria-disabled', 'true')
      await expect(appPage.getByRole('link', { name: reason })).toHaveCount(0)
    })
  })

  test.describe('a client that is configured but disabled', () => {
    test.use({ scenario: 'with-clients' })

    test('Wanted treats it as no client', async ({ appPage }) => {
      const api = await apiFor(appPage)
      for (const c of await api.get('/downloadclient')) await api.put(`/downloadclient/${c.id}`, { ...c, enabled: false })
      await gotoApp(appPage, '/wanted')
      await expect(appPage.getByRole('button', { name: /^Search this page/ })).toHaveAttribute('aria-disabled', 'true')
      await expect(appPage.getByRole('link', { name: reason })).toBeVisible()
    })

    test('manual search on a book still lists releases and says nothing can be grabbed yet', async ({ appPage, instance }) => {
      const api = await apiFor(appPage)
      for (const c of await api.get('/downloadclient')) await api.put(`/downloadclient/${c.id}`, { ...c, enabled: false })
      await gotoApp(appPage, `/book/${instance.manifest!.books['The Stone Sky']}`)
      await appPage.getByRole('button', { name: /^Search .*indexers/ }).click()
      await expect(appPage.getByText('N. K. Jemisin - The Stone Sky (2017) [EPUB]')).toBeVisible()
      await expect(appPage.getByText('Nothing here can be grabbed until a download client is added.')).toBeVisible()
    })

    test('with a client enabled the buttons are the ordinary ones', async ({ appPage, instance }) => {
      await gotoApp(appPage, '/wanted')
      await expect(appPage.getByRole('button', { name: /^Search this page/ })).toBeVisible()
      await expect(appPage.getByRole('button', { name: /^Search this page/ })).not.toHaveAttribute('aria-disabled', 'true')
      await expect(appPage.getByRole('link', { name: reason })).toHaveCount(0)
      await gotoApp(appPage, `/book/${instance.manifest!.books['The Stone Sky']}`)
      await expect(appPage.getByRole('button', { name: 'Automatic search' })).not.toHaveAttribute('aria-disabled', 'true')
    })
  })
})
