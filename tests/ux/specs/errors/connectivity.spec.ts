// The connection drops while the app is open. The person must be told something
// plain, must not be left looking at stale data presented as current, and the
// app must work again when the connection returns, without a reload.
import { test, expect, gotoApp } from '../../lib/index.ts'
import { forgiveDroppedRequests, mainText } from '../../lib/errors.ts'

test.use({ scenario: 'populated' })

const known: Record<string, string> = {
  'saving a book change while offline says the connection is down in plain words and keeps the switch as it was':
    'a save while offline shows the browser text "Failed to fetch" in a red banner, #TBD',
  'a page opened while offline explains that it could not load and offers Retry that works after going back online':
    'opening a page whose code is not loaded yet while offline leaves a blank white screen, #TBD',
}
function check(title: string, body: Parameters<typeof test>[2]) {
  const reason = known[title]
  if (reason) test.fixme(title, { annotation: { type: 'defect', description: reason } }, body)
  else test(title, body)
}

/** What a browser prints for a dropped connection. A person should not have to read it. */
const RAW_NETWORK_TEXT = /Failed to fetch|NetworkError|TypeError|ERR_INTERNET_DISCONNECTED|Load failed/

test.afterEach(({ guard }) => forgiveDroppedRequests(guard, 'the test takes the browser offline on purpose'))

check('saving a book change while offline says the connection is down in plain words and keeps the switch as it was', async ({ appPage, context, instance }) => {
  await gotoApp(appPage, `/book/${instance.manifest!.books['Oathbringer']}`)
  const monitored = appPage.getByRole('switch', { name: 'Monitored' })
  await expect(monitored).toBeChecked()

  await context.setOffline(true)
  await monitored.click()

  await expect(appPage.getByRole('main').getByText(/offline|connection|network|reach|internet/i).first(), 'the page says the connection is the problem').toBeVisible()
  expect(await mainText(appPage), 'the browser error text is not shown to a person').not.toMatch(RAW_NETWORK_TEXT)
  await expect(monitored).toBeChecked()
})

check('a page opened while offline explains that it could not load and offers Retry that works after going back online', async ({ appPage, context }) => {
  await gotoApp(appPage, '/')
  await expect(appPage.getByText('11 authors')).toBeVisible()
  await context.setOffline(true)
  // Calendar has not been opened yet: its code and its data both have to come over the wire.
  await appPage.getByRole('banner').getByRole('link', { name: 'Calendar', exact: true }).click()

  await expect(appPage.getByRole('main')).toContainText(/could not|couldn.t|offline|connection|unable|failed to/i)
  expect(await mainText(appPage)).not.toMatch(RAW_NETWORK_TEXT)

  await context.setOffline(false)
  await appPage.getByRole('button', { name: /^retry/i }).first().click()
  await expect(appPage.getByRole('heading', { name: 'Calendar' })).toBeVisible()
})

check('the dashboard opens after the connection comes back, without reloading the page', async ({ appPage, context }) => {
  await gotoApp(appPage, '/')
  await context.setOffline(true)
  await appPage.getByRole('banner').getByRole('link', { name: 'Calendar', exact: true }).click()
  await context.setOffline(false)
  await appPage.getByRole('banner').getByRole('link', { name: 'Dashboard', exact: true }).click()
  await expect(appPage.getByText(/Health:/)).toBeVisible()
  await expect(appPage.getByRole('main')).not.toContainText(/could not load/i)
})
