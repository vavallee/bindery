import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter, useLocation, useNavigationType } from 'react-router'
import QueuePage, { MatchBookControl } from './QueuePage'
import { summarizeError, ERROR_SUMMARY_LEN } from './queueError'
import { api, ApiError } from '../api/client'
import { acceptConfirm, clickBulkAction } from '../test-utils'
import type { Download, PendingRelease, QueueItem, QueueListResponse } from '../api/client'

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listQueue: vi.fn(),
      listPending: vi.fn(),
      deleteFromQueue: vi.fn(),
      bulkDeleteQueue: vi.fn(),
      retryImport: vi.fn(),
      retryDownload: vi.fn(),
      bulkRetryQueue: vi.fn(),
      dismissPending: vi.fn(),
      grabPending: vi.fn(),
      listAllBooks: vi.fn(),
      matchDownload: vi.fn(),
      triggerLibraryScan: vi.fn(),
    },
  }
})

const authState = { isAdmin: true }
vi.mock('../auth/AuthContext', async importOriginal => ({
  ...await importOriginal<typeof import('../auth/AuthContext')>(),
  useIsAdmin: () => authState.isAdmin,
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      if (key === 'queue.soulseek.queuedAt') return `Queued in ${String(options?.user)}'s upload queue (position ${String(options?.position)})`
      if (key === 'queue.soulseek.downloading') return `Downloading from ${String(options?.user)} (${String(options?.done)} of ${String(options?.total)} files done)`
      if (key === 'queue.soulseek.waiting') return `Waiting for ${String(options?.user)} to start sending`
      if (key === 'queue.remaining') return `${String(options?.time)} remaining`
      if (key === 'queue.scanLibraryFor') return `Scan library for ${String(options?.title)}`
      if (key === 'queue.scanLibrary') return 'Scan library'
      if (key === 'queue.selectItem') return `Select ${String(options?.title)}`
      if (key === 'queue.pendingHeading') return `Pending Releases (${String(options?.n)})`
      const labels: Record<string, string> = {
        'common.loading': 'Loading...',
        'queue.title': 'Queue',
        'queue.empty': 'Queue is empty',
        'queue.remove': 'Remove',
        'queue.retryImport': 'Retry import',
        'queue.retryingImport': 'Retrying…',
        'queue.retryImportHint': 'After fixing the path remap or moving the completed files in the download client, retry import to reuse the existing download.',
        'queue.retryImportError': `Retry failed: ${String(options?.error)}`,
        'queue.errorDetails': 'Show full error',
        'queue.clearAllFailed': 'Clear all failed',
        'queue.retryAllFailed': 'Retry all failed',
        'queue.retrySelected': 'Retry selected',
        'queue.retryDownload': 'Retry download',
        'queue.retryingDownload': 'Retrying…',
        'queue.retryDownloadHint': 'Sends this same release to your download client again. It does not search for a different release; use Search on the book for that.',
        'queue.retryResult': `${String(options?.ok)} retried, ${String(options?.failed)} failed`,
        'queue.partialWarning': `Could not reach ${String(options?.clients)}. This list may be incomplete, so a download missing from it is not necessarily gone.`,
        'queue.partialWarningUnnamed': 'A download client did not answer. This list may be incomplete, so a download missing from it is not necessarily gone.',
        // Download-state chip labels now come from the shared table in
        // components/downloadStatus.ts (#2342), so the mock has to resolve them.
        'history.events.grabbed': 'Grabbed',
        'history.events.importFailed': 'Import Failed',
        'queue.status.downloading': 'Downloading',
        'queue.status.completed': 'Completed',
        'queue.status.importPending': 'Import Pending',
        'queue.status.importing': 'Importing',
        'queue.status.imported': 'Imported',
        'queue.status.failed': 'Failed',
        'queue.status.importBlocked': 'Import Blocked',
        'queue.status.importExternal': 'External Import',
        'queue.status.importExternalHint': 'Handed off to the external import tool.',
        'queue.status.importHeld': 'Held for Pair',
        'queue.status.importHeldHint': 'Held until the paired format arrives.',
        'queue.selectAll': 'Select all',
        'queue.removeSelected': 'Remove selected',
        'queue.clearSelection': 'Clear selection',
        'queue.alsoUnmonitor': 'Also stop monitoring these books',
        'queue.deleteFilesLabel': 'Delete downloaded files',
        'importHints.heading': 'Already have files on disk?',
        'importHints.body': 'Bindery only auto-imports downloads it grabbed itself.',
        'importHints.manualImport': 'Import them',
        'importHints.scanLibrary': 'Scan Library',
        'queue.pendingGrab': 'Grab Now',
        'queue.importRequeued': 'Queued for another import attempt — the scanner picks it up on its next check.',
        'common.dismiss': 'Dismiss',
        'queue.pendingGrabbing': 'Grabbing…',
        'queue.importBlockedHint': 'Import blocked — manual intervention required (check library path permissions)',
        'queue.errorPrefix.importFailed': 'Import failed:',
        'queue.errorPrefix.importBlocked': 'Import blocked:',
        'queue.errorPrefix.error': 'Error:',
      }
      if (key.startsWith('queue.age.') && typeof options?.defaultValue === 'string') {
        const vars = new Map(Object.entries(options))
        return options.defaultValue.replace(/\{\{(\w+)\}\}/g, (_m, k: string) => String(vars.get(k)))
      }
      return labels[key] ?? key
    },
  }),
}))

function makeQueueItem(overrides: Partial<QueueItem> = {}): QueueItem {
  return {
    id: 1,
    guid: 'queue-guid',
    title: 'Queued Release',
    status: 'downloading',
    size: 1048576,
    protocol: 'usenet',
    errorMessage: '',
    addedAt: '2026-05-01T12:00:00Z',
    ...overrides,
  }
}

function makePendingRelease(overrides: Partial<PendingRelease> = {}): PendingRelease {
  return {
    id: 10,
    bookId: 42,
    title: 'Pending Release',
    guid: 'pending-guid',
    protocol: 'torrent',
    size: 1572864,
    ageMinutes: 30,
    quality: 'EPUB',
    customScore: 100,
    reason: 'Waiting for better quality',
    firstSeen: '2026-05-01T12:00:00Z',
    releaseJson: '{}',
    ...overrides,
  }
}

function makeDownload(overrides: Partial<Download> = {}): Download {
  return {
    id: 99,
    guid: 'download-guid',
    title: 'Grabbed Pending Release',
    status: 'queued',
    size: 1572864,
    protocol: 'torrent',
    errorMessage: '',
    addedAt: '2026-05-01T12:00:00Z',
    ...overrides,
  }
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  let reject: (reason?: unknown) => void = () => {}
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function renderQueuePage() {
  return render(
    <MemoryRouter>
      <QueuePage />
    </MemoryRouter>,
  )
}

beforeEach(() => {
  vi.clearAllMocks()
  document.title = 'Bindery'
  vi.mocked(api.listQueue).mockResolvedValue({ items: [] })
  vi.mocked(api.listPending).mockResolvedValue([])
  vi.mocked(api.deleteFromQueue).mockResolvedValue(undefined)
  vi.mocked(api.bulkDeleteQueue).mockResolvedValue({ results: {} })
  vi.mocked(api.retryImport).mockResolvedValue({ ok: true })
  vi.mocked(api.retryDownload).mockResolvedValue(makeDownload())
  vi.mocked(api.bulkRetryQueue).mockResolvedValue({ results: {} })
  vi.mocked(api.dismissPending).mockResolvedValue(undefined)
  vi.mocked(api.grabPending).mockResolvedValue(makeDownload())
})

afterEach(() => {
  vi.useRealTimers()
})

describe('summarizeError', () => {
  it('returns short plain messages unchanged', () => {
    expect(summarizeError('Missing target folder')).toBe('Missing target folder')
  })
  it('strips HTML tags and collapses whitespace', () => {
    expect(summarizeError('HTTP 403: <h1>Forbidden</h1>\n\n  <p>nope</p>')).toBe('HTTP 403: Forbidden nope')
  })
  it('truncates over the limit with an ellipsis', () => {
    const out = summarizeError('x'.repeat(ERROR_SUMMARY_LEN + 50))
    expect(out.length).toBe(ERROR_SUMMARY_LEN + 1) // limit chars + the ellipsis
    expect(out.endsWith('…')).toBe(true)
  })
})

describe('QueuePage', () => {
  it('renders loading and then the empty queue state', async () => {
    const queueLoad = deferred<QueueListResponse>()
    const pendingLoad = deferred<PendingRelease[]>()
    vi.mocked(api.listQueue).mockReturnValue(queueLoad.promise)
    vi.mocked(api.listPending).mockReturnValue(pendingLoad.promise)

    renderQueuePage()

    expect(screen.getByText('Loading...')).toBeInTheDocument()

    await act(async () => {
      queueLoad.resolve({ items: [] })
      pendingLoad.resolve([])
      await Promise.resolve()
    })

    expect(await screen.findByText('Queue is empty')).toBeInTheDocument()
  })

  it('shows the peer and queue position on a Soulseek row', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({
      items: [
        makeQueueItem({
          id: 31, title: 'Dune [EPUB]', protocol: 'soulseek', status: 'downloading',
          soulseek: { user: 'peer1', state: 'waiting', files: 1, filesDone: 0, queuePosition: 4 },
        }),
        makeQueueItem({
          id: 32, guid: 'g32', title: 'Emma [M4B]', protocol: 'soulseek', status: 'downloading',
          soulseek: { user: 'peer2', state: 'downloading', files: 12, filesDone: 3 },
        }),
      ],
    })
    renderQueuePage()

    expect(await screen.findByText("Queued in peer1's upload queue (position 4)")).toBeInTheDocument()
    expect(screen.getByText('Downloading from peer2 (3 of 12 files done)')).toBeInTheDocument()
    expect(screen.getAllByText('Downloading').length).toBe(2)
  })

  it('surfaces the Manual Import and Scan Library hints in the empty state', async () => {
    renderQueuePage()

    expect(await screen.findByText('Queue is empty')).toBeInTheDocument()
    const manualImport = screen.getByRole('link', { name: 'Import them' })
    expect(manualImport).toHaveAttribute('href', '/import?view=folder')
    const scanLibrary = screen.getByRole('link', { name: 'Scan Library' })
    expect(scanLibrary).toHaveAttribute('href', '/import')
  })

  it('renders queue statuses, progress, fallback errors, and error prefixes', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({
        id: 1,
        title: 'Dune EPUB',
        status: 'downloading',
        size: 2147483648,
        percentage: '45',
        timeLeft: '12 minutes',
        protocol: 'usenet',
      }),
      makeQueueItem({
        id: 2,
        title: 'Blocked Import',
        status: 'importBlocked',
        size: 512000,
        protocol: 'torrent',
      }),
      makeQueueItem({
        id: 3,
        title: 'Failed Import',
        status: 'importFailed',
        size: 1048576,
        errorMessage: 'Missing target folder',
      }),
      makeQueueItem({
        id: 4,
        title: 'Failed Download',
        status: 'failed',
        size: 1048576,
        errorMessage: 'Client rejected download',
      }),
    ] })

    const { container } = renderQueuePage()

    expect(await screen.findByText('Dune EPUB')).toBeInTheDocument()
    const duneCard = screen.getByText('Dune EPUB').closest('div')!.parentElement!
    expect(within(duneCard).getByText('Downloading')).toBeInTheDocument()
    expect(within(duneCard).getByText('2.0 GB')).toBeInTheDocument()
    expect(within(duneCard).getByText('45%')).toBeInTheDocument()
    expect(within(duneCard).getByText('12 minutes remaining')).toBeInTheDocument()
    expect(within(duneCard).getByText('usenet')).toBeInTheDocument()
    expect(screen.getByText('Import Blocked')).toBeInTheDocument()
    expect(screen.getByText(/Import blocked — manual intervention required/)).toBeInTheDocument()
    expect(screen.getByText('Import Failed')).toBeInTheDocument()
    expect(screen.getByText('Import failed:')).toBeInTheDocument()
    expect(screen.getByText('Missing target folder')).toBeInTheDocument()
    // Both the blocked and the failed import (neither matched to a book) show the
    // retry hint and controls — a blocked-after-3-attempts item is recoverable (#1589).
    expect(screen.getAllByText(/After fixing the path remap/)).toHaveLength(2)
    expect(screen.getByText('Failed')).toBeInTheDocument()
    expect(screen.getByText('Error:')).toBeInTheDocument()
    expect(screen.getByText('Client rejected download')).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: 'Retry import' })).toHaveLength(2)
    expect(container.querySelector('[style="width: 45%;"]')).toBeInTheDocument()
  })

  it('shows a "full error" expander for a long raw-HTML error body', async () => {
    const htmlBody = 'fetch nzb: indexer returned HTTP 403: <!DOCTYPE html><html><head><title>Forbidden</title></head><body>' +
      '<h1>403 Forbidden</h1>'.repeat(40) + '</body></html>'
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 9, title: 'Huge Error', status: 'failed', errorMessage: htmlBody }),
    ] })

    renderQueuePage()
    await screen.findByText('Huge Error')
    // A long error gets a collapsed details expander rather than dumping inline.
    expect(screen.getByText('Show full error')).toBeInTheDocument()
  })

  it('clears all failed items via the bulk action', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'OK', status: 'downloading' }),
      makeQueueItem({ id: 2, title: 'Bad A', status: 'importFailed', errorMessage: 'x' }),
      makeQueueItem({ id: 3, title: 'Bad B', status: 'failed', errorMessage: 'y' }),
    ] })
    renderQueuePage()
    fireEvent.click(await screen.findByRole('button', { name: 'Clear all failed' }))
    await acceptConfirm()

    await waitFor(() => expect(api.deleteFromQueue).toHaveBeenCalledWith(2, false))
    expect(api.deleteFromQueue).toHaveBeenCalledWith(3, false)
    // The healthy downloading item must NOT be cleared.
    expect(api.deleteFromQueue).not.toHaveBeenCalledWith(1, false)
  })

  it('bulk-removes arbitrarily selected items and unmonitors their books by default', async () => {
    vi.mocked(api.listQueue)
      .mockResolvedValueOnce({ items: [
        makeQueueItem({ id: 1, title: 'Flood A', status: 'downloading' }),
        makeQueueItem({ id: 2, title: 'Flood B', status: 'downloading' }),
        makeQueueItem({ id: 3, title: 'Keep', status: 'downloading' }),
      ] })
      .mockResolvedValueOnce({ items: [] })

    renderQueuePage()

    const a = await screen.findByText('Flood A')
    fireEvent.click(within(a.closest('div')!.parentElement!).getByRole('checkbox'))
    const b = screen.getByText('Flood B')
    fireEvent.click(within(b.closest('div')!.parentElement!).getByRole('checkbox'))

    clickBulkAction('Remove selected')
    await acceptConfirm()

    // unmonitorBooks defaults ON (undo a mass import); deleteFiles defaults OFF.
    // The unselected "Keep" item is not touched.
    await waitFor(() => expect(api.bulkDeleteQueue).toHaveBeenCalledWith([1, 2], { deleteFiles: false, unmonitorBooks: true }))
  })

  it('select-all covers the whole queue and can also delete downloaded files', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'A', status: 'downloading' }),
      makeQueueItem({ id: 2, title: 'B', status: 'downloading' }),
    ] })

    renderQueuePage()

    await screen.findByText('A')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    // The remove options are in the Remove confirmation, not the toolbar.
    clickBulkAction('Remove selected')
    fireEvent.click(within(await screen.findByTestId('confirm-dialog')).getByRole('checkbox', { name: 'Delete downloaded files' }))
    await acceptConfirm()

    await waitFor(() => expect(api.bulkDeleteQueue).toHaveBeenCalledWith([1, 2], { deleteFiles: true, unmonitorBooks: true }))
  })

  it('retries an import-failed queue item and reloads the queue', async () => {
    const retry = deferred<{ ok: boolean }>()
    vi.mocked(api.listQueue)
      .mockResolvedValueOnce({ items: [makeQueueItem({
        id: 3,
        title: 'Retry Me',
        status: 'importFailed',
        errorMessage: 'Missing target folder',
      })] })
      .mockResolvedValueOnce({ items: [] })
    vi.mocked(api.retryImport).mockReturnValue(retry.promise)

    renderQueuePage()

    expect(await screen.findByText('Retry Me')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry import' }))
    expect(api.retryImport).toHaveBeenCalledWith(3)
    expect(screen.getByRole('button', { name: 'Retrying…' })).toBeDisabled()

    await act(async () => {
      retry.resolve({ ok: true })
      await Promise.resolve()
    })

    await waitFor(() => expect(api.listQueue).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('Queue is empty')).toBeInTheDocument()
  })

  it('shows an inline error when retrying an import fails', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 4,
      title: 'Retry Fails',
      status: 'importFailed',
      errorMessage: 'Missing target folder',
    })] })
    vi.mocked(api.retryImport).mockRejectedValue(new Error('download is not in importFailed state'))

    renderQueuePage()

    expect(await screen.findByText('Retry Fails')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry import' }))

    expect(await screen.findByText('Retry failed: download is not in importFailed state')).toBeInTheDocument()
  })

  it('renders pending releases and supports grabbing a pending release', async () => {
    let resolveGrab: (download: Download) => void = () => {}
    vi.mocked(api.listPending)
      .mockResolvedValueOnce([makePendingRelease()])
      .mockResolvedValueOnce([])
    vi.mocked(api.grabPending).mockImplementation(() => new Promise(resolve => { resolveGrab = resolve }))

    renderQueuePage()

    expect(await screen.findByText('Pending Releases (1)')).toBeInTheDocument()
    expect(screen.getByText('Pending Release')).toBeInTheDocument()
    expect(screen.getByText('Waiting for better quality')).toBeInTheDocument()
    expect(screen.getByText('1.5 MB')).toBeInTheDocument()
    expect(screen.getByText('EPUB')).toBeInTheDocument()
    expect(screen.getByText('torrent')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: 'Grab Now' }))
    expect(screen.getByRole('button', { name: 'Grabbing…' })).toBeDisabled()
    expect(api.grabPending).toHaveBeenCalledWith(10)

    await act(async () => {
      resolveGrab(makeDownload())
      await Promise.resolve()
    })

    await waitFor(() => expect(api.listPending).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('Queue is empty')).toBeInTheDocument()
  })

  it('dismisses a pending release and reloads pending releases', async () => {
    vi.mocked(api.listPending)
      .mockResolvedValueOnce([makePendingRelease({ id: 11, title: 'Dismiss Me' })])
      .mockResolvedValueOnce([])

    renderQueuePage()

    const pendingTitle = await screen.findByText('Dismiss Me')
    const pendingCard = pendingTitle.closest('div')!.parentElement!
    fireEvent.click(within(pendingCard).getByRole('button', { name: 'Dismiss' }))

    await waitFor(() => expect(api.dismissPending).toHaveBeenCalledWith(11))
    await waitFor(() => expect(api.listPending).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('Queue is empty')).toBeInTheDocument()
  })

  it('deletes a queue item via the confirmation modal and reloads the queue', async () => {
    vi.mocked(api.listQueue)
      .mockResolvedValueOnce({ items: [makeQueueItem({ id: 7, title: 'Remove Me' })] })
      .mockResolvedValueOnce({ items: [] })

    renderQueuePage()

    const item = await screen.findByText('Remove Me')
    const card = item.closest('div')!.parentElement!
    fireEvent.click(within(card).getByRole('button', { name: 'Remove' }))

    // The card's Remove button opens a confirmation modal; the actual delete
    // only fires on the modal's confirm button. Its label is the untranslated
    // i18n key here because the test's t() mock only maps a curated subset.
    fireEvent.click(await screen.findByRole('button', { name: 'queue.removeConfirm' }))

    await waitFor(() => expect(api.deleteFromQueue).toHaveBeenCalledWith(7, false))
    await waitFor(() => expect(api.listQueue).toHaveBeenCalledTimes(2))
    expect(await screen.findByText('Queue is empty')).toBeInTheDocument()
  })

  it('keeps the remove dialog open and shows why the removal failed', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({ id: 7, title: 'Remove Me' })] })
    vi.mocked(api.deleteFromQueue).mockRejectedValueOnce(new Error('download client unreachable'))

    renderQueuePage()

    const item = await screen.findByText('Remove Me')
    const card = item.closest('div')!.parentElement!
    fireEvent.click(within(card).getByRole('button', { name: 'Remove' }))
    const dialog = await screen.findByRole('dialog')
    fireEvent.click(within(dialog).getByRole('button', { name: 'queue.removeConfirm' }))

    expect(await within(dialog).findByRole('alert')).toHaveTextContent('download client unreachable')
    expect(screen.getByText('Remove Me')).toBeInTheDocument()

    // Trying again succeeds and closes the dialog.
    fireEvent.click(within(dialog).getByRole('button', { name: 'queue.removeConfirm' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('passes deleteFiles=true when the modal "delete files" checkbox is ticked', async () => {
    vi.mocked(api.listQueue)
      .mockResolvedValueOnce({ items: [makeQueueItem({ id: 7, title: 'Remove Me' })] })
      .mockResolvedValueOnce({ items: [] })

    renderQueuePage()

    const item = await screen.findByText('Remove Me')
    const card = item.closest('div')!.parentElement!
    fireEvent.click(within(card).getByRole('button', { name: 'Remove' }))

    // The page now also renders per-row + select-all checkboxes, so target the
    // modal's "delete files" checkbox specifically (it is rendered last).
    await screen.findByRole('button', { name: 'queue.removeConfirm' })
    const checkboxes = screen.getAllByRole('checkbox')
    fireEvent.click(checkboxes[checkboxes.length - 1])
    fireEvent.click(screen.getByRole('button', { name: 'queue.removeConfirm' }))

    await waitFor(() => expect(api.deleteFromQueue).toHaveBeenCalledWith(7, true))
  })

  it('polls the queue every five seconds and clears the interval on unmount', async () => {
    vi.useFakeTimers()

    const clearIntervalSpy = vi.spyOn(globalThis, 'clearInterval')
    vi.mocked(api.listQueue).mockResolvedValue({ items: [] })
    vi.mocked(api.listPending).mockResolvedValue([])

    const { unmount } = renderQueuePage()

    expect(api.listQueue).toHaveBeenCalledTimes(1)
    expect(api.listPending).toHaveBeenCalledTimes(1)

    await act(async () => {
      vi.advanceTimersByTime(5000)
      await Promise.resolve()
    })

    expect(api.listQueue).toHaveBeenCalledTimes(2)
    expect(api.listPending).toHaveBeenCalledTimes(2)

    unmount()

    expect(clearIntervalSpy).toHaveBeenCalled()

    await act(async () => {
      vi.advanceTimersByTime(5000)
      await Promise.resolve()
    })

    expect(api.listQueue).toHaveBeenCalledTimes(2)
    expect(api.listPending).toHaveBeenCalledTimes(2)
    clearIntervalSpy.mockRestore()
  })
})

describe('QueuePage manual match (#1589)', () => {
  it('matches an unmatched download to a book and shows feedback', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 7,
      title: 'Unmatched Release',
      status: 'importFailed',
      errorMessage: 'could not match any book to this download',
    })] })
    vi.mocked(api.listAllBooks).mockResolvedValue([
      { id: 55, title: 'The Right Book', author: { authorName: 'A. Writer' } },
    ] as never)
    vi.mocked(api.matchDownload).mockResolvedValue({ imported: true })

    renderQueuePage()

    expect(await screen.findByText('Unmatched Release')).toBeInTheDocument()
    fireEvent.click(screen.getByText('queue.matchBook'))
    fireEvent.change(screen.getByLabelText('queue.matchBookSearch'), { target: { value: 'Right' } })
    fireEvent.click(screen.getByText('queue.matchBookSearchBtn'))

    fireEvent.click(await screen.findByText(/The Right Book/))

    await waitFor(() => expect(api.matchDownload).toHaveBeenCalledWith(7, 55))
    // Feedback is surfaced instead of a silent no-op.
    expect(await screen.findByText('queue.matchImporting')).toBeInTheDocument()
  })

  it('explains an import-failed row that carries no error message', async () => {
    // Retry import clears error_message, so between the click and the next
    // scanner check the row would otherwise show an "Import Failed" pill with
    // nothing under it and no hint that anything is going to happen.
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 12,
      title: 'Re-armed Release',
      status: 'importFailed',
      errorMessage: '',
    })] })

    renderQueuePage()

    expect(await screen.findByText('Re-armed Release')).toBeInTheDocument()
    expect(screen.getByText(/Queued for another import attempt/)).toBeInTheDocument()
  })

  it('matches a download blocked after exhausting its retry budget', async () => {
    // "Stuck after three attempts": the scanner terminally blocked it, but the
    // files are still there — the match controls must render and work (#1589).
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 8,
      title: 'Blocked Release',
      status: 'importBlocked',
      errorMessage: 'import retry limit reached (3 attempts)',
    })] })
    vi.mocked(api.listAllBooks).mockResolvedValue([
      { id: 55, title: 'The Right Book', author: { authorName: 'A. Writer' } },
    ] as never)
    vi.mocked(api.matchDownload).mockResolvedValue({ imported: true })

    renderQueuePage()

    expect(await screen.findByText('Blocked Release')).toBeInTheDocument()
    fireEvent.click(screen.getByText('queue.matchBook'))
    fireEvent.change(screen.getByLabelText('queue.matchBookSearch'), { target: { value: 'Right' } })
    fireEvent.click(screen.getByText('queue.matchBookSearchBtn'))

    fireEvent.click(await screen.findByText(/The Right Book/))

    await waitFor(() => expect(api.matchDownload).toHaveBeenCalledWith(8, 55))
  })

  it('shows a persistent matched indicator (survives reload) for an already-matched failed item', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 9,
      title: 'Already Matched Release',
      status: 'importFailed',
      errorMessage: 'could not match any book to this download',
      book: { id: 3, title: 'Assigned Book', authorId: 1, authorName: 'A. Writer' },
    })] })

    renderQueuePage()

    // Persistent indicator is driven by item.book, not transient state.
    expect(await screen.findByText('queue.matchedTo')).toBeInTheDocument()
    // The action makes clear it's already matched.
    expect(screen.getByText('queue.matchBookChange')).toBeInTheDocument()
  })

  it('routes Retry import on a matched item to a direct re-import of its book', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 9,
      title: 'Already Matched Release',
      status: 'importFailed',
      book: { id: 3, title: 'Assigned Book', authorId: 1, authorName: 'A. Writer' },
    })] })
    vi.mocked(api.matchDownload).mockResolvedValue({ imported: true })

    renderQueuePage()

    fireEvent.click(await screen.findByText('Retry import'))
    // Matched → re-imports the recorded files against the assigned book,
    // instead of the client-only retry-reset.
    await waitFor(() => expect(api.matchDownload).toHaveBeenCalledWith(9, 3))
    expect(api.retryImport).not.toHaveBeenCalled()
  })

  it('routes Retry import on an unmatched item to the client retry-reset', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 10,
      title: 'Unmatched Release',
      status: 'importFailed',
    })] })

    renderQueuePage()

    fireEvent.click(await screen.findByText('Retry import'))
    await waitFor(() => expect(api.retryImport).toHaveBeenCalledWith(10))
    expect(api.matchDownload).not.toHaveBeenCalled()
  })

  it('retries every failed row in ONE request, import stage and download stage alike (#2295, #2336)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 20, title: 'Failed Import', status: 'importFailed' }),
      makeQueueItem({ id: 21, title: 'Blocked Import', status: 'importBlocked' }),
      // A plain failed grab has no files to import, so it is retried by
      // re-sending its release. The server picks the retry per row.
      makeQueueItem({ id: 22, title: 'Failed Grab', status: 'failed' }),
      makeQueueItem({ id: 23, title: 'Still Going', status: 'downloading' }),
    ] })

    renderQueuePage()

    fireEvent.click(await screen.findByRole('button', { name: 'Retry all failed' }))
    // A resend is in the batch, so the click is confirmed before anything is
    // sent to the download client.
    await acceptConfirm()
    // One request for the whole batch: the page used to fire one POST per row.
    await waitFor(() => expect(api.bulkRetryQueue).toHaveBeenCalledWith([20, 21, 22]))
    expect(api.bulkRetryQueue).toHaveBeenCalledTimes(1)
    expect(api.retryImport).not.toHaveBeenCalled()
  })

  it('warns that the list is incomplete and names the client that did not answer (#2376)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({
      items: [],
      partial: true,
      staleClients: [{ clientId: 1, name: 'qBittorrent' }],
    })

    renderQueuePage()

    // The dangerous case: nothing came back at all, so without this the page is
    // indistinguishable from a genuinely empty queue.
    expect(await screen.findByText(/Could not reach qBittorrent/)).toBeInTheDocument()
  })

  it('falls back to an unnamed warning when the API gives no client name (#2376)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({
      items: [makeQueueItem({ id: 60, title: 'Only Row' })],
      partial: true,
    })

    renderQueuePage()

    expect(await screen.findByText(/A download client did not answer/)).toBeInTheDocument()
  })

  it('does not warn when the queue came back whole (#2376)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({ id: 61, title: 'Only Row' })] })

    renderQueuePage()

    await screen.findByText('Only Row')
    expect(screen.queryByText(/may be incomplete/)).not.toBeInTheDocument()
  })

  it('re-sends a failed row\'s own release, and offers no import retry for it (#2295)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 40, title: 'Grab Failed', status: 'failed', errorMessage: 'connection refused' }),
    ] })

    renderQueuePage()

    await screen.findByText('Grab Failed')
    // The files never arrived, so Retry import does not apply to this row.
    expect(screen.queryByRole('button', { name: 'Retry import' })).not.toBeInTheDocument()
    const retry = screen.getByRole('button', { name: 'Retry download' })
    // The copy has to say it re-sends the same release rather than searching.
    expect(retry).toHaveAttribute('title', expect.stringContaining('same release'))
    fireEvent.click(retry)
    await waitFor(() => expect(api.retryDownload).toHaveBeenCalledWith(40))
  })

  it('offers no download retry for a row that is still live (#2295)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 41, title: 'Downloading Now', status: 'downloading' }),
    ] })

    renderQueuePage()

    await screen.findByText('Downloading Now')
    expect(screen.queryByRole('button', { name: 'Retry download' })).not.toBeInTheDocument()
  })

  it('retries the selection in one request and reports partial failure (#2295)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 50, title: 'Failed Grab', status: 'failed' }),
      makeQueueItem({ id: 51, title: 'Failed Import', status: 'importFailed' }),
      makeQueueItem({ id: 52, title: 'Untouched', status: 'downloading' }),
    ] })
    vi.mocked(api.bulkRetryQueue).mockResolvedValue({
      results: {
        '50': { ok: true, action: 'resend' },
        '51': { ok: false, error: 'download not found' },
      },
    })

    renderQueuePage()

    await screen.findByText('Failed Grab')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Failed Grab' }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select Failed Import' }))
    clickBulkAction('Retry selected')
    await acceptConfirm()

    await waitFor(() => expect(api.bulkRetryQueue).toHaveBeenCalledWith([50, 51]))
    expect(api.bulkRetryQueue).toHaveBeenCalledTimes(1)
    expect(await screen.findByText('1 retried, 1 failed')).toBeInTheDocument()
  })

  it('offers no Retry selected when nothing selected can be retried (#2295)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 53, title: 'Downloading Now', status: 'downloading' }),
    ] })

    renderQueuePage()

    await screen.findByText('Downloading Now')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    expect(screen.getByTestId('bulk-action-bar')).toBeInTheDocument()
    expect(() => clickBulkAction('Retry selected')).toThrow()
  })

  it('offers Retry all failed when only blocked imports are queued (#2336)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 23, title: 'Blocked Import', status: 'importBlocked' }),
    ] })

    renderQueuePage()

    expect(await screen.findByRole('button', { name: 'Retry all failed' })).toBeInTheDocument()
  })

  it('labels importExternal and importHeld instead of showing the raw enum (#2339)', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 30, title: 'Handed Off', status: 'importExternal' }),
      makeQueueItem({ id: 31, title: 'Waiting For Sibling', status: 'importHeld' }),
    ] })

    renderQueuePage()

    expect(await screen.findByText('External Import')).toBeInTheDocument()
    expect(screen.getByText('Held for Pair')).toBeInTheDocument()
    expect(screen.queryByText('importExternal')).not.toBeInTheDocument()
    expect(screen.queryByText('importHeld')).not.toBeInTheDocument()
    // Both states sit in the queue indefinitely by design, so the row says why.
    expect(screen.getByText('Handed off to the external import tool.')).toBeInTheDocument()
    expect(screen.getByText('Held until the paired format arrives.')).toBeInTheDocument()
    // Neither is a failure, so they stay out of the failed bar and its actions.
    expect(screen.queryByRole('button', { name: 'Clear all failed' })).not.toBeInTheDocument()
  })

  it('surfaces an error when the match request fails', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({
      id: 11,
      title: 'Match Fails',
      status: 'importFailed',
      book: { id: 3, title: 'Assigned Book', authorId: 1, authorName: 'A. Writer' },
    })] })
    vi.mocked(api.matchDownload).mockRejectedValue(new Error('nope'))

    renderQueuePage()

    fireEvent.click(await screen.findByText('Retry import'))
    expect(await screen.findByText('Retry failed: nope')).toBeInTheDocument()
  })
})

describe('MatchBookControl', () => {
  const mockListAllBooks = api.listAllBooks as ReturnType<typeof vi.fn>
  beforeEach(() => vi.clearAllMocks())

  it('searches the library and matches the picked book (#1589)', async () => {
    mockListAllBooks.mockResolvedValue([
      { id: 42, title: 'Target Book', author: { authorName: 'A. Writer' } },
    ])
    const onMatch = vi.fn()
    render(<MatchBookControl disabled={false} onMatch={onMatch} />)

    // Opens the picker.
    fireEvent.click(screen.getByText('queue.matchBook'))
    fireEvent.change(screen.getByLabelText('queue.matchBookSearch'), { target: { value: 'Target' } })
    fireEvent.click(screen.getByText('queue.matchBookSearchBtn'))

    await waitFor(() => expect(screen.getByText(/Target Book/)).toBeInTheDocument())
    // Searches the library by the entered term.
    expect(mockListAllBooks).toHaveBeenCalledWith({ search: 'Target' })

    fireEvent.click(screen.getByText(/Target Book/))
    expect(onMatch).toHaveBeenCalledWith(42)
  })

  it('ignores an empty query submitted via Enter', () => {
    render(<MatchBookControl disabled={false} onMatch={vi.fn()} />)
    fireEvent.click(screen.getByText('queue.matchBook'))
    fireEvent.keyDown(screen.getByLabelText('queue.matchBookSearch'), { key: 'Enter' })
    expect(mockListAllBooks).not.toHaveBeenCalled()
  })

  it('searches on Enter and shows no results when the lookup errors', async () => {
    mockListAllBooks.mockRejectedValue(new Error('boom'))
    render(<MatchBookControl disabled={false} onMatch={vi.fn()} />)
    fireEvent.click(screen.getByText('queue.matchBook'))
    fireEvent.change(screen.getByLabelText('queue.matchBookSearch'), { target: { value: 'X' } })
    fireEvent.keyDown(screen.getByLabelText('queue.matchBookSearch'), { key: 'Enter' })
    await waitFor(() => expect(mockListAllBooks).toHaveBeenCalledWith({ search: 'X' }))
    // Error path swallows results; the Search button returns from its loading state.
    expect(await screen.findByText('queue.matchBookSearchBtn')).toBeInTheDocument()
  })

  it('closes the picker on Cancel', () => {
    render(<MatchBookControl disabled={false} onMatch={vi.fn()} />)
    fireEvent.click(screen.getByText('queue.matchBook'))
    expect(screen.getByLabelText('queue.matchBookSearch')).toBeInTheDocument()
    fireEvent.click(screen.getByText('queue.matchBookCancel'))
    expect(screen.getByText('queue.matchBook')).toBeInTheDocument()
    expect(screen.queryByLabelText('queue.matchBookSearch')).not.toBeInTheDocument()
  })
})

// Phone layout. jsdom does no layout, so these check the classes that decide
// it: below sm the actions take a full line under the content instead of a
// column beside it, and the open picker is as wide as that line.
describe('QueuePage on a phone', () => {
  const failed = () => makeQueueItem({
    id: 21,
    title: 'A.Very.Long.Release.Name.With.No.Spaces.2026.EPUB',
    status: 'importFailed',
    errorMessage: 'could not match any book to this download',
    addedAt: '2026-05-01T12:00:00Z',
  })

  it('puts the row actions on their own full width line below sm', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [failed()] })
    renderQueuePage()
    await screen.findByText('A.Very.Long.Release.Name.With.No.Spaces.2026.EPUB')
    const actions = screen.getByTestId('queue-row-actions')
    expect(actions).toHaveClass('basis-full', 'flex-wrap', 'sm:basis-auto', 'sm:flex-shrink-0')
    expect(actions).not.toHaveClass('flex-shrink-0')
    expect(actions.parentElement).toHaveClass('flex-wrap', 'sm:flex-nowrap')
  })

  it('opens the match picker at the full width of the row below sm', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [failed()] })
    renderQueuePage()
    await screen.findByText('A.Very.Long.Release.Name.With.No.Spaces.2026.EPUB')
    fireEvent.click(screen.getByText('queue.matchBook'))
    const input = screen.getByLabelText('queue.matchBookSearch')
    expect(input).toHaveClass('min-w-0')
    expect(input.parentElement?.parentElement).toHaveClass('w-full', 'sm:w-64')
  })

  it('wraps the full release name below sm instead of cutting it off', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [failed()] })
    renderQueuePage()
    const title = await screen.findByText('A.Very.Long.Release.Name.With.No.Spaces.2026.EPUB')
    expect(title).toHaveClass('[overflow-wrap:anywhere]', 'sm:truncate')
    expect(title).not.toHaveClass('truncate')
  })

  it('shows the exact time when the relative time is tapped', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [failed()] })
    renderQueuePage()
    await screen.findByText('A.Very.Long.Release.Name.With.No.Spaces.2026.EPUB')
    const exact = new Date('2026-05-01T12:00:00Z').toUTCString()
    const time = screen.getByRole('button', { name: /ago$/ })
    expect(time).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText(`(${exact})`)).not.toBeInTheDocument()
    fireEvent.click(time)
    expect(time).toHaveAttribute('aria-expanded', 'true')
    expect(time).toHaveTextContent(exact)
    fireEvent.click(time)
    expect(time).not.toHaveTextContent(exact)
  })
})

describe('QueuePage status view', () => {
  // "29 failed" over a list with no visible active section left it unclear
  // whether the queue held only failures.
  it('splits the list into active and failed rows, with counts', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
      makeQueueItem({ id: 2, title: 'Broken', status: 'failed' }),
    ] })
    renderQueuePage()
    await screen.findByText('Going')
    const view = screen.getByRole('group', { name: 'queue.statusView' })
    fireEvent.click(within(view).getByRole('button', { name: /queue\.viewFailed/ }))
    expect(screen.queryByText('Going')).toBeNull()
    expect(screen.getByText('Broken')).toBeInTheDocument()
    fireEvent.click(within(view).getByRole('button', { name: /queue\.viewActive/ }))
    expect(screen.getByText('Going')).toBeInTheDocument()
    expect(screen.queryByText('Broken')).toBeNull()
  })

  // Rows selected under All and hidden by Failed must not be removed.
  it('clears the selection when the view changes, so Remove only acts on shown rows', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
      makeQueueItem({ id: 2, title: 'Broken', status: 'failed' }),
    ] })
    vi.mocked(api.bulkDeleteQueue).mockResolvedValue({ results: {} })
    renderQueuePage()
    await screen.findByText('Going')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    expect(screen.getByTestId('bulk-action-bar')).toBeInTheDocument()
    const view = screen.getByRole('group', { name: 'queue.statusView' })
    fireEvent.click(within(view).getByRole('button', { name: /queue\.viewFailed/ }))
    expect(screen.queryByTestId('bulk-action-bar')).toBeNull()
    fireEvent.click(within(screen.getByText('Broken').closest('div')!.parentElement!).getByRole('checkbox'))
    clickBulkAction('Remove selected')
    await acceptConfirm()
    await waitFor(() => expect(api.bulkDeleteQueue).toHaveBeenCalledWith([2], { deleteFiles: false, unmonitorBooks: true }))
  })

  // Page 3 of All clamped to the last page of Failed, so the first failures
  // were never shown unless the reader paged back.
  it('goes back to the first page when the view changes', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      ...Array.from({ length: 60 }, (_, i) => makeQueueItem({ id: 100 + i, title: `Going ${i}`, status: 'downloading' })),
      ...Array.from({ length: 60 }, (_, i) => makeQueueItem({ id: 200 + i, title: `Broken ${i}`, status: 'failed' })),
    ] })
    renderQueuePage()
    await screen.findByText('Going 0')
    fireEvent.click(screen.getByRole('button', { name: /pagination\.next/ }))
    fireEvent.click(screen.getByRole('button', { name: /pagination\.next/ }))
    expect(screen.getByText('Broken 59')).toBeInTheDocument()
    const view = screen.getByRole('group', { name: 'queue.statusView' })
    fireEvent.click(within(view).getByRole('button', { name: /queue\.viewFailed/ }))
    expect(screen.getByText('Broken 0')).toBeInTheDocument()
    expect(screen.queryByText('Broken 59')).toBeNull()
  })

  it('says so when the view has no rows, with a way back to All', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
    ] })
    renderQueuePage()
    await screen.findByText('Going')
    const view = screen.getByRole('group', { name: 'queue.statusView' })
    fireEvent.click(within(view).getByRole('button', { name: /queue\.viewFailed/ }))
    expect(screen.getByText('queue.viewFailedEmpty')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'queue.viewShowAll' }))
    expect(screen.getByText('Going')).toBeInTheDocument()
  })

  // A poll can move a selected row out of the view: a download fails while
  // Active is shown. Remove must not act on the row the list no longer shows.
  it('drops a selected row from Remove once a poll moves it out of the view', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      vi.mocked(api.listQueue)
        .mockResolvedValueOnce({ items: [
          makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
          makeQueueItem({ id: 2, title: 'Also going', status: 'downloading' }),
        ] })
        .mockResolvedValue({ items: [
          makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
          makeQueueItem({ id: 2, title: 'Also going', status: 'failed' }),
        ] })
      vi.mocked(api.bulkDeleteQueue).mockResolvedValue({ results: {} })
      render(<MemoryRouter initialEntries={['/queue?view=active']}><QueuePage /></MemoryRouter>)
      await screen.findByText('Also going')
      fireEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
      await act(async () => { await vi.advanceTimersByTimeAsync(5000) })
      await waitFor(() => expect(screen.queryByText('Also going')).toBeNull())
      clickBulkAction('Remove selected')
      await acceptConfirm()
      await waitFor(() => expect(api.bulkDeleteQueue).toHaveBeenCalledWith([1], { deleteFiles: false, unmonitorBooks: true }))
    } finally {
      vi.useRealTimers()
    }
  })

  it('opens on the view the URL names, and drops an unknown one', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
      makeQueueItem({ id: 2, title: 'Broken', status: 'failed' }),
    ] })
    let search = ''
    function Loc() { search = useLocation().search; return null }
    const { unmount } = render(<MemoryRouter initialEntries={['/queue?view=failed']}><QueuePage /><Loc /></MemoryRouter>)
    await screen.findByText('Broken')
    expect(screen.queryByText('Going')).toBeNull()
    unmount()
    render(<MemoryRouter initialEntries={['/queue?view=bogus']}><QueuePage /><Loc /></MemoryRouter>)
    await screen.findByText('Going')
    expect(screen.getByText('Broken')).toBeInTheDocument()
    await waitFor(() => expect(search).toBe(''))
  })

  it('keeps the other query params when it drops an unknown view', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({ id: 1, title: 'Going', status: 'downloading' })] })
    let search = ''
    function Loc() { search = useLocation().search; return null }
    render(<MemoryRouter initialEntries={['/queue?foo=1&view=bogus&bar=two']}><QueuePage /><Loc /></MemoryRouter>)
    await screen.findByText('Going')
    await waitFor(() => expect(search).toBe('?foo=1&bar=two'))
  })

  it('drops an unknown view by replacing the entry, so Back does not return to it', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [makeQueueItem({ id: 1, title: 'Going', status: 'downloading' })] })
    let search = ''
    let navType = ''
    function Loc() { search = useLocation().search; navType = useNavigationType(); return null }
    render(<MemoryRouter initialEntries={['/queue?view=bogus']}><QueuePage /><Loc /></MemoryRouter>)
    await screen.findByText('Going')
    await waitFor(() => expect(search).toBe(''))
    expect(navType).toBe('REPLACE')
  })

  // #3992: chips for the states that used to hide inside Active.
  it('offers a chip with a count for held, handed off and needs-attention rows', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
      makeQueueItem({ id: 2, title: 'Parked', status: 'importHeld' }),
      makeQueueItem({ id: 3, title: 'Elsewhere', status: 'importExternal' }),
      makeQueueItem({ id: 4, title: 'Stuck', status: 'importBlocked' }),
    ] })
    renderQueuePage()
    await screen.findByText('Going')
    const view = screen.getByRole('group', { name: 'queue.statusView' })
    // The mocked t returns the key, so assert on the keys that carry a count.
    for (const key of ['queue.viewDownloading', 'queue.viewHeld', 'queue.viewExternal', 'queue.viewAttention']) {
      expect(within(view).getByRole('button', { name: key })).toBeInTheDocument()
    }
    // Nothing is importing, so that chip stays out of the bar.
    expect(within(view).queryByRole('button', { name: 'queue.viewImporting' })).toBeNull()
    fireEvent.click(within(view).getByRole('button', { name: 'queue.viewHeld' }))
    expect(screen.getByText('Parked')).toBeInTheDocument()
    expect(screen.queryByText('Going')).toBeNull()
    expect(screen.queryByText('Elsewhere')).toBeNull()
    fireEvent.click(within(view).getByRole('button', { name: 'queue.viewExternal' }))
    expect(screen.getByText('Elsewhere')).toBeInTheDocument()
    expect(screen.queryByText('Parked')).toBeNull()
    fireEvent.click(within(view).getByRole('button', { name: 'queue.viewAttention' }))
    expect(screen.getByText('Stuck')).toBeInTheDocument()
    expect(screen.queryByText('Elsewhere')).toBeNull()
  })

  it('opens on a new view named in the URL', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
      makeQueueItem({ id: 2, title: 'Parked', status: 'importHeld' }),
    ] })
    render(<MemoryRouter initialEntries={['/queue?view=held']}><QueuePage /></MemoryRouter>)
    await screen.findByText('Parked')
    expect(screen.queryByText('Going')).toBeNull()
  })

  it('keeps the selected chip visible when its state empties', async () => {
    vi.mocked(api.listQueue).mockResolvedValue({ items: [
      makeQueueItem({ id: 1, title: 'Going', status: 'downloading' }),
    ] })
    render(<MemoryRouter initialEntries={['/queue?view=held']}><QueuePage /></MemoryRouter>)
    await screen.findByText('queue.viewStateEmpty')
    const view = screen.getByRole('group', { name: 'queue.statusView' })
    expect(within(view).getByRole('button', { name: 'queue.viewHeld' })).toBeInTheDocument()
  })

  // #3993: the next action for a handed off row.
  describe('Scan library on handed off rows', () => {
    beforeEach(() => { authState.isAdmin = true })

    it('shows the action only on handed off rows', async () => {
      vi.mocked(api.listQueue).mockResolvedValue({ items: [
        makeQueueItem({ id: 1, title: 'Elsewhere', status: 'importExternal' }),
        makeQueueItem({ id: 2, title: 'Parked', status: 'importHeld' }),
        makeQueueItem({ id: 3, title: 'Stuck', status: 'importBlocked' }),
        makeQueueItem({ id: 4, title: 'Going', status: 'downloading' }),
        makeQueueItem({ id: 5, title: 'Broken', status: 'failed' }),
      ] })
      renderQueuePage()
      await screen.findByText('Elsewhere')
      expect(screen.getAllByRole('button', { name: /^Scan library for / })).toHaveLength(1)
      expect(screen.getByRole('button', { name: 'Scan library for Elsewhere' })).toBeInTheDocument()
    })

    it('hides the action from a non admin', async () => {
      authState.isAdmin = false
      vi.mocked(api.listQueue).mockResolvedValue({ items: [
        makeQueueItem({ id: 1, title: 'Elsewhere', status: 'importExternal' }),
      ] })
      renderQueuePage()
      await screen.findByText('Elsewhere')
      expect(screen.queryByRole('button', { name: /^Scan library for / })).toBeNull()
    })

    it('calls the library scan, disables while pending, then reports and refreshes', async () => {
      vi.mocked(api.listQueue).mockResolvedValue({ items: [
        makeQueueItem({ id: 1, title: 'Elsewhere', status: 'importExternal' }),
      ] })
      let resolve!: (v: { message: string }) => void
      vi.mocked(api.triggerLibraryScan).mockReturnValue(new Promise(r => { resolve = r }))
      renderQueuePage()
      await screen.findByText('Elsewhere')
      const calls = vi.mocked(api.listQueue).mock.calls.length
      const btn = screen.getByRole('button', { name: 'Scan library for Elsewhere' })
      fireEvent.click(btn)
      expect(api.triggerLibraryScan).toHaveBeenCalledTimes(1)
      expect(btn).toBeDisabled()
      fireEvent.click(btn)
      expect(api.triggerLibraryScan).toHaveBeenCalledTimes(1)
      await act(async () => { resolve({ message: 'library scan started' }) })
      expect(await screen.findByRole('status')).toHaveTextContent('queue.scanStarted')
      expect(btn).not.toBeDisabled()
      expect(vi.mocked(api.listQueue).mock.calls.length).toBeGreaterThan(calls)
    })

    it('says so when a scan is already running', async () => {
      vi.mocked(api.listQueue).mockResolvedValue({ items: [
        makeQueueItem({ id: 1, title: 'Elsewhere', status: 'importExternal' }),
      ] })
      vi.mocked(api.triggerLibraryScan).mockResolvedValue({ message: 'queued', queued: true })
      renderQueuePage()
      await screen.findByText('Elsewhere')
      fireEvent.click(screen.getByRole('button', { name: 'Scan library for Elsewhere' }))
      expect(await screen.findByText('queue.scanQueued')).toBeInTheDocument()
    })

    it('shows a friendly note, not the server text, on a 409 already running', async () => {
      vi.mocked(api.listQueue).mockResolvedValue({ items: [
        makeQueueItem({ id: 1, title: 'Elsewhere', status: 'importExternal' }),
      ] })
      vi.mocked(api.triggerLibraryScan).mockRejectedValue(new ApiError(409, { error: 'scan already running' }, 'Conflict'))
      renderQueuePage()
      await screen.findByText('Elsewhere')
      const btn = screen.getByRole('button', { name: 'Scan library for Elsewhere' })
      fireEvent.click(btn)
      expect(await screen.findByRole('status')).toHaveTextContent('queue.scanRunning')
      expect(screen.queryByText(/scan already running/)).toBeNull()
      expect(screen.queryByRole('alert')).toBeNull()
      expect(btn).not.toBeDisabled()
    })

    it('shows the failure on the row and re-enables the button', async () => {
      vi.mocked(api.listQueue).mockResolvedValue({ items: [
        makeQueueItem({ id: 1, title: 'Elsewhere', status: 'importExternal' }),
      ] })
      vi.mocked(api.triggerLibraryScan).mockRejectedValue(new Error('scanner busy'))
      renderQueuePage()
      await screen.findByText('Elsewhere')
      const btn = screen.getByRole('button', { name: 'Scan library for Elsewhere' })
      fireEvent.click(btn)
      const alert = await screen.findByRole('alert')
      expect(alert).toHaveTextContent('queue.scanError')
      expect(btn).not.toBeDisabled()
    })
  })

})
