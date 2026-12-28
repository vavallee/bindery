import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { useState } from 'react'
import { render, screen, fireEvent, act } from '@testing-library/react'
import ClientsTab from './ClientsTab'
import { loadClientDraft } from './clientDraft'
import { api, type DownloadClient } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: unknown) => typeof fallback === 'string' ? fallback : key,
    i18n: { changeLanguage: vi.fn() },
  }),
}))

vi.mock('../../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      updateDownloadClient: vi.fn(),
      deleteDownloadClient: vi.fn(),
      testDownloadClient: vi.fn(),
      testDownloadClientConfig: vi.fn(),
      diagnoseDownloadClient: vi.fn(),
    },
  }
})

function makeClient(overrides: Partial<DownloadClient> = {}): DownloadClient {
  return {
    id: 7,
    name: 'SABnzbd',
    type: 'sabnzbd',
    host: 'sabnzbd',
    port: 8080,
    // The API blanks both credentials and reports presence separately (#2213).
    apiKey: '',
    username: '',
    password: '',
    apiKeyConfigured: true,
    passwordConfigured: false,
    useSsl: false,
    urlBase: '',
    category: 'books',
    categoryAudiobook: '',
    pathRemap: '',
    enabled: true,
    priority: 0,
    enabledForBooks: true,
    enabledForAudiobooks: true,
    ...overrides,
  }
}

function Harness({ initial }: { initial: DownloadClient[] }) {
  const [clients, setClients] = useState(initial)
  return <ClientsTab clients={clients} setClients={setClients} />
}

const KEY = 'bindery.draft.downloadClient.add'
const host = () => screen.getByPlaceholderText('Host') as HTMLInputElement
const openAdd = () => fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
const flush = () => act(() => { vi.advanceTimersByTime(400) })

beforeEach(() => {
  vi.clearAllMocks()
  vi.useFakeTimers()
  sessionStorage.clear()
})
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks() })

describe('add download client draft (#4737)', () => {
  it('restores typed fields after unmount and remount, with credentials empty', () => {
    const first = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'my-nzb' } })
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'sekrit-key' } })
    first.unmount()

    render(<Harness initial={[]} />)
    expect(host().value).toBe('my-nzb')
    expect((screen.getByPlaceholderText('API Key') as HTMLInputElement).value).toBe('')
  })

  it('never writes a credential to storage', () => {
    render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(screen.getByLabelText('Client Type'), { target: { value: 'qbittorrent' } })
    fireEvent.change(host(), { target: { value: 'qbit' } })
    fireEvent.change(screen.getByPlaceholderText('Password'), { target: { value: 'pw-secret' } })
    flush()
    const raw = sessionStorage.getItem(KEY) as string
    expect(raw).toContain('qbit')
    expect(raw).not.toContain('pw-secret')
    expect(Object.keys(JSON.parse(raw)).join(',')).not.toMatch(/pass|key|token|secret|credential|user/i)
  })

  it('clears the draft on cancel', () => {
    const view = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'x' } })
    flush()
    expect(sessionStorage.getItem(KEY)).not.toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }))
    view.unmount()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('clears the draft after a successful save', async () => {
    vi.spyOn(api, 'addDownloadClient').mockImplementation(async data => makeClient({ ...data, id: 99 }))
    const view = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'sab' } })
    flush()
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await act(async () => { await Promise.resolve() })
    view.unmount()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('ignores corrupt JSON and an older shape', () => {
    sessionStorage.setItem(KEY, '{not json')
    expect(loadClientDraft()).toBeNull()
    sessionStorage.setItem(KEY, JSON.stringify({ name: 'old', host: 'old-host' }))
    expect(loadClientDraft()).toBeNull()
    render(<Harness initial={[]} />)
    expect(screen.queryByPlaceholderText('Host')).not.toBeInTheDocument()
    openAdd()
    expect(host().value).toBe('')
  })

  it('survives storage that throws', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked') })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('full') })
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(() => { throw new Error('blocked') })
    const view = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'x' } })
    flush()
    fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }))
    expect(() => view.unmount()).not.toThrow()
  })

  it('does not touch the edit form', () => {
    sessionStorage.setItem(KEY, JSON.stringify({ v: 1, type: 'sabnzbd', name: 'Draft', host: 'draft-host', port: '8080', useSSL: false, urlBase: '', category: 'books', categoryAudiobook: '', enabledForBooks: true, enabledForAudiobooks: true, priority: '0', pathRemap: '', removeOnImport: false }))
    render(<Harness initial={[makeClient()]} />)
    fireEvent.click(screen.getAllByRole('button', { name: 'common.edit' })[0])
    const hosts = screen.getAllByDisplayValue('sabnzbd')
    expect(hosts.length).toBeGreaterThan(0)
    expect(screen.queryByDisplayValue('draft-host')).toBeInTheDocument()
    expect(screen.getAllByPlaceholderText('Host')).toHaveLength(2)
  })
})
