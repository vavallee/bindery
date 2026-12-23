import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import MyRequestsPage from './MyRequestsPage'
import RequestsPage from './RequestsPage'
import RequesterLibraryPage from './RequesterLibraryPage'

// One t for the whole file, as in requests.test.tsx (#3606).
vi.mock('react-i18next', () => {
  const translation = {
    t: (key: string, opts?: unknown) => {
      const vars = (opts && typeof opts === 'object' ? opts : {}) as Record<string, unknown>
      const strings: Record<string, string> = {
        'requests.mine.title': 'My requests',
        'requests.mine.withdrawLabel': 'Withdraw request for {{title}}',
        'requests.kindRemoval': 'Removal',
        'requests.anyFormat': 'Any format',
        'requests.status.pending': 'Waiting for an admin',
        'requests.status.removed': 'Removed',
        'requests.status.approved': 'Approved, not here yet',
        'requests.library.title': 'Library',
        'requests.library.askRemovalLabel': 'Ask to remove {{title}}',
        'requests.library.confirmRemovalLabel': 'Confirm asking to remove {{title}}',
        'requests.library.removalSent': 'Your request to remove {{title}} was sent to an admin.',
        'requests.library.removed': '{{title}} was removed from the library.',
        'requests.admin.title': 'Requests',
        'requests.admin.approveLabel': 'Approve request for {{title}}',
        'requests.admin.approveFormLabel': 'Approve {{title}}',
        'requests.admin.requestedBy': 'asked by {{username}} on {{date}}',
        'requests.admin.removalBadge': 'Removal request',
        'requests.admin.otherRequesters': 'Also requested by {{usernames}}',
        'requests.admin.removalOthersWarning': 'Other people requested this book.',
        'requests.admin.removalDeleteFiles': 'Also delete the files',
        'requests.admin.confirmRemoval': 'Approve and remove',
        'requests.admin.confirmApprove': 'Approve and add',
      }
      const s = strings[key] ?? key
      return s.replace(/\{\{(\w+)\}\}/g, (_m, name: string) => String(vars[name] ?? ''))
    },
  }
  return { useTranslation: () => translation }
})

vi.mock('../../api/client', () => ({
  api: {
    listMyRequests: vi.fn(),
    withdrawRequest: vi.fn(),
    requesterLibrary: vi.fn(),
    requestRemoval: vi.fn(),
    listRequestQueue: vi.fn(),
    listUsers: vi.fn().mockResolvedValue([]),
    approveRequest: vi.fn(),
    declineRequest: vi.fn(),
  },
}))

import { api } from '../../api/client'
import type { LibraryRequest, RequesterLibraryBook } from '../../api/client'

function removal(overrides: Partial<LibraryRequest>): LibraryRequest {
  return {
    id: 1, kind: 'book_removal', foreignId: 'OL1W', mediaType: '', title: 'Dune', authorName: 'Frank Herbert',
    status: 'pending', createdAt: '2026-12-15T00:00:00Z', fulfilled: false, ...overrides,
  }
}

const dune: RequesterLibraryBook = { id: 7, title: 'Dune', authorName: 'Frank Herbert', status: 'imported', formats: ['ebook'] }
const emma: RequesterLibraryBook = { id: 8, title: 'Emma', authorName: 'Jane Austen', status: 'imported', formats: [] }

describe('removal requests, requester side', () => {
  beforeEach(() => vi.clearAllMocks())

  it('asks for a library book to be removed only after a confirmation, and says it went to an admin', async () => {
    vi.mocked(api.requesterLibrary).mockResolvedValue({ items: [dune, emma], total: 2, limit: 60, offset: 0 })
    vi.mocked(api.requestRemoval).mockResolvedValue(removal({ id: 3 }))
    render(<MemoryRouter><RequesterLibraryPage /></MemoryRouter>)

    fireEvent.click(await screen.findByLabelText('Ask to remove Dune'))
    expect(api.requestRemoval).not.toHaveBeenCalled()
    fireEvent.click(screen.getByLabelText('Confirm asking to remove Dune'))

    await waitFor(() => expect(api.requestRemoval).toHaveBeenCalledWith(7))
    expect(await screen.findByText('Your request to remove Dune was sent to an admin.')).toBeInTheDocument()
    // Still in the library until an admin decides.
    expect(screen.getByText('Dune')).toBeInTheDocument()
  })

  it('drops the book from the list when the removal went through at once', async () => {
    vi.mocked(api.requesterLibrary).mockResolvedValue({ items: [dune, emma], total: 2, limit: 60, offset: 0 })
    vi.mocked(api.requestRemoval).mockResolvedValue(removal({ id: 3, status: 'approved' }))
    render(<MemoryRouter><RequesterLibraryPage /></MemoryRouter>)

    fireEvent.click(await screen.findByLabelText('Ask to remove Dune'))
    fireEvent.click(screen.getByLabelText('Confirm asking to remove Dune'))

    expect(await screen.findByText('Dune was removed from the library.')).toBeInTheDocument()
    expect(screen.queryByLabelText('Ask to remove Dune')).not.toBeInTheDocument()
    expect(screen.getByLabelText('Ask to remove Emma')).toBeInTheDocument()
  })

  it('shows the server\'s refusal and leaves the book listed', async () => {
    vi.mocked(api.requesterLibrary).mockResolvedValue({ items: [dune], total: 1, limit: 60, offset: 0 })
    vi.mocked(api.requestRemoval).mockRejectedValue(new Error('You have already asked for this book to be removed.'))
    render(<MemoryRouter><RequesterLibraryPage /></MemoryRouter>)

    fireEvent.click(await screen.findByLabelText('Ask to remove Dune'))
    fireEvent.click(screen.getByLabelText('Confirm asking to remove Dune'))

    expect(await screen.findByRole('alert')).toHaveTextContent('You have already asked for this book to be removed.')
    expect(screen.getByLabelText('Ask to remove Dune')).toBeInTheDocument()
  })

  it('lists removal requests under My requests as removals, with no format, and lets a pending one be withdrawn', async () => {
    vi.mocked(api.listMyRequests).mockResolvedValue({
      items: [removal({ id: 1, title: 'Dune' }), removal({ id: 2, title: 'Emma', authorName: 'Jane Austen', status: 'approved' })],
      total: 2, limit: 50, offset: 0,
    })
    vi.mocked(api.withdrawRequest).mockResolvedValue(undefined)
    render(<MemoryRouter><MyRequestsPage /></MemoryRouter>)

    const list = await screen.findByLabelText('My requests')
    expect(within(list).getByText(/Removal · Frank Herbert/)).toBeInTheDocument()
    expect(within(list).queryByText(/Any format/)).not.toBeInTheDocument()
    expect(within(list).getByText('Waiting for an admin')).toBeInTheDocument()
    // An approved removal is not "approved, not here yet".
    expect(within(list).getByText('Removed')).toBeInTheDocument()
    expect(within(list).queryByText('Approved, not here yet')).not.toBeInTheDocument()

    fireEvent.click(screen.getByLabelText('Withdraw request for Dune'))
    await waitFor(() => expect(api.withdrawRequest).toHaveBeenCalledWith(1))
  })
})

describe('removal requests, admin queue', () => {
  beforeEach(() => vi.clearAllMocks())

  it('marks a removal, names the other requesters, and approves without deleting files unless asked', async () => {
    vi.mocked(api.listRequestQueue).mockResolvedValue({
      items: [removal({ id: 9, username: 'reader', otherRequesters: ['ana', 'ben'] })], total: 1, limit: 50, offset: 0,
    })
    vi.mocked(api.approveRequest).mockResolvedValue(removal({ id: 9, status: 'approved', notice: 'The book was removed from the library.' }))
    render(<RequestsPage />)

    expect(await screen.findByText('Removal request')).toBeInTheDocument()
    expect(screen.getByText('Also requested by ana, ben')).toBeInTheDocument()

    fireEvent.click(screen.getByLabelText('Approve request for Dune'))
    const form = screen.getByLabelText('Approve Dune')
    // The removal form, not the add form.
    expect(within(form).queryByText('Approve and add')).not.toBeInTheDocument()
    expect(within(form).getByText('Other people requested this book.')).toBeInTheDocument()
    expect(within(form).getByLabelText('Also delete the files')).not.toBeChecked()
    fireEvent.click(within(form).getByText('Approve and remove'))

    await waitFor(() => expect(api.approveRequest).toHaveBeenCalledWith(9, { deleteFiles: false }))
    expect(await screen.findByText('The book was removed from the library.')).toBeInTheDocument()
  })

  it('sends deleteFiles when the admin ticks it, and shows a failure without closing the form', async () => {
    vi.mocked(api.listRequestQueue).mockResolvedValue({ items: [removal({ id: 9, username: 'reader' })], total: 1, limit: 50, offset: 0 })
    vi.mocked(api.approveRequest).mockRejectedValueOnce(new Error('Removing is not available right now.'))
    vi.mocked(api.approveRequest).mockResolvedValueOnce(removal({ id: 9, status: 'approved' }))
    render(<RequestsPage />)

    fireEvent.click(await screen.findByLabelText('Approve request for Dune'))
    const form = screen.getByLabelText('Approve Dune')
    expect(within(form).queryByText('Other people requested this book.')).not.toBeInTheDocument()
    fireEvent.click(within(form).getByLabelText('Also delete the files'))
    fireEvent.click(within(form).getByText('Approve and remove'))
    expect(await within(form).findByRole('alert')).toHaveTextContent('Removing is not available right now.')

    fireEvent.click(within(form).getByText('Approve and remove'))
    await waitFor(() => expect(api.approveRequest).toHaveBeenLastCalledWith(9, { deleteFiles: true }))
    await waitFor(() => expect(screen.queryByLabelText('Approve Dune')).not.toBeInTheDocument())
  })
})
