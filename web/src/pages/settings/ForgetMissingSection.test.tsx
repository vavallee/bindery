import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import ForgetMissingSection from './ForgetMissingSection'
import { api, type ForgetMissingResult } from '../../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, opts?: unknown) =>
      opts && typeof opts === 'object' ? `${key} ${JSON.stringify(opts)}` : key,
  }),
}))
vi.mock('../../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../../api/client')>()
  return { ...actual, api: { ...actual.api, forgetMissingFiles: vi.fn() } }
})

const dryResult = (over: Partial<ForgetMissingResult> = {}): ForgetMissingResult => ({
  dryRun: true, files: 3, books: 2, booksToWanted: 2, booksToSearch: 2, returnedToWanted: 0,
  sample: [{ bookId: 1, title: 'Dune', format: 'ebook', path: '/books/dune.epub' }],
  outsideRoots: 0, blockedRoots: [], pendingConfirmations: [], pendingCount: 0, pendingToken: 'emptytoken', setHash: 'abc', max: 5000, ...over,
})

describe('ForgetMissingSection', () => {
  beforeEach(() => vi.mocked(api.forgetMissingFiles).mockReset())

  it('sends the exact apply body for a dry run with pending folders, and shows the whole list', async () => {
    const m = vi.mocked(api.forgetMissingFiles)
    const folders = Array.from({ length: 1200 }, (_, i) => `/books/author-${i}`)
    m.mockResolvedValueOnce(dryResult({ pendingConfirmations: folders, pendingCount: 1200, pendingToken: 'tok' }))
    m.mockResolvedValueOnce(dryResult({ dryRun: false, returnedToWanted: 2 }))
    render(<ForgetMissingSection />)

    expect(screen.queryByText(/forgetMissingConfirm /)).toBeNull() // no confirm before a Check
    fireEvent.click(screen.getByText('settings.general.forgetMissingCheck'))
    await waitFor(() => expect(screen.getByTestId('forget-missing-dry')).toBeInTheDocument())
    expect(m).toHaveBeenLastCalledWith({ format: 'ebook', dryRun: true })

    const list = screen.getByLabelText('settings.general.forgetMissingPendingList')
    expect(list).toHaveAttribute('tabindex', '0')
    expect(list.querySelectorAll('li')).toHaveLength(1200)

    fireEvent.click(screen.getByText(/forgetMissingConfirm /))
    await waitFor(() => expect(screen.getByTestId('forget-missing-done')).toBeInTheDocument())
    expect(m).toHaveBeenLastCalledWith({
      format: 'ebook',
      dryRun: false,
      expectedFiles: 3,
      expectedHash: 'abc',
      confirmToken: 'tok',
      confirmCount: 1200,
    })
  })

  it('sends the dry run token and count back as returned when nothing is pending', async () => {
    const m = vi.mocked(api.forgetMissingFiles)
    m.mockResolvedValueOnce(dryResult())
    m.mockResolvedValueOnce(dryResult({ dryRun: false }))
    render(<ForgetMissingSection />)
    fireEvent.click(screen.getByText('settings.general.forgetMissingCheck'))
    await waitFor(() => expect(screen.getByTestId('forget-missing-dry')).toBeInTheDocument())
    expect(screen.queryByTestId('forget-missing-pending')).toBeNull()
    fireEvent.click(screen.getByText(/forgetMissingConfirm /))
    await waitFor(() => expect(screen.getByTestId('forget-missing-done')).toBeInTheDocument())
    expect(m).toHaveBeenLastCalledWith({
      format: 'ebook',
      dryRun: false,
      expectedFiles: 3,
      expectedHash: 'abc',
      confirmToken: 'emptytoken',
      confirmCount: 0,
    })
  })

  it('offers no confirm when a library folder looks unmounted', async () => {
    vi.mocked(api.forgetMissingFiles).mockResolvedValueOnce(dryResult({ files: 0, books: 0, blockedRoots: ['/books'] }))
    render(<ForgetMissingSection />)
    fireEvent.click(screen.getByText('settings.general.forgetMissingCheck'))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('forgetMissingBlocked'))
    expect(screen.queryByText(/forgetMissingConfirm /)).toBeNull()
  })

  it('offers no confirm above the batch cap', async () => {
    vi.mocked(api.forgetMissingFiles).mockResolvedValueOnce(dryResult({ files: 6000, max: 5000 }))
    render(<ForgetMissingSection />)
    fireEvent.click(screen.getByText('settings.general.forgetMissingCheck'))
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('forgetMissingTooMany'))
    expect(screen.queryByText(/forgetMissingConfirm /)).toBeNull()
  })
})
