import { act, render, screen, within } from '@testing-library/react'
import { beforeAll, describe, expect, it } from 'vitest'
import { http, HttpResponse } from 'msw'
import { MemoryRouter } from 'react-router'
import i18n from '../../i18n'
import HealthStrip from './HealthStrip'
import { apiUrl, server } from '../../test/msw'
import type { SystemHealth } from '../../api/client'

// Real i18n, so a code with no en.json string falls back to the server's
// English and a missing key shows up as a raw key.

function renderStrip() {
  return render(
    <MemoryRouter>
      <HealthStrip />
    </MemoryRouter>,
  )
}

beforeAll(async () => {
  await act(async () => { await i18n.changeLanguage('en') })
})

describe('HealthStrip', () => {
  it('shows one line when every check passes', async () => {
    server.use(http.get(apiUrl('/system/health'), () => HttpResponse.json<SystemHealth>({ checks: [], passing: 9, total: 9 })))
    renderStrip()

    expect(await screen.findByText('All 9 checks passing')).toBeInTheDocument()
    expect(screen.queryAllByTestId('health-check')).toHaveLength(0)
  })

  it('lists warnings and errors in the order sent, each with a word, fix text and a link', async () => {
    const health: SystemHealth = {
      checks: [
        {
          source: 'indexer', code: 'indexer.failing', severity: 'error',
          message: 'server text', fix: 'server fix', link: '/settings?tab=indexers',
          params: { name: 'NZBgeek', error: 'connection refused' },
        },
        {
          source: 'queue', code: 'queue.failed', severity: 'warning',
          message: '3 failed downloads are waiting in the queue.', fix: 'x', link: '/queue?view=failed',
          params: { count: '3' },
        },
        {
          // A code this build has no string for: the server's English shows.
          source: 'scheduler', code: 'scheduler.somethingNew', severity: 'warning',
          message: 'A brand new check failed.', fix: 'Do the new thing.', link: '/settings?tab=logs',
        },
      ],
      passing: 5,
      total: 8,
    }
    server.use(http.get(apiUrl('/system/health'), () => HttpResponse.json(health)))
    renderStrip()

    const items = await screen.findAllByTestId('health-check')
    expect(items).toHaveLength(3)
    expect(screen.getByText(/3 issues need attention/)).toBeInTheDocument()
    expect(screen.getByText('5 of 8 checks passing')).toBeInTheDocument()

    // Severity as a word, not only a colour.
    expect(within(items[0]).getByText('Error:')).toBeInTheDocument()
    expect(items[0]).toHaveTextContent('Indexer NZBgeek failed its last search: connection refused')
    expect(items[0]).toHaveTextContent('Test the indexer in Settings')
    expect(within(items[0]).getByRole('link', { name: 'Open' })).toHaveAttribute('href', '/settings?tab=indexers')

    expect(within(items[1]).getByText('Warning:')).toBeInTheDocument()
    expect(items[1]).toHaveTextContent('3 failed downloads are waiting in the queue.')
    expect(within(items[1]).getByRole('link', { name: 'Open' })).toHaveAttribute('href', '/queue?view=failed')

    expect(items[2]).toHaveTextContent('A brand new check failed.')
    expect(items[2]).toHaveTextContent('Do the new thing.')
  })

  it('says so inline when the checks cannot load', async () => {
    server.use(http.get(apiUrl('/system/health'), () => HttpResponse.json({ error: 'boom' }, { status: 500 })))
    renderStrip()

    expect(await screen.findByText('Could not load the health checks.')).toBeInTheDocument()
  })
})
