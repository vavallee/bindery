// Tests of the helpers themselves. A gate that cannot fail is worse than no
// gate, so each helper is shown a page that is broken in the way it guards
// against, and must say so. They run on the sign in page of an empty instance,
// which is the cheapest page there is (the setup page).
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import net from 'node:net'
import type { Page } from '@playwright/test'
import {
  test, expect, assertNoHorizontalScroll, assertA11y, startInstance, assertTouchTargets, tabThroughPage, loadAllowlist, Guard,
} from '../lib/index.ts'

test.use({ scenario: 'empty', user: 'anonymous' })

// The first run setup page: the sign in page of an instance with no account.
async function open(page: Page): Promise<void> {
  await page.goto('/setup')
  await page.getByRole('heading', { name: 'First-run setup' }).waitFor()
}

test.describe('the guard', () => {
  test('records a console error and an uncaught exception', async ({ appPage, guard }) => {
    await open(appPage)
    await appPage.evaluate(() => {
      console.error('boom')
      setTimeout(() => { throw new Error('thrown later') })
    })
    await expect.poll(() => guard.violations.length).toBe(2)
    expect(guard.violations.join('\n')).toContain('console.error')
    expect(guard.violations.join('\n')).toContain('thrown later')
    guard.violations.length = 0
  })

  test('blocks and records a request to another host', async ({ appPage, guard }) => {
    // A navigation is not subject to the page's connect-src, so this reaches the
    // guard's own block rather than the browser's.
    await appPage.goto('https://example.com/x').catch(() => undefined)
    expect(guard.violations.join('\n')).toContain('request to an external host: GET https://example.com/x')
    guard.violations.length = 0
  })

  test('the page policy also refuses a script request to another host, and the guard reports it', async ({ appPage, guard }) => {
    await open(appPage)
    const outcome = await appPage.evaluate(() => fetch('https://example.com/x').then(() => 'reached', () => 'blocked'))
    expect(outcome).toBe('blocked')
    expect(guard.violations.join('\n')).toContain('https://example.com/x')
    guard.violations.length = 0
  })

  test('records an API error unless the test allows it, and an allowance needs a reason', async ({ appPage, guard }) => {
    await open(appPage)
    await appPage.evaluate(() => fetch('/api/v1/author/999999'))
    await expect.poll(() => guard.violations.length).toBe(1)
    expect(guard.violations[0]).toMatch(/^(401|404) from GET .*\/api\/v1\/author\/999999$/)
    guard.violations.length = 0

    guard.allowResponse({ reason: 'the test asks for a missing author', url: '/api/v1/author/999999' })
    await appPage.evaluate(() => fetch('/api/v1/author/999999'))
    await appPage.evaluate(() => fetch('/api/v1/health'))
    expect(guard.violations).toEqual([])
    expect(() => guard.allowResponse({ reason: '' })).toThrow('needs a reason')
    expect(() => new Guard().allowConsole({ reason: '', message: 'x' })).toThrow('needs a reason')
  })
})

test('a dropped request is a violation unless the test allows it', async ({ appPage, guard }) => {
  await open(appPage)
  await appPage.route('**/api/v1/health', route => route.abort('connectionreset'))
  await appPage.evaluate(() => fetch('/api/v1/health').catch(() => undefined))
  await expect.poll(() => guard.violations.length).toBe(1)
  expect(guard.violations[0]).toMatch(/request failed: GET .*\/api\/v1\/health/)
  guard.violations.length = 0

  guard.allowRequestFailed({ reason: 'the test drops the connection', url: '/api/v1/health', error: 'CONNECTION_RESET' })
  await appPage.evaluate(() => fetch('/api/v1/health').catch(() => undefined))
  await appPage.evaluate(() => fetch('/api/v1/health').catch(() => undefined))
  expect(guard.violations).toEqual([])
  expect(() => guard.allowRequestFailed({ reason: '' })).toThrow('needs a reason')
})

test('a theme chosen in the page survives a reload; the option only sets the first one', async ({ appPage }) => {
  await open(appPage)
  expect(await appPage.evaluate(() => localStorage.getItem('bindery.theme'))).toBe('light')
  await appPage.evaluate(() => localStorage.setItem('bindery.theme', 'dark'))
  await appPage.reload()
  expect(await appPage.evaluate(() => localStorage.getItem('bindery.theme'))).toBe('dark')
})

test('assertNoHorizontalScroll fails on a page wider than the window and names the culprit', async ({ appPage }) => {
  await open(appPage)
  await assertNoHorizontalScroll(appPage)
  await appPage.evaluate(() => {
    const wide = document.createElement('div')
    wide.id = 'too-wide'
    wide.style.cssText = 'width:5000px;height:10px'
    document.body.append(wide)
  })
  await expect(assertNoHorizontalScroll(appPage)).rejects.toThrow(/scrolls sideways.*div#too-wide/s)
})

test.describe('assertA11y', () => {
  test('passes the setup page', async ({ appPage }) => {
    await open(appPage)
    await assertA11y(appPage)
  })

  test('fails on an image with no text alternative, and the allowlist can excuse it', async ({ appPage }) => {
    await open(appPage)
    await appPage.evaluate(() => {
      document.body.insertAdjacentHTML('beforeend', '<img id="bad" src="data:image/gif;base64,R0lGODlhAQABAAAAACw=">')
    })
    await expect(assertA11y(appPage)).rejects.toThrow(/image-alt/)
    await expect(assertA11y(appPage, { exclude: ['#bad'] })).resolves.toBeUndefined()
  })

  test('refuses an allowlist entry with no reason or no issue number', () => {
    const file = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'allow-')), 'a.json')
    fs.writeFileSync(file, JSON.stringify({ entries: [{ rule: 'color-contrast', reason: 'later', issue: 0 }] }))
    expect(() => loadAllowlist(file)).toThrow(/reason and an issue number/)
    fs.writeFileSync(file, JSON.stringify({ entries: [{ rule: 'color-contrast', reason: '', issue: 12 }] }))
    expect(() => loadAllowlist(file)).toThrow(/reason and an issue number/)
    fs.writeFileSync(file, JSON.stringify({ entries: [{ rule: 'color-contrast', reason: 'tracked', issue: 12 }] }))
    expect(loadAllowlist(file)).toHaveLength(1)
    expect(loadAllowlist()).toEqual([]) // the committed allowlist is valid
  })
})

test.describe('assertTouchTargets', () => {
  test('fails on two tiny buttons side by side, passes when they are large or far apart', async ({ appPage }) => {
    await open(appPage)
    await appPage.evaluate(() => {
      document.body.insertAdjacentHTML('beforeend',
        '<div id="tiny" style="position:fixed;top:300px;left:20px"><button style="width:10px;height:10px;padding:0">a</button><button style="width:10px;height:10px;padding:0;margin-left:2px">b</button></div>')
    })
    await expect(assertTouchTargets(appPage, { within: '#tiny' })).rejects.toThrow(/smaller than 24x24/)

    await appPage.evaluate(() => {
      const box = document.getElementById('tiny')!
      box.innerHTML = '<button style="width:30px;height:30px">a</button><button style="width:30px;height:30px;margin-left:2px">b</button>'
    })
    await assertTouchTargets(appPage, { within: '#tiny' })

    await appPage.evaluate(() => {
      document.getElementById('tiny')!.innerHTML = '<button style="width:10px;height:10px;padding:0">a</button><button style="width:10px;height:10px;padding:0;margin-left:200px">b</button>'
    })
    // Spacing exception: each undersized control has 24 pixels of room around it.
    await assertTouchTargets(appPage, { within: '#tiny' })
  })

  test('a link inside a sentence is exempt', async ({ appPage }) => {
    await open(appPage)
    await appPage.evaluate(() => {
      document.body.insertAdjacentHTML('beforeend', '<p id="p" style="position:fixed;top:300px">Read the <a href="#a">docs</a> or the <a href="#b">faq</a> first.</p>')
    })
    await assertTouchTargets(appPage, { within: '#p' })
  })
})

test.describe('tabThroughPage', () => {
  test('walks the setup page', async ({ appPage }) => {
    await open(appPage)
    const stops = await tabThroughPage(appPage)
    expect(stops.length).toBeGreaterThan(2)
  })

  test('fails on a control with no focus indicator', async ({ appPage }) => {
    await open(appPage)
    await appPage.evaluate(() => {
      document.body.insertAdjacentHTML('afterbegin', '<style>#naked:focus{outline:none!important;box-shadow:none!important}</style><button id="naked">naked</button>')
    })
    await expect(tabThroughPage(appPage)).rejects.toThrow(/change nothing when focused.*naked/s)
  })

  test('fails on a focus trap', async ({ appPage }) => {
    await open(appPage)
    await appPage.evaluate(() => {
      document.body.insertAdjacentHTML('beforeend', '<button id="trap-a">a</button><button id="trap-b">b</button>')
      const a = document.getElementById('trap-a')!, b = document.getElementById('trap-b')!
      // Tab on b goes back to a, so focus never leaves.
      b.addEventListener('keydown', e => { if (e.key === 'Tab' && !e.shiftKey) { e.preventDefault(); a.focus() } })
      a.addEventListener('keydown', e => { if (e.key === 'Tab' && !e.shiftKey) { e.preventDefault(); b.focus() } })
    })
    await expect(tabThroughPage(appPage)).rejects.toThrow(/focus is trapped.*trap-/s)
  })
})

test('startInstance retries on a new port when the first one is taken', async () => {
  // Hold a port, and offer it as the first choice: the binary cannot bind it.
  const held = net.createServer()
  // The health poll connects to the held port and is never answered. close()
  // waits for those sockets, so destroy them.
  const sockets = new Set<net.Socket>()
  held.on('connection', s => { sockets.add(s); s.once('close', () => sockets.delete(s)) })
  await new Promise<void>(resolve => held.listen(0, '127.0.0.1', resolve))
  const taken = (held.address() as net.AddressInfo).port
  let asked = 0
  const instance = await startInstance('empty', { pickPort: async () => {
    asked++
    if (asked === 1) return taken
    return new Promise<number>(resolve => {
      const probe = net.createServer().listen(0, '127.0.0.1', () => {
        const { port } = probe.address() as net.AddressInfo
        probe.close(() => resolve(port))
      })
    })
  } })
  try {
    expect(asked).toBe(2)
    expect(instance.baseURL).not.toContain(`:${taken}`)
    expect((await fetch(`${instance.baseURL}/api/v1/health`)).ok).toBe(true)
  } finally {
    await instance.stop()
    for (const s of sockets) s.destroy()
    await new Promise(resolve => held.close(resolve))
  }
})
