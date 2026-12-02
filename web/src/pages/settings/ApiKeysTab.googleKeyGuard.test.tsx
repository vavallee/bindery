import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import ApiKeysTab from './ApiKeysTab'
import { api } from '../../api/client'

// The Google Books key is write-only (#2351), so it never comes back from
// listSettings and the field always renders empty. Saving from that empty
// field would overwrite the stored key with "", which the user cannot see
// happen: the running process keeps serving the old key until it restarts.
// The field commits on blur or Enter (#4074) and must therefore never send an
// empty value.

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
    api: { ...actual.api, listSettings: vi.fn(), status: vi.fn(), setSetting: vi.fn(), testHardcover: vi.fn() },
  }
})

beforeEach(() => {
  // Exactly what the server sends after #2351: the key is filtered out.
  vi.mocked(api.listSettings).mockResolvedValue([])
  vi.mocked(api.status).mockRejectedValue(new Error('no status'))
  vi.mocked(api.setSetting).mockReset()
  vi.mocked(api.setSetting).mockResolvedValue(undefined as never)
})

describe('Google Books API key field', () => {
  it('is never sent empty, so leaving the blank field does not wipe the stored key', async () => {
    render(<ApiKeysTab />)
    const input = await screen.findByPlaceholderText(/Saved key is hidden/i)

    fireEvent.focus(input)
    fireEvent.blur(input)
    fireEvent.keyDown(input, { key: 'Enter' })
    // Whitespace is not a key either.
    fireEvent.change(input, { target: { value: '   ' } })
    fireEvent.blur(input)
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  it('is saved on blur once a key is typed, and the box empties again', async () => {
    render(<ApiKeysTab />)
    const input = await screen.findByPlaceholderText(/Saved key is hidden/i)

    fireEvent.change(input, { target: { value: 'AIzaNEWKEY' } })
    expect(api.setSetting).not.toHaveBeenCalled()

    fireEvent.blur(input)
    await waitFor(() =>
      expect(api.setSetting).toHaveBeenCalledWith('googlebooks.apiKey', 'AIzaNEWKEY'),
    )
    await waitFor(() => expect(input).toHaveValue(''))
  })
})

describe('API key fields on mobile', () => {
  it('opt out of login autofill so the saved Bindery password is never filled in as a key', async () => {
    render(<ApiKeysTab />)
    const input = await screen.findByPlaceholderText(/Saved key is hidden/i)

    expect(input).toHaveAttribute('type', 'password')
    expect(input).toHaveAttribute('autocomplete', 'new-password')
    expect(input).toHaveAttribute('autocapitalize', 'none')
    expect(input).toHaveAttribute('autocorrect', 'off')
    expect(input).toHaveAttribute('spellcheck', 'false')
  })
})

describe('Hardcover token field (#4074)', () => {
  it('never sends a blank or whitespace token', async () => {
    render(<ApiKeysTab />)
    const input = await screen.findByPlaceholderText('Paste a Hardcover API token')
    fireEvent.change(input, { target: { value: '   ' } })
    fireEvent.blur(input)
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  it('makes Clear wait for a pending token save, then clears, and the cleared token is not saved again', async () => {
    vi.mocked(api.status).mockResolvedValue({ hardcoverTokenConfigured: true } as Awaited<ReturnType<typeof api.status>>)
    const release: (() => void)[] = []
    vi.mocked(api.setSetting).mockImplementation(() => new Promise<never>(res => { release.push(() => res(undefined as never)) }))
    render(<ApiKeysTab />)
    const input = await screen.findByPlaceholderText(/Saved token is hidden/)
    const clear = await screen.findByRole('button', { name: 'Clear Hardcover API token' })
    fireEvent.change(input, { target: { value: 'new-token' } })
    fireEvent.blur(input)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', 'new-token'))
    fireEvent.click(clear)
    // The clear has not been sent while the token save is pending.
    expect(api.setSetting).toHaveBeenCalledTimes(1)
    release[0]()
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledTimes(2))
    expect(api.setSetting).toHaveBeenLastCalledWith('hardcover.api_token', '')
    release[1]()
    await waitFor(() => expect(input).toHaveValue(''))
    fireEvent.blur(input)
    expect(api.setSetting).toHaveBeenCalledTimes(2)
  })

  it('lets a click on Test, which blurs the field, run after the token save finishes', async () => {
    vi.mocked(api.status).mockResolvedValue({ hardcoverTokenConfigured: true } as Awaited<ReturnType<typeof api.status>>)
    vi.mocked(api.testHardcover).mockResolvedValue({ ok: true, tokenConfigured: true, searchResults: 1, catalogOk: true } as Awaited<ReturnType<typeof api.testHardcover>>)
    let release!: () => void
    vi.mocked(api.setSetting).mockImplementation(() => new Promise<never>(res => { release = () => res(undefined as never) }))
    render(<ApiKeysTab />)
    const input = await screen.findByPlaceholderText(/Saved token is hidden/)
    const test = screen.getByRole('button', { name: 'Test Hardcover API' })
    await waitFor(() => expect(test).not.toBeDisabled())
    fireEvent.change(input, { target: { value: 'new-token' } })
    fireEvent.blur(input)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', 'new-token'))
    expect(test).not.toBeDisabled()
    fireEvent.click(test)
    expect(api.testHardcover).not.toHaveBeenCalled()
    release()
    await waitFor(() => expect(api.testHardcover).toHaveBeenCalledTimes(1))
  })
})
