// The same flows by keyboard alone and on a phone: signing in without a mouse,
// reaching an author and a settings tab on a small screen, and a very long
// title that must not push the page sideways.
import { test, expect, gotoApp, signOut, assertNoHorizontalScroll, viewport } from '../../lib/index.ts'
import { allowUnsetSettings } from '../../lib/flows.ts'

test.describe('by keyboard alone', () => {
  test.use({ user: 'anonymous' })

  test('the sign in page has the username focused, and typing, Tab, typing and Enter signs in', async ({ appPage, instance }) => {
    await appPage.goto('/login')
    await expect(appPage.getByLabel('Username')).toBeFocused()
    await appPage.keyboard.type(instance.admin.username)
    await appPage.keyboard.press('Tab')
    await expect(appPage.getByLabel('Password')).toBeFocused()
    await appPage.keyboard.type(instance.admin.password)
    await appPage.keyboard.press('Enter')
    await expect(appPage.getByRole('heading', { name: 'Authors', level: 2 })).toBeVisible()
  })

  test('Tab from the password field reaches Remember me and then the Sign in button', async ({ appPage }) => {
    await appPage.goto('/login')
    await appPage.getByLabel('Password').focus()
    await appPage.keyboard.press('Tab')
    await expect(appPage.getByRole('checkbox', { name: /Remember me/ })).toBeFocused()
    await appPage.keyboard.press('Tab')
    await expect(appPage.getByRole('button', { name: 'Sign in' })).toBeFocused()
  })
})

test.describe('signed in, by keyboard', () => {
  test('the add by hand form can be filled and submitted without the mouse', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).focus()
    await appPage.keyboard.press('Enter')
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: 'Add by hand' }).focus()
    await appPage.keyboard.press('Enter')
    await dialog.getByLabel('Title').focus()
    await appPage.keyboard.type('Keyboard Only Title')
    await dialog.getByLabel('Author', { exact: true }).focus()
    await appPage.keyboard.type('Key Board')
    await appPage.keyboard.press('Enter')
    await expect(dialog).toHaveCount(0)
    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).fill('Keyboard Only')
    await expect(appPage.getByRole('heading', { name: 'Keyboard Only Title', level: 3 })).toBeVisible()
  })

  test('Escape closes the removal question in the queue and keeps the item', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await appPage.getByRole('button', { name: 'Remove' }).first().focus()
    await appPage.keyboard.press('Enter')
    await expect(appPage.getByRole('dialog')).toBeVisible()
    await appPage.keyboard.press('Escape')
    await expect(appPage.getByRole('dialog')).toHaveCount(0)
    await expect(appPage.getByRole('heading', { name: /Wind\.and\.Truth/ })).toBeVisible()
  })
})

test.describe('on a phone', () => {
  test.use({ viewport: viewport('phone'), hasTouch: true, isMobile: true })

  test('signing out from the menu and back in works at phone width', async ({ appPage, instance }) => {
    await gotoApp(appPage, '/')
    await signOut(appPage)
    await appPage.getByLabel('Username').fill(instance.admin.username)
    await appPage.getByLabel('Password').fill(instance.admin.password)
    await appPage.getByRole('button', { name: 'Sign in' }).click()
    await expect(appPage.getByRole('heading', { name: 'Authors', level: 2 })).toBeVisible()
    await assertNoHorizontalScroll(appPage)
  })

  test('an author can be found by search and opened', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await appPage.getByRole('searchbox', { name: 'Search authors…' }).fill('Austen')
    await appPage.getByRole('link', { name: /^Jane Austen/ }).tap()
    await expect(appPage.getByRole('heading', { name: 'Jane Austen', level: 2 })).toBeVisible()
    await assertNoHorizontalScroll(appPage)
  })

  test('a settings tab can be reached and its form fits the screen', async ({ appPage }) => {
    await gotoApp(appPage, '/settings')
    await appPage.getByRole('combobox', { name: 'Settings section' }).selectOption({ label: 'Download Clients' })
    await expect(appPage.getByRole('heading', { name: 'Download Clients', level: 3 })).toBeVisible()
    await appPage.getByRole('button', { name: '+ Add Client' }).tap()
    await expect(appPage.getByRole('textbox', { name: 'Name', exact: true })).toBeVisible()
    await assertNoHorizontalScroll(appPage)
  })

  test('the queue fits and a long release name wraps instead of widening the page', async ({ appPage }) => {
    await gotoApp(appPage, '/queue')
    await expect(appPage.getByRole('heading', { name: /Extraordinarily/ })).toBeVisible()
    await assertNoHorizontalScroll(appPage)
  })
})

test.describe('very long text', () => {
  const LONG_TITLE = `Seventeen ${'very long words in a title that keeps on going '.repeat(4)}end`
  const LONG_AUTHOR = `Maximilian ${'Wolfgang '.repeat(10)}Featherstonehaugh`

  test('a 200 character title and a long author added by hand show in full on the book page without scrolling sideways', async ({ appPage, guard }) => {
    allowUnsetSettings(guard)
    await gotoApp(appPage, '/books')
    await appPage.getByRole('button', { name: 'Add Book' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('button', { name: 'Add by hand' }).click()
    await dialog.getByLabel('Title').fill(LONG_TITLE)
    await dialog.getByLabel('Author', { exact: true }).fill(LONG_AUTHOR)
    await dialog.getByRole('button', { name: 'Add book' }).click()
    await expect(dialog).toHaveCount(0)
    await appPage.getByRole('searchbox', { name: 'Search books or authors…' }).fill('Seventeen')
    await appPage.getByRole('link', { name: LONG_TITLE }).first().click()
    await expect(appPage.getByRole('heading', { name: LONG_TITLE, level: 2 })).toBeVisible()
    await assertNoHorizontalScroll(appPage)
  })
})
