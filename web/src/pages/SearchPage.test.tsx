import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, useNavigate } from 'react-router'
import SearchPage from './SearchPage'
import { ApiError, api } from '../api/client'
import type { Download, SearchResult } from '../api/client'
import en from '../i18n/locales/en.json'

// Resolve a dotted i18n key against the real English locale so the test asserts
// against the strings the page actually renders.
function resolveKey(key: string): string | undefined {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  let node: any = en
  for (const part of key.split('.')) {
    if (node && typeof node === 'object' && part in node) node = node[part]
    else return undefined
  }
  return typeof node === 'string' ? node : undefined
}

function translate(key: string, arg?: unknown): string {
  const resolved = resolveKey(key)
  const fallback = typeof arg === 'string' ? arg : key
  let str = resolved ?? fallback
  if (arg && typeof arg === 'object') {
    for (const [k, v] of Object.entries(arg as Record<string, unknown>)) {
      str = str.replace(new RegExp(`{{\\s*${k}\\s*}}`, 'g'), String(v))
    }
  }
  return str
}

const translation = { t: translate }

vi.mock('react-i18next', () => ({
  useTranslation: () => translation,
}))

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      searchIndexers: vi.fn(),
      searchIndexersPhase: (q: string) => Promise.resolve((api.searchIndexers as unknown as (q: string) => Promise<SearchResult[] | undefined>)(q)).then(results => ({ results: results ?? [] })),
      grab: vi.fn(),
      listIndexers: vi.fn(),
    },
  }
})

function makeResult(overrides: Partial<SearchResult> & { guid: string; title: string }): SearchResult {
  return {
    indexerId: 7,
    indexerName: 'Test Indexer',
    size: 1572864,
    nzbUrl: 'https://indexer.example.com/release.nzb',
    grabs: 5,
    pubDate: '2026-05-01',
    protocol: 'usenet',
    ...overrides,
  }
}

function makeDownload(overrides: Partial<Download> = {}): Download {
  return {
    id: 1,
    guid: 'dl-guid',
    title: 'Queued release',
    status: 'queued',
    size: 1572864,
    protocol: 'usenet',
    errorMessage: '',
    addedAt: '2026-05-01T12:00:00Z',
    ...overrides,
  }
}

function renderSearchPage() {
  return render(
    <MemoryRouter>
      <SearchPage />
    </MemoryRouter>,
  )
}

const noClientBody = en.search.noClient.body
const noClientAction = en.search.noClient.action

async function searchAndGetGrabButton() {
  vi.mocked(api.searchIndexers).mockResolvedValue([
    makeResult({ guid: 'g1', title: 'Some Book EPUB' }),
  ])
  renderSearchPage()
  fireEvent.change(screen.getByPlaceholderText(en.search.placeholder), {
    target: { value: 'some book' },
  })
  fireEvent.submit(screen.getByPlaceholderText(en.search.placeholder).closest('form')!)
  return screen.findByRole('button', { name: en.search.grab })
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.listIndexers).mockResolvedValue([])
})

describe('SearchPage no-download-client nudge', () => {
  it('shows the contextual setup nudge when a grab fails with the no-client error', async () => {
    const grabButton = await searchAndGetGrabButton()
    vi.mocked(api.grab).mockRejectedValue(
      new ApiError(400, { error: 'no enabled usenet download client configured — add a download client', code: 'no_download_client' }, 'Bad Request'),
    )

    fireEvent.click(grabButton)

    expect(await screen.findByText(noClientBody)).toBeInTheDocument()
    const link = screen.getByRole('link', { name: noClientAction })
    expect(link).toHaveAttribute('href', '/settings?tab=clients')
  })

  it('does not show the nudge on a successful grab', async () => {
    const grabButton = await searchAndGetGrabButton()
    vi.mocked(api.grab).mockResolvedValue(makeDownload({ guid: 'g1' }))

    fireEvent.click(grabButton)

    await waitFor(() => expect(screen.getByText(en.search.grabbed)).toBeInTheDocument())
    expect(screen.queryByText(noClientBody)).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: noClientAction })).not.toBeInTheDocument()
  })

  it('shows the raw error (not the nudge) for an unrelated grab failure', async () => {
    const grabButton = await searchAndGetGrabButton()
    vi.mocked(api.grab).mockRejectedValue(
      new ApiError(502, { error: 'indexer unreachable' }, 'Bad Gateway'),
    )

    fireEvent.click(grabButton)

    expect(await screen.findByText('indexer unreachable')).toBeInTheDocument()
    expect(screen.queryByText(noClientBody)).not.toBeInTheDocument()
  })
})

describe('SearchPage no-eligible-client nudge', () => {
  it('shows the audiobook-specific nudge when a grab fails with the eligibility error', async () => {
    vi.mocked(api.searchIndexers).mockResolvedValue([
      makeResult({ guid: 'audio-guid', title: 'Some Book M4B', mediaType: 'audiobook' }),
    ])
    renderSearchPage()
    fireEvent.change(screen.getByPlaceholderText(en.search.placeholder), { target: { value: 'some book' } })
    fireEvent.submit(screen.getByPlaceholderText(en.search.placeholder).closest('form')!)
    const grabButton = await screen.findByRole('button', { name: en.search.grab })
    vi.mocked(api.grab).mockRejectedValue(
      new ApiError(400, { error: 'no enabled download client is eligible for audiobooks — enable a download client for audiobooks in Settings' }, 'Bad Request'),
    )

    fireEvent.click(grabButton)

    expect(await screen.findByText(en.search.noEligibleClient.bodyAudiobooks)).toBeInTheDocument()
    const link = screen.getByRole('link', { name: en.search.noEligibleClient.action })
    expect(link).toHaveAttribute('href', '/settings?tab=clients')
  })

  it('does not show the no-client nudge for an eligibility failure', async () => {
    const grabButton = await searchAndGetGrabButton()
    vi.mocked(api.grab).mockRejectedValue(
      new ApiError(400, { error: 'no enabled download client is eligible for books — enable a download client for books in Settings' }, 'Bad Request'),
    )

    fireEvent.click(grabButton)

    expect(await screen.findByText(en.search.noEligibleClient.bodyBooks)).toBeInTheDocument()
    expect(screen.queryByText(noClientBody)).not.toBeInTheDocument()
  })
})

// A free-text search result carries its own detected mediaType (the search
// page groups results as "Ebook"/"Audiobook" from exactly this field), so the
// grab payload must forward it — otherwise the backend can't route the grab
// to a client eligible for that media type (#2401 regression).
describe('SearchPage grab forwards mediaType', () => {
  it('includes the search result mediaType in the grab payload', async () => {
    vi.mocked(api.searchIndexers).mockResolvedValue([
      makeResult({ guid: 'audio-guid', title: 'Some Book M4B', mediaType: 'audiobook' }),
    ])
    vi.mocked(api.grab).mockResolvedValue(makeDownload({ guid: 'audio-guid' }))
    renderSearchPage()
    fireEvent.change(screen.getByPlaceholderText(en.search.placeholder), {
      target: { value: 'some book' },
    })
    fireEvent.submit(screen.getByPlaceholderText(en.search.placeholder).closest('form')!)
    const grabButton = await screen.findByRole('button', { name: en.search.grab })

    fireEvent.click(grabButton)

    await waitFor(() => expect(api.grab).toHaveBeenCalledWith(
      expect.objectContaining({ guid: 'audio-guid', mediaType: 'audiobook' }),
    ))
  })
})
// #2289: a release Bindery already imported is refused with forceAvailable,
// and the page offers to grab it anyway instead of leaving the user stuck.
describe('SearchPage forced re-grab (#2289)', () => {
  const refusal = () => new ApiError(
    409,
    { error: 'already grabbed: this release has already been imported; grab it anyway to download it again', forceAvailable: true },
    'Conflict',
  )

  // A queued once value a test did not consume must not leak into the next.
  beforeEach(() => {
    vi.mocked(api.grab).mockReset()
  })

  it('asks, and grabs again with force when the user confirms', async () => {
    const grabButton = await searchAndGetGrabButton()
    vi.mocked(api.grab)
      .mockRejectedValueOnce(refusal())
      .mockResolvedValueOnce(makeDownload())

    fireEvent.click(grabButton)

    expect(await screen.findByText(en.search.forceTitle)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: en.search.forceConfirm }))

    await waitFor(() => expect(api.grab).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.grab).mock.calls[0][0].force).toBeUndefined()
    expect(vi.mocked(api.grab).mock.calls[1][0]).toMatchObject({ guid: 'g1', force: true })
    expect(await screen.findByText(en.search.grabbed)).toBeInTheDocument()
  })

  it('does not grab again when the user cancels', async () => {
    const grabButton = await searchAndGetGrabButton()
    vi.mocked(api.grab).mockRejectedValueOnce(refusal())

    fireEvent.click(grabButton)

    expect(await screen.findByText(en.search.forceTitle)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: en.common.cancel }))

    await waitFor(() => expect(screen.queryByText(en.search.forceTitle)).not.toBeInTheDocument())
    expect(api.grab).toHaveBeenCalledTimes(1)
  })

  it('shows a refusal without forceAvailable as an error and offers nothing', async () => {
    const grabButton = await searchAndGetGrabButton()
    vi.mocked(api.grab).mockRejectedValueOnce(new ApiError(
      409,
      { error: 'already grabbed: it is already in the queue (downloading), see the Queue page', forceAvailable: false },
      'Conflict',
    ))

    fireEvent.click(grabButton)

    expect(await screen.findByText(/already in the queue/)).toBeInTheDocument()
    expect(screen.queryByText(en.search.forceTitle)).not.toBeInTheDocument()
    expect(api.grab).toHaveBeenCalledTimes(1)
  })
})

// The header's "Search indexers for …" row lands here with ?q=.
describe('SearchPage ?q=', () => {
  beforeEach(() => { vi.mocked(api.searchIndexers).mockReset() })

  it('runs the query it arrives with', async () => {
    vi.mocked(api.searchIndexers).mockResolvedValue([makeResult({ guid: 'a', title: 'Dune release' })])
    render(<MemoryRouter initialEntries={['/search?q=dune']}><SearchPage /></MemoryRouter>)
    expect(await screen.findByText('Dune release')).toBeInTheDocument()
    expect(api.searchIndexers).toHaveBeenCalledTimes(1)
    expect(api.searchIndexers).toHaveBeenCalledWith('dune')
    expect(screen.getByDisplayValue('dune')).toBeInTheDocument()
  })

  it('runs a new header query while the page is already open', async () => {
    vi.mocked(api.searchIndexers)
      .mockResolvedValueOnce([makeResult({ guid: 'a', title: 'Dune release' })])
      .mockResolvedValueOnce([makeResult({ guid: 'b', title: 'Emma release' })])
    // Stands in for the header: same route, new ?q=, page stays mounted.
    function HeaderSearch() {
      const navigate = useNavigate()
      return <button type="button" onClick={() => navigate('/search?q=emma')}>header</button>
    }
    render(<MemoryRouter initialEntries={['/search?q=dune']}><HeaderSearch /><SearchPage /></MemoryRouter>)
    await screen.findByText('Dune release')
    fireEvent.click(screen.getByRole('button', { name: 'header' }))
    expect(await screen.findByText('Emma release')).toBeInTheDocument()
    expect(screen.queryByText('Dune release')).toBeNull()
    expect(api.searchIndexers).toHaveBeenLastCalledWith('emma')
  })

  it('shows the latest query when an earlier, slower search answers last', async () => {
    let answerDune: (r: SearchResult[]) => void = () => {}
    vi.mocked(api.searchIndexers)
      .mockImplementationOnce(() => new Promise(r => { answerDune = r }))
      .mockResolvedValueOnce([makeResult({ guid: 'b', title: 'Emma release' })])
    function HeaderSearch() {
      const navigate = useNavigate()
      return <button type="button" onClick={() => navigate('/search?q=emma')}>header</button>
    }
    render(<MemoryRouter initialEntries={['/search?q=dune']}><HeaderSearch /><SearchPage /></MemoryRouter>)
    fireEvent.click(screen.getByRole('button', { name: 'header' }))
    expect(await screen.findByText('Emma release')).toBeInTheDocument()
    await act(async () => { answerDune([makeResult({ guid: 'a', title: 'Dune release' })]) })
    expect(screen.queryByText('Dune release')).toBeNull()
    expect(screen.getByText('Emma release')).toBeInTheDocument()
  })
})

describe('SearchPage Soulseek results', () => {
  const soulseekResult = makeResult({
    guid: 'slskd:abc',
    title: 'Frank Herbert - Dune [EPUB]',
    indexerId: null,
    indexerName: 'my slskd',
    protocol: 'soulseek',
    nzbUrl: '',
    grabs: 0,
    soulseek: { username: 'peer1', freeSlot: false, queueLength: 4, uploadSpeed: 1000, fileCount: 1, format: 'epub' },
  })

  it('marks the result with a source badge, the peer and the queue', async () => {
    vi.mocked(api.searchIndexers).mockResolvedValue([soulseekResult])
    renderSearchPage()
    fireEvent.change(screen.getByPlaceholderText(en.search.placeholder), { target: { value: 'dune' } })
    fireEvent.submit(screen.getByPlaceholderText(en.search.placeholder).closest('form')!)

    expect(await screen.findByTestId('soulseek-badge')).toHaveTextContent(en.search.soulseek.badge)
    expect(screen.getByTestId('soulseek-user')).toHaveTextContent('peer1')
    expect(screen.getByTestId('soulseek-slot')).toHaveTextContent('queue 4')
  })

  it('enables Grab and sends the grab for a Soulseek result', async () => {
    vi.mocked(api.searchIndexers).mockResolvedValue([soulseekResult])
    vi.mocked(api.grab).mockResolvedValue(makeDownload({ guid: 'slskd:abc' }))
    renderSearchPage()
    fireEvent.change(screen.getByPlaceholderText(en.search.placeholder), { target: { value: 'dune' } })
    fireEvent.submit(screen.getByPlaceholderText(en.search.placeholder).closest('form')!)

    const grab = await screen.findByRole('button', { name: en.search.grab })
    expect(grab).not.toBeDisabled()
    expect(grab).not.toHaveAttribute('aria-disabled')
    expect(grab).not.toHaveAttribute('title')
    fireEvent.click(grab)
    await waitFor(() => expect(api.grab).toHaveBeenCalledWith(
      expect.objectContaining({ guid: 'slskd:abc', protocol: 'soulseek' }),
    ))
  })

  it('leaves an indexer result alone: no badge, Grab enabled', async () => {
    vi.mocked(api.searchIndexers).mockResolvedValue([makeResult({ guid: 'g1', title: 'Some Book EPUB' })])
    renderSearchPage()
    fireEvent.change(screen.getByPlaceholderText(en.search.placeholder), { target: { value: 'x' } })
    fireEvent.submit(screen.getByPlaceholderText(en.search.placeholder).closest('form')!)
    const grab = await screen.findByRole('button', { name: en.search.grab })
    expect(grab).toBeEnabled()
    expect(screen.queryByTestId('soulseek-badge')).not.toBeInTheDocument()
  })
})
