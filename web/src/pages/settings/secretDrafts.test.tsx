import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react'
import ApiKeysTab from './ApiKeysTab'
import CalibreTab from './CalibreTab'
import { SettingsToastHost } from './autoSave'
import { api } from '../../api/client'

// A click on Test or Clear blurs the box first. A tester typed a junk Hardcover
// token, clicked Test, and the blur had already replaced the working token.

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: unknown, opts?: Record<string, string>) => {
      if (typeof fallback !== 'string') return key
      return fallback.replace(/\{\{(\w+)\}\}/g, (_, k) => opts?.[k] ?? '')
    },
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
      status: vi.fn(),
      setSetting: vi.fn(),
      testHardcover: vi.fn(),
      testCalibre: vi.fn(),
      calibreImportStatus: vi.fn(),
      calibreSyncStatus: vi.fn(),
      calibreRuns: vi.fn(),
      calibreDeliverySummary: vi.fn(),
      calibreDeliveries: vi.fn(),
    },
  }
})

type Result = Awaited<ReturnType<typeof api.testHardcover>>
const passed = { ok: true, tokenConfigured: true, searchResults: 1, catalogOk: true } as Result
const refused = { ok: false, tokenConfigured: true, searchResults: 0, catalogOk: false, error: 'token rejected (HTTP 401)' } as Result

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.listSettings).mockResolvedValue([])
  vi.mocked(api.status).mockResolvedValue({ hardcoverTokenConfigured: true, googleBooksKeyConfigured: true } as Awaited<ReturnType<typeof api.status>>)
  vi.mocked(api.setSetting).mockResolvedValue(undefined as never)
  vi.mocked(api.testHardcover).mockResolvedValue(refused)
})

async function hardcover() {
  render(<><SettingsToastHost /><ApiKeysTab /></>)
  const input = await screen.findByPlaceholderText(/Saved token is hidden/)
  const test = screen.getByRole('button', { name: 'Test Hardcover API' })
  await waitFor(() => expect(test).not.toBeDisabled())
  const clear = screen.getByRole('button', { name: 'Clear Hardcover API token' })
  act(() => input.focus())
  fireEvent.change(input, { target: { value: 'typed-token' } })
  return { input, test, clear }
}

// What a browser does for a click: mousedown, then (unless prevented) focus
// moves to the button and the field blurs, then click.
function pointerClick(button: HTMLElement) {
  if (fireEvent.mouseDown(button)) act(() => button.focus())
  fireEvent.click(button)
}

describe('Hardcover token beside Test and Clear', () => {
  it('tests the typed token without saving it, and leaving the box after a failure does not save it', async () => {
    const { input, test } = await hardcover()
    pointerClick(test)
    await screen.findByText('token rejected (HTTP 401)')
    expect(api.testHardcover).toHaveBeenCalledWith('typed-token')
    expect(screen.getByText('The saved token was not changed.')).toBeInTheDocument()
    fireEvent.blur(input)
    expect(api.setSetting).not.toHaveBeenCalled()
    expect(input).toHaveValue('typed-token')
  })

  it('does not save when the keyboard moves focus to Test or Clear', async () => {
    const { input, test, clear } = await hardcover()
    fireEvent.blur(input, { relatedTarget: clear })
    fireEvent.blur(input, { relatedTarget: test })
    expect(api.setSetting).not.toHaveBeenCalled()
    // Anywhere else is still a commit.
    fireEvent.blur(input)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledTimes(1))
  })

  it('saves a token that passed once the box is left', async () => {
    vi.mocked(api.testHardcover).mockResolvedValue(passed)
    const { input, test } = await hardcover()
    pointerClick(test)
    await screen.findByText(/works but is not saved yet/)
    expect(api.setSetting).not.toHaveBeenCalled()
    fireEvent.blur(input)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', 'typed-token'))
  })

  it('still saves a refused token on Enter', async () => {
    const { input, test } = await hardcover()
    pointerClick(test)
    await screen.findByText('token rejected (HTTP 401)')
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', 'typed-token'))
  })

  it('tests the saved token when the box is empty', async () => {
    const { input, test } = await hardcover()
    fireEvent.change(input, { target: { value: '' } })
    pointerClick(test)
    await waitFor(() => expect(api.testHardcover).toHaveBeenCalledWith(undefined))
  })

  it('Clear sends only the clear, and confirms it', async () => {
    const { input, clear } = await hardcover()
    pointerClick(clear)
    await waitFor(() => expect(input).toHaveValue(''))
    expect(api.setSetting).toHaveBeenCalledTimes(1)
    expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', '')
    expect(await screen.findByTestId('settings-toast')).toHaveTextContent('Hardcover API Token cleared')
  })

  it('says why a refused Clear did not happen', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(api.setSetting).mockRejectedValue(new Error('switch the primary provider first'))
    const { clear } = await hardcover()
    pointerClick(clear)
    expect(await screen.findByText('switch the primary provider first')).toBeInTheDocument()
  })
})

describe('Google Books key', () => {
  it('shows it is configured and clears it with one request and a toast', async () => {
    render(<><SettingsToastHost /><ApiKeysTab /></>)
    const clear = await screen.findByRole('button', { name: 'Clear Google Books API key' })
    expect(screen.getByText('Key configured')).toBeInTheDocument()
    const input = screen.getByPlaceholderText(/Saved key is hidden/)
    act(() => input.focus())
    fireEvent.change(input, { target: { value: 'half-typed' } })
    vi.mocked(api.status).mockResolvedValue({ googleBooksKeyConfigured: false } as Awaited<ReturnType<typeof api.status>>)
    pointerClick(clear)
    await screen.findByText('No key configured')
    expect(api.setSetting).toHaveBeenCalledTimes(1)
    expect(api.setSetting).toHaveBeenCalledWith('googlebooks.apiKey', '')
    expect(screen.getByTestId('settings-toast')).toHaveTextContent('cleared')
    expect(input).toHaveValue('')
    expect(screen.queryByRole('button', { name: 'Clear Google Books API key' })).not.toBeInTheDocument()
  })
})

describe('Calibre Test connection', () => {
  beforeEach(() => {
    vi.mocked(api.listSettings).mockResolvedValue([
      { key: 'calibre.mode', value: 'plugin' },
      { key: 'calibre.plugin_url', value: 'http://calibre:8099' },
    ] as Awaited<ReturnType<typeof api.listSettings>>)
    vi.mocked(api.calibreImportStatus).mockResolvedValue({ running: false } as never)
    vi.mocked(api.calibreSyncStatus).mockResolvedValue({ running: false } as never)
    vi.mocked(api.calibreRuns).mockResolvedValue([])
    vi.mocked(api.calibreDeliverySummary).mockResolvedValue({ pending: 0, delivered: 0, failed: 0, skipped: 0, mode: 'plugin', target: {} } as never)
    vi.mocked(api.calibreDeliveries).mockResolvedValue({ items: [], total: 0 } as never)
    vi.mocked(api.testCalibre).mockRejectedValue(new Error('401 from the bridge'))
  })

  it('tries a typed API key without saving it', async () => {
    render(<CalibreTab />)
    const input = await screen.findByPlaceholderText('plugin api key')
    act(() => input.focus())
    fireEvent.change(input, { target: { value: 'typed-key' } })
    pointerClick(screen.getByRole('button', { name: 'Test connection' }))
    await screen.findByText('The saved key was not changed.')
    expect(api.testCalibre).toHaveBeenLastCalledWith('typed-key')
    fireEvent.blur(input)
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  it('waits for a URL save that the click on Test started', async () => {
    let release!: () => void
    vi.mocked(api.setSetting).mockImplementation(() => new Promise<never>(res => { release = () => res(undefined as never) }))
    render(<CalibreTab />)
    const input = await screen.findByDisplayValue('http://calibre:8099')
    await waitFor(() => expect(api.testCalibre).toHaveBeenCalled())
    fireEvent.change(input, { target: { value: 'http://other:8099' } })
    vi.mocked(api.testCalibre).mockClear()
    fireEvent.blur(input)
    // The silent reachability probe also runs on a URL change.
    const probes = vi.mocked(api.testCalibre).mock.calls.length
    fireEvent.click(screen.getByRole('button', { name: 'Test connection' }))
    await act(async () => {})
    expect(api.testCalibre).toHaveBeenCalledTimes(probes)
    await act(async () => { release() })
    await waitFor(() => expect(api.testCalibre).toHaveBeenCalledTimes(probes + 1))
  })
})
