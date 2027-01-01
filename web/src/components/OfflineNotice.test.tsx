import { afterEach, describe, expect, it } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import OfflineNotice from './OfflineNotice'

function setOnline(value: boolean) {
  Object.defineProperty(navigator, 'onLine', { configurable: true, get: () => value })
  act(() => { window.dispatchEvent(new Event(value ? 'online' : 'offline')) })
}

afterEach(() => setOnline(true))

describe('OfflineNotice', () => {
  it('shows nothing while online', () => {
    render(<OfflineNotice />)
    expect(screen.queryByTestId('offline-notice')).toBeNull()
  })

  it('appears when the browser goes offline and leaves when it is back', () => {
    render(<OfflineNotice />)
    setOnline(false)
    expect(screen.getByTestId('offline-notice')).toHaveTextContent(/appear to be offline/)
    setOnline(true)
    expect(screen.queryByTestId('offline-notice')).toBeNull()
  })
})
