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
  outsideRoots: 0, blockedRoots: [], pendingConfirmations: [], setHash: 'abc', max: 5000, ...over,
})

describe('ForgetMissingSection', () => {
  beforeEach(() => vi.mocked(api.forgetMissingFiles).mockReset())

  it('runs a dry run first and confirms with the dry run count', async () => {
    const m = vi.mocked(api.forgetMissingFiles)
    m.mockResolvedValueOnce(dryResult({ pendingConfirmations: ['/books/audio'] }))
    m.mockResolvedValueOnce(dryResult({ dryRun: false, returnedToWanted: 2 }))
    render(<ForgetMissingSection />)

    fireEvent.click(screen.getByText('settings.general.forgetMissingCheck'))
    await waitFor(() => expect(screen.getByTestId('forget-missing-dry')).toBeInTheDocument())
    expect(m).toHaveBeenLastCalledWith({ format: 'ebook', dryRun: true })

    fireEvent.click(screen.getByText(/forgetMissingConfirm /))
    await waitFor(() => expect(screen.getByTestId('forget-missing-done')).toBeInTheDocument())
    expect(m).toHaveBeenLastCalledWith({ format: 'ebook', dryRun: false, expectedFiles: 3,
      expectedHash: 'abc',
      confirmSubfolders: ['/books/audio'],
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
