import { describe, it, expect, vi, beforeEach } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'

vi.mock('../../api/client', () => ({
  api: {
    mediaServers: vi.fn(),
    saveMediaServers: vi.fn(),
    testMediaServer: vi.fn(),
  },
}))

import { api, MediaServer } from '../../api/client'
import MediaServersTab from './MediaServersTab'
import '../../i18n'

const mocked = api as unknown as Record<keyof typeof api, ReturnType<typeof vi.fn>>

const saved: MediaServer = {
  id: 'abc', name: 'Living room', type: 'emby', baseUrl: 'http://192.168.1.5:8096', enabled: true, tokenConfigured: true,
}

beforeEach(() => {
  vi.resetAllMocks()
  mocked.mediaServers.mockResolvedValue([saved])
})

describe('MediaServersTab', () => {
  it('never shows a saved token and sends none when the field is left blank', async () => {
    mocked.saveMediaServers.mockResolvedValue([saved])
    const { container } = render(<MediaServersTab />)
    fireEvent.click(await screen.findByRole('button', { name: 'Save' }))
    await waitFor(() => expect(mocked.saveMediaServers).toHaveBeenCalled())
    const sent = mocked.saveMediaServers.mock.calls[0][0][0]
    expect(sent.id).toBe('abc')
    expect('token' in sent).toBe(false)
    const secrets = Array.from(container.querySelectorAll<HTMLInputElement>('input[type=password]'))
    expect(secrets.length).toBe(1)
    expect(secrets.every(i => i.value === '')).toBe(true)
  })

  it('sends a typed token and tests with the saved id', async () => {
    mocked.testMediaServer.mockResolvedValue({ ok: true, message: 'Connected to Living room' })
    render(<MediaServersTab />)
    fireEvent.change(await screen.findByLabelText(/API key or token/), { target: { value: 'new-token' } })
    fireEvent.click(screen.getByRole('button', { name: 'Test' }))
    expect(await screen.findByText('Connected to Living room')).toHaveClass('text-success')
    expect(mocked.testMediaServer.mock.calls[0][0]).toMatchObject({ id: 'abc', token: 'new-token' })
  })

  it('shows a failed save in the error colour', async () => {
    mocked.saveMediaServers.mockRejectedValue(new Error('a token is required for X'))
    render(<MediaServersTab />)
    fireEvent.click(await screen.findByRole('button', { name: 'Save' }))
    expect(await screen.findByText('a token is required for X')).toHaveClass('text-danger')
  })
})
