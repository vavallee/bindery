// v1.58.1 regressions about File Naming: an unset template reads as using the
// default, not as an error (#4740), and a template that renders empty for a
// book does not send its files beside the library (#4767, seen through the
// Rename files preview).
import { test, expect, gotoApp, assertA11y } from '../../lib/index.ts'
import { apiFor } from '../../lib/regressions.ts'
import fs from 'node:fs'
import path from 'node:path'

test.use({ scenario: 'populated' })

const BOOK_PLACEHOLDER = '{Author}/{Title} ({Year})/{Title} - {Author}.{ext}'
const AUDIO_PLACEHOLDER = '{Author}/{Title} ({Year})'

test.describe('an unset template', () => {
  test('reads as using the default, shows what the default produces, and is not an error', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    for (const placeholder of [BOOK_PLACEHOLDER, AUDIO_PLACEHOLDER]) {
      const input = appPage.getByPlaceholder(placeholder, { exact: true })
      await input.fill('')
      await input.blur()
    }
    await expect(appPage.getByText('Empty, so the default pattern is used:')).toHaveCount(2)
    await expect(appPage.getByText(/^Required/)).toHaveCount(0)
    await expect(appPage.getByRole('alert').filter({ hasText: /Enter at least one token/ })).toHaveCount(0)
    for (const placeholder of [BOOK_PLACEHOLDER, AUDIO_PLACEHOLDER]) {
      await expect(appPage.getByPlaceholder(placeholder, { exact: true })).not.toHaveAttribute('aria-invalid', 'true')
    }
    await assertA11y(appPage)
  })

  test('clearing a template goes back to the default and the empty value is saved', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    const input = appPage.getByPlaceholder(BOOK_PLACEHOLDER, { exact: true })
    await input.fill('{Author}/{Title}.{ext}')
    await input.blur()
    await expect(appPage.getByText(/Saved/).first()).toBeVisible()
    await input.fill('')
    await input.blur()
    await expect(appPage.getByText('Empty, so the default pattern is used:').first()).toBeVisible()
    await appPage.reload()
    await expect(appPage.getByPlaceholder(BOOK_PLACEHOLDER, { exact: true })).toHaveValue('')
    await expect(appPage.getByText('Empty, so the default pattern is used:').first()).toBeVisible()
    const api = await apiFor(appPage)
    const saved = await api.get('/setting/naming.bookTemplate').catch(() => ({ value: '' }))
    expect(saved?.value ?? '').toBe('')
  })

  test('a template of only spaces is still a mistake and is not saved', async ({ appPage }) => {
    await gotoApp(appPage, '/settings?tab=naming')
    const input = appPage.getByPlaceholder(BOOK_PLACEHOLDER, { exact: true })
    await input.fill('{Author}/{Title}.{ext}')
    await input.blur()
    await expect(appPage.getByText(/Saved/).first()).toBeVisible()
    await input.fill('   ')
    await input.blur()
    await expect(appPage.getByRole('alert').filter({ hasText: /Enter at least one token or path segment, or clear the field to use the default\./ })).toBeVisible()
    await expect(input).toHaveAttribute('aria-invalid', 'true')
    const api = await apiFor(appPage)
    expect((await api.get('/setting/naming.bookTemplate')).value).toBe('{Author}/{Title}.{ext}')
  })
})

test.describe('a template that renders empty for a book', () => {
  test('the audiobook Rename files preview stays inside the library', async ({ appPage, instance }) => {
    const api = await apiFor(appPage)
    // Parable of the Sower is an audiobook in no series, so {Series} renders nothing for it.
    await api.put('/setting/naming_template_audiobook', { value: '{Series}' })
    await gotoApp(appPage, `/book/${instance.manifest!.books['Parable of the Sower']}`)
    await appPage.getByRole('button', { name: 'More' }).last().click()
    await appPage.getByRole('menuitem', { name: 'Rename files' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Rename files' })
    await expect(dialog.getByText('Computing changes…')).toBeHidden()
    const library = path.join(instance.dir, 'library')
    const text = (await dialog.textContent()) ?? ''
    expect(text, 'no proposal beside the library root').not.toContain(`${library} (2)`)
    // Every absolute path the preview shows is inside the library.
    const paths = text.match(new RegExp(`${instance.dir.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}[^\\s]*`, 'g')) ?? []
    expect(paths.length).toBeGreaterThan(0)
    for (const p of paths) expect(p.startsWith(`${library}/`), p).toBe(true)
    await expect(dialog.getByText('Octavia E. Butler').first()).toBeVisible()
  })

  test('the ebook Rename files preview never names the root folder itself, even when its name has a dot', async ({ appPage, instance }) => {
    const api = await apiFor(appPage)
    const root = path.join(instance.dir, 'books.v2')
    fs.mkdirSync(root, { recursive: true })
    const folder = await api.post('/rootfolder', { path: root })
    const { authors, books } = instance.manifest!
    await api.put(`/author/${authors['Octavia E. Butler']}`, { rootFolderId: folder.id })
    await api.put('/setting/naming.bookTemplate', { value: '{Series}' })
    await gotoApp(appPage, `/book/${books['Kindred']}`)
    await appPage.getByRole('button', { name: 'More' }).last().click()
    await appPage.getByRole('menuitem', { name: 'Rename files' }).click()
    const dialog = appPage.getByRole('dialog', { name: 'Rename files' })
    await expect(dialog.getByText('Computing changes…')).toBeHidden()
    const text = (await dialog.textContent()) ?? ''
    // A proposal that is the root folder itself would end at books.v2 with no file name.
    expect(text).not.toMatch(/books\.v2(?![\w/])/)
    await expect(dialog.getByText(/Kindred/).first()).toBeVisible()
  })
})
