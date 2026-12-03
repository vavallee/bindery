import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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

// The keyboard: each focus() is one Tab, with the blur a browser sends.
const focus = (el: HTMLElement) => act(() => el.focus())
const settle = () => act(async () => { await new Promise(r => setTimeout(r, 0)) })

describe('Hardcover token box and buttons as one group', () => {
  const outside = () => screen.getByRole('link', { name: 'Create or copy a Hardcover API token' })

  it('saves once when Tab goes through the buttons and out', async () => {
    const { test, clear } = await hardcover()
    focus(clear)
    focus(test)
    expect(api.setSetting).not.toHaveBeenCalled()
    focus(outside())
    await settle()
    expect(api.setSetting).toHaveBeenCalledTimes(1)
    expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', 'typed-token')
  })

  it('tests before saving when Test is reached by Tab and pressed, and a failure stays unsaved on the way out', async () => {
    const { test, clear } = await hardcover()
    focus(clear)
    focus(test)
    fireEvent.click(test)
    await screen.findByText('token rejected (HTTP 401)')
    expect(api.testHardcover).toHaveBeenCalledWith('typed-token')
    focus(outside())
    await settle()
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  it('says only Enter saves once a test has failed', async () => {
    const { input, test } = await hardcover()
    expect(screen.getByTestId('commit-status')).toHaveTextContent('move on past it and its buttons')
    pointerClick(test)
    await screen.findByText('token rejected (HTTP 401)')
    expect(screen.getByTestId('commit-status')).toHaveTextContent('Only Enter in the box saves this text')
    fireEvent.change(input, { target: { value: 'another' } })
    expect(screen.getByTestId('commit-status')).toHaveTextContent('move on past it and its buttons')
  })

  it('does not save the typed text when a blur lands while Clear runs, or after it is refused', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    let refuse!: (e: Error) => void
    vi.mocked(api.setSetting).mockImplementationOnce(() => new Promise<never>((_, rej) => { refuse = rej }))
    const { input, clear } = await hardcover()
    pointerClick(clear)
    await settle()
    focus(outside())
    await act(async () => { refuse(new Error('switch the primary provider first')) })
    focus(input)
    focus(outside())
    await settle()
    expect(api.setSetting).toHaveBeenCalledTimes(1)
    expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', '')
    expect(input).toHaveValue('typed-token')
  })
})

describe('Google Books key', () => {
  async function google() {
    render(<><SettingsToastHost /><ApiKeysTab /></>)
    const clear = await screen.findByRole('button', { name: 'Clear Google Books API key' })
    const input = screen.getByPlaceholderText(/Saved key is hidden/)
    focus(input)
    fireEvent.change(input, { target: { value: 'half-typed' } })
    return { input, clear, outside: screen.getByRole('link', { name: 'Create or copy a Hardcover API token' }) }
  }

  it('saves once when Tab goes through Clear and out', async () => {
    const { clear, outside } = await google()
    focus(clear)
    expect(api.setSetting).not.toHaveBeenCalled()
    focus(outside)
    await settle()
    expect(api.setSetting).toHaveBeenCalledTimes(1)
    expect(api.setSetting).toHaveBeenCalledWith('googlebooks.apiKey', 'half-typed')
  })

  it('does not save the typed text after a refused Clear', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(api.setSetting).mockRejectedValueOnce(new Error('no'))
    const { input, clear, outside } = await google()
    pointerClick(clear)
    await screen.findByText('no')
    focus(input)
    focus(outside)
    await settle()
    expect(api.setSetting).toHaveBeenCalledTimes(1)
  })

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
    expect(api.testCalibre).toHaveBeenLastCalledWith({ apiKey: 'typed-key' })
    fireEvent.blur(input)
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  // The box showed the rejected URL as saved after it was hidden and shown.
  it('shows the stored URL again after a rejected one is hidden', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(api.setSetting).mockImplementation(async key => {
      if (key === 'calibre.plugin_url') throw new Error('bad url')
      return undefined as never
    })
    render(<CalibreTab />)
    const input = await screen.findByDisplayValue('http://calibre:8099')
    fireEvent.change(input, { target: { value: 'nonsense' } })
    fireEvent.blur(input)
    await screen.findByText('bad url')
    fireEvent.click(screen.getByRole('radio', { name: /settings\.calibre\.transport\.pull/ }))
    await settle()
    fireEvent.click(screen.getByRole('radio', { name: /settings\.calibre\.transport\.push/ }))
    expect(await screen.findByDisplayValue('http://calibre:8099')).toBeInTheDocument()
    expect(screen.queryByDisplayValue('nonsense')).not.toBeInTheDocument()
    expect(screen.queryByText('bad url')).not.toBeInTheDocument()
  })

  async function urlBox() {
    render(<CalibreTab />)
    const input = await screen.findByDisplayValue('http://calibre:8099')
    await settle()
    // The one silent probe of the saved pair.
    expect(api.testCalibre).toHaveBeenCalledTimes(1)
    vi.mocked(api.testCalibre).mockClear()
    focus(input)
    return input
  }
  const type = (input: HTMLElement, value: string) => {
    for (let n = 1; n <= value.length; n++) fireEvent.change(input, { target: { value: value.slice(0, n) } })
  }
  const testButton = () => screen.getByRole('button', { name: 'Test connection' })

  it('sends no test request while the URL or key is typed, and one after a URL is saved', async () => {
    const input = await urlBox()
    type(input, 'http://other:8099')
    type(screen.getByPlaceholderText('plugin api key'), 'abc')
    await settle()
    expect(api.testCalibre).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(api.testCalibre).toHaveBeenCalledTimes(1))
    expect(api.testCalibre).toHaveBeenCalledWith()
  })

  it('tests the typed URL from the button further down without saving it', async () => {
    const input = await urlBox()
    type(input, 'http://other:8099')
    pointerClick(testButton())
    await screen.findByText(/The saved URL was not changed/)
    expect(api.testCalibre).toHaveBeenCalledTimes(1)
    expect(api.testCalibre).toHaveBeenCalledWith({ pluginUrl: 'http://other:8099' })
    // Leaving the box after a failure does not save it either.
    fireEvent.blur(input)
    await settle()
    expect(api.setSetting).not.toHaveBeenCalled()
    expect(input).toHaveValue('http://other:8099')
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('calibre.plugin_url', 'http://other:8099'))
  })

  it('says the typed URL is not saved when it passes, and then lets a click away save it', async () => {
    vi.mocked(api.testCalibre).mockResolvedValue({ ok: 'true', version: 'v1', message: 'plugin reachable' })
    const input = await urlBox()
    type(input, 'http://other:8099')
    pointerClick(testButton())
    await screen.findByText(/The typed URL is not saved yet/)
    expect(api.setSetting).not.toHaveBeenCalled()
    fireEvent.blur(input)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('calibre.plugin_url', 'http://other:8099'))
  })

  it('says the saved key was not sent to the typed URL, then sends a typed URL and key together', async () => {
    vi.mocked(api.testCalibre).mockRejectedValue(Object.assign(new Error('401 from the bridge'), { body: { savedKeyWithheld: 'true' } }))
    const input = await urlBox()
    type(input, 'http://other:8099')
    pointerClick(testButton())
    await screen.findByText(/The saved API key is only sent to the saved URL/)
    const key = screen.getByPlaceholderText('plugin api key')
    act(() => key.focus())
    type(key, 'typed-key')
    pointerClick(testButton())
    await settle()
    expect(api.testCalibre).toHaveBeenLastCalledWith({ pluginUrl: 'http://other:8099', apiKey: 'typed-key' })
    expect(api.setSetting).not.toHaveBeenCalled()
  })

  it('does not save a tested URL when its field goes away', async () => {
    const input = await urlBox()
    type(input, 'http://other:8099')
    pointerClick(testButton())
    await screen.findByText(/The saved URL was not changed/)
    fireEvent.click(screen.getByRole('radio', { name: /settings\.calibre\.transport\.pull/ }))
    await settle()
    expect(vi.mocked(api.setSetting).mock.calls.map(c => c[0])).toEqual(['calibre.plugin_transport'])
  })

  it('tests a URL that failed to save as typed', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.mocked(api.setSetting).mockRejectedValue(new Error('bad url'))
    const input = await urlBox()
    type(input, 'nonsense')
    fireEvent.keyDown(input, { key: 'Enter' })
    await screen.findByText('bad url')
    pointerClick(testButton())
    await screen.findByText(/The saved URL was not changed/)
    expect(api.testCalibre).toHaveBeenLastCalledWith({ pluginUrl: 'nonsense' })
    expect(api.setSetting).toHaveBeenCalledTimes(1)
  })

  it('waits for a URL save already in flight before testing', async () => {
    let release!: () => void
    vi.mocked(api.setSetting).mockImplementation(() => new Promise<never>(res => { release = () => res(undefined as never) }))
    const input = await urlBox()
    type(input, 'http://other:8099')
    fireEvent.keyDown(input, { key: 'Enter' })
    pointerClick(testButton())
    await act(async () => {})
    expect(api.testCalibre).not.toHaveBeenCalled()
    await act(async () => { release() })
    // The probe of the newly saved URL and the Test itself, neither with a candidate.
    await waitFor(() => expect(api.testCalibre).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.testCalibre).mock.calls).toEqual([[], [undefined]])
  })
})

// The URL, the key it issued, the remap and Test are one draft. Leaving used to
// send the key alone, or both at once, and the URL save dropped the new key.
describe('Calibre connection fields save together', () => {
  // Every PUT, and whether it had answered when the next one was sent.
  let puts: string[]
  let answer: Array<(ok: boolean) => void>

  beforeEach(() => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    puts = []
    answer = []
    vi.mocked(api.listSettings).mockResolvedValue([
      { key: 'calibre.mode', value: 'plugin' },
      { key: 'calibre.plugin_url', value: 'http://calibre:8099' },
    ] as Awaited<ReturnType<typeof api.listSettings>>)
    vi.mocked(api.calibreImportStatus).mockResolvedValue({ running: false } as never)
    vi.mocked(api.calibreSyncStatus).mockResolvedValue({ running: false } as never)
    vi.mocked(api.calibreRuns).mockResolvedValue([])
    vi.mocked(api.calibreDeliverySummary).mockResolvedValue({ pending: 0, delivered: 0, failed: 0, skipped: 0, mode: 'plugin', target: {} } as never)
    vi.mocked(api.calibreDeliveries).mockResolvedValue({ items: [], total: 0 } as never)
    vi.mocked(api.testCalibre).mockResolvedValue({ ok: 'true', version: 'v1', message: 'plugin reachable' })
    vi.mocked(api.setSetting).mockImplementation((key, value) => {
      puts.push(`${key}=${value}`)
      return new Promise<never>((res, rej) => { answer.push(ok => ok ? res(undefined as never) : rej(new Error('bad url'))) })
    })
  })

  const URL_PUT = 'calibre.plugin_url=http://other:8099'
  const KEY_PUT = 'calibre.plugin_api_key=new-key'

  async function open() {
    const user = userEvent.setup()
    const view = render(<><CalibreTab /><button type="button">elsewhere</button></>)
    const url = await screen.findByDisplayValue('http://calibre:8099')
    const key = screen.getByPlaceholderText('plugin api key')
    const test = screen.getByRole('button', { name: 'Test connection' })
    const outside = screen.getByRole('button', { name: 'elsewhere' })
    await settle()
    vi.mocked(api.testCalibre).mockClear()
    return { user, view, url, key, test, outside }
  }
  async function typeBoth(o: Awaited<ReturnType<typeof open>>) {
    await o.user.clear(o.url)
    await o.user.type(o.url, 'http://other:8099')
    await o.user.tab()
    expect(o.key).toHaveFocus()
    await o.user.type(o.key, 'new-key')
  }
  const reply = async (ok: boolean) => { await act(async () => { answer.shift()!(ok) }); await settle() }
  // The URL goes first, and the key only after it has answered.
  async function expectUrlThenKey() {
    await settle()
    expect(puts).toEqual([URL_PUT])
    await reply(true)
    expect(puts).toEqual([URL_PUT, KEY_PUT])
    await reply(true)
  }

  it('Tab through URL, key, remap and Test, then Enter on Test, saves nothing', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.tab()
    await o.user.tab()
    expect(o.test).toHaveFocus()
    await o.user.keyboard('{Enter}')
    await settle()
    expect(api.testCalibre).toHaveBeenCalledWith({ pluginUrl: 'http://other:8099', apiKey: 'new-key' })
    expect(puts).toEqual([])
  })

  it('leaving from the key box after a passed test saves the URL then the key', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.click(o.test)
    expect(o.key).toHaveFocus()
    await settle()
    expect(puts).toEqual([])
    await o.user.click(o.outside)
    await expectUrlThenKey()
  })

  it('leaving from Test after a passed test saves the URL then the key', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.tab()
    await o.user.tab()
    await o.user.keyboard('{Enter}')
    await settle()
    await o.user.tab()
    expect(o.test).not.toHaveFocus()
    await expectUrlThenKey()
  })

  it('Enter in the key box saves the URL first', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.keyboard('{Enter}')
    await expectUrlThenKey()
  })

  it('never saves the key when the URL save fails, and says so', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.click(o.outside)
    await settle()
    await reply(false)
    expect(puts).toEqual([URL_PUT])
    expect(o.url).toHaveValue('http://other:8099')
    expect(o.key).toHaveValue('new-key')
    expect(screen.getAllByText(/The key is only saved once the Plugin URL is/).length).toBeGreaterThan(0)
    await o.user.click(o.key)
    await o.user.click(o.outside)
    await settle()
    expect(puts).toEqual([URL_PUT])
  })

  it('keeps the order when the page is left while the URL is saving', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.click(o.outside)
    await settle()
    o.view.unmount()
    await expectUrlThenKey()
  })

  it('does not send the key when the page is left and the URL then fails', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.click(o.outside)
    await settle()
    o.view.unmount()
    await reply(false)
    expect(puts).toEqual([URL_PUT])
  })

  it('saves neither when the page goes away with focus still inside', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.click(o.test)
    await settle()
    o.view.unmount()
    await settle()
    expect(puts).toEqual([])
  })

  it('does not save a corrected URL on leaving while the key that failed with it stays unsaved', async () => {
    vi.mocked(api.testCalibre).mockRejectedValue(new Error('401 from the bridge'))
    const o = await open()
    await typeBoth(o)
    await o.user.click(o.test)
    await settle()
    await o.user.click(o.url)
    await o.user.type(o.url, '9')
    await o.user.click(o.outside)
    await settle()
    expect(puts).toEqual([])
  })

  it('does not let a blur save the key once its typed URL is undone', async () => {
    const o = await open()
    await typeBoth(o)
    await o.user.tab({ shift: true })
    await o.user.keyboard('{Escape}')
    await o.user.click(o.outside)
    await settle()
    expect(puts).toEqual([])
  })
})
