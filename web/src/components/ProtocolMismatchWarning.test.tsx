import { describe, it, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import ProtocolMismatchWarning from './ProtocolMismatchWarning'
import type { Indexer } from '../api/indexers'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: string) => fallback ?? key,
  }),
}))

const torznab = { id: 1, type: 'torznab', enabled: true } as unknown as Indexer

describe('ProtocolMismatchWarning', () => {
  it('links to the Download Clients tab when given a way to get there', () => {
    render(<ProtocolMismatchWarning indexers={[torznab]} clients={[]} onNavigate={vi.fn()} />)
    expect(screen.getByRole('button', { name: 'Set up Download Clients' })).toBeInTheDocument()
  })

  // #4743: on that tab the link would point at the page you are on.
  it('drops the link when no navigation is offered', () => {
    render(<ProtocolMismatchWarning indexers={[torznab]} clients={[]} />)
    expect(screen.getByText(/Torznab indexer is enabled/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Set up Download Clients' })).not.toBeInTheDocument()
  })
})
