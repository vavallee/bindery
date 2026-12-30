// Two people on one install: an administrator who manages accounts and
// decides on requests, and a requester who browses and asks for books. Each
// test drives both through their own browser, as two real people would.
import { test, expect, gotoApp } from '../../lib/index.ts'
import { apiAs, personAs } from '../../lib/flows.ts'

const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

test.describe('managing users', () => {
  test('an admin creates a user, who can then sign in', async ({ appPage, browser, instance }) => {
    await gotoApp(appPage, '/users')
    await expect(appPage.getByRole('button', { name: 'Create User' })).toBeDisabled()
    await appPage.getByRole('textbox', { name: 'Username' }).fill('new-reader')
    await appPage.getByRole('textbox', { name: 'Password' }).fill('a long enough password')
    await appPage.getByRole('combobox', { name: 'Role', exact: true }).selectOption('requester')
    await appPage.getByRole('button', { name: 'Create User' }).click()
    await expect(appPage.getByRole('row', { name: /new-reader/ })).toBeVisible()
    await expect(appPage.getByRole('combobox', { name: 'Role for new-reader' })).toHaveValue('requester')
    await appPage.reload()
    await expect(appPage.getByRole('combobox', { name: 'Role for new-reader' })).toHaveValue('requester')

    const person = await personAs(browser, instance, { username: 'new-reader', password: 'a long enough password' })
    await expect(person.getByRole('button', { name: 'Signed in as new-reader' })).toBeVisible()
    // A requester has no administration pages.
    await expect(person.getByRole('link', { name: 'Settings' })).toHaveCount(0)
    await person.context().close()
  })

  test('a password that is too short is refused with a message and no user is created', async ({ appPage, guard }) => {
    guard.allowResponse({ reason: 'the server refuses a short password', status: 400, url: '/api/v1/auth/users' })
    await gotoApp(appPage, '/users')
    await appPage.getByRole('textbox', { name: 'Username' }).fill('short-pass')
    await appPage.getByRole('textbox', { name: 'Password' }).fill('short')
    await appPage.getByRole('button', { name: 'Create User' }).click()
    await expect(appPage.getByRole('alert').or(appPage.getByText(/Failed to create user|at least 8/))).toBeVisible()
    await expect(appPage.getByRole('row', { name: /short-pass/ })).toHaveCount(0)
  })

  test('an admin changes a requester into a user and the change survives a reload', async ({ appPage }) => {
    await gotoApp(appPage, '/users')
    const role = appPage.getByRole('combobox', { name: 'Role for requester' })
    await role.selectOption('user')
    await expect(role).toHaveValue('user')
    await appPage.reload()
    await expect(appPage.getByRole('combobox', { name: 'Role for requester' })).toHaveValue('user')
  })

  test('the account you are signed in with cannot be deleted from its own row', async ({ appPage }) => {
    await gotoApp(appPage, '/users')
    await expect(appPage.getByRole('row', { name: /^admin/ }).getByRole('button', { name: 'Delete' })).toBeDisabled()
  })

  test('deleting another user asks first, Cancel keeps them', async ({ appPage }) => {
    await gotoApp(appPage, '/users')
    await appPage.getByRole('row', { name: /^requester/ }).getByRole('button', { name: 'Delete' }).click()
    const dialog = appPage.getByRole('dialog')
    await expect(dialog.getByText(/requester/)).toBeVisible()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(appPage.getByRole('row', { name: /^requester/ })).toBeVisible()
  })

  test('confirming the delete removes only that user and they stay gone after a reload', async ({ appPage }) => {
    await gotoApp(appPage, '/users')
    await appPage.getByRole('row', { name: /^requester/ }).getByRole('button', { name: 'Delete' }).click()
    await appPage.getByRole('dialog').getByRole('button', { name: /^(Delete|Confirm)/ }).last().click()
    await expect(appPage.getByRole('row', { name: /^requester/ })).toHaveCount(0)
    await expect(appPage.getByRole('row', { name: /^admin/ })).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByRole('row', { name: /^admin/ })).toBeVisible()
    await expect(appPage.getByRole('row', { name: /^requester/ })).toHaveCount(0)
  })
})

test.describe('requests', () => {
  const AUTHOR = {
    id: 0, foreignAuthorId: 'OL999001A', authorName: 'Ada Lindgren-Ström', sortName: 'Lindgren-Ström, Ada',
    description: '', imageUrl: '', disambiguation: '', ratingsCount: 0, averageRating: 0, monitored: false,
  }

  test('a requester who asks for an author while the metadata provider cannot be reached is told so and nothing is requested', async ({ browser, instance }) => {
    const person = await personAs(browser, instance, instance.requester)
    await person.route('**/api/v1/search/author?*', route => route.fulfill(json([AUTHOR])))
    await person.route('**/api/v1/search/book?*', route => route.fulfill(json({ results: [], providers: { searched: ['openlibrary'], skipped: [], failed: [] } })))
    await person.goto('/request')
    const dialog = person.getByRole('dialog', { name: 'Add to library' })
    await dialog.getByRole('textbox').first().fill('Lindgren')
    await dialog.getByRole('button', { name: 'Search' }).click()
    await dialog.getByRole('button', { name: `Select ${AUTHOR.authorName}` }).click()
    await dialog.getByRole('button', { name: 'Request author' }).click()
    // The server looks the author up at the provider before it records the request.
    await expect(dialog.getByText('Could not look this author up right now. Try again shortly.')).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Request author' })).toBeEnabled()
    await expect(person).toHaveURL(/\/request$/)

    await person.goto('/my-requests')
    await expect(person.getByText(AUTHOR.authorName)).toHaveCount(0)
    await expect(person.getByText('The Requested Book')).toBeVisible()
    await person.context().close()
  })

  test('a declined request shows the requester the reason', async ({ appPage, browser, instance }) => {
    const person = await personAs(browser, instance, instance.requester)
    await person.goto('/my-requests')
    await expect(person.getByText('Waiting for an admin')).toBeVisible()

    await gotoApp(appPage, '/requests')
    await appPage.getByRole('button', { name: 'Decline request for The Requested Book' }).click()
    await appPage.getByLabel('Reason the requester will see (optional)').fill('We already have this under another name')
    await appPage.getByRole('button', { name: 'Decline', exact: true }).last().click()
    await expect(appPage.getByRole('button', { name: 'Decline request for The Requested Book' })).toHaveCount(0)
    await expect(appPage.getByText('No requests are waiting.')).toBeVisible()

    await person.reload()
    await expect(person.getByText('Declined')).toBeVisible()
    await expect(person.getByText('Reason: We already have this under another name')).toBeVisible()
    await expect(person.getByText('Waiting for an admin')).toHaveCount(0)
    await person.context().close()
  })

  test('a declined request is listed under Declined for the admin and no longer under Pending', async ({ appPage }) => {
    await gotoApp(appPage, '/requests')
    await appPage.getByRole('button', { name: 'Decline request for The Requested Book' }).click()
    await appPage.getByRole('button', { name: 'Decline', exact: true }).last().click()
    await appPage.getByRole('tab', { name: 'Declined' }).click()
    await expect(appPage.getByText('The Requested Book')).toBeVisible()
    await appPage.getByRole('tab', { name: 'Pending' }).click()
    await expect(appPage.getByText('The Requested Book')).toHaveCount(0)
  })

  test('the pending request the seed left is listed for the admin under Pending and in All, not under Approved', async ({ appPage }) => {
    await gotoApp(appPage, '/requests')
    await expect(appPage.getByText('The Requested Book')).toBeVisible()
    await appPage.getByRole('tab', { name: 'Approved' }).click()
    await expect(appPage.getByText('The Requested Book')).toHaveCount(0)
    await appPage.getByRole('tab', { name: 'All' }).click()
    await expect(appPage.getByText('The Requested Book')).toBeVisible()
  })

  test('approving a request opens a form with the choices an admin makes and Cancel leaves the request pending', async ({ appPage }) => {
    await gotoApp(appPage, '/requests')
    await appPage.getByRole('button', { name: 'Approve request for The Requested Book' }).click()
    await expect(appPage.getByRole('button', { name: 'Approve and add' })).toBeVisible()
    await appPage.getByRole('button', { name: 'Cancel' }).click()
    await expect(appPage.getByRole('button', { name: 'Approve request for The Requested Book' })).toBeVisible()
  })

  test('a requester can withdraw a request they made', async ({ browser, instance }) => {
    const person = await personAs(browser, instance, instance.requester)
    await person.goto('/my-requests')
    await expect(person.getByText('The Requested Book')).toBeVisible()
    await person.getByRole('button', { name: 'Withdraw request for The Requested Book' }).click()
    await expect(person.getByText('The Requested Book')).toHaveCount(0)
    await person.reload()
    await expect(person.getByText('You have not requested anything yet.')).toBeVisible()
    await person.context().close()
  })
})

test.describe('a requester', () => {
  test.use({ user: 'requester' })

  test('sees a read only library with no admin navigation', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    await expect(appPage.getByRole('heading', { name: 'Library', level: 2 })).toBeVisible()
    await expect(appPage.getByRole('link', { name: 'Settings' })).toHaveCount(0)
    await expect(appPage.getByRole('link', { name: 'Users' })).toHaveCount(0)
    await expect(appPage.getByRole('link', { name: 'Queue' })).toHaveCount(0)
  })

  for (const path of ['/settings', '/users', '/queue', '/requests', '/history']) {
    test(`opening ${path} leads back to the library with a page showing, not a blank screen`, async ({ appPage, instance }) => {
      await appPage.goto(path)
      await expect(appPage).toHaveURL(`${instance.baseURL}/`)
      await expect(appPage.getByRole('heading', { name: 'Library', level: 2 })).toBeVisible()
    })
  }

  test('the library search finds a book by title and says so when nothing matches', async ({ appPage }) => {
    await gotoApp(appPage, '/')
    const box = appPage.getByRole('searchbox', { name: 'Search the library' })
    await box.fill('Oathbringer')
    await box.press('Enter')
    await expect(appPage.getByText('Oathbringer').first()).toBeVisible()
    await box.fill('no such book anywhere')
    await box.press('Enter')
    await expect(appPage.getByText('Nothing in the library matches. Try requesting it.')).toBeVisible()
  })
})

test.describe('a user who is not an admin', () => {
  test('cannot open the users page and sees a clear message, not a blank screen', async ({ instance, browser }) => {
    const admin = await apiAs(instance)
    await admin.post('/auth/users', { username: 'plain-user', password: 'a long enough password', role: 'user' })
    await admin.dispose()
    const person = await personAs(browser, instance, { username: 'plain-user', password: 'a long enough password' })
    await person.goto('/users')
    await expect(person.getByRole('main')).not.toBeEmpty()
    await expect(person.getByRole('heading', { name: 'Users', level: 1 })).toHaveCount(0)
    await expect(person.getByText(/Page not found|Admin access required/)).toBeVisible()
    await person.context().close()
  })
})
