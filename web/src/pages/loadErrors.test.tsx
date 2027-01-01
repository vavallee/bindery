import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { http, HttpResponse, type JsonBodyType } from 'msw'
import type { ReactElement } from 'react'
import { server, apiUrl } from '../test/msw'
import AuthorsPage from './AuthorsPage'
import BooksPage from './BooksPage'
import WantedPage from './WantedPage'
import QueuePage from './QueuePage'
import CalendarPage from './CalendarPage'
import DiscoverPage from './DiscoverPage'
import UsersPage from './UsersPage'
import DuplicatesPage from './DuplicatesPage'
import RequestsPage from './requests/RequestsPage'

// A failed list load used to fall into the page's empty state, so a healthy
// library read as "No authors yet" (#4807), and Users and Requests printed the
// server's bare message (#4809). Each page now says the load failed and Retry
// asks again; the second answer is a good one, so a Retry that does nothing
// leaves the heading on screen and fails the test.

vi.mock('../auth/AuthContext', async importOriginal => {
  const actual = await importOriginal<typeof import('../auth/AuthContext')>()
  return {
    ...actual,
    useAuth: () => ({ isAdmin: true, status: { username: 'admin', authenticated: true, mode: 'enabled' }, refresh: vi.fn() }),
    useIsAdmin: () => true,
  }
})

const page = { items: [], total: 0 }

interface Case {
  name: string
  ui: () => ReactElement
  // The endpoint whose failure the page must report, and its good answer.
  path: string
  ok: JsonBodyType
  title: string
}

const cases: Case[] = [
  { name: 'authors', ui: () => <AuthorsPage />, path: '/author', ok: page, title: 'Could not load authors' },
  { name: 'books', ui: () => <BooksPage />, path: '/book', ok: page, title: 'Could not load books' },
  { name: 'wanted', ui: () => <WantedPage />, path: '/wanted/missing', ok: page, title: 'Could not load wanted books' },
  { name: 'queue', ui: () => <QueuePage />, path: '/queue', ok: { items: [] }, title: 'Could not load the queue' },
  { name: 'calendar', ui: () => <CalendarPage />, path: '/book', ok: page, title: 'Could not load the calendar' },
  { name: 'discover', ui: () => <DiscoverPage />, path: '/recommendations', ok: [], title: 'Could not load recommendations' },
  { name: 'users', ui: () => <UsersPage />, path: '/auth/users', ok: [], title: 'Could not load users' },
  { name: 'requests', ui: () => <RequestsPage />, path: '/requests/queue', ok: { items: [], total: 0 }, title: 'Could not load requests' },
  {
    name: 'duplicates',
    ui: () => <DuplicatesPage />,
    path: '/library/duplicate-candidates',
    ok: { total: 0, count: 0, limit: 25, offset: 0, groups: [] },
    title: 'Could not load duplicates',
  },
]

describe('a 403 on a list', () => {
  it('shows the reason with a heading and no Retry', async () => {
    server.use(http.get(apiUrl('/requests/queue'), () => HttpResponse.json({ error: 'admin only' }, { status: 403 })))
    vi.spyOn(console, 'error').mockImplementation(() => {})
    render(<MemoryRouter><RequestsPage /></MemoryRouter>)
    expect(await screen.findByRole('heading', { name: 'Could not load requests' })).toBeInTheDocument()
    expect(screen.getByText('admin only')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })
})

describe.each(cases)('$name: a failed load', ({ ui, path, ok, title }) => {
  it('says the load failed, shows the reason, and Retry asks again', async () => {
    let failing = true
    server.use(
      http.get(apiUrl(path), () => (failing
        ? HttpResponse.json({ error: 'database is locked' }, { status: 500 })
        : HttpResponse.json(ok))),
      http.get(apiUrl('/pending'), () => HttpResponse.json([])),
    )
    vi.spyOn(console, 'error').mockImplementation(() => {})

    render(<MemoryRouter>{ui()}</MemoryRouter>)

    expect(await screen.findByText(title)).toBeInTheDocument()
    expect(screen.getByText('database is locked')).toBeInTheDocument()
    // Not the empty library reading.
    expect(screen.queryByText(/No authors yet|Queue is empty|No wanted books/i)).toBeNull()

    failing = false
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await vi.waitFor(() => expect(screen.queryByText(title)).toBeNull())
  })

  it('words a dropped connection in plain language, not "Failed to fetch"', async () => {
    server.use(http.get(apiUrl(path), () => HttpResponse.error()))
    vi.spyOn(console, 'error').mockImplementation(() => {})

    render(<MemoryRouter>{ui()}</MemoryRouter>)

    expect(await screen.findByText(title)).toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent(/offline|Could not reach Bindery/)
    expect(screen.queryByText(/Failed to fetch/)).toBeNull()
  })
})
