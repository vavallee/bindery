import type { Page } from '@playwright/test'

/**
 * Open a route and wait until the page has settled: the shell is there, the
 * network is quiet and the fonts are loaded. Playwright's own auto waiting
 * covers every action after this; use it for the first load of a route, where
 * "settled" has no single element to wait for.
 */
export async function gotoApp(page: Page, path: string): Promise<void> {
  await page.goto(path)
  await page.locator('main').waitFor()
  await page.waitForLoadState('networkidle')
  await page.evaluate(() => document.fonts.ready)
}

/**
 * Sign out through the interface: the account menu on a wide screen, the
 * hamburger menu on a narrow one. Resolves when the sign in page is showing.
 */
export async function signOut(page: Page): Promise<void> {
  const toggle = page.getByRole('button', { name: 'Toggle menu' })
  if (await toggle.isVisible()) {
    await toggle.click()
    await page.getByRole('button', { name: 'Sign out' }).click()
  } else {
    await page.getByRole('button', { name: /^Signed in as / }).click()
    await page.getByRole('menuitem', { name: 'Sign out' }).click()
  }
  await page.waitForURL(/\/login/)
}
