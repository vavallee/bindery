import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react'

// i18n: return the key (with crude interpolation) so assertions are stable.
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      if (!options) return key
      let out = key
      for (const [k, v] of Object.entries(options)) {
        out += ` ${k}=${String(v)}`
      }
      return out
    },
  }),
}))

vi.mock('../../api/client', () => ({
  api: {
    goodreadsPreview: vi.fn(),
    goodreadsPreviewStatus: vi.fn(),
    goodreadsPreviewCancel: vi.fn(),
    goodreadsCommit: vi.fn(),
  },
  ApiError: class extends Error {},
}))

import { api, GoodreadsPreview, GoodreadsPreviewStatus, GoodreadsCommitResult } from '../../api/client'
import GoodreadsImportSection from './GoodreadsImportSection'

const mockPreview = api.goodreadsPreview as ReturnType<typeof vi.fn>
const mockCommit = api.goodreadsCommit as ReturnType<typeof vi.fn>

function preview(overrides: Partial<GoodreadsPreview> = {}): GoodreadsPreview {
  return {
    token: 'tok-123',
    totalRows: 3,
    resolved: 2,
    skippedShelf: 0,
    skippedExisting: 0,
    unresolved: 1,
    shelfFilter: ['to-read'],
    rows: [
      { row: { rowNumber: 1, title: 'Book A', author: 'Author A', exclusiveShelf: 'to-read' }, outcome: 'resolved', matchedBy: 'isbn13' },
      { row: { rowNumber: 2, title: 'Book B', author: 'Author B', exclusiveShelf: 'to-read' }, outcome: 'resolved', matchedBy: 'title+author' },
      { row: { rowNumber: 3, title: 'Book C', author: 'Author C', exclusiveShelf: 'to-read' }, outcome: 'unresolved', reason: 'no metadata match' },
    ],
    ...overrides,
  }
}

const idle: GoodreadsPreviewStatus = { status: 'idle', total: 0, done: 0 }
const running = (done: number): GoodreadsPreviewStatus => ({ status: 'running', total: 3, done })
const completed = (p: GoodreadsPreview): GoodreadsPreviewStatus => ({ status: 'completed', total: 3, done: 3, preview: p })

const mockStatus = api.goodreadsPreviewStatus as ReturnType<typeof vi.fn>
const mockCancel = api.goodreadsPreviewCancel as ReturnType<typeof vi.fn>

function uploadFile() {
  const input = document.querySelector('input[type="file"]') as HTMLInputElement
  const file = new File(['Title,Author\nBook A,Author A\n'], 'goodreads.csv', { type: 'text/csv' })
  fireEvent.change(input, { target: { files: [file] } })
}

describe('GoodreadsImportSection', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    mockStatus.mockResolvedValue(idle)
    mockCancel.mockResolvedValue(undefined)
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('renders the shelf filter with to-read checked by default', () => {
    render(<GoodreadsImportSection />)
    const checkboxes = screen.getAllByRole('checkbox') as HTMLInputElement[]
    expect(checkboxes).toHaveLength(3)
    // to-read is the first shelf and the only one ticked.
    expect(checkboxes[0].checked).toBe(true)
    expect(checkboxes[1].checked).toBe(false)
    expect(checkboxes[2].checked).toBe(false)
  })

  it('uploads a CSV and shows the dry-run preview summary', async () => {
    mockPreview.mockResolvedValue(completed(preview()))
    render(<GoodreadsImportSection />)
    uploadFile()

    await waitFor(() => {
      expect(screen.getByText('settings.import.goodreadsPreviewHeading')).toBeInTheDocument()
    })
    expect(mockPreview).toHaveBeenCalledTimes(1)
    // The commit button reflects the resolved count.
    expect(screen.getByText(/goodreadsCommit count=2/)).toBeInTheDocument()
  })

  it('sends the selected shelves with the upload', async () => {
    mockPreview.mockResolvedValue(completed(preview()))
    render(<GoodreadsImportSection />)
    // Tick the "read" shelf (third checkbox).
    const checkboxes = screen.getAllByRole('checkbox')
    fireEvent.click(checkboxes[2])
    uploadFile()

    await waitFor(() => expect(mockPreview).toHaveBeenCalledTimes(1))
    const fd = mockPreview.mock.calls[0][0] as FormData
    expect(fd.get('shelves')).toBe('to-read,read')
  })

  it('commits the preview token and shows the result', async () => {
    mockPreview.mockResolvedValue(completed(preview()))
    const result: GoodreadsCommitResult = { added: 2, skipped: 0, failed: 0 }
    mockCommit.mockResolvedValue(result)
    render(<GoodreadsImportSection />)
    uploadFile()

    await waitFor(() => screen.getByText(/goodreadsCommit count=2/))
    fireEvent.click(screen.getByText(/goodreadsCommit count=2/))

    await waitFor(() => {
      expect(screen.getByText(/goodreadsCommitResult/)).toBeInTheDocument()
    })
    expect(mockCommit).toHaveBeenCalledWith('tok-123')
  })

  it('disables import when no rows resolve', async () => {
    mockPreview.mockResolvedValue(completed(preview({ resolved: 0, unresolved: 3, rows: [] })))
    render(<GoodreadsImportSection />)
    uploadFile()

    await waitFor(() => {
      expect(screen.getByText('settings.import.goodreadsNoResolved')).toBeInTheDocument()
    })
    expect(screen.queryByText(/goodreadsCommit count=/)).not.toBeInTheDocument()
  })

  it('surfaces an upload error', async () => {
    mockPreview.mockRejectedValue(new Error('bad csv'))
    render(<GoodreadsImportSection />)
    uploadFile()

    await waitFor(() => {
      expect(screen.getByText('bad csv')).toBeInTheDocument()
    })
  })

  const tick = () => act(() => vi.advanceTimersByTimeAsync(2000))

  it('polls a running preview and shows it when done', async () => {
    vi.useFakeTimers()
    mockPreview.mockResolvedValue(running(0))
    render(<GoodreadsImportSection />)
    await act(async () => uploadFile())
    expect(screen.getByText('settings.import.goodreadsProgress done=0 total=3')).toBeInTheDocument()

    mockStatus.mockResolvedValue(running(2))
    await tick()
    expect(screen.getByText('settings.import.goodreadsProgress done=2 total=3')).toBeInTheDocument()

    // One failed poll is not the end of the run.
    mockStatus.mockRejectedValueOnce(new Error('gateway timeout'))
    await tick()
    mockStatus.mockResolvedValue(completed(preview()))
    await tick()
    expect(screen.getByText(/goodreadsCommit count=2/)).toBeInTheDocument()
  })

  it('picks a running preview up again after a reload and can cancel it', async () => {
    vi.useFakeTimers()
    mockStatus.mockResolvedValue(running(1))
    await act(async () => void render(<GoodreadsImportSection />))
    expect(screen.getByText('settings.import.goodreadsProgress done=1 total=3')).toBeInTheDocument()

    mockStatus.mockResolvedValue({ status: 'cancelled', total: 3, done: 1 })
    await act(async () => void fireEvent.click(screen.getByText('common.cancel')))
    expect(mockCancel).toHaveBeenCalledWith(false)
    expect(screen.queryByText(/goodreadsProgress/)).not.toBeInTheDocument()
    expect(screen.queryByText(/goodreadsPreviewLost/)).not.toBeInTheDocument()
  })

  it('reports nothing lost when the run had finished before Cancel', async () => {
    mockStatus.mockResolvedValue(idle)
    mockStatus.mockResolvedValueOnce(running(2))
    await act(async () => void render(<GoodreadsImportSection />))
    // The DELETE discarded a finished preview, so the next answer is idle.
    await act(async () => void fireEvent.click(screen.getByText('common.cancel')))
    expect(mockCancel).toHaveBeenCalledWith(false)
    expect(screen.queryByText(/goodreadsProgress/)).not.toBeInTheDocument()
    expect(screen.queryByText(/goodreadsPreviewLost/)).not.toBeInTheDocument()
  })

  it('says so when a running preview disappears', async () => {
    vi.useFakeTimers()
    mockStatus.mockResolvedValueOnce(running(1))
    await act(async () => void render(<GoodreadsImportSection />))
    await tick()
    expect(screen.getByText('settings.import.goodreadsPreviewLost')).toBeInTheDocument()
  })

  it('discards a finished preview on the server too', async () => {
    mockStatus.mockResolvedValue(completed(preview()))
    render(<GoodreadsImportSection />)
    fireEvent.click(await screen.findByText('settings.import.goodreadsCancel'))
    await waitFor(() => expect(screen.queryByText('settings.import.goodreadsPreviewHeading')).not.toBeInTheDocument())
    expect(mockCancel).toHaveBeenCalledWith(false)
  })

  it("offers to stop another admin's run", async () => {
    mockStatus.mockResolvedValue({ ...idle, otherRunning: true })
    render(<GoodreadsImportSection />)
    fireEvent.click(await screen.findByText('settings.import.goodreadsCancelOther'))
    await waitFor(() => expect(mockCancel).toHaveBeenCalledWith(true))
  })
})
