import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import PendingRestoreNotice from './PendingRestoreNotice'
import { api } from '../../api/client'
import '../../i18n'

vi.mock('../../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../../api/client')>()
  return {
    ...actual,
    api: { ...actual.api, getPendingRestore: vi.fn(), cancelPendingRestore: vi.fn() },
  }
})

beforeEach(() => {
  vi.clearAllMocks()
})

describe('PendingRestoreNotice', () => {
  it('shows nothing when no restore is waiting', async () => {
    vi.mocked(api.getPendingRestore).mockResolvedValue({ pending: false })
    render(<PendingRestoreNotice />)
    await waitFor(() => expect(api.getPendingRestore).toHaveBeenCalled())
    expect(screen.queryByTestId('pending-restore')).toBeNull()
  })

  it('says the swap happens at the next restart, names the backup and cancels', async () => {
    vi.mocked(api.getPendingRestore).mockResolvedValue({
      pending: true,
      source: 'bindery_20261201_000000.db',
      stagedAt: '2026-12-01T10:00:00Z',
      expiresAt: '2026-12-08T10:00:00Z',
      schemaVersion: 147,
    })
    vi.mocked(api.cancelPendingRestore).mockResolvedValue(undefined)
    render(<PendingRestoreNotice />)

    const box = await screen.findByTestId('pending-restore')
    expect(box).toHaveTextContent('A restore is waiting for the next restart')
    expect(box).toHaveTextContent('bindery_20261201_000000.db will replace the running database the next time Bindery starts')
    expect(box).toHaveTextContent('Discarded if Bindery restarts after')

    fireEvent.click(screen.getByRole('button', { name: 'Cancel restore' }))
    await waitFor(() => expect(api.cancelPendingRestore).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(screen.queryByTestId('pending-restore')).toBeNull())
  })

  it('shows why the next start would refuse the file, and no expiry for a hand placed one', async () => {
    vi.mocked(api.getPendingRestore).mockResolvedValue({
      pending: true,
      stagedAt: '2026-12-01T10:00:00Z',
      problem: 'the database is at schema version 9999 but this Bindery only knows up to 148',
    })
    render(<PendingRestoreNotice />)
    const box = await screen.findByTestId('pending-restore')
    expect(box).toHaveTextContent('A backup file placed by hand')
    expect(box).toHaveTextContent('The next start will not apply it: the database is at schema version 9999')
    expect(box).not.toHaveTextContent('Discarded if')
  })
})
