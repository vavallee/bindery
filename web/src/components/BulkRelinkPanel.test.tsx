import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import BulkRelinkPanel from './BulkRelinkPanel'
import { api, BulkRelinkStatus } from '../api/client'

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return { ...actual, api: { ...actual.api, bulkRelinkStatus: vi.fn(), cancelBulkRelink: vi.fn(), relinkAuthorUpstream: vi.fn() } }
})

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))

const status: BulkRelinkStatus = {
  status: 'completed',
  provider: 'hardcover',
  total: 3,
  done: 3,
  skipped: 0,
  failed: 0,
  linked: [{ authorId: 1, authorName: 'Auto Person', foreignAuthorId: 'hc:auto' }],
  review: [
    { authorId: 2, authorName: 'Unsure Person', reason: 'confirm', candidates: [{ foreignAuthorId: 'hc:unsure', authorName: 'Unsure Person', bookCount: 4 }] },
    { authorId: 3, authorName: 'Held Person', reason: 'conflict', canonicalAuthorId: 9, candidates: [{ foreignAuthorId: 'hc:held', authorName: 'Held Person' }] },
  ],
}

const renderPanel = (onChanged = vi.fn(), onProviders = vi.fn()) => render(
  <MemoryRouter><BulkRelinkPanel runKey={0} onChanged={onChanged} onProviders={onProviders} /></MemoryRouter>,
)

describe('BulkRelinkPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.mocked(api.bulkRelinkStatus).mockResolvedValue(status)
    vi.mocked(api.cancelBulkRelink).mockResolvedValue(undefined)
  })

  it('links a reviewed author only when its record is picked', async () => {
    vi.mocked(api.relinkAuthorUpstream).mockResolvedValue({} as never)
    renderPanel()

    // A conflict offers no link button; the confirm entry offers one.
    const buttons = await screen.findAllByRole('button', { name: 'bulkRelink.linkLabel' })
    expect(buttons).toHaveLength(1)
    expect(api.relinkAuthorUpstream).not.toHaveBeenCalled()

    fireEvent.click(buttons[0])
    await waitFor(() => expect(api.relinkAuthorUpstream).toHaveBeenCalledWith(2, { foreignAuthorId: 'hc:unsure', authorName: 'Unsure Person' }))
    await waitFor(() => expect(api.bulkRelinkStatus).toHaveBeenCalledTimes(2))
  })

  it('shows why a link failed', async () => {
    vi.mocked(api.relinkAuthorUpstream).mockRejectedValue(new Error('upstream author already exists locally'))
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: 'bulkRelink.linkLabel' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('upstream author already exists locally')
  })

  it('offers cancel while running and no link buttons', async () => {
    vi.mocked(api.bulkRelinkStatus).mockResolvedValue({ ...status, status: 'running' })
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: 'common.cancel' }))
    expect(api.cancelBulkRelink).toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'bulkRelink.linkLabel' })).toBeNull()
  })

  it('links out to every record, linked ones included, and says when more exist', async () => {
    const onProviders = vi.fn()
    vi.mocked(api.bulkRelinkStatus).mockResolvedValue({
      ...status,
      providers: ['openlibrary', 'hardcover'],
      review: [{ ...status.review[0], moreCandidates: true }],
    })
    renderPanel(vi.fn(), onProviders)
    expect(await screen.findByText('bulkRelink.moreCandidates')).toBeInTheDocument()
    const hrefs = screen.getAllByRole('link', { name: 'authorMetadataLink.verify', hidden: true }).map(a => a.getAttribute('href'))
    expect(hrefs).toEqual(['https://hardcover.app/authors/auto', 'https://hardcover.app/authors/unsure'])
    // The panel reports providers from an effect, which can run after the text appears.
    await waitFor(() => expect(onProviders).toHaveBeenLastCalledWith(['openlibrary', 'hardcover']))
  })

  it('lets an admin cancel another run', async () => {
    vi.mocked(api.bulkRelinkStatus).mockResolvedValue({ ...status, status: 'idle', otherRunning: true })
    renderPanel()
    fireEvent.click(await screen.findByRole('button', { name: 'bulkRelink.cancelOther' }))
    expect(api.cancelBulkRelink).toHaveBeenCalledWith(true)
  })

  it('renders nothing before any run', async () => {
    vi.mocked(api.bulkRelinkStatus).mockResolvedValue({ ...status, status: 'idle' })
    const { container } = renderPanel()
    await waitFor(() => expect(api.bulkRelinkStatus).toHaveBeenCalled())
    expect(container).toBeEmptyDOMElement()
  })
})
