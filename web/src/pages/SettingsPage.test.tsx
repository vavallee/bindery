import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { BrowserRouter } from 'react-router'
import SettingsPage from './SettingsPage'
import { acceptConfirm } from '../test-utils'
import { api, type ABSImportRun, type DownloadClient, type HardcoverList, type ImportList, type ImportListSyncProgress, type Indexer, type OidcProvider, type ProwlarrInstance, type RootFolder, type SystemStatus } from '../api/client'

const mockAuthContext = vi.hoisted(() => ({
  status: {
    authenticated: true,
    setupRequired: false,
    username: 'admin',
    role: 'admin',
    mode: 'enabled' as const,
  },
  loading: false,
  isAdmin: true,
  refresh: vi.fn(),
  logout: vi.fn(),
}))

vi.mock('../components/ThemeToggle', () => ({ default: () => <button type="button">Theme</button> }))
vi.mock('../components/LanguageSwitcher', () => ({ default: () => <select aria-label="Language" /> }))
vi.mock('../auth/AuthContext', () => ({
  useAuth: () => mockAuthContext,
}))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: unknown) => typeof fallback === 'string' ? fallback : key,
    i18n: { changeLanguage: vi.fn() },
  }),
}))
vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listBlocklist: vi.fn(),
      listIndexers: vi.fn(),
      addIndexer: vi.fn(),
      updateIndexer: vi.fn(),
      deleteIndexer: vi.fn(),
      testIndexer: vi.fn(),
      listDownloadClients: vi.fn(),
      addDownloadClient: vi.fn(),
      updateDownloadClient: vi.fn(),
      deleteDownloadClient: vi.fn(),
      testDownloadClient: vi.fn(),
      listProwlarr: vi.fn(),
      addProwlarr: vi.fn(),
      syncProwlarr: vi.fn(),
      testProwlarr: vi.fn(),
      deleteProwlarr: vi.fn(),
      absConfig: vi.fn(),
      absSetConfig: vi.fn(),
      absLibraries: vi.fn(),
      absImportStart: vi.fn(),
      absImportStatus: vi.fn(),
      absImportRuns: vi.fn(),
      absReviewItems: vi.fn(),
      absConflicts: vi.fn(),
      listSettings: vi.fn(),
      listBackups: vi.fn(),
      libraryScanStatus: vi.fn(),
      getStorage: vi.fn(),
      listRootFolders: vi.fn(),
      status: vi.fn(),
      setSetting: vi.fn(),
      testHardcover: vi.fn(),
      listImportLists: vi.fn(),
      addImportList: vi.fn(),
      updateImportList: vi.fn(),
      deleteImportList: vi.fn(),
      syncImportList: vi.fn(),
      importListSyncStatus: vi.fn(),
      hardcoverLists: vi.fn(),
      triggerLibraryScan: vi.fn(),
      createBackup: vi.fn(),
      deleteBackup: vi.fn(),
      addRootFolder: vi.fn(),
      deleteRootFolder: vi.fn(),
      listMetadataProfiles: vi.fn(),
      authConfig: vi.fn(),
      authSetMode: vi.fn(),
      authRegenerateApiKey: vi.fn(),
      authChangePassword: vi.fn(),
      oidcProviders: vi.fn(),
      oidcSetProviders: vi.fn(),
      oidcRedirectBase: vi.fn(),
      oidcTestDiscovery: vi.fn(),
    },
  }
})

const defaultStatus: SystemStatus = {
  version: 'dev',
  commit: 'unknown',
  buildDate: '',
  enhancedHardcoverApi: false,
  hardcoverTokenConfigured: false,
  enhancedHardcoverDisabledReason: 'env_disabled',
}

function makeIndexer(overrides: Partial<Indexer> = {}): Indexer {
  return {
    id: 1,
    name: 'NZBGeek',
    type: 'newznab',
    url: 'https://nzbgeek.example.com',
    apiKey: 'indexer-key',
    categories: [7020],
    priority: 0,
    enabled: true,
    ...overrides,
  }
}

function makeProwlarr(overrides: Partial<ProwlarrInstance> = {}): ProwlarrInstance {
  return {
    id: 10,
    name: 'Prowlarr',
    url: 'http://prowlarr:9696',
    apiKey: 'prowlarr-key',
    syncOnStartup: true,
    enabled: true,
    ...overrides,
  }
}

function makeClient(overrides: Partial<DownloadClient> = {}): DownloadClient {
  return {
    id: 20,
    name: 'SABnzbd',
    type: 'sabnzbd',
    host: 'sabnzbd',
    port: 8080,
    // Credentials are write-only (#2213): responses blank apiKey and password
    // and report whether one is stored through the two booleans instead.
    apiKey: '',
    username: '',
    password: '',
    apiKeyConfigured: true,
    passwordConfigured: false,
    useSsl: false,
    urlBase: '',
    category: 'books',
    pathRemap: '',
    enabled: true,
    priority: 0,
    enabledForBooks: true,
    enabledForAudiobooks: true,
    ...overrides,
  }
}

function makeRootFolder(overrides: Partial<RootFolder> = {}): RootFolder {
  return {
    id: 1,
    path: '/books',
    freeSpace: 1024,
    createdAt: '2026-05-06T12:00:00Z',
    ...overrides,
  }
}

function makeABSImportRun(id: number, libraryId: string): ABSImportRun {
  return {
    id,
    sourceId: 'abs',
    sourceLabel: 'Shelf',
    baseUrl: 'https://abs.example.com',
    libraryId,
    status: 'completed',
    dryRun: false,
    startedAt: '2026-05-20T14:00:00Z',
    source: {
      sourceId: 'abs',
      label: 'Shelf',
      baseUrl: 'https://abs.example.com',
      libraryId,
      libraryIds: ['lib-books', 'lib-audio'],
      pathRemap: '',
      enabled: true,
      dryRun: false,
    },
    summary: {
      dryRun: false,
      resumedFromCheckpoint: false,
      stats: {
        librariesScanned: 1,
        pagesScanned: 1,
        itemsSeen: 0,
        itemsNormalized: 0,
        itemsDetailFetched: 0,
        authorsCreated: 0,
        authorsLinked: 0,
        booksCreated: 0,
        booksLinked: 0,
        booksUpdated: 0,
        seriesCreated: 0,
        seriesLinked: 0,
        editionsAdded: 0,
        ownedMarked: 0,
        pendingManual: 0,
        reviewQueued: 0,
        metadataMatched: 0,
        metadataRelinked: 0,
        metadataConflicts: 0,
        metadataAutoResolved: 0,
        skipped: 0,
        failed: 0,
      },
    },
  }
}

function makeImportList(overrides: Partial<ImportList> = {}): ImportList {
  return {
    id: 1,
    name: 'Want to Read',
    type: 'hardcover',
    url: 'want-to-read',
    apiKey: '',
    apiKeyConfigured: false,
  account: '',
    rootFolderId: null,
    qualityProfileId: null,
    monitorNew: true,
    autoAdd: true,
    enabled: false,
    mediaType: '',
    lastSyncAt: null,
    createdAt: '2026-05-06T12:00:00Z',
    updatedAt: '2026-05-06T12:00:00Z',
    ...overrides,
  }
}

function makeSyncProgress(overrides: Partial<ImportListSyncProgress> = {}): ImportListSyncProgress {
  return {
    running: false,
    startedAt: '0001-01-01T00:00:00Z',
    stats: { total: 0, processed: 0, imported: 0, skipped: 0, failed: 0 },
    ...overrides,
  }
}

function makeHardcoverList(overrides: Partial<HardcoverList> = {}): HardcoverList {
  return {
    id: -1,
    name: 'Want to Read',
    slug: 'want-to-read',
    booksCount: 12,
    ...overrides,
  }
}

function seedSettingsMocks(options: {
  indexers?: Indexer[]
  clients?: DownloadClient[]
  prowlarr?: ProwlarrInstance[]
  status?: SystemStatus
  settings?: Array<{ key: string; value: string }>
  rootFolders?: RootFolder[]
  oidcProviders?: OidcProvider[]
  importLists?: ImportList[]
  hardcoverLists?: HardcoverList[]
  hardcoverAccount?: string
  // Snapshot POST /importlist/{id}/sync answers with (202), and the one the
  // status poll reports (#1854).
  syncStart?: ImportListSyncProgress
  syncStatus?: ImportListSyncProgress
} = {}) {
  vi.mocked(api.listIndexers).mockResolvedValue(options.indexers ?? [])
  vi.mocked(api.addIndexer).mockImplementation(async data => makeIndexer({ id: 100, ...data }))
  vi.mocked(api.updateIndexer).mockImplementation(async (id, data) => makeIndexer({ ...data, id }))
  vi.mocked(api.deleteIndexer).mockResolvedValue(undefined)
  vi.mocked(api.testIndexer).mockResolvedValue({ ok: true, status: 200, categories: 12, bookSearch: true, latencyMs: 34, searchResults: 2 })

  vi.mocked(api.listDownloadClients).mockResolvedValue(options.clients ?? [])
  vi.mocked(api.addDownloadClient).mockImplementation(async data => makeClient({ id: 200, ...data }))
  vi.mocked(api.updateDownloadClient).mockImplementation(async (id, data) => makeClient({ ...data, id }))
  vi.mocked(api.deleteDownloadClient).mockResolvedValue(undefined)
  vi.mocked(api.testDownloadClient).mockResolvedValue({ message: 'ok' })

  vi.mocked(api.listProwlarr).mockResolvedValue(options.prowlarr ?? [])
  vi.mocked(api.addProwlarr).mockImplementation(async data => makeProwlarr({ id: 300, ...data }))
  vi.mocked(api.syncProwlarr).mockResolvedValue({ added: 0, updated: 0, removed: 0 })
  vi.mocked(api.testProwlarr).mockResolvedValue({ ok: true, version: '1.0.0' })
  vi.mocked(api.deleteProwlarr).mockResolvedValue(undefined)

    vi.mocked(api.absConfig).mockResolvedValue({ featureEnabled: false, baseUrl: '', label: '', enabled: false, libraryId: '', libraryIds: [], pathRemap: '', apiKeyConfigured: false })
    vi.mocked(api.absSetConfig).mockResolvedValue({ featureEnabled: false, baseUrl: '', label: '', enabled: false, libraryId: '', libraryIds: [], pathRemap: '', apiKeyConfigured: false })
    vi.mocked(api.absLibraries).mockResolvedValue([])
    vi.mocked(api.absImportStart).mockResolvedValue({ running: true, dryRun: true, processed: 0 })
    vi.mocked(api.absImportStatus).mockResolvedValue({ running: false, processed: 0 })
    vi.mocked(api.absImportRuns).mockResolvedValue([])
    vi.mocked(api.absReviewItems).mockResolvedValue({ items: [], total: 0, limit: 50, offset: 0 })
    vi.mocked(api.absConflicts).mockResolvedValue({ items: [], total: 0, limit: 50, offset: 0 })
    vi.mocked(api.listSettings).mockResolvedValue(options.settings ?? [{ key: 'hardcover.enhanced_series_enabled', value: 'false' }])
    vi.mocked(api.listBackups).mockResolvedValue([])
    vi.mocked(api.libraryScanStatus).mockRejectedValue(new Error('no scan'))
    vi.mocked(api.getStorage).mockResolvedValue({ downloadDir: '/downloads', audiobookDownloadDir: '', libraryDir: '/books', audiobookDir: '', dirs: [], hardlinkable: true })
    vi.mocked(api.listRootFolders).mockResolvedValue(options.rootFolders ?? [])
    vi.mocked(api.status).mockResolvedValue(options.status ?? defaultStatus)
    vi.mocked(api.setSetting).mockResolvedValue(undefined)
    vi.mocked(api.listImportLists).mockResolvedValue(options.importLists ?? [])
    vi.mocked(api.addImportList).mockImplementation(async data => makeImportList({ id: 900, ...data }))
    vi.mocked(api.updateImportList).mockImplementation(async (id, data) => makeImportList({ id, ...data }))
    vi.mocked(api.deleteImportList).mockResolvedValue(undefined)
    // "Sync now" answers 202 with a running snapshot; the tab then polls
    // importListSyncStatus until running flips false (#1854).
    vi.mocked(api.syncImportList).mockResolvedValue(options.syncStart ?? makeSyncProgress({ running: true }))
    vi.mocked(api.importListSyncStatus).mockResolvedValue(options.syncStatus ?? makeSyncProgress())
    vi.mocked(api.hardcoverLists).mockResolvedValue({ account: options.hardcoverAccount ?? '', lists: options.hardcoverLists ?? [] })
    vi.mocked(api.triggerLibraryScan).mockResolvedValue({ message: 'started' })
    vi.mocked(api.createBackup).mockResolvedValue({ name: 'bindery-backup.zip', size: 0, modTime: '' })
    vi.mocked(api.deleteBackup).mockResolvedValue(undefined)
    vi.mocked(api.addRootFolder).mockImplementation(async path => makeRootFolder({ id: 99, path }))
    vi.mocked(api.deleteRootFolder).mockResolvedValue(undefined)
    vi.mocked(api.listMetadataProfiles).mockResolvedValue([])
    vi.mocked(api.testHardcover).mockResolvedValue({
      ok: true,
      tokenConfigured: true,
      searchResults: 2,
      sampleSeriesId: 'hc-series:1150',
      sampleTitle: 'Dune',
      catalogOk: true,
      catalogBookCount: 8,
      message: 'Found 2 series; catalog "Dune" has 8 books',
    })
    vi.mocked(api.authConfig).mockResolvedValue({ mode: 'enabled', apiKey: 'key', username: 'admin' })
    vi.mocked(api.authSetMode).mockResolvedValue({ mode: 'enabled' })
    vi.mocked(api.authRegenerateApiKey).mockResolvedValue({ apiKey: 'rotated-key' })
    vi.mocked(api.authChangePassword).mockResolvedValue({ ok: true })
    vi.mocked(api.oidcProviders).mockResolvedValue(options.oidcProviders ?? [])
    vi.mocked(api.oidcSetProviders).mockResolvedValue(undefined)
    vi.mocked(api.oidcRedirectBase).mockResolvedValue({ base: 'http://localhost', callback_path: '/api/v1/auth/oidc/{id}/callback', configured: true })
    vi.mocked(api.oidcTestDiscovery).mockResolvedValue({
      ok: true,
      discovered: {
        issuer: 'https://accounts.example.com',
        authorization_endpoint: 'https://accounts.example.com/auth',
        token_endpoint: 'https://accounts.example.com/token',
        scopes_supported: ['openid', 'email', 'profile'],
      },
    })
}

function renderSettings(options?: Parameters<typeof seedSettingsMocks>[0]) {
  if (options) seedSettingsMocks(options)
  // BrowserRouter reads window.location, so tests set the starting URL with
  // history.replaceState and read ?tab= back from window.location.
  return render(<BrowserRouter><SettingsPage /></BrowserRouter>)
}

async function openIndexersTab() {
  fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.indexers' }))
  // The tab is React.lazy/Suspense code-split (#773); await its content so the
  // chunk has resolved before synchronous queries on the tab body run.
  await screen.findByRole('button', { name: 'settings.indexers.addButton' })
}

async function openClientsTab() {
  fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.clients' }))
  await screen.findByRole('button', { name: 'settings.clients.addButton' })
}

async function openImportTab() {
  fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.import' }))
  await screen.findByText('settings.import.csvHeading')
}

// The General tab was de-cluttered (#1106/#1109): API keys, root-folder default,
// author/metadata defaults, and backups moved to their own domain tabs. These
// helpers click into the relevant tab and await its lazy chunk before the test
// queries the moved controls.
async function openApiKeysTab() {
  fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.apiKeys' }))
  await screen.findByRole('heading', { name: 'settings.general.apiKeys' })
}

async function openRootFoldersTab() {
  fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.rootfolders' }))
  await screen.findByRole('heading', { name: 'settings.rootfolders.heading' })
}

async function openMetadataTab() {
  fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.metadata' }))
  await screen.findByRole('heading', { name: 'Library Defaults' })
}

async function openLogsTab() {
  fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.logs' }))
  await screen.findByRole('heading', { name: 'settings.logs.heading' })
}

// The Settings search box is also a combobox now, so pick the select by tag.
function clientTypeSelect() {
  return screen.getAllByRole('combobox').find(el => el.tagName === 'SELECT') as HTMLSelectElement
}

function sectionForHeading(name: string) {
  const heading = screen.getByRole('heading', { name })
  const section = heading.closest('section')
  if (!section) throw new Error(`No section found for heading: ${name}`)
  return within(section as HTMLElement)
}

describe('SettingsPage', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // SettingsPage keeps the active tab in ?tab=; reset it
    // between tests so a tab selected in one test doesn't leak into the next
    // test's initial tab (jsdom shares one location across the file).
    window.history.replaceState(null, '', '/settings')
    vi.mocked(api.listBlocklist).mockResolvedValue([])
    mockAuthContext.status = {
      authenticated: true,
      setupRequired: false,
      username: 'admin',
      role: 'admin',
      mode: 'enabled',
    }
    mockAuthContext.loading = false
    mockAuthContext.isAdmin = true
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: vi.fn().mockResolvedValue(undefined) },
      configurable: true,
    })
    Object.defineProperty(window, 'isSecureContext', {
      value: true,
      configurable: true,
    })
    Object.defineProperty(document, 'execCommand', {
      value: vi.fn().mockReturnValue(false),
      configurable: true,
    })
    seedSettingsMocks()
  })

  it('deep-links to the blocklist tab via ?tab=blocklist', async () => {
    window.history.replaceState(null, '', '/settings?tab=blocklist')
    renderSettings()
    // BlocklistTab renders its title; the General tab would not. (The t() mock
    // returns the key, so we assert on the key the blocklist tab emits.)
    expect(await screen.findByText('blocklist.title')).toBeInTheDocument()
  })

  it.each([true, false])('shows only an active Hardcover daily pause (%s)', async active => {
    renderSettings({ status: { ...defaultStatus, hardcoverPausedUntil: new Date(Date.now() + (active ? 3600000 : -3600000)).toISOString() } })
    await openApiKeysTab()
    await screen.findByText('Hardcover API Token')
    if (active) expect(await screen.findByText('settings.general.hardcoverPausedUntil')).toBeInTheDocument()
    else expect(screen.queryByText('settings.general.hardcoverPausedUntil')).not.toBeInTheDocument()
  })

  it.each([true, false])('shows the rejected Hardcover token notice only when set (%s)', async rejected => {
    renderSettings({ status: { ...defaultStatus, hardcoverTokenRejected: rejected } })
    await openApiKeysTab()
    await screen.findByText('Hardcover API Token')
    if (rejected) expect(await screen.findByText('settings.general.hardcoverTokenRejected')).toBeInTheDocument()
    else expect(screen.queryByText('settings.general.hardcoverTokenRejected')).not.toBeInTheDocument()
  })

  it('adds a write-only Hardcover token field with API link', async () => {
    renderSettings()
    await openApiKeysTab()

    expect(await screen.findByText('Hardcover API Token')).toBeInTheDocument()
    const link = screen.getByRole('link', { name: 'Create or copy a Hardcover API token' })
    expect(link).toHaveAttribute('href', 'https://hardcover.app/account/api')

    fireEvent.change(screen.getByPlaceholderText('Paste a Hardcover API token'), { target: { value: 'hc-secret' } })
    fireEvent.blur(screen.getByPlaceholderText('Paste a Hardcover API token'))

    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', 'hc-secret')
    })
  })

  it('persists the enhanced Hardcover admin toggle separately from effective status', async () => {
    renderSettings()
    await openApiKeysTab()

    const apiKeys = sectionForHeading('settings.general.apiKeys')
    fireEvent.click(apiKeys.getByTitle('common.enable'))

    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('hardcover.enhanced_series_enabled', 'true')
    })
  })

  it('tests the configured Hardcover token without exposing it', async () => {
    vi.mocked(api.status).mockResolvedValue({
    version: 'dev',
    commit: 'unknown',
    buildDate: '',
    enhancedHardcoverApi: true,
    hardcoverTokenConfigured: true,
    })

    renderSettings()
    await openApiKeysTab()

    fireEvent.click(await screen.findByRole('button', { name: 'Test Hardcover API' }))

    await waitFor(() => {
    expect(api.testHardcover).toHaveBeenCalled()
    })
    expect(await screen.findByText('Found 2 series; catalog "Dune" has 8 books')).toBeInTheDocument()
    expect(screen.queryByText('hc-secret')).not.toBeInTheDocument()
  })

  it('adds global-token Hardcover lists disabled by default from the import picker', async () => {
    renderSettings({
    status: {
      version: 'dev',
      commit: 'unknown',
      buildDate: '',
      enhancedHardcoverApi: false,
      hardcoverTokenConfigured: true,
    },
    hardcoverLists: [makeHardcoverList({ name: 'Sci-Fi Backlog', slug: 'sci-fi-backlog', booksCount: 7 })],
    })

    await openImportTab()
    expect(await screen.findByText('Sci-Fi Backlog')).toBeInTheDocument()
    await waitFor(() => {
    expect(api.hardcoverLists).toHaveBeenCalledWith(undefined)
    })

    fireEvent.click(screen.getByRole('checkbox', { name: 'settings.import.hardcoverImportList' }))

    await waitFor(() => {
    expect(api.addImportList).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Sci-Fi Backlog',
      type: 'hardcover',
      url: 'sci-fi-backlog',
      apiKey: '',
      enabled: false,
    }))
    })
  })

  it('toggles a Hardcover list between downloading and cataloguing its books (#2124)', async () => {
    renderSettings({
    importLists: [makeImportList({ id: 44, name: 'Want to Read', url: 'want-to-read', enabled: true, monitorNew: true })],
    hardcoverLists: [makeHardcoverList()],
    })

    await openImportTab()
    const toggle = await screen.findByRole('checkbox', { name: 'Download books from this list' })
    expect(toggle).toBeChecked()

    fireEvent.click(toggle)
    await waitFor(() => {
    expect(api.updateImportList).toHaveBeenCalledWith(44, { monitorNew: false })
    })
    // The row reflects the saved value, so the next click sends true again.
    expect(await screen.findByRole('checkbox', { name: 'Download books from this list' })).not.toBeChecked()
  })

  it('keeps per-list Hardcover override tokens write-only in the import picker', async () => {
    renderSettings({
    importLists: [makeImportList({ id: 44, name: 'Want to Read', url: 'want-to-read', apiKeyConfigured: true, enabled: true })],
    hardcoverLists: [makeHardcoverList()],
    })

    await openImportTab()
    expect(await screen.findByText('Override token')).toBeInTheDocument()
    expect(screen.queryByText('stored-hc-secret')).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Token override' }))
    expect(screen.getByPlaceholderText('Override token is hidden. Enter a new token to replace it.')).toHaveValue('')

    fireEvent.click(screen.getByRole('button', { name: 'Clear override' }))
    await waitFor(() => {
    expect(api.updateImportList).toHaveBeenCalledWith(44, { clearApiKey: true })
    })
  })

  it('starts a Hardcover sync in the background and shows it running (#1854)', async () => {
    renderSettings({
    importLists: [makeImportList({ id: 44, name: 'Want to Read', url: 'want-to-read', enabled: true })],
    hardcoverLists: [makeHardcoverList()],
    syncStart: makeSyncProgress({
      running: true,
      listId: 44,
      trigger: 'manual',
      message: 'reading list from Hardcover…',
    }),
    })

    await openImportTab()
    fireEvent.click(await screen.findByRole('button', { name: 'Sync now' }))

    // The request returns 202 immediately: the row switches to "Syncing…" and
    // the button locks, without the click awaiting the whole sync.
    await waitFor(() => {
    expect(api.syncImportList).toHaveBeenCalledWith(44)
    })
    const syncing = await screen.findByRole('button', { name: 'Syncing…' })
    expect(syncing).toBeDisabled()
    expect(screen.getByText(/reading list from Hardcover/)).toBeInTheDocument()
  })

  it('adopts a Hardcover sync already running when the tab mounts', async () => {
    renderSettings({
    importLists: [makeImportList({ id: 44, name: 'Want to Read', url: 'want-to-read', enabled: true })],
    hardcoverLists: [makeHardcoverList()],
    syncStatus: makeSyncProgress({
      running: true,
      listId: 44,
      trigger: 'scheduled',
      message: 'importing 40 books from Want to Read…',
      stats: { total: 40, processed: 12, imported: 9, skipped: 3, failed: 0 },
    }),
    })

    await openImportTab()
    expect(await screen.findByText(/importing 40 books from Want to Read.*\(12\/40\)/)).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Syncing…' })).toBeDisabled()
  })

  it('keeps duplicate saved Hardcover lists with the same slug visible and actionable', async () => {
    renderSettings({
    importLists: [
      makeImportList({ id: 44, name: 'Global Want to Read', url: 'want-to-read', apiKeyConfigured: false, enabled: false }),
      makeImportList({ id: 45, name: 'Override Want to Read', url: 'want-to-read', apiKeyConfigured: true, enabled: true }),
    ],
    hardcoverLists: [makeHardcoverList({ name: 'Remote Want to Read', slug: 'want-to-read', booksCount: 12 })],
    })

    await openImportTab()
    const globalName = await screen.findByText('Global Want to Read')
    expect(screen.getByText('Override Want to Read')).toBeInTheDocument()
    expect(screen.getAllByText('want-to-read')).toHaveLength(2)
    expect(screen.getByText('Global token')).toBeInTheDocument()
    expect(screen.getByText('Override token')).toBeInTheDocument()

    const globalRow = globalName.closest('label')
    expect(globalRow).not.toBeNull()
    fireEvent.click(within(globalRow as HTMLElement).getByRole('checkbox'))

    await waitFor(() => {
    expect(api.updateImportList).toHaveBeenCalledWith(44, { enabled: true })
    })
  })

  it("keeps two accounts' identically-slugged shelves apart (#1489)", async () => {
    // Alice's Want to Read is already saved. Browsing Bob's lists (account
    // "bob") must NOT match Alice's row: the shelf shows as a fresh, addable
    // list, and clicking it creates a NEW import list carrying account bob —
    // not a toggle of Alice's row.
    renderSettings({
    importLists: [
      makeImportList({ id: 61, name: "Alice Want to Read", url: 'want-to-read', account: 'alice', apiKeyConfigured: true, enabled: true }),
    ],
    hardcoverLists: [makeHardcoverList({ name: 'Want to Read', slug: 'want-to-read', booksCount: 4 })],
    hardcoverAccount: 'bob',
    status: { ...defaultStatus, hardcoverTokenConfigured: true },
    })

    await openImportTab()
    const remoteName = await screen.findByText('Want to Read')
    expect(screen.getByText('Alice Want to Read')).toBeInTheDocument()
    // Alice's healthy row from another account must not be flagged stale.
    expect(screen.queryByText('Saved only')).not.toBeInTheDocument()

    const remoteRow = remoteName.closest('label')
    expect(remoteRow).not.toBeNull()
    fireEvent.click(within(remoteRow as HTMLElement).getByRole('checkbox'))

    await waitFor(() => {
    expect(api.addImportList).toHaveBeenCalledWith(
      expect.objectContaining({ url: 'want-to-read', account: 'bob' }),
    )
    })
    expect(api.updateImportList).not.toHaveBeenCalled()
  })

  it('can load Hardcover list picker results from a per-list override token', async () => {
    renderSettings({
    hardcoverLists: [makeHardcoverList({ id: 51, name: 'Other Account', slug: 'other-account', booksCount: 3 })],
    status: { ...defaultStatus, hardcoverTokenConfigured: true },
    })

    await openImportTab()
    expect(await screen.findByText('Other Account')).toBeInTheDocument()
    fireEvent.change(screen.getByPlaceholderText('settings.import.hardcoverTokenPlaceholder'), { target: { value: 'override-token' } })
    fireEvent.click(screen.getByRole('button', { name: 'Load token lists' }))

    await waitFor(() => {
    expect(api.hardcoverLists).toHaveBeenCalledWith('override-token')
    })
  })

  it('persists import mode, naming templates, and preferred language', async () => {
    // The General tab was split (#3990): this control lives on the naming tab.
    window.history.replaceState(null, '', '/settings?tab=naming')
    renderSettings({
    settings: [
      { key: 'import.mode', value: 'move' },
      { key: 'naming.bookTemplate', value: '{OldBook}' },
      { key: 'naming_template_audiobook', value: '{OldAudio}' },
      { key: 'search.preferredLanguage', value: 'en' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })

    expect(await screen.findByText('Import Mode')).toBeInTheDocument()
    const fileNaming = sectionForHeading('settings.general.fileNaming')

    fireEvent.click(fileNaming.getByRole('button', { name: 'Copy' }))
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('import.mode', 'copy'))

    fireEvent.change(fileNaming.getByPlaceholderText('{Author}/{Title} ({Year})/{Title} - {Author}.{ext}'), {
    target: { value: '{Author}/{Title}/{Title}.{ext}' },
    })
    // Text fields commit on blur or Enter (#4074).
    fireEvent.blur(fileNaming.getByTestId('naming-input-book'))
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('naming.bookTemplate', '{Author}/{Title}/{Title}.{ext}')
    })

    fireEvent.change(fileNaming.getByPlaceholderText('{Author}/{Title} ({Year})'), {
    target: { value: '{Author}/{Title}' },
    })
    fireEvent.keyDown(fileNaming.getByTestId('naming-input-audiobook'), { key: 'Enter' })
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('naming_template_audiobook', '{Author}/{Title}')
    })

    // Preferred language moved to the Schedules tab (#3990).
    fireEvent.click(screen.getByRole('link', { name: 'settings.tabs.schedules' }))
    await screen.findByRole('heading', { name: 'settings.general.downloads' })
    const downloads = sectionForHeading('settings.general.downloads')
    // A select saves the moment it changes (#4074).
    const langSelect = downloads.getByRole('combobox')
    fireEvent.change(langSelect, { target: { value: 'any' } })
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('search.preferredLanguage', 'any')
    })
  })

  // #4074: the text fields have no Save button, so the deep link has to land
  // the cursor in the field and the field has to save from there.
  it('lands a deep link on a text field, which then commits on Enter and undoes on Escape (#4074)', async () => {
    window.history.replaceState(null, '', '/settings?tab=naming#naming.bookTemplate')
    renderSettings({ settings: [{ key: 'naming.bookTemplate', value: '{OldBook}' }] })

    const input = await screen.findByTestId('naming-input-book')
    await waitFor(() => expect(input).toHaveFocus())
    expect(input).toHaveValue('{OldBook}')
    expect(api.setSetting).not.toHaveBeenCalled()

    fireEvent.change(input, { target: { value: '{Author}/{Title}.{ext}' } })
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(input).toHaveValue('{OldBook}')
    expect(api.setSetting).not.toHaveBeenCalled()

    fireEvent.change(input, { target: { value: '{Author}/{Title}.{ext}' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('naming.bookTemplate', '{Author}/{Title}.{ext}'))
    expect(api.setSetting).toHaveBeenCalledTimes(1)
  })

  it('defaults the import mode selector to Auto when unset and persists an explicit Auto choice', async () => {
    // The General tab was split (#3990): this control lives on the naming tab.
    window.history.replaceState(null, '', '/settings?tab=naming')
    // No import.mode row (seedSettingsMocks default) — the backend treats an
    // absent value as auto (hardlink/copy), so the UI must show Auto selected,
    // not Move (#1444: the display default used to be 'move' and contradicted
    // the backend, misleading operators into thinking sources were being moved).
    renderSettings()

    expect(await screen.findByText('Import Mode')).toBeInTheDocument()
    const fileNaming = sectionForHeading('settings.general.fileNaming')

    const autoBtn = fileNaming.getByRole('button', { name: 'Auto' })
    const moveBtn = fileNaming.getByRole('button', { name: 'Move' })
    expect(autoBtn.className).toContain('bg-accent-fill')
    expect(moveBtn.className).not.toContain('bg-accent-fill')

    // Clicking Auto writes the explicit value so the choice round-trips through
    // the settings table rather than relying on an absent key.
    fireEvent.click(autoBtn)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('import.mode', 'auto'))
  })

  it('defaults the audiobook import mode to Same as ebooks and shows only the drop folders that apply (#1632)', async () => {
    // The General tab was split (#3990): this control lives on the naming tab.
    window.history.replaceState(null, '', '/settings?tab=naming')
    renderSettings({
    settings: [
      { key: 'import.mode', value: 'external' },
      { key: 'import.drop_folder', value: '/cwa-book-ingest' },
    ],
    })

    expect(await screen.findByText('Import Mode')).toBeInTheDocument()
    const fileNaming = sectionForHeading('settings.general.fileNaming')

    // Unset override: "same as ebooks", and since both formats are external
    // the audiobook drop folder input is offered alongside the ebook one.
    const select = fileNaming.getByTestId('import-audiobook-mode') as HTMLSelectElement
    expect(select.value).toBe('')
    expect(fileNaming.getByText('settings.general.audiobookImportModeSame')).toBeInTheDocument()
    expect(fileNaming.getByDisplayValue('/cwa-book-ingest')).toBeInTheDocument()
    expect(fileNaming.getByTestId('import-audiobook-drop-folder')).toBeInTheDocument()

    // The CWA + Audiobookshelf split: audiobooks copy into the library, so the
    // audiobook drop folder goes away while the ebook one stays.
    fireEvent.change(select, { target: { value: 'copy' } })
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('import.audiobook.mode', 'copy'))
    expect(fileNaming.queryByTestId('import-audiobook-drop-folder')).not.toBeInTheDocument()
    expect(fileNaming.getByDisplayValue('/cwa-book-ingest')).toBeInTheDocument()
  })

  it('shows only the audiobook drop folder when just audiobooks are external (#1632)', async () => {
    // The General tab was split (#3990): this control lives on the naming tab.
    window.history.replaceState(null, '', '/settings?tab=naming')
    renderSettings({
    settings: [
      { key: 'import.mode', value: 'copy' },
      { key: 'import.audiobook.mode', value: 'external' },
    ],
    })

    expect(await screen.findByText('Import Mode')).toBeInTheDocument()
    const fileNaming = sectionForHeading('settings.general.fileNaming')

    expect(fileNaming.queryByPlaceholderText('/cwa-book-ingest')).not.toBeInTheDocument()
    const input = fileNaming.getByTestId('import-audiobook-drop-folder')
    fireEvent.change(input, { target: { value: '/audiobook-ingest' } })
    fireEvent.blur(input)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('import.audiobook.drop_folder', '/audiobook-ingest'))
  })

  it('refreshes library scan status', async () => {
    // The General tab was split (#3990): this control lives on the storage tab.
    window.history.replaceState(null, '', '/settings?tab=storage')
    vi.mocked(api.libraryScanStatus)
    .mockResolvedValueOnce({ ran_at: new Date(Date.now() - 10_000).toISOString(), files_found: 2, reconciled: 1, unmatched: 1 })
    .mockResolvedValueOnce({ ran_at: new Date(Date.now() + 10_000).toISOString(), files_found: 9, reconciled: 5, unmatched: 4 })

    renderSettings()

    expect(await screen.findByText('settings.general.lastScan')).toBeInTheDocument()
    expect(screen.getByText('2')).toBeInTheDocument()

    const library = sectionForHeading('settings.general.library')
    fireEvent.click(library.getByRole('button', { name: 'settings.general.scanLibraryButton' }))

    await waitFor(() => expect(api.triggerLibraryScan).toHaveBeenCalled())
    await waitFor(() => expect(api.libraryScanStatus).toHaveBeenCalledTimes(2), { timeout: 2500 })
    expect(await screen.findByText('9', {}, { timeout: 2500 })).toBeInTheDocument()
    expect(screen.getByText('5')).toBeInTheDocument()
    expect(screen.getByText('4')).toBeInTheDocument()
  })

  it('surfaces scanned paths and warns when no files were found', async () => {
    // The General tab was split (#3990): this control lives on the storage tab.
    window.history.replaceState(null, '', '/settings?tab=storage')
    vi.mocked(api.libraryScanStatus).mockResolvedValue({
    ran_at: new Date().toISOString(),
    files_found: 0,
    reconciled: 0,
    unmatched: 0,
    library_dir: '/books',
    audiobook_dir: '',
    scanned_paths: ['/books'],
    no_files_found: true,
    })

    renderSettings()

    expect(await screen.findByText('settings.general.lastScan')).toBeInTheDocument()
    // The resolved path label and the path itself must both render.
    expect(screen.getByText('settings.general.scannedPaths')).toBeInTheDocument()
    expect(screen.getByText('/books')).toBeInTheDocument()
    // Zero-files warning is shown, naming the path via the t() key.
    expect(screen.getByText('settings.general.scanNoFilesWarning')).toBeInTheDocument()
  })

  it('counts unmatched books and links to the Import page instead of listing files', async () => {
    // The General tab was split (#3990): this control lives on the storage tab.
    window.history.replaceState(null, '', '/settings?tab=storage')
    // The per file table and its reason hints moved to the Import page's
    // "In your library" view, where each book can be acted on. Settings keeps
    // the count and the way there.
    vi.mocked(api.libraryScanStatus).mockResolvedValue({
    ran_at: new Date().toISOString(),
    files_found: 212,
    reconciled: 0,
    unmatched: 212,
    unmatched_units: 14,
    library_dir: '/books',
    scanned_paths: ['/books'],
    no_files_found: false,
    })

    renderSettings()

    expect(await screen.findByText('settings.general.lastScan')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /settings\.general\.reviewUnmatched/ })).toHaveAttribute('href', '/import')
    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    expect(screen.queryByText('settings.general.scanNoFilesWarning')).not.toBeInTheDocument()
  })

  it('shows no review link when nothing needs a decision', async () => {
    // The General tab was split (#3990): this control lives on the storage tab.
    window.history.replaceState(null, '', '/settings?tab=storage')
    vi.mocked(api.libraryScanStatus).mockResolvedValue({
    ran_at: new Date().toISOString(),
    files_found: 3,
    reconciled: 3,
    unmatched: 0,
    unmatched_units: 0,
    })

    renderSettings()

    expect(await screen.findByText('settings.general.lastScan')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: /settings\.general\.reviewUnmatched/ })).not.toBeInTheDocument()
  })

  it('soft-navigates to Root Folders from the Default library location link', async () => {
    // The General tab was split (#3990): this control lives on the storage tab.
    window.history.replaceState(null, '', '/settings?tab=storage')
    // The "Default library location" section is now an informational pointer to
    // the Root Folders tab. The link must switch tabs in place (soft nav) rather
    // than full-page-reload.
    renderSettings({
    rootFolders: [makeRootFolder({ id: 7, path: '/mnt/books' })],
    settings: [
      { key: 'default.media_type', value: 'ebook' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })

    await screen.findByRole('heading', { name: 'settings.general.defaultLibraryLocation' })
    const defaultLocation = sectionForHeading('settings.general.defaultLibraryLocation')
    // No functional root-folder selector lives here anymore.
    expect(defaultLocation.queryByRole('combobox')).not.toBeInTheDocument()

    fireEvent.click(defaultLocation.getByRole('button', { name: 'settings.general.defaultLibraryLocationLink' }))
    // Soft nav: the Root Folders tab content renders without a page reload.
    expect(await screen.findByRole('heading', { name: 'settings.rootfolders.heading' })).toBeInTheDocument()
    expect(new URLSearchParams(window.location.search).get('tab')).toBe('rootfolders')
  })

  // The default-root-folder selector moved out of the General tab into the Root
  // Folders tab (#1109): it's the only UI for library.defaultRootFolderId, which
  // the importer reads to place authors without an explicit root folder.
  it('persists the default root folder from the Root Folders tab', async () => {
    renderSettings({
    rootFolders: [makeRootFolder({ id: 7, path: '/mnt/books' })],
    settings: [
      { key: 'library.defaultRootFolderId', value: '' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })
    vi.mocked(api.addRootFolder).mockResolvedValue(makeRootFolder({ id: 8, path: '/mnt/audiobooks' }))

    await openRootFoldersTab()

    // Empty/unset by default — falls back to BINDERY_LIBRARY_DIR.
    const select = await screen.findByLabelText('settings.rootfolders.defaultLabel')
    expect(select).toHaveValue('')

    fireEvent.change(select, { target: { value: '7' } })
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('library.defaultRootFolderId', '7')
    })

    // A newly added folder becomes selectable as the default.
    fireEvent.change(screen.getByPlaceholderText('settings.rootfolders.addPlaceholder'), { target: { value: ' /mnt/audiobooks ' } })
    fireEvent.click(screen.getByRole('button', { name: 'settings.rootfolders.addButton' }))
    await waitFor(() => expect(api.addRootFolder).toHaveBeenCalledWith('/mnt/audiobooks'))

    fireEvent.change(screen.getByLabelText('settings.rootfolders.defaultLabel'), { target: { value: '8' } })
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('library.defaultRootFolderId', '8')
    })
    expect(screen.getByLabelText('settings.rootfolders.defaultLabel')).toHaveValue('8')
  })

  it('clears the default root folder when the default folder is deleted', async () => {
    const a = makeRootFolder({ id: 7, path: '/mnt/books' })
    const b = makeRootFolder({ id: 8, path: '/mnt/audiobooks' })
    vi.mocked(api.deleteRootFolder).mockResolvedValue(undefined)

    renderSettings({
    rootFolders: [a, b],
    settings: [
      { key: 'library.defaultRootFolderId', value: '7' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })

    await openRootFoldersTab()
    await waitFor(() => expect(screen.getByLabelText('settings.rootfolders.defaultLabel')).toHaveValue('7'))

    // Delete the folder that is currently the default — the setting must not be
    // left pointing at a dead id.
    fireEvent.click(screen.getAllByRole('button', { name: 'common.remove' })[0])
    await waitFor(() => expect(api.deleteRootFolder).toHaveBeenCalledWith(7))
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('library.defaultRootFolderId', '')
    })
  })

  // #2166: the audiobook twin of the default root folder picker. Before it the
  // only install wide audiobook location was BINDERY_AUDIOBOOK_DIR.
  it('persists the default audiobook root folder from the Root Folders tab', async () => {
    renderSettings({
    rootFolders: [makeRootFolder({ id: 7, path: '/mnt/books' }), makeRootFolder({ id: 8, path: '/mnt/audiobooks' })],
    settings: [
      { key: 'library.defaultRootFolderId', value: '7' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })

    await openRootFoldersTab()
    const select = await screen.findByLabelText('settings.rootfolders.audiobookDefaultLabel')
    expect(select).toHaveValue('')
    fireEvent.change(select, { target: { value: '8' } })
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('library.defaultAudiobookRootFolderId', '8')
    })
    // The ebook default is left alone.
    expect(api.setSetting).not.toHaveBeenCalledWith('library.defaultRootFolderId', expect.anything())
    expect(screen.getByLabelText('settings.rootfolders.defaultLabel')).toHaveValue('7')
    expect(screen.getByText('settings.rootfolders.audiobookDefaultBadge')).toBeInTheDocument()
  })

  it('clears the default audiobook root folder when that folder is deleted', async () => {
    const a = makeRootFolder({ id: 7, path: '/mnt/books' })
    const b = makeRootFolder({ id: 8, path: '/mnt/audiobooks' })
    vi.mocked(api.deleteRootFolder).mockResolvedValue(undefined)

    renderSettings({
    rootFolders: [a, b],
    settings: [
      { key: 'library.defaultRootFolderId', value: '7' },
      { key: 'library.defaultAudiobookRootFolderId', value: '8' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })

    await openRootFoldersTab()
    await waitFor(() => expect(screen.getByLabelText('settings.rootfolders.audiobookDefaultLabel')).toHaveValue('8'))

    fireEvent.click(screen.getAllByRole('button', { name: 'common.remove' })[1])
    await waitFor(() => expect(api.deleteRootFolder).toHaveBeenCalledWith(8))
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('library.defaultAudiobookRootFolderId', '')
    })
    expect(api.setSetting).not.toHaveBeenCalledWith('library.defaultRootFolderId', '')
  })

  it('persists author/metadata default choices from the Metadata tab', async () => {
    renderSettings({
    settings: [
      { key: 'default.media_type', value: 'ebook' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })

    await openMetadataTab()

    const authorDefaults = sectionForHeading('Library Defaults')
    const selects = authorDefaults.getAllByRole('combobox')
    // [0] metadata provider, [1] audnex marketplace, [2] default media type,
    // [3] default monitor mode.
    fireEvent.change(selects[2], { target: { value: 'audiobook' } })
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('default.media_type', 'audiobook')
    })
    fireEvent.change(selects[3], { target: { value: 'latest' } })
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('author.default_monitor_mode', 'latest')
    })
    fireEvent.change(authorDefaults.getByRole('spinbutton'), { target: { value: '3' } })
    fireEvent.blur(authorDefaults.getByRole('spinbutton'))
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('author.default_monitor_latest_count', '3')
    })
  })

  it('persists auto-grab and recommendations toggles', async () => {
    renderSettings({
    settings: [
      { key: 'autoGrab.enabled', value: 'true' },
      { key: 'recommendations.enabled', value: 'false' },
      { key: 'hardcover.enhanced_series_enabled', value: 'false' },
    ],
    })

    // Auto-grab + recommendations moved to the Metadata tab's Library Defaults.
    await openMetadataTab()
    const libraryDefaults = sectionForHeading('Library Defaults')

    // Two Toggle switches in render order: [0] auto-grab, [1] recommendations.
    // Capture both up front by role — toggling one flips its title, so a
    // title-based query would become ambiguous after the first click.
    const switches = libraryDefaults.getAllByRole('switch')
    const [autoGrabToggle, recommendationsToggle] = switches

    fireEvent.click(autoGrabToggle)
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('autoGrab.enabled', 'false')
    })

    fireEvent.click(recommendationsToggle)
    await waitFor(() => {
    expect(api.setSetting).toHaveBeenCalledWith('recommendations.enabled', 'true')
    })
  })

  it('persists authentication mode changes and refreshes auth status', async () => {
    vi.mocked(api.authConfig)
    .mockResolvedValueOnce({ mode: 'enabled', apiKey: 'api-secret', username: 'admin' })
    .mockResolvedValue({ mode: 'local-only', apiKey: 'api-secret', username: 'admin' })
    vi.mocked(api.authSetMode).mockResolvedValue({ mode: 'local-only' })

    renderSettings()

    await screen.findByRole('heading', { name: 'Security' })
    fireEvent.change(sectionForHeading('Security').getByRole('combobox'), { target: { value: 'local-only' } })

    await waitFor(() => expect(api.authSetMode).toHaveBeenCalledWith('local-only'))
    expect(mockAuthContext.refresh).toHaveBeenCalled()
    await waitFor(() => expect(api.authConfig).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(sectionForHeading('Security').getByRole('combobox')).toHaveValue('local-only'))
  })

  it('shows, copies, and regenerates the security API key', async () => {
    vi.mocked(api.authConfig).mockResolvedValue({ mode: 'enabled', apiKey: 'api-secret', username: 'admin' })
    vi.mocked(api.authRegenerateApiKey).mockResolvedValue({ apiKey: 'rotated-secret' })

    renderSettings()

    await screen.findByRole('heading', { name: 'Security' })
    const security = sectionForHeading('Security')
    expect(security.queryByText('api-secret')).not.toBeInTheDocument()

    fireEvent.click(security.getByRole('button', { name: 'Show' }))
    expect(security.getByText('api-secret')).toBeInTheDocument()
    fireEvent.click(security.getByRole('button', { name: 'Hide' }))
    expect(security.queryByText('api-secret')).not.toBeInTheDocument()

    fireEvent.click(security.getByRole('button', { name: 'Copy' }))
    await waitFor(() => {
      expect(navigator.clipboard.writeText).toHaveBeenCalledWith('api-secret')
    })
    expect(await security.findByRole('button', { name: 'Copied' })).toBeInTheDocument()

    fireEvent.click(security.getByRole('button', { name: 'Regenerate' }))
    // In-app modal since #2359. The message is an i18n key here because this
    // suite stubs t to return keys.
    await acceptConfirm()
    await waitFor(() => expect(api.authRegenerateApiKey).toHaveBeenCalled())
    expect(await security.findByText('rotated-secret')).toBeInTheDocument()
  })

  it('shows manual copy fallback when security API key clipboard access is blocked', async () => {
    vi.mocked(api.authConfig).mockResolvedValue({ mode: 'enabled', apiKey: 'api-secret', username: 'admin' })
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
      configurable: true,
    })

    renderSettings()

    await screen.findByRole('heading', { name: 'Security' })
    const security = sectionForHeading('Security')
    expect(security.queryByDisplayValue('api-secret')).not.toBeInTheDocument()

    fireEvent.click(security.getByRole('button', { name: 'Copy' }))
    await waitFor(() => {
      expect(navigator.clipboard.writeText).toHaveBeenCalledWith('api-secret')
    })

    expect(await security.findByRole('status')).toHaveTextContent('Clipboard access is blocked')
    expect(security.getByLabelText('Text to copy')).toHaveValue('api-secret')
  })

  it('validates and submits password changes', async () => {
    renderSettings()

    await screen.findByRole('heading', { name: 'Security' })
    const security = sectionForHeading('Security')
    const current = security.getByPlaceholderText('Current password')
    const next = security.getByPlaceholderText('New password')
    const confirm = security.getByPlaceholderText('Confirm new password')
    const submit = security.getByRole('button', { name: 'Change password' })

    fireEvent.change(current, { target: { value: 'old-password' } })
    fireEvent.change(next, { target: { value: 'long-enough' } })
    fireEvent.change(confirm, { target: { value: 'different' } })
    fireEvent.click(submit)

    expect(await security.findByText('New passwords do not match')).toBeInTheDocument()
    expect(api.authChangePassword).not.toHaveBeenCalled()

    fireEvent.change(next, { target: { value: 'short' } })
    fireEvent.change(confirm, { target: { value: 'short' } })
    fireEvent.click(submit)

    expect(await security.findByText('Password must be at least 8 characters')).toBeInTheDocument()
    expect(api.authChangePassword).not.toHaveBeenCalled()

    fireEvent.change(next, { target: { value: 'long-enough' } })
    fireEvent.change(confirm, { target: { value: 'long-enough' } })
    fireEvent.click(submit)

    await waitFor(() => {
      expect(api.authChangePassword).toHaveBeenCalledWith('old-password', 'long-enough')
    })
    expect(await security.findByText('Password updated')).toBeInTheDocument()
    expect(current).toHaveValue('')
    expect(next).toHaveValue('')
    expect(confirm).toHaveValue('')
  })

  it('renders OIDC empty state and adds a provider with callback preview', async () => {
    vi.mocked(api.oidcRedirectBase).mockResolvedValue({
      base: 'https://bindery.example.com',
      callback_path: '/api/v1/auth/oidc/{id}/callback',
      configured: true,
    })

    renderSettings()

    expect(await screen.findByText('settings.oidc.empty')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'settings.oidc.addButton' }))

    const form = screen.getByText('settings.oidc.addHeading').closest('form')
    if (!form) throw new Error('OIDC add form not found')
    const oidcForm = within(form)
    const inputs = Array.from(form.querySelectorAll('input')) as HTMLInputElement[]

    fireEvent.change(oidcForm.getByPlaceholderText('google'), { target: { value: ' okta ' } })
    fireEvent.change(oidcForm.getByPlaceholderText('Google'), { target: { value: ' Okta ' } })
    expect(await screen.findByText('https://bindery.example.com/api/v1/auth/oidc/okta/callback')).toBeInTheDocument()
    fireEvent.change(oidcForm.getByPlaceholderText('https://accounts.google.com'), {
      target: { value: ' https://issuer.example.com ' },
    })
    fireEvent.change(inputs[3], { target: { value: ' client-id ' } })
    fireEvent.change(inputs[4], { target: { value: ' client-secret ' } })
    fireEvent.change(inputs[5], { target: { value: 'openid email profile groups' } })

    const add = oidcForm.getByRole('button', { name: 'settings.oidc.addSave' })
    expect(add).toBeEnabled()
    fireEvent.click(add)

    await waitFor(() => {
      expect(api.oidcSetProviders).toHaveBeenCalledWith([
        {
          id: 'okta',
          name: 'Okta',
          issuer: 'https://issuer.example.com',
          client_id: 'client-id',
          client_secret: 'client-secret',
          scopes: ['openid', 'email', 'profile', 'groups'],
        },
      ])
    })
  })

  it('persists external API key controls without exposing stored Hardcover secrets', async () => {
    renderSettings({
      status: {
        version: 'dev',
        commit: 'unknown',
        buildDate: '',
        enhancedHardcoverApi: false,
        hardcoverTokenConfigured: true,
        enhancedHardcoverDisabledReason: 'admin_disabled',
      },
      settings: [
        { key: 'googlebooks.apiKey', value: '' },
        { key: 'hardcover.enhanced_series_enabled', value: 'false' },
      ],
    })

    await openApiKeysTab()
    const apiKeys = sectionForHeading('settings.general.apiKeys')

    // The key is write-only (#2351), so the field is always empty on load and
    // its placeholder says so rather than showing an example key.
    const googleKeyInput = apiKeys.getByPlaceholderText('Saved key is hidden. Enter a new key to replace it.')
    fireEvent.change(googleKeyInput, { target: { value: 'AIza-test-key' } })
    fireEvent.blur(googleKeyInput)
    await waitFor(() => {
      expect(api.setSetting).toHaveBeenCalledWith('googlebooks.apiKey', 'AIza-test-key')
    })

    expect(apiKeys.getByText('Token configured')).toBeInTheDocument()
    expect(apiKeys.getByPlaceholderText('Saved token is hidden. Enter a new token to rotate it.')).toHaveValue('')
    expect(apiKeys.queryByText('stored-hc-secret')).not.toBeInTheDocument()

    fireEvent.click(apiKeys.getByRole('button', { name: 'Clear Hardcover API token' }))
    await waitFor(() => {
      expect(api.setSetting).toHaveBeenCalledWith('hardcover.api_token', '')
    })
  })

  it('requires saved Audiobookshelf settings before starting an import', async () => {
    vi.mocked(api.absConfig).mockResolvedValue({
      featureEnabled: true,
      baseUrl: 'https://abs.example.com',
      label: 'Shelf',
      enabled: true,
      libraryId: 'lib-books',
      libraryIds: ['lib-books'],
      pathRemap: '/abs:/books',
      apiKeyConfigured: true,
    })
    vi.mocked(api.absSetConfig).mockImplementation(async data => ({
      featureEnabled: true,
      baseUrl: data.baseUrl,
      label: data.label,
      enabled: data.enabled,
      libraryId: data.libraryId,
      libraryIds: data.libraryIds ?? [data.libraryId],
      pathRemap: data.pathRemap,
      apiKeyConfigured: true,
    }))

    renderSettings()

    fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.abs' }))
    const preview = await screen.findByRole('button', { name: 'Preview changes' })
    expect(preview).toBeEnabled()

    fireEvent.change(screen.getByPlaceholderText('/audiobookshelf:/books/audiobookshelf,/abs:/books'), { target: { value: '/draft:/books' } })
    expect(preview).toBeDisabled()
    expect(screen.getByText('Save Audiobookshelf settings before starting an import so the run uses the stored source configuration.')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Save source' }))
    await waitFor(() => {
      expect(api.absSetConfig).toHaveBeenCalledWith({
        baseUrl: 'https://abs.example.com',
        apiKey: undefined,
        label: 'Shelf',
        enabled: true,
        libraryId: 'lib-books',
        libraryIds: ['lib-books'],
        pathRemap: '/draft:/books',
      })
    })
    await waitFor(() => expect(preview).toBeEnabled())

    fireEvent.click(preview)
    await waitFor(() => {
      expect(api.absImportStart).toHaveBeenCalledWith({ dryRun: true })
    })
  })

  it('uses a multi-library selector instead of the old Audiobookshelf library dropdown', async () => {
    vi.mocked(api.absConfig).mockResolvedValue({
      featureEnabled: true,
      baseUrl: 'https://abs.example.com',
      label: 'Shelf',
      enabled: true,
      libraryId: 'lib-books',
      libraryIds: ['lib-books', 'lib-audio'],
      pathRemap: '/abs:/books',
      apiKeyConfigured: true,
    })
    vi.mocked(api.absLibraries).mockResolvedValue([
      { id: 'lib-books', name: 'Books', mediaType: 'book', icon: '', provider: 'local', folders: [] },
      { id: 'lib-audio', name: 'Audiobooks', mediaType: 'book', icon: '', provider: 'audible', folders: [] },
    ])

    renderSettings()

    fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.abs' }))
    expect(await screen.findByRole('heading', { name: 'Libraries' })).toBeInTheDocument()
    expect(screen.queryByLabelText('Library')).not.toBeInTheDocument()
    expect(screen.getByRole('checkbox', { name: /Books/ })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: /Audiobooks/ })).toBeChecked()
  })

  it('labels recent Audiobookshelf import runs by library', async () => {
    vi.mocked(api.absConfig).mockResolvedValue({
      featureEnabled: true,
      baseUrl: 'https://abs.example.com',
      label: 'Shelf',
      enabled: true,
      libraryId: 'lib-books',
      libraryIds: ['lib-books', 'lib-audio'],
      pathRemap: '/abs:/books',
      apiKeyConfigured: true,
    })
    vi.mocked(api.absLibraries).mockResolvedValue([
      { id: 'lib-books', name: 'Books', mediaType: 'book', icon: '', provider: 'local', folders: [] },
      { id: 'lib-audio', name: 'Audiobooks', mediaType: 'book', icon: '', provider: 'audible', folders: [] },
    ])
    vi.mocked(api.absImportRuns).mockResolvedValue([
      makeABSImportRun(42, 'lib-books'),
      makeABSImportRun(43, 'lib-audio'),
    ])

    renderSettings()

    fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.abs' }))

    expect(await screen.findByText(/Shelf · Books \(lib-books\)/)).toBeInTheDocument()
    expect(screen.getByText(/Shelf · Audiobooks \(lib-audio\)/)).toBeInTheDocument()
  })

  it('saves all selected Audiobookshelf libraries', async () => {
    vi.mocked(api.absConfig).mockResolvedValue({
      featureEnabled: true,
      baseUrl: 'https://abs.example.com',
      label: 'Shelf',
      enabled: true,
      libraryId: 'lib-books',
      libraryIds: ['lib-books'],
      pathRemap: '/abs:/books',
      apiKeyConfigured: true,
    })
    vi.mocked(api.absLibraries).mockResolvedValue([
      { id: 'lib-books', name: 'Books', mediaType: 'book', icon: '', provider: 'local', folders: [] },
      { id: 'lib-audio', name: 'Audiobooks', mediaType: 'book', icon: '', provider: 'audible', folders: [] },
    ])
    vi.mocked(api.absSetConfig).mockImplementation(async data => ({
      featureEnabled: true,
      baseUrl: data.baseUrl,
      label: data.label,
      enabled: data.enabled,
      libraryId: data.libraryId,
      libraryIds: data.libraryIds ?? [],
      pathRemap: data.pathRemap,
      apiKeyConfigured: true,
    }))

    renderSettings()

    fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.abs' }))
    fireEvent.click(await screen.findByRole('checkbox', { name: /Audiobooks/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Save source' }))

    await waitFor(() => {
      expect(api.absSetConfig).toHaveBeenCalledWith({
        baseUrl: 'https://abs.example.com',
        apiKey: undefined,
        label: 'Shelf',
        enabled: true,
        libraryId: 'lib-books',
        libraryIds: ['lib-books', 'lib-audio'],
        pathRemap: '/abs:/books',
      })
    })
  })

  it('keeps ABS import disabled until selected libraries are saved', async () => {
    vi.mocked(api.absConfig).mockResolvedValue({
      featureEnabled: true,
      baseUrl: 'https://abs.example.com',
      label: 'Shelf',
      enabled: true,
      libraryId: '',
      libraryIds: [],
      pathRemap: '/abs:/books',
      apiKeyConfigured: true,
    })
    vi.mocked(api.absLibraries).mockResolvedValue([
      { id: 'lib-books', name: 'Books', mediaType: 'book', icon: '', provider: 'local', folders: [] },
    ])
    vi.mocked(api.absSetConfig).mockImplementation(async data => ({
      featureEnabled: true,
      baseUrl: data.baseUrl,
      label: data.label,
      enabled: data.enabled,
      libraryId: data.libraryId,
      libraryIds: data.libraryIds ?? [],
      pathRemap: data.pathRemap,
      apiKeyConfigured: true,
    }))

    renderSettings()

    fireEvent.click(await screen.findByRole('link', { name: 'settings.tabs.abs' }))
    const preview = await screen.findByRole('button', { name: 'Preview changes' })
    expect(preview).toBeDisabled()
    fireEvent.click(await screen.findByRole('checkbox', { name: /Books/ }))
    expect(preview).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Save source' }))
    await waitFor(() => expect(preview).toBeEnabled())
  })

  it('adds an indexer with parsed categories', async () => {
    renderSettings()
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.indexers.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.namePlaceholderExample'), { target: { value: 'SceneNZBs' } })
    fireEvent.change(screen.getByDisplayValue('settings.indexers.form.typeNewznab'), { target: { value: 'torznab' } })
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.urlPlaceholderExample'), { target: { value: 'http://prowlarr:9696/1/api' } })
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.apiKey'), { target: { value: 'scene-key' } })
    fireEvent.change(screen.getByDisplayValue('7020'), { target: { value: '7020, 7120, bad, 3030' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.addIndexer).toHaveBeenCalledWith({
        name: 'SceneNZBs',
        url: 'http://prowlarr:9696/1/api',
        apiKey: 'scene-key',
        type: 'torznab',
        categories: [7020, 7120, 3030],
        includeParentCategories: false,
        priority: 0,
        enabled: true,
        seedRatio: null,
        seedTimeMinutes: null,
        inactiveSeedTimeMinutes: null,
        freeleechOnly: false,
        dailyQueryLimit: null,
        downloadClientId: null,
      })
    })
    expect(await screen.findByText('SceneNZBs')).toBeInTheDocument()
  })

  it('edits an indexer while preserving existing fields', async () => {
    const indexer = makeIndexer({ id: 7, name: 'Old Indexer', categories: [7020, 3030], enabled: true })

    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.namePlaceholder'), { target: { value: 'DrunkenSlug' } })
    fireEvent.change(screen.getByDisplayValue('settings.indexers.form.typeNewznabUsenet'), { target: { value: 'torznab' } })
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.urlPlaceholder'), { target: { value: 'https://slug.example.com/api' } })
    fireEvent.change(screen.getByPlaceholderText('••••••••'), { target: { value: 'slug-key' } })
    fireEvent.change(screen.getByDisplayValue('7020, 3030'), { target: { value: '7020, bad, 3030' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(7, {
        ...indexer,
        name: 'DrunkenSlug',
        type: 'torznab',
        url: 'https://slug.example.com/api',
        apiKey: 'slug-key',
        categories: [7020, 3030],
        includeParentCategories: false,
        seedRatio: null,
        seedTimeMinutes: null,
        inactiveSeedTimeMinutes: null,
        freeleechOnly: false,
        dailyQueryLimit: null,
        downloadClientId: null,
      })
    })
    expect(await screen.findByText('DrunkenSlug')).toBeInTheDocument()
  })

  it('loads and changes the broad parent category option', async () => {
    const indexer = makeIndexer({ id: 8, name: 'Parent Indexer', categories: [7000, 7020], includeParentCategories: true })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    const checkbox = screen.getByRole('checkbox', { name: /settings\.indexers\.form\.includeParentCategories/ })
    expect(checkbox).toBeChecked()
    expect(screen.getByText('settings.indexers.form.includeParentCategoriesHint')).toBeInTheDocument()
    fireEvent.click(checkbox)
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(8, expect.objectContaining({ includeParentCategories: false }))
    })
  })

  it('saves a numeric per-indexer seed ratio', async () => {
    const indexer = makeIndexer({ id: 11, name: 'RatioIdx' })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.seedRatioPlaceholder'), { target: { value: '1.5' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(11, expect.objectContaining({ seedRatio: 1.5 }))
    })
  })

  it('saves the unlimited seed-ratio sentinel via the toggle', async () => {
    const indexer = makeIndexer({ id: 12, name: 'UnlimitedIdx' })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    fireEvent.click(screen.getByLabelText('settings.indexers.form.seedRatioUnlimited'))
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(12, expect.objectContaining({ seedRatio: -1 }))
    })
  })

  it('round-trips an existing -1 seed ratio as the unlimited toggle', async () => {
    const indexer = makeIndexer({ id: 13, name: 'PreUnlimited', seedRatio: -1 })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    expect(screen.getByLabelText('settings.indexers.form.seedRatioUnlimited')).toBeChecked()
  })

  it('saves per-indexer seed time and inactive seed time in minutes (#2206)', async () => {
    const indexer = makeIndexer({ id: 31, name: 'TimedIdx' })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    expect(screen.getByText('settings.indexers.form.seedTimeHint')).toBeInTheDocument()
    fireEvent.change(screen.getByLabelText('settings.indexers.form.seedTime'), { target: { value: '4320' } })
    // A fraction rounds down to whole minutes.
    fireEvent.change(screen.getByLabelText('settings.indexers.form.inactiveSeedTime'), { target: { value: '90.7' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(31, expect.objectContaining({ seedTimeMinutes: 4320, inactiveSeedTimeMinutes: 90 }))
    })
  })

  it('clears stored seed times to null, and reads zero as blank rather than a limit', async () => {
    const indexer = makeIndexer({ id: 32, name: 'ClearIdx', seedTimeMinutes: 600, inactiveSeedTimeMinutes: 60 })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    const seedTime = screen.getByLabelText('settings.indexers.form.seedTime')
    const inactive = screen.getByLabelText('settings.indexers.form.inactiveSeedTime')
    expect(seedTime).toHaveValue(600)
    expect(inactive).toHaveValue(60)
    fireEvent.change(seedTime, { target: { value: '' } })
    fireEvent.change(inactive, { target: { value: '0' } })
    fireEvent.blur(inactive)
    expect(inactive).toHaveValue(null)
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(32, expect.objectContaining({ seedTimeMinutes: null, inactiveSeedTimeMinutes: null }))
    })
  })

  it('marks a seed time that came from Prowlarr', async () => {
    const indexer = makeIndexer({ id: 33, name: 'ProwlarrTimed', seedTimeMinutes: 2880, seedTimeSource: 'prowlarr' })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    expect(screen.getByText('settings.indexers.form.seedTimeFromProwlarr')).toBeInTheDocument()
  })

  it('sends seed times when adding an indexer', async () => {
    renderSettings()
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.indexers.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.namePlaceholderExample'), { target: { value: 'Tracker' } })
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.urlPlaceholderExample'), { target: { value: 'http://prowlarr:9696/2/api' } })
    fireEvent.change(screen.getByLabelText('settings.indexers.form.seedTime'), { target: { value: '10080' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.addIndexer).toHaveBeenCalledWith(expect.objectContaining({ seedTimeMinutes: 10080, inactiveSeedTimeMinutes: null }))
    })
  })

  it('saves a per-indexer daily query limit', async () => {
    const indexer = makeIndexer({ id: 21, name: 'CappedIdx' })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    fireEvent.change(screen.getByPlaceholderText('settings.indexers.form.dailyQueryLimitPlaceholder'), { target: { value: '1000' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(21, expect.objectContaining({ dailyQueryLimit: 1000 }))
    })
  })

  it('clears a daily query limit back to unlimited', async () => {
    const indexer = makeIndexer({ id: 22, name: 'UncapMe', dailyQueryLimit: 500 })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    const field = screen.getByPlaceholderText('settings.indexers.form.dailyQueryLimitPlaceholder')
    expect(field).toHaveValue(500)
    fireEvent.change(field, { target: { value: '' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(22, expect.objectContaining({ dailyQueryLimit: null }))
    })
  })

  it('shows when a rate limited indexer resumes, in place of the stored failure', async () => {
    renderSettings({
      indexers: [
        makeIndexer({
          id: 26, name: 'Held',
          cooldownUntil: '2026-09-16T15:00:00Z', cooldownReason: 'HTTP 429: error code: 1015',
          lastError: 'HTTP 429: error code: 1015', lastFailureAt: '2026-09-16T12:00:00Z',
        }),
        makeIndexer({ id: 27, name: 'Failed', lastError: 'connection refused', lastFailureAt: '2026-09-16T12:00:00Z' }),
      ],
    })
    await openIndexersTab()

    const held = await screen.findByText('settings.indexers.cooldown')
    expect(held.parentElement?.className).toContain('warning')
    // The held indexer shows the resume line only; the other one keeps the
    // stored failure line.
    expect(screen.getAllByText(/settings\.indexers\.healthFail/)).toHaveLength(1)
  })

  it('shows daily query usage on a capped indexer, and says so once the cap is reached', async () => {
    renderSettings({
      indexers: [
        makeIndexer({ id: 23, name: 'PartlySpent', dailyQueryLimit: 1000, dailyQueriesUsed: 412 }),
        makeIndexer({ id: 24, name: 'FullySpent', dailyQueryLimit: 300, dailyQueriesUsed: 300 }),
        makeIndexer({ id: 25, name: 'Uncapped' }),
      ],
    })
    await openIndexersTab()

    expect(await screen.findByText('settings.indexers.quotaUsage')).toBeInTheDocument()
    // The i18n mock returns the key, so the interpolated numbers are not
    // visible here. What is worth pinning is the styling difference: the
    // reached row is warning, the partly spent one is not, because a capped
    // indexer that looks idle is the failure this line exists to prevent.
    const reached = screen.getByText('settings.indexers.quotaReached')
    expect(reached.parentElement?.className).toContain('warning')
    expect(screen.getByText('settings.indexers.quotaUsage').parentElement?.className).not.toContain('warning')
    // One usage line and one reached line, so the uncapped indexer rendered
    // neither rather than "0 of 0".
    expect(screen.getAllByText(/settings\.indexers\.quota/)).toHaveLength(2)
  })

  it('rounds a fractional daily query limit down instead of silently keeping the old one', async () => {
    const indexer = makeIndexer({ id: 26, name: 'FractionIdx', dailyQueryLimit: 500 })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    const field = screen.getByPlaceholderText('settings.indexers.form.dailyQueryLimitPlaceholder')
    fireEvent.change(field, { target: { value: '1.5' } })
    fireEvent.blur(field)
    expect(field).toHaveValue(1)
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(26, expect.objectContaining({ dailyQueryLimit: 1 }))
    })
  })

  it('saves the freeleech-only auto-grab toggle', async () => {
    const indexer = makeIndexer({ id: 14, name: 'FreeleechIdx' })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    fireEvent.click(screen.getByLabelText('settings.indexers.form.freeleechOnly'))
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(14, expect.objectContaining({ freeleechOnly: true }))
    })
  })

  it('initializes the freeleech-only toggle from the existing indexer', async () => {
    const indexer = makeIndexer({ id: 15, name: 'PreFreeleech', freeleechOnly: true })
    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    expect(screen.getByLabelText('settings.indexers.form.freeleechOnly')).toBeChecked()
  })

  it('toggles and deletes an indexer', async () => {
    const indexer = makeIndexer({ id: 8, name: 'Toggle Indexer', enabled: true })
    vi.mocked(api.updateIndexer).mockResolvedValue({ ...indexer, enabled: false })

    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    fireEvent.click(screen.getByTitle('common.disable'))
    await waitFor(() => {
      expect(api.updateIndexer).toHaveBeenCalledWith(8, { ...indexer, enabled: false })
    })
    expect(await screen.findByTitle('common.enable')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'common.delete' }))
    fireEvent.click(screen.getByRole('button', { name: 'common.yes' }))
    await waitFor(() => expect(api.deleteIndexer).toHaveBeenCalledWith(8))
    await waitFor(() => expect(screen.queryByText('Toggle Indexer')).not.toBeInTheDocument())
  })

  it('renders indexer test success, warning, and failure states', async () => {
    const indexer = makeIndexer({ id: 9, name: 'Probe Indexer' })

    renderSettings({ indexers: [indexer] })
    await openIndexersTab()

    vi.mocked(api.testIndexer).mockResolvedValueOnce({ ok: true, status: 200, categories: 12, bookSearch: true, latencyMs: 20, searchResults: 3 })
    fireEvent.click(screen.getByRole('button', { name: 'common.test' }))
    await waitFor(() => expect(api.testIndexer).toHaveBeenCalledWith(9))
    expect(await screen.findByText('settings.indexers.testOk')).toBeInTheDocument()

    vi.mocked(api.testIndexer).mockResolvedValueOnce({ ok: true, status: 200, categories: 12, bookSearch: true, latencyMs: 20, searchResults: 0, searchError: 'no book results' })
    fireEvent.click(screen.getByRole('button', { name: 'common.test' }))
    expect(await screen.findByText(/settings\.indexers\.testWarn/)).toBeInTheDocument()
    expect(screen.getByText(/no book results/)).toBeInTheDocument()

    vi.mocked(api.testIndexer).mockRejectedValueOnce(new Error('bad key'))
    fireEvent.click(screen.getByRole('button', { name: 'common.test' }))
    expect(await screen.findByText('settings.indexers.testFail')).toBeInTheDocument()
  })

  it('adds Prowlarr and immediately syncs refreshed indexers', async () => {
    const added = makeProwlarr({ id: 31, name: 'Main Prowlarr', url: 'http://prowlarr:9696' })
    vi.mocked(api.addProwlarr).mockResolvedValue(added)
    vi.mocked(api.syncProwlarr).mockResolvedValue({ added: 2, updated: 1, removed: 0 })
    vi.mocked(api.listProwlarr).mockResolvedValueOnce([]).mockResolvedValueOnce([{ ...added, lastSyncAt: '2026-05-06T12:00:00Z' }])

    renderSettings()
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.prowlarr.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('settings.prowlarr.namePlaceholder'), { target: { value: 'Main Prowlarr' } })
    fireEvent.change(screen.getByPlaceholderText('settings.prowlarr.urlPlaceholder'), { target: { value: 'http://prowlarr:9696' } })
    fireEvent.change(screen.getByPlaceholderText('settings.prowlarr.apiKeyPlaceholder'), { target: { value: 'prowlarr-secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'settings.prowlarr.saveAndSync' }))

    await waitFor(() => {
      expect(api.addProwlarr).toHaveBeenCalledWith({
        name: 'Main Prowlarr',
        url: 'http://prowlarr:9696',
        apiKey: 'prowlarr-secret',
        syncOnStartup: true,
        enabled: true,
      })
    })
    await waitFor(() => expect(api.syncProwlarr).toHaveBeenCalledWith(31))
    await waitFor(() => expect(api.listProwlarr).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(api.listIndexers).toHaveBeenCalledTimes(2))
  })

  it('keeps a newly added Prowlarr instance when immediate sync fails', async () => {
    const added = makeProwlarr({ id: 32, name: 'Fallback Prowlarr' })
    vi.mocked(api.addProwlarr).mockResolvedValue(added)
    vi.mocked(api.syncProwlarr).mockRejectedValue(new Error('sync failed'))

    renderSettings()
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.prowlarr.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('settings.prowlarr.namePlaceholder'), { target: { value: 'Fallback Prowlarr' } })
    fireEvent.change(screen.getByPlaceholderText('settings.prowlarr.urlPlaceholder'), { target: { value: 'http://prowlarr:9696' } })
    fireEvent.change(screen.getByPlaceholderText('settings.prowlarr.apiKeyPlaceholder'), { target: { value: 'prowlarr-secret' } })
    fireEvent.click(screen.getByRole('button', { name: 'settings.prowlarr.saveAndSync' }))

    await waitFor(() => expect(api.syncProwlarr).toHaveBeenCalledWith(32))
    expect(await screen.findByText('Fallback Prowlarr')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'settings.prowlarr.saveAndSync' })).not.toBeInTheDocument()
  })

  it('tests, syncs, and deletes an existing Prowlarr instance', async () => {
    const prowlarr = makeProwlarr({ id: 33, name: 'Library Prowlarr', lastSyncAt: '2026-05-06T12:00:00Z' })

    renderSettings({ prowlarr: [prowlarr], indexers: [makeIndexer({ id: 11, prowlarrInstanceId: 33 })] })
    vi.mocked(api.syncProwlarr).mockResolvedValue({ added: 1, updated: 2, removed: 3 })
    vi.mocked(api.listProwlarr).mockResolvedValue([{ ...prowlarr, lastSyncAt: '2026-05-06T13:00:00Z' }])
    await openIndexersTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.prowlarr.test' }))
    await waitFor(() => expect(api.testProwlarr).toHaveBeenCalledWith(33))
    expect(await screen.findByText('settings.prowlarr.connectedVersion')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'settings.prowlarr.syncNow' }))
    await waitFor(() => expect(api.syncProwlarr).toHaveBeenCalledWith(33))
    expect(await screen.findByText('settings.prowlarr.synced')).toBeInTheDocument()
    await waitFor(() => expect(api.listIndexers).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(api.listProwlarr).toHaveBeenCalledTimes(2))

    fireEvent.click(screen.getByRole('button', { name: 'settings.prowlarr.delete' }))
    await acceptConfirm()
    await waitFor(() => expect(api.deleteProwlarr).toHaveBeenCalledWith(33))
    await waitFor(() => expect(screen.queryByText('Library Prowlarr')).not.toBeInTheDocument())
  })

  it('adds a SABnzbd download client with API key, SSL, URL Base, and category mapping', async () => {
    renderSettings()
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('Name'), { target: { value: 'SAB Books' } })
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'sabnzbd' } })
    fireEvent.change(screen.getByPlaceholderText('Port'), { target: { value: '8085' } })
    fireEvent.click(screen.getByRole('checkbox', { name: 'Use SSL' }))
    fireEvent.change(screen.getByPlaceholderText('/sabnzbd'), { target: { value: ' /sab ' } })
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'sab-secret' } })
    fireEvent.change(screen.getByDisplayValue('books'), { target: { value: 'ebooks' } })
    fireEvent.change(screen.getByLabelText('Download client path remap'), { target: { value: ' /media:/books ' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.addDownloadClient).toHaveBeenCalledWith({
        name: 'SAB Books',
        host: 'sabnzbd',
        port: 8085,
        apiKey: 'sab-secret',
        username: '',
        password: '',
        category: 'ebooks',
        categoryAudiobook: '',
        pathRemap: '/media:/books',
        type: 'sabnzbd',
        enabled: true,
        useSsl: true,
        urlBase: '/sab',
        enabledForBooks: true,
        enabledForAudiobooks: true,
        priority: 0,
      })
    })
    expect(await screen.findByText('SAB Books')).toBeInTheDocument()
  })

  it('updates add-client defaults and clears stale credentials when switching types', async () => {
    renderSettings()
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'stale-key' } })

    fireEvent.change(clientTypeSelect(), { target: { value: 'nzbget' } })
    expect(screen.getByPlaceholderText('Name')).toHaveValue('NZBGet')
    expect(screen.getByPlaceholderText('Port')).toHaveValue('6789')
    expect(screen.getByPlaceholderText('Username')).toBeInTheDocument()
    expect(screen.getByPlaceholderText('Password')).toHaveValue('')

    fireEvent.change(clientTypeSelect(), { target: { value: 'qbittorrent' } })
    expect(screen.getByPlaceholderText('Name')).toHaveValue('qBittorrent')
    expect(screen.getByPlaceholderText('Port')).toHaveValue('8080')

    fireEvent.change(clientTypeSelect(), { target: { value: 'transmission' } })
    expect(screen.getByPlaceholderText('Name')).toHaveValue('Transmission')
    expect(screen.getByPlaceholderText('Port')).toHaveValue('9091')
    expect(screen.getByText('Download Directory')).toBeInTheDocument()

    fireEvent.change(clientTypeSelect(), { target: { value: 'deluge' } })
    expect(screen.getByPlaceholderText('Name')).toHaveValue('Deluge')
    expect(screen.getByPlaceholderText('Port')).toHaveValue('8112')
    expect(screen.getByText('Category / Label')).toBeInTheDocument()
    expect(screen.queryByPlaceholderText('Username')).not.toBeInTheDocument()

    // rTorrent authenticates with HTTP basic auth, so — unlike Deluge — it has
    // a username, and its URL Base is the full RPC path rather than a prefix.
    fireEvent.change(clientTypeSelect(), { target: { value: 'rtorrent' } })
    expect(screen.getByPlaceholderText('Name')).toHaveValue('rTorrent')
    expect(screen.getByPlaceholderText('Port')).toHaveValue('8080')
    expect(screen.getByText('Category / Label')).toBeInTheDocument()
    expect(screen.getByPlaceholderText('Username')).toBeInTheDocument()
    expect(screen.getByPlaceholderText('/RPC2')).toBeInTheDocument()
    expect(screen.getByText('settings.clients.rtorrentCategoryHelp')).toBeInTheDocument()
  })

  it.each([
    { type: 'nzbget', name: 'NZBGet', port: 6789, username: 'nzb-user', password: 'nzb-pass', category: 'books' },
    { type: 'qbittorrent', name: 'qBittorrent', port: 8080, username: 'qbit-user', password: 'qbit-pass', category: 'ebooks' },
    { type: 'transmission', name: 'Transmission', port: 9091, username: 'tr-user', password: 'tr-pass', category: '/downloads/books' },
    { type: 'deluge', name: 'Deluge', port: 8112, username: '', password: 'deluge-pass', category: 'books-audio' },
    { type: 'rtorrent', name: 'rTorrent', port: 8080, username: 'rt-user', password: 'rt-pass', category: 'books' },
  ])('maps $name download client credentials on add', async ({ type, name, port, username, password, category }) => {
    renderSettings()
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(clientTypeSelect(), { target: { value: type } })
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: `${type}.local` } })
    if (username) {
      fireEvent.change(screen.getByPlaceholderText('Username'), { target: { value: username } })
    }
    fireEvent.change(screen.getByPlaceholderText('Password'), { target: { value: password } })
    fireEvent.change(screen.getByDisplayValue('books'), { target: { value: category } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.addDownloadClient).toHaveBeenCalledWith({
        name,
        host: `${type}.local`,
        port,
        username,
        password,
        apiKey: '',
        category,
        categoryAudiobook: '',
        pathRemap: '',
        type,
        enabled: true,
        useSsl: false,
        urlBase: '',
        enabledForBooks: true,
        enabledForAudiobooks: true,
        priority: 0,
        // qBittorrent and Transmission carry the remove-on-import toggle, off
        // by default. The other clients have no removal wired up, so the form
        // omits it.
        ...(type === 'qbittorrent' || type === 'transmission' ? { removeOnImport: false } : {}),
      })
    })
  })

  it('edits a download client with credential remapping, SSL, URL Base, and category updates', async () => {
    const client = makeClient({ id: 44, name: 'Old SAB', host: 'sab-old' })

    renderSettings({ clients: [client] })
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    fireEvent.change(screen.getByPlaceholderText('Name'), { target: { value: 'qBit Books' } })
    fireEvent.change(clientTypeSelect(), { target: { value: 'qbittorrent' } })
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'qbittorrent' } })
    fireEvent.change(screen.getByPlaceholderText('Port'), { target: { value: '8081' } })
    fireEvent.click(screen.getByRole('checkbox', { name: 'Use SSL' }))
    fireEvent.change(screen.getByPlaceholderText('/sabnzbd'), { target: { value: ' /qbittorrent ' } })
    fireEvent.change(screen.getByPlaceholderText('Username'), { target: { value: 'qbit-user' } })
    fireEvent.change(screen.getByPlaceholderText('Password'), { target: { value: 'qbit-pass' } })
    fireEvent.change(screen.getByDisplayValue('books'), { target: { value: 'ebooks' } })
    fireEvent.change(screen.getByLabelText('Download client path remap'), { target: { value: ' /media:/books ' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      // clearApiKey rather than apiKey: ''. An empty string now means "keep
      // the stored value", so abandoning the API key takes the explicit flag.
      expect(api.updateDownloadClient).toHaveBeenCalledWith(44, {
        id: 44,
        enabled: true,
        name: 'qBit Books',
        type: 'qbittorrent',
        host: 'qbittorrent',
        port: 8081,
        username: 'qbit-user',
        password: 'qbit-pass',
        clearApiKey: true,
        category: 'ebooks',
        categoryAudiobook: '',
        pathRemap: '/media:/books',
        // The type switched to a torrent client, so the toggle is now part of
        // the payload; the form leaves it off unless the user ticks it.
        removeOnImport: false,
        useSsl: true,
        urlBase: '/qbittorrent',
        enabledForBooks: true,
        enabledForAudiobooks: true,
        priority: 0,
      })
    })
    expect(await screen.findByText('qBit Books')).toBeInTheDocument()
  })

  // #700: per-media-type categories. Verifies the audiobook category field
  // round-trips through the add form. The transmission case is excluded — its
  // "Category" field is repurposed as a download-directory override; an audiobook
  // category for it would need a separate path UI (left to a follow-up).
  it('adds a download client with a separate audiobook category', async () => {
    renderSettings()
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'sabnzbd' } })
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'k' } })
    fireEvent.change(screen.getByDisplayValue('books'), { target: { value: 'ebooks' } })
    fireEvent.change(screen.getByPlaceholderText('settings.clients.audiobookCategoryPlaceholder'), { target: { value: ' audiobooks ' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.addDownloadClient).toHaveBeenCalledWith(expect.objectContaining({
        category: 'ebooks',
        categoryAudiobook: 'audiobooks',
      }))
    })
  })

  it('defaults media-type eligibility to both, and persists opting a client out of one', async () => {
    renderSettings()
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'sabnzbd' } })
    fireEvent.change(screen.getByPlaceholderText('API Key'), { target: { value: 'k' } })
    expect(screen.getByRole('checkbox', { name: 'settings.clients.enabledForBooks' })).toBeChecked()
    expect(screen.getByRole('checkbox', { name: 'settings.clients.enabledForAudiobooks' })).toBeChecked()

    fireEvent.click(screen.getByRole('checkbox', { name: 'settings.clients.enabledForAudiobooks' }))
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    await waitFor(() => {
      expect(api.addDownloadClient).toHaveBeenCalledWith(expect.objectContaining({
        enabledForBooks: true,
        enabledForAudiobooks: false,
      }))
    })
  })

  it('displays and sorts download clients by priority', async () => {
    const low = makeClient({ id: 51, name: 'Low priority', priority: 5 })
    const high = makeClient({ id: 52, name: 'High priority', priority: 1 })

    renderSettings({ clients: [low, high] })
    await openClientsTab()

    const names = screen.getAllByRole('heading', { level: 4 }).map(h => h.textContent)
    expect(names).toEqual(['High priority', 'Low priority'])
    expect(screen.getByText(/High priority/).closest('div')?.parentElement?.textContent).toContain('settings.clients.priorityLabel: 1')
  })

  it('shows qBittorrent path health errors under the client', async () => {
    const client = makeClient({
      id: 46,
      name: 'qBit Books',
      type: 'qbittorrent',
      health: { status: 'error', message: 'qBittorrent category "books" saves to "/media/downloads"; expected "/books/downloads"' },
    })

    renderSettings({ clients: [client] })
    await openClientsTab()

    expect(await screen.findByText(/expected "\/books\/downloads"/)).toBeInTheDocument()
  })

  it('toggles, tests, and deletes a download client', async () => {
    const client = makeClient({ id: 45, name: 'Client Actions', enabled: true })
    vi.mocked(api.updateDownloadClient).mockResolvedValue({ ...client, enabled: false })

    renderSettings({ clients: [client] })
    await openClientsTab()

    fireEvent.click(screen.getByTitle('common.disable'))
    await waitFor(() => {
      expect(api.updateDownloadClient).toHaveBeenCalledWith(45, { ...client, enabled: false })
    })
    expect(await screen.findByTitle('common.enable')).toBeInTheDocument()

    vi.mocked(api.testDownloadClient).mockResolvedValue({ message: 'Connection verified' })
    fireEvent.click(screen.getByRole('button', { name: 'common.test' }))
    await waitFor(() => expect(api.testDownloadClient).toHaveBeenCalledWith(45))
    expect(await screen.findByText('common.connOk')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'common.delete' }))
    fireEvent.click(screen.getByRole('button', { name: 'common.yes' }))
    await waitFor(() => expect(api.deleteDownloadClient).toHaveBeenCalledWith(45))
    await waitFor(() => expect(screen.queryByText('Client Actions')).not.toBeInTheDocument())
  })

  it('shows error message when adding a download client fails', async () => {
    renderSettings()
    vi.mocked(api.addDownloadClient).mockRejectedValue(new Error('Connection refused'))
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'settings.clients.addButton' }))
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'badhost' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    expect(await screen.findByText('Connection refused')).toBeInTheDocument()
    expect(api.addDownloadClient).toHaveBeenCalledOnce()
  })

  it('shows error message when editing a download client fails', async () => {
    const client = makeClient({ id: 55, name: 'Broken SAB' })

    renderSettings({ clients: [client] })
    vi.mocked(api.updateDownloadClient).mockRejectedValue(new Error('Server error'))
    await openClientsTab()

    fireEvent.click(screen.getByRole('button', { name: 'common.edit' }))
    fireEvent.change(screen.getByPlaceholderText('Host'), { target: { value: 'newhost' } })
    fireEvent.click(screen.getByRole('button', { name: 'common.save' }))

    expect(await screen.findByText('Server error')).toBeInTheDocument()
    expect(api.updateDownloadClient).toHaveBeenCalledOnce()
  })

  // #2269: a backup is a whole-database copy, so it carries every stored
  // credential in plain text. The realistic exposure is an operator attaching
  // one to a bug report or syncing it offsite without knowing that. The note
  // has to be on the screen unconditionally, not only once a backup exists.
  it('warns that a backup contains every stored credential, before any backup exists', async () => {
    vi.mocked(api.listBackups).mockResolvedValue([])
    renderSettings()
    await openLogsTab()

    expect(await screen.findByText('settings.general.backupSecretsNote')).toBeInTheDocument()
  })

  it('deletes a backup from the list', async () => {
    const backup = { name: 'bindery_20260513_120000.db', size: 1024 * 512, modTime: new Date().toISOString() }
    vi.mocked(api.listBackups).mockResolvedValue([backup])
    renderSettings()
    await openLogsTab()

    expect(await screen.findByText(backup.name)).toBeInTheDocument()

    const deleteBtn = screen.getByRole('button', { name: 'common.delete' })
    fireEvent.click(deleteBtn)
    await acceptConfirm()

    await waitFor(() => expect(api.deleteBackup).toHaveBeenCalledWith(backup.name))
    await waitFor(() => expect(screen.queryByText(backup.name)).not.toBeInTheDocument())
  })
})
