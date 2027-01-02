import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { http, HttpResponse } from 'msw'
import { apiUrl, server } from '../test/msw'
import QueuePage from './QueuePage'

// The 5 s poll shares load() with the first load. A dropped poll must not swap
// "Queue is empty" for an error; only the first load and Retry report one.

const polled = vi.hoisted(() => ({ fn: null as null | (() => void) }))
vi.mock('../components/usePolling', () => ({ usePolling: (fn: () => void) => { polled.fn = fn } }))
vi.mock('../auth/AuthContext', async importOriginal => ({
  ...(await importOriginal<typeof import('../auth/AuthContext')>()),
  useIsAdmin: () => true,
}))

const queueOk = () => http.get(apiUrl('/queue'), () => HttpResponse.json({ items: [] }))
const queueDown = () => http.get(apiUrl('/queue'), () => HttpResponse.error())

async function poll() {
  await act(async () => { polled.fn?.(); await new Promise(r => setTimeout(r, 50)) })
}

describe('QueuePage background poll', () => {
  beforeEach(() => {
    polled.fn = null
    vi.spyOn(console, 'error').mockImplementation(() => {})
    server.use(http.get(apiUrl('/pending'), () => HttpResponse.json([])))
  })

  it('keeps "Queue is empty" when one poll fails', async () => {
    server.use(queueOk())
    render(<MemoryRouter><QueuePage /></MemoryRouter>)
    expect(await screen.findByText('queue.empty')).toBeInTheDocument()
    server.use(queueDown())
    await poll()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.getByText('queue.empty')).toBeInTheDocument()
  })

  it('reports a failed first load with Retry, and a good poll clears it', async () => {
    server.use(queueDown())
    render(<MemoryRouter><QueuePage /></MemoryRouter>)
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not load the queue')
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    server.use(queueOk())
    await poll()
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(screen.getByText('queue.empty')).toBeInTheDocument()
  })
})
