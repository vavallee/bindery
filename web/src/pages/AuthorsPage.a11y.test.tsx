import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import AuthorsPage from './AuthorsPage'
import { api } from '../api/client'
import type { Author } from '../api/client'
import '../i18n'

// Accessible names on the Authors list, read through the real English
// strings so a key that is missing from en.json fails here too.

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listAuthors: vi.fn(),
      setupState: vi.fn().mockResolvedValue({ hasIndexer: true, hasClient: true, hasAuthor: true, hasGrab: true, hasImport: true, complete: true }),
    },
  }
})

function author(id: number, authorName: string, overrides: Partial<Author> = {}): Author {
  return {
    id,
    foreignAuthorId: `OL${id}A`,
    authorName,
    sortName: authorName,
    description: '',
    imageUrl: '',
    disambiguation: '',
    ratingsCount: 0,
    averageRating: 0,
    monitored: true,
    ...overrides,
  } as Author
}

async function renderAuthors(view: 'table' | 'grid', items: Author[]) {
  localStorage.setItem('bindery.view.authors', view)
  vi.mocked(api.listAuthors).mockResolvedValue({ items, total: items.length, limit: 100, offset: 0 })
  render(<MemoryRouter><AuthorsPage /></MemoryRouter>)
  await screen.findAllByText(items[0].authorName)
}

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
})

// #4659: every row's switch was named "Monitor" or "Stop monitoring", so a
// screen reader heard the same thing on every row, and the name flipped
// with the state it was meant to report.
describe('AuthorsPage: Monitored switch names (#4659)', () => {
  it('names each row switch after its author', async () => {
    await renderAuthors('table', [author(1, 'Ryūnosuke Akutagawa'), author(2, 'Andy Weir')])
    expect(screen.getByRole('switch', { name: 'Monitored, Ryūnosuke Akutagawa' })).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Monitored, Andy Weir' })).toBeInTheDocument()
  })

  it('keeps the same name whatever the state, and lets aria-checked carry it', async () => {
    await renderAuthors('table', [author(1, 'Andy Weir', { monitored: true }), author(2, 'Ann Leckie', { monitored: false })])
    expect(screen.getByRole('switch', { name: 'Monitored, Andy Weir' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('switch', { name: 'Monitored, Ann Leckie' })).toHaveAttribute('aria-checked', 'false')
  })

  it('keeps saying what a click does in the tooltip', async () => {
    await renderAuthors('table', [author(1, 'Andy Weir', { monitored: true }), author(2, 'Ann Leckie', { monitored: false })])
    expect(screen.getByRole('switch', { name: 'Monitored, Andy Weir' })).toHaveAttribute('title', 'Stop monitoring')
    expect(screen.getByRole('switch', { name: 'Monitored, Ann Leckie' })).toHaveAttribute('title', 'Monitor')
  })
})

// #4660: the letter placeholder for an author with no photo sat inside the
// author link as text, so the link read "R Ryūnosuke Akutagawa".
describe('AuthorsPage: author link names leave out the photo placeholder (#4660)', () => {
  it('names the table link after the author alone', async () => {
    await renderAuthors('table', [author(1, 'Ryūnosuke Akutagawa')])
    expect(screen.getByRole('link', { name: 'Ryūnosuke Akutagawa' })).toBeInTheDocument()
  })

  it('starts the card link with the author name when there is no photo', async () => {
    await renderAuthors('grid', [author(1, 'Ryūnosuke Akutagawa')])
    const link = screen.getByRole('link', { name: /Akutagawa/ })
    expect(link).toHaveAccessibleName('Ryūnosuke Akutagawa')
  })

  // The card heading already carries the name; an alt with the name too
  // made the link read it twice.
  it('does not read the name twice on a card with a photo', async () => {
    await renderAuthors('grid', [author(1, 'Ryūnosuke Akutagawa', { imageUrl: 'https://example.test/a.jpg' })])
    const link = screen.getByRole('link', { name: /Akutagawa/ })
    expect(link).toHaveAccessibleName('Ryūnosuke Akutagawa')
    expect(link.querySelector('img')).toHaveAttribute('alt', '')
  })
})
