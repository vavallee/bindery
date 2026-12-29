// The empty scenario: a fresh install with no account, author, indexer or
// download client. A new user's first five minutes.
import { test, expect, assertNoHorizontalScroll, assertA11y, gotoApp, signOut, viewport } from '../lib/index.ts'

test.use({ scenario: 'empty' })

test('a fresh install sends every address to first run setup', async ({ appPage, instance }) => {
  await appPage.goto('/')
  await expect(appPage).toHaveURL(`${instance.baseURL}/setup`)
  await expect(appPage.getByRole('heading', { name: 'First-run setup' })).toBeVisible()
})

test('setup rejects a short password and a mismatch without creating an account', async ({ appPage }) => {
  await appPage.goto('/setup')
  await appPage.getByLabel('Username').fill('owner')
  await appPage.getByLabel('Password', { exact: true }).fill('short')
  await appPage.getByLabel('Confirm password').fill('short')
  await appPage.getByRole('button', { name: 'Create account' }).click()
  await expect(appPage.getByText('Password must be at least 8 characters')).toBeVisible()

  await appPage.getByLabel('Password', { exact: true }).fill('long enough 1')
  await appPage.getByLabel('Confirm password').fill('long enough 2')
  await appPage.getByRole('button', { name: 'Create account' }).click()
  await expect(appPage.getByText('Passwords do not match')).toBeVisible()
  await expect(appPage).toHaveURL(/\/setup$/)
})

for (const [name, theme] of [['phone', 'light'], ['desktop', 'dark']] as const) {
  test.describe(`on a ${name} in ${theme}`, () => {
    test.use({ theme, viewport: viewport(name) })

    test('the setup page fits and passes the accessibility scan', async ({ appPage }) => {
      await appPage.goto('/setup')
      await expect(appPage.getByRole('heading', { name: 'First-run setup' })).toBeVisible()
      await assertNoHorizontalScroll(appPage)
      await assertA11y(appPage)
    })
  })
}

test('creating the administrator signs in and shows the empty library with the setup prompts', async ({ appPage, instance }) => {
  await appPage.goto('/setup')
  await appPage.getByLabel('Username').fill(instance.admin.username)
  await appPage.getByLabel('Password', { exact: true }).fill(instance.admin.password)
  await appPage.getByLabel('Confirm password').fill(instance.admin.password)
  await appPage.getByRole('button', { name: 'Create account' }).click()

  await expect(appPage).not.toHaveURL(/\/setup/)
  await expect(appPage.getByRole('navigation').first()).toBeVisible()
  // No author yet: the page says how to add one instead of showing an empty grid.
  await expect(appPage.getByRole('button', { name: /add author/i }).first()).toBeVisible()
  await assertNoHorizontalScroll(appPage)
  await assertA11y(appPage)
})

test('after setup, signing out and back in works', async ({ appPage, instance }) => {
  await appPage.goto('/setup')
  await appPage.getByLabel('Username').fill(instance.admin.username)
  await appPage.getByLabel('Password', { exact: true }).fill(instance.admin.password)
  await appPage.getByLabel('Confirm password').fill(instance.admin.password)
  await appPage.getByRole('button', { name: 'Create account' }).click()
  await expect(appPage).not.toHaveURL(/\/setup/)

  await signOut(appPage)
  await appPage.getByLabel('Username').fill(instance.admin.username)
  await appPage.getByLabel('Password').fill(instance.admin.password)
  await appPage.getByRole('button', { name: /sign in/i }).click()
  await expect(appPage).not.toHaveURL(/\/login/)
  await gotoApp(appPage, '/settings')
  await expect(appPage.getByRole('heading', { name: 'Settings' }).first()).toBeVisible()
})
