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

// The Bridge URL, key and remap are a form with one Save button. Saving them
// as focus moved kept finding ways to put a key against the wrong address.
describe('Calibre Bridge connection form', () => {
  // Every PUT, and the means to answer each one.
  let puts: string[]
  let answer: Array<(ok: boolean) => void>
  let stored: { key: string; value: string }[]

  beforeEach(() => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    puts = []
    answer = []
    stored = [{ key: 'calibre.mode', value: 'plugin' }, { key: 'calibre.plugin_url', value: 'http://calibre:8099' }]
    vi.mocked(api.listSettings).mockImplementation(async () => stored as Awaited<ReturnType<typeof api.listSettings>>)
    vi.mocked(api.calibreImportStatus).mockResolvedValue({ running: false } as never)
    vi.mocked(api.calibreSyncStatus).mockResolvedValue({ running: false } as never)
    vi.mocked(api.calibreRuns).mockResolvedValue([])
    vi.mocked(api.calibreDeliverySummary).mockResolvedValue({ pending: 0, delivered: 0, failed: 0, skipped: 0, mode: 'plugin', target: {} } as never)
    vi.mocked(api.calibreDeliveries).mockResolvedValue({ items: [], total: 0 } as never)
    vi.mocked(api.testCalibre).mockResolvedValue({ ok: 'true', version: 'v1', message: 'plugin reachable' })
    vi.mocked(api.setSetting).mockImplementation((key, value) => {
      puts.push(`${key}=${value}`)
      return new Promise<never>((res, rej) => { answer.push(ok => ok ? res(undefined as never) : rej(new Error('refused by server'))) })
    })
  })

  const URL_PUT = 'calibre.plugin_url=http://other:8099'
  const KEY_PUT = 'calibre.plugin_api_key=new-key'
  const REMAP_PUT = 'calibre.push_path_remap=/books:/mnt'

  async function open() {
    const user = userEvent.setup()
    const view = render(<><SettingsToastHost /><CalibreTab /><button type="button">elsewhere</button></>)
    const url = await screen.findByDisplayValue('http://calibre:8099')
    const key = screen.getByPlaceholderText('plugin api key')
    const remap = screen.getByPlaceholderText('/books:/mnt/user/media/books')
    const test = screen.getByRole('button', { name: 'Test connection' })
    const save = screen.getByRole('button', { name: 'Save' })
    const outside = screen.getByRole('button', { name: 'elsewhere' })
    await settle()
    vi.mocked(api.testCalibre).mockClear()
    return { user, view, url, key, remap, test, save, outside }
  }
  type Form = Awaited<ReturnType<typeof open>>
  async function typeURL(f: Form, value = 'http://other:8099') {
    await f.user.clear(f.url)
    if (value) await f.user.type(f.url, value)
  }
  async function typeAll(f: Form) {
    await typeURL(f)
    await f.user.type(f.key, 'new-key')
    await f.user.type(f.remap, '/books:/mnt')
  }
  const reply = async (ok: boolean) => { await act(async () => { answer.shift()!(ok) }); await settle() }
  const unsaved = () => screen.queryByText(/Nothing here is saved until you press Save/)

  it('saves nothing as focus moves, on a label or hint click, on window blur, or on leaving', async () => {
    const f = await open()
    await typeAll(f)
    await f.user.tab({ shift: true })
    await f.user.tab({ shift: true })
    await f.user.tab()
    await f.user.tab()
    await f.user.tab() // Cancel
    await f.user.tab()
    expect(f.test).toHaveFocus()
    await f.user.click(screen.getByText(/Base URL of the Bindery Bridge/))
    await f.user.click(f.key)
    await f.user.click(screen.getByText('API key', { selector: 'label' }))
    fireEvent.blur(window)
    fireEvent.blur(f.key)
    await f.user.click(f.outside)
    f.view.unmount()
    await settle()
    expect(puts).toEqual([])
    expect(api.testCalibre).not.toHaveBeenCalled()
  })

  it('saves nothing after a failed test, Escape, or leaving, until Save', async () => {
    vi.mocked(api.testCalibre).mockRejectedValue(new Error('401 from the bridge'))
    const f = await open()
    await typeAll(f)
    await f.user.click(f.test)
    await screen.findByText(/The saved key was not changed/)
    expect(screen.getByText(/The saved URL was not changed/)).toBeInTheDocument()
    expect(screen.getByText(/typed push path remap is not saved/)).toBeInTheDocument()
    expect(api.testCalibre).toHaveBeenLastCalledWith({ pluginUrl: 'http://other:8099', apiKey: 'new-key' })
    await f.user.click(f.url)
    await f.user.keyboard('{Escape}')
    await f.user.click(f.outside)
    await settle()
    expect(puts).toEqual([])
    expect(unsaved()).toBeInTheDocument()
  })

  it.each(['url', 'key', 'remap', 'button'] as const)('Save from the %s sends the URL, then the key, then the remap, one at a time', async from => {
    const f = await open()
    await typeAll(f)
    if (from === 'button') await f.user.click(f.save)
    else { await f.user.click(f[from]); await f.user.keyboard('{Enter}') }
    await settle()
    expect(puts).toEqual([URL_PUT])
    await reply(true)
    expect(puts).toEqual([URL_PUT, KEY_PUT])
    await reply(true)
    expect(puts).toEqual([URL_PUT, KEY_PUT, REMAP_PUT])
    await reply(true)
    expect(f.url).toHaveValue('http://other:8099')
    expect(f.key).toHaveValue('')
    expect(f.remap).toHaveValue('/books:/mnt')
    expect(unsaved()).not.toBeInTheDocument()
    expect(f.save).toBeDisabled()
  })

  it('sends only what changed, and probes after the save rather than while typing', async () => {
    const f = await open()
    expect(f.save).toBeDisabled()
    await f.user.type(f.key, 'new-key')
    expect(api.testCalibre).not.toHaveBeenCalled()
    expect(f.save).toBeEnabled()
    await f.user.click(f.save)
    await reply(true)
    expect(puts).toEqual([KEY_PUT])
    expect(api.testCalibre).toHaveBeenCalledTimes(1)
    expect(api.testCalibre).toHaveBeenCalledWith()
  })

  it('keeps what was typed and does not send the key when the URL save fails', async () => {
    const f = await open()
    await typeAll(f)
    await f.user.click(f.save)
    await reply(false)
    expect(puts).toEqual([URL_PUT])
    expect(screen.getByText('refused by server The API key was not sent.')).toBeInTheDocument()
    expect(f.url).toHaveValue('http://other:8099')
    expect(f.key).toHaveValue('new-key')
    expect(f.remap).toHaveValue('/books:/mnt')
    expect(f.save).toBeEnabled()
  })

  it('says the old key is gone when the URL saves and the new key does not', async () => {
    const f = await open()
    await typeAll(f)
    await f.user.click(f.save)
    await reply(true)
    await reply(false)
    expect(puts).toEqual([URL_PUT, KEY_PUT])
    expect(screen.getByText(/which removed the old key/)).toBeInTheDocument()
    expect(f.key).toHaveValue('new-key')
  })

  it('does not send the key when the tab is left and opened again while a failing URL save runs', async () => {
    const f = await open()
    await typeAll(f)
    await f.user.click(f.save)
    f.view.unmount()
    render(<CalibreTab />)
    await screen.findByDisplayValue('http://calibre:8099')
    await reply(false)
    expect(puts).toEqual([URL_PUT])
  })

  it('says before Save that a new URL needs the key again', async () => {
    const f = await open()
    await typeURL(f, 'http://calibre:8099/')
    expect(screen.queryByText(/Enter the key again/)).not.toBeInTheDocument()
    await typeURL(f)
    expect(screen.getByText(/Enter the key again before you press Save/)).toBeInTheDocument()
    await f.user.type(f.key, 'new-key')
    expect(screen.queryByText(/Enter the key again/)).not.toBeInTheDocument()
  })

  it('will not save a key with an emptied URL', async () => {
    const f = await open()
    await typeURL(f, '')
    await f.user.type(f.key, 'new-key')
    expect(screen.getByRole('alert')).toHaveTextContent('Enter a Plugin URL, or empty this box')
    expect(f.save).toBeDisabled()
    await f.user.keyboard('{Enter}')
    await settle()
    expect(puts).toEqual([])
  })

  it('will not send a typed key to the saved URL when the URL box is emptied', async () => {
    const f = await open()
    await typeURL(f, '')
    await f.user.type(f.key, 'new-key')
    expect(f.test).toBeDisabled()
    await f.user.click(f.test)
    await settle()
    expect(api.testCalibre).not.toHaveBeenCalled()
  })

  it('treats a failure with no message as a failure', async () => {
    vi.mocked(api.setSetting).mockImplementation(async (key, value) => {
      puts.push(`${key}=${value}`)
      throw new Error('')
    })
    const f = await open()
    await typeAll(f)
    await f.user.click(f.save)
    await settle()
    expect(puts).toEqual([URL_PUT])
    expect(screen.getByText('Save failed The API key was not sent.')).toBeInTheDocument()
    expect(f.key).toHaveValue('new-key')
  })

  it.each([
    ['the transport', [/transport\.pull/, /transport\.push/]],
    ['the mode', [/calibredb CLI/, /Calibre Bridge plugin/]],
  ])('drops what was typed when %s changes', async (_, away) => {
    const f = await open()
    await typeAll(f)
    vi.mocked(api.setSetting).mockImplementation(async (key, value) => { puts.push(`${key}=${value}`); return undefined as never })
    // There and back, so the same boxes are on screen again.
    for (const name of away) {
      await f.user.click(screen.getByRole('radio', { name }))
      await settle()
    }
    expect(screen.getByPlaceholderText('plugin api key')).toHaveValue('')
    expect(screen.getByDisplayValue('http://calibre:8099')).toBeInTheDocument()
    expect(unsaved()).not.toBeInTheDocument()
    expect(puts.join()).not.toContain('new-key')
  })

  it('warns about removing a saved key only when one is saved', async () => {
    vi.mocked(api.status).mockResolvedValue({ calibrePluginKeyConfigured: false } as Awaited<ReturnType<typeof api.status>>)
    const f = await open()
    await typeURL(f)
    expect(screen.queryByText(/removes the saved API key/)).not.toBeInTheDocument()
    await typeURL(f, '')
    expect(screen.queryByText(/removes the saved URL and its API key/)).not.toBeInTheDocument()
  })

  it('does not say an old key was removed when there was none', async () => {
    vi.mocked(api.status).mockResolvedValue({ calibrePluginKeyConfigured: false } as Awaited<ReturnType<typeof api.status>>)
    const f = await open()
    await typeAll(f)
    await f.user.click(f.save)
    await reply(true)
    await reply(false)
    expect(screen.getByText('refused by server')).toBeInTheDocument()
    expect(screen.queryByText(/removed the old key/)).not.toBeInTheDocument()
  })

  it('says what saving an empty URL removes, and then sends only that', async () => {
    const f = await open()
    await typeURL(f, '')
    expect(screen.getByText(/removes the saved URL and its API key/)).toBeInTheDocument()
    await f.user.click(f.save)
    await reply(true)
    expect(puts).toEqual(['calibre.plugin_url='])
  })

  it('submits once however often Save is asked for, and does not test meanwhile', async () => {
    const f = await open()
    await typeURL(f)
    await f.user.keyboard('{Enter}{Enter}')
    await f.user.click(f.save)
    await f.user.click(f.test)
    await settle()
    expect(puts).toEqual([URL_PUT])
    expect(f.save).toBeDisabled()
    expect(api.testCalibre).not.toHaveBeenCalled()
  })

  it('does not save while a test is running', async () => {
    vi.mocked(api.testCalibre).mockReturnValue(new Promise(() => {}))
    const f = await open()
    await typeURL(f)
    await f.user.click(f.test)
    expect(f.save).toBeDisabled()
    await f.user.click(f.url)
    await f.user.keyboard('{Enter}')
    await settle()
    expect(puts).toEqual([])
  })

  it('Cancel puts the saved values back', async () => {
    const f = await open()
    await typeAll(f)
    await f.user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(f.url).toHaveValue('http://calibre:8099')
    expect(f.key).toHaveValue('')
    expect(f.remap).toHaveValue('')
    expect(f.save).toBeDisabled()
    expect(puts).toEqual([])
  })

  it('says the saved key was not sent to a typed URL', async () => {
    vi.mocked(api.testCalibre).mockRejectedValue(Object.assign(new Error('401 from the bridge'), { body: { savedKeyWithheld: 'true' } }))
    const f = await open()
    await typeURL(f)
    await f.user.click(f.test)
    await screen.findByText(/The saved API key is only sent to the saved URL/)
    expect(api.testCalibre).toHaveBeenLastCalledWith({ pluginUrl: 'http://other:8099' })
    expect(puts).toEqual([])
  })

  it('in pull saves only the key typed after the switch', async () => {
    const f = await open()
    await typeAll(f)
    vi.mocked(api.setSetting).mockImplementation(async (key, value) => { puts.push(`${key}=${value}`); return undefined as never })
    await f.user.click(screen.getByRole('radio', { name: /settings\.calibre\.transport\.pull/ }))
    await settle()
    // The switch dropped what was typed for push.
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    await f.user.type(screen.getByPlaceholderText('plugin api key'), 'new-key')
    await f.user.click(screen.getByRole('button', { name: 'Save' }))
    await settle()
    expect(puts).toEqual(['calibre.plugin_transport=pull', KEY_PUT])
  })
})
