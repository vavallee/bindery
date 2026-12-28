import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router'
import RequireRecordId from './RequireRecordId'
import '../i18n'

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/author/:id" element={<RequireRecordId kind="author"><div>the page</div></RequireRecordId>} />
        <Route path="/book/:id" element={<RequireRecordId kind="book"><div>the page</div></RequireRecordId>} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('RequireRecordId', () => {
  it.each(['/author/42', '/book/7'])('lets %s through', path => {
    renderAt(path)
    expect(screen.getByText('the page')).toBeInTheDocument()
  })

  it.each([
    ['/author/abc', 'Author not found'],
    ['/author/0', 'Author not found'],
    ['/author/-3', 'Author not found'],
    ['/author/1.5', 'Author not found'],
    ['/book/12x', 'Book not found'],
  ])('shows not found for %s without rendering the page', (path, title) => {
    renderAt(path)
    expect(screen.getByText(title)).toBeInTheDocument()
    expect(screen.queryByText('the page')).toBeNull()
    expect(screen.queryByText(/Could not load/)).toBeNull()
  })
})
