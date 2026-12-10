import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor, fireEvent } from '@testing-library/react'
import LogsTab from './LogsTab'
import { api } from '../../api/client'
import '../../i18n'

vi.mock('../../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      getLogs: vi.fn(),
      getLogLevel: vi.fn(),
      listSettings: vi.fn(),
      setSetting: vi.fn(),
      listBackups: vi.fn(),
    },
  }
})

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.getLogs).mockResolvedValue([])
  vi.mocked(api.getLogLevel).mockResolvedValue({ level: 'WARN' })
  vi.mocked(api.listSettings).mockResolvedValue([])
  vi.mocked(api.setSetting).mockResolvedValue(undefined)
  vi.mocked(api.listBackups).mockResolvedValue([])
})

describe('LogsTab scheduled backups', () => {
  it('is off with seven kept until the settings say otherwise', async () => {
    render(<LogsTab />)
    expect(await screen.findByLabelText('Scheduled backups')).toHaveValue('off')
    expect(screen.getByLabelText('Scheduled backups to keep')).toHaveValue(7)
  })

  it('saves the cadence and the number to keep', async () => {
    render(<LogsTab />)
    await waitFor(() => expect(api.listSettings).toHaveBeenCalled())

    fireEvent.change(screen.getByLabelText('Scheduled backups'), { target: { value: 'daily' } })
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('backup.schedule', 'daily'))

    const keep = screen.getByLabelText('Scheduled backups to keep')
    fireEvent.change(keep, { target: { value: '14' } })
    fireEvent.blur(keep)
    await waitFor(() => expect(api.setSetting).toHaveBeenCalledWith('backup.keep', '14'))
  })
})
