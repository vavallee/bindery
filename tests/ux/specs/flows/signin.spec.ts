// Signing in and out, as a person does it: the sign in page, a wrong password,
// a deep link while signed out, a session that ends mid use, and a theme that
// survives a reload.
import { test, expect, gotoApp, signOut } from '../../lib/index.ts'
import { signInThroughPage, freshBrowser, personAs } from '../../lib/flows.ts'

test.describe('signed out', () => {
  test.use({ user: 'anonymous' })

  test('a wrong password says so, keeps the username and does not sign in', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the server refuses a wrong password', status: 401, url: '/api/v1/auth/login' })
    await appPage.goto('/login')
    await signInThroughPage(appPage, { username: instance.admin.username, password: 'not the password' })

    await expect(appPage.getByRole('alert').filter({ hasText: /\S/ })).toBeVisible()
    await expect(appPage).toHaveURL(/\/login$/)
    await expect(appPage.getByLabel('Username')).toHaveValue(instance.admin.username)
    await expect(appPage.getByRole('button', { name: 'Sign in' })).toBeEnabled()
  })

  test('an unknown username gets the same refusal as a wrong password', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the server refuses an unknown user', status: 401, url: '/api/v1/auth/login' })
    await appPage.goto('/login')
    await signInThroughPage(appPage, { username: instance.admin.username, password: 'not the password' })
    const wrongPassword = await appPage.getByRole('alert').filter({ hasText: /\S/ }).innerText()

    await appPage.getByLabel('Username').fill('nobody-by-this-name')
    await appPage.getByLabel('Password').fill(instance.admin.password)
    await appPage.getByRole('button', { name: 'Sign in' }).click()
    await expect(appPage.getByRole('alert')).toHaveText(wrongPassword)
  })

  test('a username of only spaces is refused before anything is sent', async ({ appPage, instance }) => {
    await appPage.goto('/login')
    await appPage.getByLabel('Username').fill('   ')
    await appPage.getByLabel('Password').fill(instance.admin.password)
    await appPage.getByRole('button', { name: 'Sign in' }).click()
    await expect(appPage.getByText('Username and password are required')).toBeVisible()
    await expect(appPage).toHaveURL(/\/login$/)
  })

  test('the right password opens the library and names who is signed in', async ({ appPage, instance }) => {
    await appPage.goto('/login')
    await signInThroughPage(appPage, instance.admin)

    await expect(appPage).toHaveURL(`${instance.baseURL}/`)
    await expect(appPage.getByRole('heading', { name: 'Authors', level: 2 })).toBeVisible()
    await expect(appPage.getByRole('button', { name: `Signed in as ${instance.admin.username}` })).toBeVisible()
  })

  test('pressing Enter in the password field signs in', async ({ appPage, instance }) => {
    await appPage.goto('/login')
    await appPage.getByLabel('Username').fill(instance.admin.username)
    await appPage.getByLabel('Password').fill(instance.admin.password)
    await appPage.getByLabel('Password').press('Enter')
    await expect(appPage.getByRole('heading', { name: 'Authors', level: 2 })).toBeVisible()
  })

  test('a signed out visit to a page sends you to sign in instead of showing the page', async ({ appPage, instance }) => {
    await appPage.goto('/queue')
    await expect(appPage).toHaveURL(`${instance.baseURL}/login`)
    await expect(appPage.getByRole('heading', { name: 'Sign in' })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Queue' })).toHaveCount(0)
  })

  test.fixme('after signing in from a deep link the app returns to the page that was asked for, #4790', async ({ appPage, instance }) => {
    // AuthGuard sends a signed out visit to /login without remembering where it
    // was going, and LoginPage navigates to / on success, so /queue is lost.
    await appPage.goto('/queue')
    await expect(appPage).toHaveURL(/\/login/)
    await signInThroughPage(appPage, instance.admin)
    await expect(appPage).toHaveURL(`${instance.baseURL}/queue`)
  })

  test('signing in at an address that was bookmarked while signed out still ends up somewhere usable', async ({ appPage, instance }) => {
    await appPage.goto('/books')
    await signInThroughPage(appPage, instance.admin)
    await expect(appPage.getByRole('navigation', { name: 'Library' })).toBeVisible()
    await expect(appPage.getByText('Page not found')).toHaveCount(0)
  })

  test('someone already signed in who opens the sign in page is sent to the library', async ({ browser, instance }) => {
    const page = await freshBrowser(browser, instance)
    await page.goto('/login')
    await signInThroughPage(page, instance.admin)
    await expect(page.getByRole('heading', { name: 'Authors', level: 2 })).toBeVisible()
    await page.goto('/login')
    await expect(page).toHaveURL(`${instance.baseURL}/`)
    await page.context().close()
  })
})

test.describe('signed in', () => {
  test('signing out lands on the sign in page and the back button does not reopen the library', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/')
    await signOut(appPage)
    await expect(appPage.getByRole('heading', { name: 'Sign in' })).toBeVisible()

    await appPage.goBack()
    await expect(appPage.getByRole('heading', { name: 'Sign in' })).toBeVisible()
    await expect(appPage.getByRole('heading', { name: 'Authors', level: 2 })).toHaveCount(0)
    await appPage.goto('/wanted')
    await expect(appPage).toHaveURL(`${instance.baseURL}/login`)
  })

  test('when the session ends while a page is open, the next click lands on sign in with no blank screen', async ({ appPage, instance, guard }) => {
    guard.allowResponse({ reason: 'the session was removed on purpose', status: 401, url: '/api/v1/' })
    guard.allowConsole({ reason: 'the app logs the unauthorized error it throws while it redirects to sign in', message: 'Error: unauthorized' })
    await gotoApp(appPage, '/')
    await expect(appPage.getByRole('heading', { name: 'Authors', level: 2 })).toBeVisible()

    await appPage.context().clearCookies()
    await appPage.getByRole('link', { name: 'Books', exact: true }).click()

    await expect(appPage).toHaveURL(`${instance.baseURL}/login`)
    await expect(appPage.getByRole('heading', { name: 'Sign in' })).toBeVisible()
    await expect(appPage.getByLabel('Username')).toBeVisible()
  })

  // These two use a browser of their own: the harness page sets the theme on
  // every load, which would hide whether the app remembers the person's choice.
  test('the theme chosen in settings is still there after a reload', async ({ browser, instance }) => {
    const page = await personAs(browser, instance, instance.admin)
    await gotoApp(page, '/settings')
    await page.getByRole('button', { name: 'Switch to dark mode' }).click()
    await expect(page.getByRole('button', { name: 'Switch to light mode' })).toBeVisible()
    await expect(page.locator('html')).toHaveClass(/dark/)

    await page.reload()
    await expect(page.getByRole('button', { name: 'Switch to light mode' })).toBeVisible()
    await expect(page.locator('html')).toHaveClass(/dark/)
    await page.context().close()
  })

  test('the chosen theme also shows on the sign in page after signing out', async ({ browser, instance }) => {
    const page = await personAs(browser, instance, instance.admin)
    await gotoApp(page, '/settings')
    await page.getByRole('button', { name: 'Switch to dark mode' }).click()
    await expect(page.locator('html')).toHaveClass(/dark/)
    await signOut(page)
    await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
    await expect(page.locator('html')).toHaveClass(/dark/)
    await page.context().close()
  })
})
