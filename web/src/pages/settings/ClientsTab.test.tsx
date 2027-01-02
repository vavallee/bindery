import { describe, it, expect, vi, beforeEach } from 'vitest'
import { useState } from 'react'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import ClientsTab from './ClientsTab'
import { api, type DiagnoseResult, type DownloadClient } from '../../api/client'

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

function renderTab(initial: DownloadClient[]) {
  render(<Harness initial={initial} />)
}

function openEditForm() {
  fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
}

function save() {
  fireEvent.click(screen.getByRole('button', { name: 'common.save' }))
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.updateDownloadClient).mockImplementation(async (id, data) => makeClient({ ...data, id }))
  vi.mocked(api.testDownloadClientConfig).mockResolvedValue({ message: 'Connection verified' })
})

// #3240: the edit form's labels name their fields.
describe('download client edit form labels', () => {
  it('names the fields by their labels', () => {
    renderTab([makeClient()])
    openEditForm()
    expect(screen.getByLabelText('Name').tagName).toBe('INPUT')
    expect(screen.getByLabelText('Client Type').tagName).toBe('SELECT')
  })
})

describe('download client edit form credentials', () => {
  it('never seeds the credential field from the client', () => {
    renderTab([makeClient({ apiKeyConfigured: true })])
    openEditForm()

    const credential = screen.getByLabelText('settings.clients.apiKeyEditLabel') as HTMLInputElement
    expect(credential.value).toBe('')
    expect(credential.placeholder).toBe('••••••••')
    expect(screen.getByText('settings.clients.credentialKeepHint')).toBeInTheDocument()
  })

  it('says so when no credential is stored yet', () => {
    renderTab([makeClient({ apiKeyConfigured: false })])
    openEditForm()

    const credential = screen.getByLabelText('settings.clients.apiKeyEditLabel') as HTMLInputElement
    expect(credential.placeholder).toBe('API Key')
    expect(screen.getByText('settings.clients.credentialUnsetHint')).toBeInTheDocument()
  })

  it('omits the credential when the user leaves it blank', async () => {
    renderTab([makeClient()])
    openEditForm()
    fireEvent.change(screen.getByPlaceholderText('Name'), { target: { value: 'Renamed' } })
    save()

    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalled())
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload).not.toHaveProperty('apiKey')
    expect(payload).not.toHaveProperty('password')
    expect(payload.clearPassword).toBe(true)
    expect(payload.name).toBe('Renamed')
  })

  it('sends the typed credential when the user enters one', async () => {
    renderTab([makeClient()])
    openEditForm()
    fireEvent.change(screen.getByLabelText('settings.clients.apiKeyEditLabel'), { target: { value: 'rotated-key' } })
    save()

    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalled())
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload.apiKey).toBe('rotated-key')
    expect(payload.clearPassword).toBe(true)
    expect(payload).not.toHaveProperty('clearApiKey')
  })

  // The regression this guards: an empty string used to be how the form
  // dropped the credential it no longer needed. Under the write-only contract
  // an empty string means "keep", so a type switch that did not send the clear
  // flag would leave the old secret in the row.
  it('clears the abandoned API key when switching to a password client', async () => {
    renderTab([makeClient({ type: 'sabnzbd', apiKeyConfigured: true })])
    openEditForm()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'qbittorrent' } })
    fireEvent.change(screen.getByLabelText('settings.clients.passwordEditLabel'), { target: { value: 'qbit-pass' } })
    save()

    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalled())
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload.clearApiKey).toBe(true)
    expect(payload.password).toBe('qbit-pass')
    expect(payload).not.toHaveProperty('apiKey')
    expect(payload).not.toHaveProperty('clearPassword')
  })

  it('clears the abandoned password when switching to an API-key client', async () => {
    renderTab([makeClient({ type: 'qbittorrent', name: 'qBit', apiKeyConfigured: false, passwordConfigured: true })])
    openEditForm()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'sabnzbd' } })
    fireEvent.change(screen.getByLabelText('settings.clients.apiKeyEditLabel'), { target: { value: 'sab-key' } })
    save()

    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalled())
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload.clearPassword).toBe(true)
    expect(payload.apiKey).toBe('sab-key')
    expect(payload).not.toHaveProperty('password')
    expect(payload).not.toHaveProperty('clearApiKey')
  })

  // A type switch abandons the stored credential, so the field must stop
  // claiming there is one to keep.
  it('stops offering to keep the credential after a type switch', () => {
    renderTab([makeClient({ type: 'sabnzbd', apiKeyConfigured: true })])
    openEditForm()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'qbittorrent' } })

    const credential = screen.getByLabelText('settings.clients.passwordEditLabel') as HTMLInputElement
    expect(credential.placeholder).toBe('Password')
    expect(screen.getByText('settings.clients.credentialUnsetHint')).toBeInTheDocument()
  })

  // The backend fills a blank credential in from the saved row, but only when
  // the probe still points at that row's host, so the id has to travel with it.
  it('sends the saved client id with a config test', async () => {
    renderTab([makeClient()])
    openEditForm()
    // The client row has a Test button of its own; the form's is the later one.
    const testButtons = screen.getAllByRole('button', { name: 'common.test' })
    fireEvent.click(testButtons[testButtons.length - 1])

    await waitFor(() => expect(api.testDownloadClientConfig).toHaveBeenCalled())
    const [payload] = vi.mocked(api.testDownloadClientConfig).mock.calls[0]
    expect(payload.id).toBe(7)
    expect(payload).not.toHaveProperty('apiKey')
  })
})

describe('download client add form', () => {
  it('still sends the credential it collected', async () => {
    const addDownloadClient = vi.spyOn(api, 'addDownloadClient').mockImplementation(async data => makeClient({ ...data, id: 99 }))
    renderTab([])

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'sabnzbd' } })
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'fresh-key' } })
    save()

    await waitFor(() => expect(addDownloadClient).toHaveBeenCalled())
    expect(addDownloadClient.mock.calls[0][0]).toMatchObject({ apiKey: 'fresh-key', password: '' })
    addDownloadClient.mockRestore()
  })

  it('offers slskd with its port, an API key and the slskd hint', async () => {
    const addDownloadClient = vi.spyOn(api, 'addDownloadClient').mockImplementation(async data => makeClient({ ...data, id: 99 }))
    renderTab([])

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByLabelText('Client Type'), { target: { value: 'slskd' } })
    expect(screen.getByText('settings.clients.slskdHint')).toBeInTheDocument()
    expect(screen.queryByText('Category / Label')).not.toBeInTheDocument()
    expect(screen.queryByPlaceholderText('books')).not.toBeInTheDocument()
    expect(screen.queryByText('settings.clients.audiobookCategoryLabel')).not.toBeInTheDocument()
    expect((screen.getByPlaceholderText('Port') as HTMLInputElement).value).toBe('5030')
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'slskd' } })
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'slskd-key' } })
    save()

    await waitFor(() => expect(addDownloadClient).toHaveBeenCalled())
    expect(addDownloadClient.mock.calls[0][0]).toMatchObject({ type: 'slskd', port: 5030, apiKey: 'slskd-key', username: '', password: '', category: '', categoryAudiobook: '' })
    addDownloadClient.mockRestore()
  })
})

// #4791: choosing a Client Type used to replace whatever Name was typed.
describe('download client add form name', () => {
  const nameInput = () => screen.getByLabelText('Name') as HTMLInputElement
  const pickType = (type: string) => fireEvent.change(screen.getByLabelText('Client Type'), { target: { value: type } })
  const openForm = () => {
    renderTab([])
    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
  }

  it('keeps a name the person typed when the type changes', () => {
    openForm()
    fireEvent.change(nameInput(), { target: { value: 'Seedbox' } })
    pickType('qbittorrent')
    expect(nameInput().value).toBe('Seedbox')
    expect((screen.getByPlaceholderText('Port') as HTMLInputElement).value).toBe('8080')
  })

  it('follows the type while the name is still the default of the previous type', () => {
    openForm()
    expect(nameInput().value).toBe('SABnzbd')
    pickType('qbittorrent')
    expect(nameInput().value).toBe('qBittorrent')
    pickType('slskd')
    expect(nameInput().value).toBe('slskd')
  })

  it('fills the default when the name was cleared', () => {
    openForm()
    fireEvent.change(nameInput(), { target: { value: '' } })
    pickType('deluge')
    expect(nameInput().value).toBe('Deluge')
  })
})

function makeDiagnosis(overrides: Partial<DiagnoseResult> = {}): DiagnoseResult {
  return {
    clientType: 'qbittorrent',
    checks: [
      { code: 'connect', status: 'pass', message: 'Connected to qBittorrent.' },
      { code: 'local_path', status: 'fail', message: 'Bindery would look outside every folder.', fix: 'Add a path remap.' },
      { code: 'hardlinks', status: 'skipped', message: 'Skipped because an earlier check failed.' },
      { code: 'indexer_reach', status: 'unknown', message: 'Bindery cannot test indexer reach.', fix: 'Check the client network.' },
    ],
    paths: [{ clientPath: '/torrents/books', source: 'the category save path', remapRule: 'none', localPath: '/torrents/books' }],
    hardlinks: [],
    primaryFix: 'Add a path remap.',
    ...overrides,
  }
}

describe('download client diagnose', () => {
  it('runs for the saved client and shows the fix, the checklist and the paths inline', async () => {
    vi.mocked(api.diagnoseDownloadClient).mockResolvedValue(makeDiagnosis())
    renderTab([makeClient({ id: 7, type: 'qbittorrent' })])

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.diagnose.button' }))

    const panel = await screen.findByRole('region', { name: 'settings.clients.diagnose.heading' })
    expect(api.diagnoseDownloadClient).toHaveBeenCalledWith(7)
    expect(screen.getByRole('alert')).toHaveTextContent('Add a path remap.')
    expect(panel).toHaveTextContent('Bindery would look outside every folder.')
    expect(panel).toHaveTextContent('Bindery cannot test indexer reach.')
    expect(panel).toHaveTextContent('/torrents/books')

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.diagnose.close' }))
    expect(screen.queryByRole('region', { name: 'settings.clients.diagnose.heading' })).not.toBeInTheDocument()
  })

  it('says so when nothing needs fixing and lists hardlinks per library folder', async () => {
    vi.mocked(api.diagnoseDownloadClient).mockResolvedValue(makeDiagnosis({
      checks: [{ code: 'connect', status: 'pass', message: 'Connected.' }],
      primaryFix: '',
      hardlinks: [
        { downloadPath: '/downloads', root: '/books', result: 'yes', linkable: true },
        { downloadPath: '/downloads', root: '/audiobooks', result: 'no', linkable: false, reason: 'different filesystems' },
      ],
    }))
    renderTab([makeClient()])
    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.diagnose.button' }))

    expect(await screen.findByText('settings.clients.diagnose.allClear')).toBeInTheDocument()
    const table = screen.getByRole('table', { name: 'settings.clients.diagnose.hardlinksCaption' })
    expect(table).toHaveTextContent('/audiobooks')
    expect(table).toHaveTextContent('different filesystems')
  })

  it('shows an error when the request fails', async () => {
    vi.mocked(api.diagnoseDownloadClient).mockRejectedValue(new Error('boom'))
    renderTab([makeClient()])
    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.diagnose.button' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('settings.clients.diagnose.failed')
  })
})

describe('download client remove-on-import toggle', () => {
  it('is hidden for a usenet client, which always clears its own history', () => {
    renderTab([makeClient({ type: 'sabnzbd' })])
    openEditForm()

    expect(screen.queryByLabelText('settings.clients.removeOnImportLabel')).not.toBeInTheDocument()
  })

  it.each(['deluge', 'rtorrent'])('is hidden for %s, whose import path does not remove torrents', type => {
    renderTab([makeClient({ type })])
    openEditForm()

    expect(screen.queryByLabelText('settings.clients.removeOnImportLabel')).not.toBeInTheDocument()
  })

  it('is shown for a torrent client and reflects the stored value', () => {
    renderTab([makeClient({ type: 'transmission', removeOnImport: true })])
    openEditForm()

    const toggle = screen.getByLabelText('settings.clients.removeOnImportLabel') as HTMLInputElement
    expect(toggle.checked).toBe(true)
  })

  it('defaults to off and sends the change on save', async () => {
    renderTab([makeClient({ type: 'transmission' })])
    openEditForm()

    const toggle = screen.getByLabelText('settings.clients.removeOnImportLabel') as HTMLInputElement
    expect(toggle.checked).toBe(false)
    fireEvent.click(toggle)
    save()

    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalled())
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload.removeOnImport).toBe(true)
  })

  it('never sends it enabled for a usenet client', async () => {
    renderTab([makeClient({ type: 'sabnzbd', removeOnImport: true })])
    openEditForm()
    save()

    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalled())
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload.removeOnImport).toBe(false)
  })
})

// Phones capitalised hosts and usernames, offered a QWERTY keyboard for the
// port, and autofilled the saved Bindery login into the client credential.
describe('download client form mobile keyboards', () => {
  it('treats host and username as literal text, the port as digits and the credential as a key', () => {
    renderTab([makeClient({ type: 'qbittorrent', apiKeyConfigured: false })])
    openEditForm()

    const host = screen.getByPlaceholderText('Host')
    expect(host).toHaveAttribute('inputmode', 'url')
    expect(host).toHaveAttribute('autocapitalize', 'none')
    expect(host).toHaveAttribute('autocorrect', 'off')
    expect(host).toHaveAttribute('spellcheck', 'false')
    expect(host).not.toHaveAttribute('type', 'url')

    const port = screen.getByPlaceholderText('Port')
    expect(port).toHaveAttribute('inputmode', 'numeric')
    expect(port).toHaveAttribute('pattern', '[0-9]*')

    const username = screen.getByPlaceholderText('Username')
    expect(username).toHaveAttribute('autocapitalize', 'none')
    expect(username).toHaveAttribute('autocorrect', 'off')
    expect(username).toHaveAttribute('spellcheck', 'false')

    const credential = screen.getByPlaceholderText('Password')
    expect(credential).toHaveAttribute('type', 'password')
    expect(credential).toHaveAttribute('autocomplete', 'new-password')
    expect(credential).toHaveAttribute('data-1p-ignore', 'true')
    expect(credential).toHaveAttribute('data-lpignore', 'true')
  })
})

// #3693: optional HTTP basic auth for a qBittorrent behind a reverse proxy.
describe('download client proxy basic auth', () => {
  const qbit = (overrides: Partial<DownloadClient> = {}) =>
    makeClient({ type: 'qbittorrent', name: 'qBit', apiKeyConfigured: false, passwordConfigured: true, ...overrides })

  it('shows the proxy fields only for qBittorrent', () => {
    renderTab([makeClient()])
    openEditForm()
    expect(screen.queryByText('settings.clients.proxyAuthSummary')).not.toBeInTheDocument()
  })

  it('collapses the section when no proxy login is stored', () => {
    renderTab([qbit()])
    openEditForm()
    const details = screen.getByText('settings.clients.proxyAuthSummary').closest('details')
    expect(details).not.toHaveAttribute('open')
  })

  it('opens the section and keeps a stored proxy password out of the form', () => {
    renderTab([qbit({ proxyUsername: 'proxyuser', proxyPasswordConfigured: true })])
    openEditForm()
    const details = screen.getByText('settings.clients.proxyAuthSummary').closest('details')
    expect(details).toHaveAttribute('open')
    expect((screen.getByLabelText('settings.clients.proxyUsername') as HTMLInputElement).value).toBe('proxyuser')
    const pass = screen.getByLabelText('settings.clients.proxyPassword') as HTMLInputElement
    expect(pass.value).toBe('')
    expect(pass.placeholder).toBe('••••••••')
  })

  it('omits the proxy password when left blank and sends a typed one', async () => {
    renderTab([qbit({ proxyUsername: 'proxyuser', proxyPasswordConfigured: true })])
    openEditForm()
    save()
    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalledTimes(1))
    const [, first] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(first.proxyUsername).toBe('proxyuser')
    expect(first).not.toHaveProperty('proxyPassword')
    expect(first).not.toHaveProperty('clearProxyPassword')
  })

  it('sends a typed proxy password', async () => {
    renderTab([qbit({ proxyUsername: 'proxyuser', proxyPasswordConfigured: true })])
    openEditForm()
    fireEvent.change(screen.getByLabelText('settings.clients.proxyPassword'), { target: { value: 'new-proxy-pass' } })
    save()
    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalledTimes(1))
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload.proxyPassword).toBe('new-proxy-pass')
  })

  it('clears the stored proxy password when the proxy username is emptied', async () => {
    renderTab([qbit({ proxyUsername: 'proxyuser', proxyPasswordConfigured: true })])
    openEditForm()
    fireEvent.change(screen.getByLabelText('settings.clients.proxyUsername'), { target: { value: '' } })
    save()
    await waitFor(() => expect(api.updateDownloadClient).toHaveBeenCalled())
    const [, payload] = vi.mocked(api.updateDownloadClient).mock.calls[0]
    expect(payload.proxyUsername).toBe('')
    expect(payload.clearProxyPassword).toBe(true)
  })

  it('includes the proxy login in the config test', async () => {
    renderTab([qbit()])
    openEditForm()
    fireEvent.change(screen.getByLabelText('settings.clients.proxyUsername'), { target: { value: 'proxyuser' } })
    fireEvent.change(screen.getByLabelText('settings.clients.proxyPassword'), { target: { value: 'pp' } })
    const testButtons = screen.getAllByRole('button', { name: 'common.test' })
    fireEvent.click(testButtons[testButtons.length - 1])
    await waitFor(() => expect(api.testDownloadClientConfig).toHaveBeenCalled())
    expect(vi.mocked(api.testDownloadClientConfig).mock.calls[0][0]).toMatchObject({ proxyUsername: 'proxyuser', proxyPassword: 'pp' })
  })
})

// #4739: the server answers 400 "name and host required", so the form says so first.
describe('download client required fields', () => {
  it('blocks an empty add, marks name and host, and names the problem', async () => {
    const addDownloadClient = vi.spyOn(api, 'addDownloadClient').mockImplementation(async data => makeClient({ ...data, id: 99 }))
    renderTab([])
    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))

    const host = screen.getByPlaceholderText('Host')
    expect(host).toHaveAttribute('aria-required', 'true')
    expect(host).not.toHaveAttribute('aria-invalid')

    save()

    expect(addDownloadClient).not.toHaveBeenCalled()
    expect(host).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByRole('alert')).toHaveTextContent('Host is required.')
    expect(host).toHaveAttribute('aria-describedby', screen.getByRole('alert').id)

    fireEvent.change(host, { target: { value: '  ' } })
    save()
    expect(addDownloadClient).not.toHaveBeenCalled()

    fireEvent.change(host, { target: { value: 'sabnzbd' } })
    expect(host).not.toHaveAttribute('aria-invalid')
    save()
    await waitFor(() => expect(addDownloadClient).toHaveBeenCalled())
    addDownloadClient.mockRestore()
  })

  it('blocks an edit with the name or host cleared', () => {
    renderTab([makeClient()])
    openEditForm()
    fireEvent.change(screen.getByPlaceholderText('Name'), { target: { value: '' } })
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: '' } })
    save()

    expect(api.updateDownloadClient).not.toHaveBeenCalled()
    expect(screen.getByRole('alert')).toHaveTextContent('Name and host are required.')
    expect(screen.getByPlaceholderText('Name')).toHaveAttribute('aria-invalid', 'true')
  })
})
