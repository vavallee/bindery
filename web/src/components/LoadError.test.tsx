import { describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import LoadError from './LoadError'

describe('LoadError', () => {
  it('names the failure, shows the reason and retries', () => {
    const onRetry = vi.fn()
    render(<LoadError title="Could not load authors" error="Internal Server Error" onRetry={onRetry} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Could not load authors')
    expect(screen.getByText('Internal Server Error')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(onRetry).toHaveBeenCalledTimes(1)
  })

  it('shows a heading and no Retry for an answer a retry cannot change', () => {
    render(<LoadError title="Could not load requests" error="forbidden" onRetry={vi.fn()} retryable={false} />)
    expect(screen.getByRole('heading', { name: 'Could not load requests' })).toBeInTheDocument()
    expect(screen.getByText('forbidden')).toBeInTheDocument()
    expect(screen.queryByRole('button')).toBeNull()
  })

  it('says it is not an empty library when there is no reason to show', () => {
    render(<LoadError title="Could not load books" />)
    expect(screen.getByText(/not an empty library/i)).toBeInTheDocument()
    expect(screen.queryByRole('button')).toBeNull()
  })
})
