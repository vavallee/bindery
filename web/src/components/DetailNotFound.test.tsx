import { describe, it, expect, vi } from 'vitest'
import { fireEvent, render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import DetailNotFound from './DetailNotFound'
import '../i18n'

function renderIt(kind: 'author' | 'book', error?: string | null, onRetry?: () => void) {
  return render(<MemoryRouter><DetailNotFound kind={kind} error={error} onRetry={onRetry} /></MemoryRouter>)
}

describe('DetailNotFound', () => {
  it.each([
    ['author', 'Author not found', 'Back to Authors', '/'],
    ['book', 'Book not found', 'Back to Books', '/books'],
  ] as const)('says a missing %s is gone and links back', (kind, title, link, href) => {
    renderIt(kind)
    expect(screen.getByText(title)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: link })).toHaveAttribute('href', href)
  })

  it('reports a load failure as such, with the reason, not as a missing record', () => {
    renderIt('author', 'Bad Gateway')
    expect(screen.getByText('Could not load this author')).toBeInTheDocument()
    expect(screen.getByText('Bad Gateway')).toBeInTheDocument()
    expect(screen.queryByText('Author not found')).toBeNull()
  })

  it('offers Retry only for a load failure', () => {
    const retry = vi.fn()
    renderIt('book', 'Bad Gateway', retry)
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(retry).toHaveBeenCalledTimes(1)
  })

  it('has no Retry for a missing record', () => {
    renderIt('book', null, vi.fn())
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('shows the loading line, not a failure, for the unauthorized error', () => {
    renderIt('author', 'unauthorized', vi.fn())
    expect(screen.getByText('Loading…')).toBeInTheDocument()
    expect(screen.queryByText('Could not load this author')).toBeNull()
  })
})
