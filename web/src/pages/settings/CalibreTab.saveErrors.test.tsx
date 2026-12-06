import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, act } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import CalibreTab from './CalibreTab'
import { SettingsToastHost } from './autoSave'
import { request, ApiError } from '../../api/core'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, fallback?: unknown) => (typeof fallback === 'string' ? fallback : key) }),
}))

// A reverse proxy's error page over HTTP/2: not JSON, and statusText is ''.
const proxyPage = (status: number) => new Response('<html>blocked</html>', { status, statusText: '' })
const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } })
const settle = () => act(async () => { await new Promise(r => setTimeout(r, 0)) })

// The real API client over a stubbed fetch: PUTs to failing answer with the page.
function serve(failing: string, status: number) {
  const puts: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
    const path = String(input)
    if (init?.method === 'PUT') {
      const key = decodeURIComponent(path.split('/').pop()!)
      puts.push(key)
      return key === failing ? proxyPage(status) : json({})
    }
    if (path.endsWith('/setting')) return json([{ key: 'calibre.mode', value: 'plugin' }, { key: 'calibre.plugin_url', value: 'http://calibre:8099' }])
    if (path.endsWith('/status')) return json({ running: false, calibrePluginKeyConfigured: true })
    if (path.includes('/runs')) return json([])
    return json({ pending: 0, delivered: 0, failed: 0, skipped: 0, mode: 'plugin', target: {}, items: [], total: 0 })
  }))
  return puts
}

async function save() {
  const user = userEvent.setup()
  render(<><SettingsToastHost /><CalibreTab /></>)
  const url = await screen.findByDisplayValue('http://calibre:8099')
  const key = screen.getByPlaceholderText('plugin api key')
  await user.clear(url)
  await user.type(url, 'http://other:8099')
  await user.type(key, 'new-key')
  await user.click(screen.getByRole('button', { name: 'Save' }))
  await settle()
  return { url, key }
}

describe('a failed save with no error text', () => {
  afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

  it('does not send the key after the URL is refused', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const puts = serve('calibre.plugin_url', 403)
    const { url, key } = await save()
    expect(puts).toEqual(['calibre.plugin_url'])
    expect(screen.getByText('HTTP 403 The API key was not sent.')).toBeInTheDocument()
    expect(url).toHaveValue('http://other:8099')
    expect(key).toHaveValue('new-key')
  })

  it('keeps the key when its save fails', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const puts = serve('calibre.plugin_api_key', 502)
    const { key } = await save()
    expect(puts).toEqual(['calibre.plugin_url', 'calibre.plugin_api_key'])
    expect(screen.getByText(/^HTTP 502 .*removed the old key/)).toBeInTheDocument()
    expect(key).toHaveValue('new-key')
    expect(screen.getByText(/Unsaved changes/)).toBeInTheDocument()
  })

  it.each([
    ['a body that is not JSON', '<html></html>'],
    ['JSON with neither error nor message', '{"detail":1}'],
    ['a null body', 'null'],
  ])('names the status for %s', async (_, body) => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(body, { status: 502, statusText: '' })))
    const err = await request('/setting/x', { method: 'PUT' }).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(ApiError)
    expect((err as ApiError).message).toBe('HTTP 502')
  })
})
