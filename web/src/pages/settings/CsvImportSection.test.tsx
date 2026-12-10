import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, act } from '@testing-library/react'

// Keys only: the assertions name i18n keys, never English copy.
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, opts?: unknown) =>
      opts && typeof opts === 'object' ? `${key} ${JSON.stringify(opts)}` : key,
  }),
}))

vi.mock('../../api/client', () => ({
  api: { uploadMigrate: vi.fn(), csvImportStatus: vi.fn(), csvImportCancel: vi.fn() },
}))

import { api } from '../../api/client'
import CsvImportSection from './CsvImportSection'

const mocked = api as unknown as Record<string, ReturnType<typeof vi.fn>>

const idle = { status: 'idle', total: 0, done: 0 }
const running = (done: number) => ({ status: 'running', total: 5, done })
const result = { requested: 5, added: 2 }
const PROGRESS = (done: number) => `settings.import.csvProgress ${JSON.stringify({ done, total: 5 })}`

const tick = (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })

function mount() {
  return render(<CsvImportSection renderResult={r => <p>added {r?.added}</p>} />)
}

describe('CsvImportSection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.useFakeTimers({ shouldAdvanceTime: false })
    mocked.csvImportStatus.mockResolvedValue(idle)
    mocked.csvImportCancel.mockResolvedValue(undefined)
  })
  afterEach(() => { vi.useRealTimers() })

  it('picks up a running import after a reload and polls to the result', async () => {
    mocked.csvImportStatus
      .mockResolvedValueOnce(running(1))
      .mockResolvedValueOnce(running(3))
      .mockResolvedValue({ status: 'completed', total: 5, done: 5, result })
    const { container } = mount()
    await tick()
    expect(screen.getByText(PROGRESS(1))).toBeInTheDocument()
    expect(container.querySelector('input[type="file"]')).toBeDisabled()
    await tick(2000)
    expect(screen.getByText(PROGRESS(3))).toBeInTheDocument()
    await tick(2000)
    expect(screen.getByText('added 2')).toBeInTheDocument()
    const calls = mocked.csvImportStatus.mock.calls.length
    await tick(10000)
    expect(mocked.csvImportStatus.mock.calls.length).toBe(calls)
  })

  it('stops a run, shows what was added, then dismisses it', async () => {
    mocked.csvImportStatus
      .mockResolvedValueOnce(running(2))
      .mockResolvedValue({ status: 'cancelled', total: 5, done: 2, result })
    mount()
    await tick()
    fireEvent.click(screen.getByText('common.cancel'))
    await tick()
    expect(mocked.csvImportCancel).toHaveBeenLastCalledWith(undefined)
    expect(screen.getByText('settings.import.csvCancelled')).toBeInTheDocument()
    expect(screen.getByText('added 2')).toBeInTheDocument()
    fireEvent.click(screen.getByText('settings.import.csvDismiss'))
    await tick()
    expect(mocked.csvImportCancel).toHaveBeenLastCalledWith('dismiss')
    expect(screen.queryByText('added 2')).not.toBeInTheDocument()
  })

  it('says why a failed run stopped', async () => {
    mocked.csvImportStatus.mockResolvedValue({ status: 'failed', total: 5, done: 2, result, error: 'daily quota' })
    mount()
    await tick()
    expect(screen.getByText('settings.import.csvFailed daily quota')).toBeInTheDocument()
    expect(screen.getByText('added 2')).toBeInTheDocument()
  })

  it('reports a run the server no longer has', async () => {
    mocked.csvImportStatus.mockResolvedValueOnce(running(1)).mockResolvedValue(idle)
    mount()
    await tick()
    await tick(2000)
    expect(screen.getByText('settings.import.csvLost')).toBeInTheDocument()
  })

  it('shows a refused second start and offers to stop another admin\'s run', async () => {
    mocked.uploadMigrate.mockRejectedValue(new Error('already running'))
    mocked.csvImportStatus.mockResolvedValue({ ...idle, otherRunning: true })
    const { container } = mount()
    await tick()
    fireEvent.change(container.querySelector('input[type="file"]') as HTMLInputElement, { target: { files: [new File(['a'], 'a.csv')] } })
    await tick()
    expect(screen.getByText('already running')).toBeInTheDocument()
    fireEvent.click(screen.getByText('settings.import.csvCancelOther'))
    await tick()
    expect(mocked.csvImportCancel).toHaveBeenLastCalledWith('other')
  })
})
