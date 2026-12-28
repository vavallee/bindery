import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import SearchRegion from './SearchRegion'
import type { SearchResult } from '../../api/client'

const result = { guid: 'g1', title: 'Some Release', indexerName: 'idx', size: 1000, grabs: 1, approved: true } as unknown as SearchResult

function renderRegion(noDownloadClient?: boolean) {
  render(
    <MemoryRouter>
      <SearchRegion
        regionRef={() => {}} results={[result]} filtered={[]} searchDebug={null}
        hasIndexers grabbing={null} grabError={null} noDownloadClient={noDownloadClient} onGrab={() => {}}
      />
    </MemoryRouter>,
  )
}

describe('SearchRegion with no download client (#4760)', () => {
  it('says nothing can be grabbed yet and links to the fix', () => {
    renderRegion(true)
    expect(screen.getByText(/Nothing here can be grabbed until a download client is added/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Add a download client to download results' })).toHaveAttribute('href', '/settings?tab=clients')
  })

  it('shows no such line when a client exists or the answer is unknown', () => {
    renderRegion(false)
    expect(screen.queryByText(/Nothing here can be grabbed/)).not.toBeInTheDocument()
  })
})
