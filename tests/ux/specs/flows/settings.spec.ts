// Settings, as an administrator works through them: every tab opens, a value
// changed on a tab is still there after a reload, a download client and an
// indexer can be added, tested and removed, and a root folder can be added.
import fs from 'node:fs'
import path from 'node:path'
import { test, expect, gotoApp } from '../../lib/index.ts'

/** Tab label, its address and a heading only that tab has. */
const TABS: Array<[string, string, string]> = [
  ['General', 'general', 'Appearance'],
  ['About', 'about', 'About'],
  ['Indexers', 'indexers', 'Indexers'],
  ['Download Clients', 'clients', 'Download Clients'],
  ['Quality Profiles', 'quality', 'Quality Profiles'],
  ['Metadata Profiles', 'metadata', 'Library Defaults'],
  ['File Naming', 'naming', 'File Naming'],
  ['Root Folders', 'rootfolders', 'Root Folders'],
  ['Storage', 'storage', 'Database check'],
  ['Notifications', 'notifications', 'Webhook Notifications'],
  ['Calibre', 'calibre', 'Calibre-Web-Automated (CWA)'],
  ['Audiobookshelf', 'abs', 'Libraries'],
  ['BookOrbit', 'bookorbit', 'Libraries to import'],
  ['Grimmory Preview', 'grimmory', 'Push library to Grimmory'],
  ['Media Servers', 'mediaservers', 'Media servers'],
  ['API Keys', 'api-keys', 'External API Keys'],
  ['Schedules', 'schedules', 'New release discovery'],
  ['Import / Migrate', 'import', 'Readarr database'],
  ['Blocklist', 'blocklist', 'Blocklist'],
  ['Logs', 'logs', 'Log Retention'],
  ['Advanced', 'advanced', 'Advanced'],
]

/** Tabs that ask for something a fresh install does not have yet and get an error status back, by tab id. */
const TAB_NOISE: Record<string, { reason: string; status: number; url: string }> = {
  quality: { reason: 'quality tab reads a default that is not set on a fresh install', status: 404, url: '/api/v1/setting/author.default_quality_profile_id' },
  storage: { reason: 'storage tab asks for a library scan that has never run', status: 404, url: '/api/v1/library/scan/status' },
  import: { reason: 'import tab asks for Hardcover lists before a Hardcover key is set, #4792', status: 400, url: '/api/v1/importlist/hardcover/lists' },
}

test.describe('every tab opens', () => {
  for (const [label, id, heading] of TABS) {
    test(`the ${label} tab opens from the list and shows its own content`, async ({ appPage, guard }) => {
      const noise = TAB_NOISE[id]
      if (noise) guard.allowResponse(noise)
      await gotoApp(appPage, '/settings')
      await appPage.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: label, exact: true }).click()
      await expect(appPage).toHaveURL(new RegExp(`/settings\\?tab=${id}$`))
      await expect(appPage.getByRole('main').getByRole('heading', { name: heading, exact: true }).first()).toBeVisible()
      await expect(appPage.getByText(/Something went wrong|Unexpected error/)).toHaveCount(0)
    })
  }

  test('an address with a tab name that does not exist falls back to General', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=no-such-tab')
    await expect(appPage.getByRole('heading', { name: 'Appearance', level: 3 })).toBeVisible()
  })

  test('the address /settings/indexers opens the Indexers tab', async ({ appPage }) => {
    await gotoApp(appPage, '/settings/indexers')
    await expect(appPage).toHaveURL(/\/settings\?tab=indexers/)
    await expect(appPage.getByRole('heading', { name: 'Indexers', level: 3 })).toBeVisible()
  })
})

test.describe('a changed value is still there after a reload', () => {
  test('Schedules: the wanted search interval', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=schedules')
    const interval = appPage.getByRole('combobox', { name: 'Wanted search interval' })
    await interval.selectOption({ label: '24 hours' })
    await expect(appPage.getByText(/ (saved|set to .+)$/).first()).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('combobox', { name: 'Wanted search interval' })).toHaveValue(/24|1440/)
    await expect(appPage.getByRole('combobox', { name: 'Wanted search interval' }).locator('option:checked')).toHaveText('24 hours')
  })

  test('Schedules: words that reject a release by its title', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=schedules')
    const box = appPage.getByRole('textbox', { name: 'Reject releases by title words' })
    await box.fill('abridged, Full Cast, Dramatised')
    await box.blur()
    await expect(appPage.getByText('Saved').first()).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('textbox', { name: 'Reject releases by title words' })).toHaveValue('abridged, Full Cast, Dramatised')
  })

  test('Metadata: the default media type', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=metadata')
    await appPage.getByRole('combobox', { name: 'Default media type' }).selectOption({ label: 'Both' })
    await expect(appPage.getByText(/ (saved|set to .+)$/).first()).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('combobox', { name: 'Default media type' }).locator('option:checked')).toHaveText('Both')
  })

  test('File Naming: the import mode', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    await appPage.getByRole('button', { name: 'Copy', exact: true }).click()
    await expect(appPage.getByText('Current: Copy')).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByText('Current: Copy')).toBeVisible()
  })

  test('Logs: how long log entries are kept', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=logs')
    const days = appPage.getByRole('spinbutton', { name: 'Keep log entries for' })
    await days.fill('30')
    await days.blur()
    await expect(appPage.getByText('Saved').first()).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('spinbutton', { name: 'Keep log entries for' })).toHaveValue('30')
  })

  test('General: the accent colour', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=general')
    await appPage.getByRole('radio', { name: 'Blue' }).check()
    await expect(appPage.getByRole('radio', { name: 'Blue' })).toBeChecked()
    await appPage.reload()
    await expect(appPage.getByRole('radio', { name: 'Blue' })).toBeChecked()
  })

  test('a value that cannot be saved is put back and the page says so', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'the save was made to fail', status: 500, url: '/api/v1/setting' })
    guard.allowConsole({ reason: 'the app logs the save error it then reports in a toast', message: 'disk full' })
    await gotoApp(appPage, '/settings?tab=schedules')
    await appPage.route('**/api/v1/setting/**', route => route.request().method() === 'PUT'
      ? route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"disk full"}' })
      : route.continue())
    const interval = appPage.getByRole('combobox', { name: 'Wanted search interval' })
    await interval.selectOption({ label: '7 days' })
    await expect(appPage.getByText(/Couldn't save/)).toBeVisible()
    await expect(interval.locator('option:checked')).toHaveText('12 hours (default)')
  })
})

test.describe('file naming', () => {
  test('an empty book template says the default is used and shows an example of it', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    await expect(appPage.getByText('Empty, so the default pattern is used:').first()).toBeVisible()
    await expect(appPage.getByText('Jane Doe/Sample Book (2024)/Sample Book - Jane Doe.epub')).toBeVisible()
  })

  test('typing a template shows what it would produce, and clearing it returns to the default', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    const box = appPage.getByRole('textbox', { name: '{Author}/{Title} ({Year})/{Title} - {Author}.{ext}' })
    await box.fill('{Author} - {Title}.{ext}')
    await expect(appPage.getByText('Jane Doe - Sample Book.epub')).toBeVisible()
    await box.fill('')
    await expect(appPage.getByText('Jane Doe/Sample Book (2024)/Sample Book - Jane Doe.epub')).toBeVisible()
  })

  test('the token buttons add their token to the template', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    const box = appPage.getByRole('textbox', { name: '{Author}/{Title} ({Year})/{Title} - {Author}.{ext}' })
    await box.fill('')
    await appPage.getByRole('group', { name: 'Insert a token' }).first().getByRole('button', { name: '{Title}' }).click()
    await expect(box).toHaveValue(/\{Title\}/)
  })

  test('a saved template is still there after a reload', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    const box = appPage.getByRole('textbox', { name: '{Author}/{Title} ({Year})/{Title} - {Author}.{ext}' })
    await box.fill('{Author}/{Title}.{ext}')
    await box.blur()
    await expect(appPage.getByText(/Saved/)).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('textbox', { name: '{Author}/{Title} ({Year})/{Title} - {Author}.{ext}' })).toHaveValue('{Author}/{Title}.{ext}')
  })
})

test.describe('download clients', () => {
  test.use({ scenario: 'with-clients' })

  test('the client from the seed is listed and its test succeeds against the mock', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=clients')
    await expect(appPage.getByRole('heading', { name: 'Mock qBittorrent', level: 4 })).toBeVisible()
    await appPage.getByRole('button', { name: 'Test' }).click()
    await expect(appPage.getByText(/Connection successful|Connected/)).toBeVisible()
  })

  test('adding a client, testing the connection and saving lists it, and deleting removes it', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/settings?tab=clients')
    await appPage.getByRole('button', { name: '+ Add Client' }).click()
    await appPage.getByRole('combobox', { name: 'Client Type' }).selectOption({ label: 'qBittorrent' })
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('Second qBittorrent')
    await appPage.getByRole('textbox', { name: 'Connection' }).fill('127.0.0.1')
    await appPage.getByRole('textbox', { name: 'Port' }).fill(String(instance.qbittorrent!.port))
    await appPage.getByRole('button', { name: 'Test' }).last().click()
    await expect(appPage.getByText(/Connection successful|Connected/)).toBeVisible()
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('heading', { name: 'Second qBittorrent', level: 4 })).toBeVisible()

    await appPage.reload()
    await expect(appPage.getByRole('heading', { name: 'Second qBittorrent', level: 4 })).toBeVisible()

    const card = appPage.locator('div', { has: appPage.getByRole('heading', { name: 'Second qBittorrent', level: 4 }) }).filter({ has: appPage.getByRole('button', { name: 'Delete' }) }).last()
    await card.getByRole('button', { name: 'Delete' }).click()
    // The card asks "Delete?" in place; nothing is deleted until Yes.
    await expect(appPage.getByRole('heading', { name: 'Second qBittorrent', level: 4 })).toBeVisible()
    await card.getByRole('button', { name: 'Yes' }).click()
    await expect(appPage.getByRole('heading', { name: 'Second qBittorrent', level: 4 })).toHaveCount(0)
    await appPage.reload()
    await expect(appPage.getByRole('heading', { name: 'Mock qBittorrent', level: 4 })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Second qBittorrent', level: 4 })).toHaveCount(0)
    await expect(appPage.getByRole('heading', { name: 'Mock qBittorrent', level: 4 })).toBeVisible()
  })

  // Reproduced 3 times, evidence in /home/ubuntu/ux-evidence/client-type-overwrites-name.
  // The add form (ClientsTab.tsx, the type handler near line 706) sets the Name to the type's default on every type change.
  test.fixme('a name typed before choosing the client type is still there afterwards, #4791', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=clients')
    await appPage.getByRole('button', { name: '+ Add Client' }).click()
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('My seedbox')
    await appPage.getByRole('combobox', { name: 'Client Type' }).selectOption({ label: 'qBittorrent' })
    await expect(appPage.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('My seedbox')
  })

  test('a name and nothing else is refused with a message saying what is missing', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=clients')
    await appPage.getByRole('button', { name: '+ Add Client' }).click()
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('Half done')
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByText(/Host is required|Name and host are required/)).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Half done', level: 4 })).toHaveCount(0)
  })

  test('what was typed in the add form is still there after visiting another tab and coming back', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=clients')
    await appPage.getByRole('button', { name: '+ Add Client' }).click()
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('Typed before leaving')
    await appPage.getByRole('textbox', { name: 'Connection' }).fill('seedbox.example')

    await appPage.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'Indexers', exact: true }).click()
    await expect(appPage.getByRole('heading', { name: 'Indexers', level: 3 })).toBeVisible()
    await appPage.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'Download Clients', exact: true }).click()

    await expect(appPage.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('Typed before leaving')
    await expect(appPage.getByRole('textbox', { name: 'Connection' })).toHaveValue('seedbox.example')
  })

  test('cancelling the add form discards the draft', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=clients')
    await appPage.getByRole('button', { name: '+ Add Client' }).click()
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('Never saved')
    await appPage.getByRole('button', { name: 'Cancel' }).click()
    await appPage.getByRole('button', { name: '+ Add Client' }).click()
    await expect(appPage.getByRole('textbox', { name: 'Name', exact: true })).not.toHaveValue('Never saved')
  })

  test('a test against a port nothing listens on fails with a visible reason', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'the connection test is expected to fail', status: 502, url: '/api/v1/downloadclient/test' })
    await gotoApp(appPage, '/settings?tab=clients')
    await appPage.getByRole('button', { name: '+ Add Client' }).click()
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('Dead end')
    await appPage.getByRole('combobox', { name: 'Client Type' }).selectOption({ label: 'qBittorrent' })
    await appPage.getByRole('textbox', { name: 'Connection' }).fill('127.0.0.1')
    await appPage.getByRole('textbox', { name: 'Port' }).fill('9')
    await appPage.getByRole('button', { name: 'Test' }).last().click()
    await expect(appPage.getByText(/Test failed: could not reach qBittorrent at 127\.0\.0\.1:9 \(connection refused/).first()).toBeVisible()
  })
})

test.describe('indexers', () => {
  test.use({ scenario: 'with-clients' })

  test('adding a Torznab indexer that points at the mock, testing it and saving lists it', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/settings?tab=indexers')
    await appPage.getByRole('button', { name: '+ Add Indexer' }).click()
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('Second Torznab')
    await appPage.getByRole('combobox', { name: 'Indexer Type' }).selectOption({ label: 'Torznab' })
    await appPage.getByRole('textbox', { name: 'URL' }).fill(`${instance.torznab!.url}/api`)
    await appPage.getByRole('textbox', { name: 'API Key' }).fill('not-a-real-key')
    await appPage.getByRole('button', { name: 'Test' }).last().click()
    await expect(appPage.getByText(/Connected/)).toBeVisible()
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('heading', { name: 'Second Torznab', level: 4 })).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('heading', { name: 'Second Torznab', level: 4 })).toBeVisible()
  })

  test('adding an indexer with the same URL as an existing one is refused with a message', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the server refuses a second indexer with the same URL', status: 409, url: '/api/v1/indexer' })
    await gotoApp(appPage, '/settings?tab=indexers')
    await appPage.getByRole('button', { name: '+ Add Indexer' }).click()
    await appPage.getByRole('textbox', { name: 'Name', exact: true }).fill('Same again')
    await appPage.getByRole('combobox', { name: 'Indexer Type' }).selectOption({ label: 'Torznab' })
    await appPage.getByRole('textbox', { name: 'URL' }).fill(instance.torznab!.url)
    await appPage.getByRole('textbox', { name: 'API Key' }).fill('not-a-real-key')
    await appPage.getByRole('button', { name: 'Save' }).click()
    await expect(appPage.getByRole('alert').filter({ hasText: 'indexer with this URL already exists' })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Same again', level: 4 })).toHaveCount(0)
  })

  test('disabling an indexer with its switch is still disabled after a reload', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=indexers')
    const toggle = appPage.getByRole('switch').first()
    await expect(toggle).toBeChecked()
    await toggle.click()
    await expect(toggle).not.toBeChecked()
    await appPage.reload()
    await expect(appPage.getByRole('switch').first()).not.toBeChecked()
  })
})

test.describe('root folders', () => {
  test('adding a folder that exists lists it, and it is still listed after a reload', async ({ appPage, instance }) => {
    const folder = path.join(instance.dir, 'second-library')
    fs.mkdirSync(folder, { recursive: true })
    await gotoApp(appPage, '/settings?tab=rootfolders')
    await expect(appPage.getByRole('button', { name: 'Add Folder' })).toBeDisabled()
    await appPage.getByRole('textbox', { name: '/data/books' }).fill(folder)
    await appPage.getByRole('button', { name: 'Add Folder' }).click()
    await expect(appPage.getByText(folder).first()).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByText(folder).first()).toBeVisible()
  })

  test('a folder that does not exist is refused with a message and not listed', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the server refuses a folder that is not there', status: 400, url: '/api/v1/rootfolder' })
    const folder = path.join(instance.dir, 'not-there')
    await gotoApp(appPage, '/settings?tab=rootfolders')
    await appPage.getByRole('textbox', { name: '/data/books' }).fill(folder)
    await appPage.getByRole('button', { name: 'Add Folder' }).click()
    await expect(appPage.getByText(/Failed to add folder|does not exist|not found|cannot/i).first()).toBeVisible()
    await expect(appPage.getByText(folder, { exact: true })).toHaveCount(0)
  })
})

test.describe('backup', () => {
  test('creating a backup with a label says so and lists it, and nothing is restored', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=logs')
    await appPage.getByRole('textbox', { name: 'Label (optional)' }).fill('before-the-test')
    // The app reports the result with a browser alert.
    const alert = appPage.waitForEvent('dialog')
    await appPage.getByRole('button', { name: 'Create Backup' }).click()
    const dialog = await alert
    expect(dialog.type()).toBe('alert')
    expect(dialog.message()).toContain('Backup created:')
    expect(dialog.message()).toContain('before-the-test')
    await dialog.accept()
    await expect(appPage.getByText('Existing backups:')).toBeVisible()
    await expect(appPage.getByText(/before-the-test/).first()).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByText(/before-the-test/).first()).toBeVisible()
  })
})
