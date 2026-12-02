import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import GeneralTab from '../../test/allGeneralSections'
import { api } from '../../api/client'

vi.mock('../../components/ThemeToggle', () => ({ default: () => <button type="button">Theme</button> }))
vi.mock('../../components/LanguageSwitcher', () => ({ default: () => <select aria-label="Language" /> }))
vi.mock('../../auth/AuthContext', () => ({
  useAuth: () => ({
    status: { authenticated: true, username: 'admin', role: 'admin', mode: 'enabled', setupRequired: false },
    loading: false,
    isAdmin: true,
    refresh: vi.fn(),
    logout: vi.fn(),
  }),
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: unknown) => (typeof fallback === 'string' ? fallback : key),
    i18n: { changeLanguage: vi.fn() },
  }),
}))
vi.mock('../../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listSettings: vi.fn(),
      libraryScanStatus: vi.fn(),
      getStorage: vi.fn(),
      authConfig: vi.fn(),
      setSetting: vi.fn(),
    },
  }
})

beforeEach(() => {
  vi.mocked(api.listSettings).mockResolvedValue([
    { key: 'naming.bookTemplate', value: '{Author}/{Title}.{ext}', updatedAt: '' },
    { key: 'naming_template_audiobook', value: '{Author}/{Title}', updatedAt: '' },
    { key: 'naming.audiobook_file_template', value: '{Title}.{ext}', updatedAt: '' },
  ] as unknown as Awaited<ReturnType<typeof api.listSettings>>)
  vi.mocked(api.libraryScanStatus).mockRejectedValue(new Error('no scan'))
  vi.mocked(api.getStorage).mockRejectedValue(new Error('no storage'))
  vi.mocked(api.authConfig).mockRejectedValue(new Error('no auth cfg'))
  vi.mocked(api.setSetting).mockReset()
})

// #1668 and #4074: the File Naming fields have no Save button. They commit on
// blur or Enter and confirm it under the field. These assert that is wired end
// to end through GeneralTab, and that a failed save is reported as one.
describe('GeneralTab file-naming save confirmation', () => {
  it.each([
    ['{Author}/{Title}.{ext}', 'naming.bookTemplate', '{Title}.{ext}'],
    ['{Author}/{Title}', 'naming_template_audiobook', '{Title}'],
    ['{Title}.{ext}', 'naming.audiobook_file_template', '{Title} - Part {Part:3}.{ext}'],
  ])('confirms the save on the field holding %s', async (initial, key, next) => {
    vi.mocked(api.setSetting).mockResolvedValue(undefined as never)
    render(<GeneralTab />)

    const input = await screen.findByDisplayValue(initial)
    fireEvent.change(input, { target: { value: next } })
    expect(api.setSetting).not.toHaveBeenCalled()
    fireEvent.blur(input)

    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith(key, next))
    await waitFor(() => expect(screen.getByText('Saved ✓')).toBeInTheDocument())
  })

  it('reports a failed template save as an error and brings the saved template back', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(api.setSetting).mockRejectedValue(new Error('disk full'))
    render(<GeneralTab />)

    const input = await screen.findByDisplayValue('{Author}/{Title}.{ext}')
    fireEvent.change(input, { target: { value: '{Title}.{ext}' } })
    fireEvent.keyDown(input, { key: 'Enter' })

    await waitFor(() => expect(screen.getByText(/Not saved/)).toBeInTheDocument())
    expect(input).toHaveValue('{Author}/{Title}.{ext}')
    expect(screen.queryByText('Saved ✓')).not.toBeInTheDocument()
  })
})
