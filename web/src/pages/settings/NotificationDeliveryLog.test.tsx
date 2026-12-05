import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'

vi.mock('react-i18next', () => {
  const t = (key: string, opts?: Record<string, unknown>) =>
    opts ? `${key}:${Object.values(opts).join(',')}` : key
  return { useTranslation: () => ({ t }) }
})

vi.mock('../../api/client', () => ({
  api: { listNotificationDeliveries: vi.fn() },
}))

import { api, NotificationDelivery } from '../../api/client'
import NotificationDeliveryLog from './NotificationDeliveryLog'

function delivery(overrides: Partial<NotificationDelivery> = {}): NotificationDelivery {
  return {
    id: 1,
    notificationId: 1,
    notificationName: 'ntfy',
    eventType: 'grabbed',
    subject: 'Dune',
    state: 'delivered',
    attempts: 1,
    errorCode: '',
    createdAt: '2026-01-01T12:00:00Z',
    ...overrides,
  }
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.listNotificationDeliveries).mockResolvedValue([])
})

describe('NotificationDeliveryLog', () => {
  it('shows each state with why it failed', async () => {
    vi.mocked(api.listNotificationDeliveries).mockResolvedValue([
      delivery(),
      delivery({ id: 2, state: 'failed', attempts: 6, errorCode: 'http_status', statusCode: 502 }),
      delivery({ id: 3, state: 'pending', attempts: 2, errorCode: 'timeout', nextAttemptAt: '2026-01-01T12:05:00Z' }),
      delivery({ id: 4, state: 'pending', attempts: 0, eventType: 'somethingNew', subject: '' }),
    ])
    render(<NotificationDeliveryLog />)
    for (const s of ['delivered', 'failed', 'retrying', 'queued']) {
      expect(await screen.findByText(`settings.notifications.log.status.${s}`)).toBeInTheDocument()
    }
    expect(screen.getByText(/log\.reason\.http_status:502/)).toBeInTheDocument()
    expect(screen.getByText(/log\.reason\.timeout.*log\.attempts:2.*log\.nextAttempt/)).toBeInTheDocument()
    expect(screen.getByText('somethingNew')).toBeInTheDocument()
  })

  it('asks for problems only when ticked and can refresh', async () => {
    render(<NotificationDeliveryLog />)
    expect(await screen.findByText('settings.notifications.log.empty')).toBeInTheDocument()
    expect(api.listNotificationDeliveries).toHaveBeenLastCalledWith(false)

    fireEvent.click(screen.getByRole('checkbox'))
    expect(await screen.findByText('settings.notifications.log.noProblems')).toBeInTheDocument()
    expect(api.listNotificationDeliveries).toHaveBeenLastCalledWith(true)

    vi.mocked(api.listNotificationDeliveries).mockResolvedValue([delivery({ state: 'failed', errorCode: 'connection' })])
    fireEvent.click(screen.getByText('settings.notifications.log.refresh'))
    expect(await screen.findByText('settings.notifications.log.status.failed')).toBeInTheDocument()
  })

  it('does not claim the log is empty while it is still loading', () => {
    vi.mocked(api.listNotificationDeliveries).mockReturnValue(new Promise(() => {}))
    render(<NotificationDeliveryLog />)
    expect(screen.getByText('common.loading')).toBeInTheDocument()
    expect(screen.queryByText('settings.notifications.log.empty')).not.toBeInTheDocument()
  })

  it('reloads when the targets change', async () => {
    const { rerender } = render(<NotificationDeliveryLog targetsKey="1:true" />)
    await screen.findByText('settings.notifications.log.empty')
    rerender(<NotificationDeliveryLog targetsKey="1:true" />)
    expect(api.listNotificationDeliveries).toHaveBeenCalledTimes(1)
    rerender(<NotificationDeliveryLog targetsKey="1:false" />)
    await waitFor(() => expect(api.listNotificationDeliveries).toHaveBeenCalledTimes(2))
  })

  it('says when the log cannot be loaded', async () => {
    vi.mocked(api.listNotificationDeliveries).mockRejectedValue(new Error('down'))
    render(<NotificationDeliveryLog />)
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('log.loadFailed:down'))
  })
})
