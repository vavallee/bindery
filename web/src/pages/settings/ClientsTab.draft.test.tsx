import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { useState } from 'react'
import { render, screen, fireEvent, act } from '@testing-library/react'
import ClientsTab from './ClientsTab'
import { loadClientDraft } from './clientDraft'
import { clearAllDrafts, unlockDrafts } from '../../util/draftStorage'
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
  // The tab renders here without an AuthProvider, so name the draft owner the
  // way a status check would.
  unlockDrafts('user:admin')
})
afterEach(() => { vi.useRealTimers(); vi.restoreAllMocks() })

const sab = { v: 2, owner: 'user:admin', type: 'sabnzbd', name: 'Draft', host: 'draft-host', port: '8080', useSSL: false, urlBase: '', category: 'books', categoryAudiobook: '', enabledForBooks: true, enabledForAudiobooks: true, priority: '0', pathRemap: '', removeOnImport: false }
const seed = (o: object = {}) => sessionStorage.setItem(KEY, JSON.stringify({ ...sab, ...o }))
const cancel = () => fireEvent.click(screen.getByRole('button', { name: 'common.cancel' }))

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

  it('stores nothing for a host or url base that carries a login', () => {
    render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'http://zuser9:zpass9@h' } })
    fireEvent.change(screen.getByPlaceholderText('/sabnzbd'), { target: { value: 'https://zuser8:zpass8@x/sab' } })
    flush()
    // Both fields are dropped, which leaves a fresh form: no draft at all.
    expect(sessionStorage.getItem(KEY)).toBeNull()
    fireEvent.change(screen.getByPlaceholderText('books'), { target: { value: 'audio' } })
    flush()
    const raw = sessionStorage.getItem(KEY) as string
    expect(raw).not.toMatch(/zuser|zpass/)
    expect(JSON.parse(raw)).toMatchObject({ host: '', urlBase: '', category: 'audio' })
    // The live form is not touched: only the stored copy loses the fields.
    expect(host().value).toBe('http://zuser9:zpass9@h')
  })

  it('does not save from the debounce timer once drafts are locked', () => {
    const view = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'internal-nas' } }) // timer pending
    clearAllDrafts() // the session ends: a 401, a logout, a signed out status
    flush()
    expect(sessionStorage.getItem(KEY)).toBeNull()
    fireEvent.change(host(), { target: { value: 'internal-nas-2' } })
    flush()
    expect(sessionStorage.getItem(KEY)).toBeNull()
    view.unmount()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('does not reopen for a draft that belongs to another user', () => {
    seed({ owner: 'user:alice' })
    render(<Harness initial={[]} />)
    expect(screen.queryByPlaceholderText('Host')).not.toBeInTheDocument()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('clears the draft on cancel and stays closed when you come back', () => {
    const view = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'x' } })
    flush()
    expect(sessionStorage.getItem(KEY)).not.toBeNull()
    cancel()
    view.unmount()
    expect(sessionStorage.getItem(KEY)).toBeNull()
    render(<Harness initial={[]} />)
    expect(screen.queryByPlaceholderText('Host')).not.toBeInTheDocument()
  })

  it('clears a stored draft after a successful save, even with a timer pending', async () => {
    const add = vi.spyOn(api, 'addDownloadClient').mockImplementation(async data => makeClient({ ...data, id: 99 }))
    const view = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'sab' } })
    flush()
    expect(sessionStorage.getItem(KEY)).not.toBeNull()
    fireEvent.change(host(), { target: { value: 'sab2' } }) // debounce timer now pending
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await act(async () => { await Promise.resolve() })
    expect(add).toHaveBeenCalled()
    flush()
    view.unmount()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('keeps the draft when save fails', async () => {
    vi.spyOn(api, 'addDownloadClient').mockRejectedValue(new Error('boom'))
    render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(host(), { target: { value: 'sab' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
    await act(async () => { await Promise.resolve() })
    flush()
    expect(JSON.parse(sessionStorage.getItem(KEY) as string).host).toBe('sab')
  })

  it.each([
    ['port', () => fireEvent.change(screen.getByPlaceholderText('Port'), { target: { value: '9999' } })],
    ['category', () => fireEvent.change(screen.getByPlaceholderText('books'), { target: { value: 'audio' } })],
  ])('keeps and reopens for a %s-only draft', (_n, edit) => {
    const view = render(<Harness initial={[]} />)
    openAdd()
    edit()
    view.unmount()
    expect(sessionStorage.getItem(KEY)).not.toBeNull()
    render(<Harness initial={[]} />)
    expect(screen.getByPlaceholderText('Host')).toBeInTheDocument()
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
    cancel()
    expect(() => view.unmount()).not.toThrow()
  })

  it('does not count a type change alone as a draft', () => {
    const view = render(<Harness initial={[]} />)
    openAdd()
    fireEvent.change(screen.getByLabelText('Client Type'), { target: { value: 'qbittorrent' } })
    flush()
    view.unmount()
    expect(sessionStorage.getItem(KEY)).toBeNull()
    render(<Harness initial={[]} />)
    expect(screen.queryByPlaceholderText('Host')).not.toBeInTheDocument()
  })

  it('does not seed the edit form from the draft', () => {
    const view = render(<Harness initial={[makeClient()]} />)
    seed() // a draft exists, but the add form is closed and only the edit form opens
    expect(screen.queryByPlaceholderText('Host')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    expect(screen.getAllByPlaceholderText('Host')).toHaveLength(1)
    expect(host().value).toBe('sabnzbd')
    expect(screen.queryByDisplayValue('draft-host')).not.toBeInTheDocument()
    view.unmount()
  })
})
