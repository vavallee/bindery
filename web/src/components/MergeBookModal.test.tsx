import { useState } from 'react'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { userEvent } from '@testing-library/user-event'
import { http, HttpResponse, type JsonBodyType } from 'msw'
import { MemoryRouter } from 'react-router'
import { describe, expect, it, vi } from 'vitest'
import '../i18n'
import type { Book, BookMergeResult } from '../api/client'
import { apiUrl, server } from '../test/msw'
import MergeBookModal from './MergeBookModal'

// The real api client and the real English strings, with the network stubbed by
// MSW, so these tests read what a person would read and send what the server
// would receive.

function makeBook(overrides: Partial<Book> & { id: number; title: string }): Book {
  return {
    foreignBookId: `OL${overrides.id}W`,
    authorId: 7,
    description: '',
    imageUrl: '',
    genres: [],
    monitored: true,
    status: 'wanted',
    filePath: '',
    mediaType: 'ebook',
    ebookFilePath: '',
    audiobookFilePath: '',
    excluded: false,
    language: 'eng',
    author: { id: 7, authorName: 'Philip Reeve' } as Book['author'],
    ...overrides,
  }
}

const loser = makeBook({ id: 1, title: 'Mortal Engines (2003)' })
const winnerBook = makeBook({
  id: 2, title: 'Mortal Engines', releaseDate: '2004-01-01T00:00:00Z', mediaType: 'both',
  ebookFilePath: '/lib/me.epub', monitored: false, language: 'ita',
})
const sameAuthorOther = makeBook({ id: 3, title: 'Predator’s Gold' })
const otherAuthor = makeBook({ id: 4, title: 'Mortal Engines, other author', authorId: 99 })
const excludedBook = makeBook({ id: 5, title: 'Excluded Engines', excluded: true })

// The real handler stops before it counts anything while a refusal stands, so a
// dry run with refusals carries no moved list (internal/db/books_merge.go
// MergeBooks). A clean dry run, or one with the language confirmed, carries it.
function dryResult(over: Partial<BookMergeResult['plan']> = {}): BookMergeResult {
  const result: BookMergeResult = {
    merged: false,
    dryRun: true,
    undoable: false,
    note: 'A merge cannot be undone.',
    plan: {
      winnerId: 2,
      loserId: 1,
      winnerTitle: 'Mortal Engines',
      loserTitle: 'Mortal Engines (2003)',
      moved: [
        { table: 'editions.book_id', rows: 1 },
        { table: 'history.book_id', rows: 3 },
        { table: 'series_books.book_id', rows: 1 },
        { table: 'downloads.book_id', rows: 2 },
        { table: 'blocklist.book_id', rows: 1 },
        { table: 'book_files.book_id', rows: 0 },
      ],
      tombstonedForeignIds: ['OL1W'],
      ...over,
    },
  }
  if (over.refusals && over.refusals.length > 0 && !('moved' in over)) delete result.plan.moved
  return result
}

interface Calls { list: URL[]; merges: Array<Record<string, unknown>> }

function serve(opts: {
  dry?: BookMergeResult | { status: number; body: JsonBodyType }
  // The dry run answer once confirmLanguage is sent.
  dryConfirmed?: BookMergeResult
  // A merge that never answers, to look at the dialog while it is in flight.
  hang?: boolean
  // Holds a request until the returned promise settles, and answers it with `answer` when given.
  hold?: (body: Record<string, unknown>) => { until: Promise<void>; answer?: BookMergeResult } | undefined
  merge?: { status: number; body: JsonBodyType }
  books?: Book[]
} = {}): Calls {
  const calls: Calls = { list: [], merges: [] }
  const books = opts.books ?? [loser, winnerBook, sameAuthorOther, otherAuthor, excludedBook]
  server.use(
    http.get(apiUrl('/book'), ({ request }) => {
      const url = new URL(request.url)
      calls.list.push(url)
      // Behave like the server for the author filter and for excluded books,
      // but also hand back a book of another author so a client side leak shows.
      const items = books.filter(b => !b.excluded || url.searchParams.get('includeExcluded') === 'true')
      return HttpResponse.json({ items, total: items.length })
    }),
    http.post(apiUrl('/book/1/merge'), async ({ request }) => {
      const body = await request.json() as Record<string, unknown>
      calls.merges.push(body)
      const held = opts.hold?.(body)
      if (held) {
        await held.until
        if (held.answer) return HttpResponse.json(held.answer)
      }
      if (body.dryRun) {
        if (body.confirmLanguage && opts.dryConfirmed) return HttpResponse.json(opts.dryConfirmed)
        const dry = opts.dry ?? dryResult()
        if ('status' in dry) return HttpResponse.json(dry.body, { status: dry.status })
        return HttpResponse.json(dry)
      }
      if (opts.hang) return new Promise<Response>(() => {})
      const merge = opts.merge ?? {
        status: 200,
        body: { ...dryResult(), merged: true, dryRun: undefined, book: winnerBook },
      }
      return HttpResponse.json(merge.body, { status: merge.status })
    }),
  )
  return calls
}

function Harness({ onMerged, onClose = () => {} }: { onMerged: (id: number, r: BookMergeResult) => void; onClose?: () => void }) {
  const [open, setOpen] = useState(true)
  return (
    <MemoryRouter>
      <button type="button" onClick={() => setOpen(true)}>Open merge</button>
      {open && (
        <MergeBookModal
          book={loser}
          onClose={() => { setOpen(false); onClose() }}
          onMerged={onMerged}
        />
      )}
    </MemoryRouter>
  )
}

async function pickWinner(title: RegExp = /^Mortal Engines(?! \()/) {
  const radio = await screen.findByRole('radio', { name: title })
  fireEvent.click(radio)
  fireEvent.click(screen.getByRole('button', { name: 'Check this merge' }))
}

const mergeButton = () => screen.getByRole('button', { name: 'Merge books' })

describe('MergeBookModal', () => {
  it('is a labelled modal dialog', async () => {
    serve()
    render(<Harness onMerged={vi.fn()} />)
    const dialog = await screen.findByRole('dialog', { name: 'Merge into another book' })
    expect(dialog).toHaveAttribute('aria-modal', 'true')
  })

  it('offers only other, non excluded books of the same author', async () => {
    const calls = serve()
    render(<Harness onMerged={vi.fn()} />)
    expect(await screen.findByRole('radio', { name: /Mortal Engines/ })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Predator/ })).toBeInTheDocument()
    // The book being merged, another author's book and an excluded book are not offered.
    expect(screen.queryByRole('radio', { name: /Mortal Engines \(2003\)/ })).toBeNull()
    expect(screen.queryByRole('radio', { name: /other author/ })).toBeNull()
    expect(screen.queryByRole('radio', { name: /Excluded Engines/ })).toBeNull()
    expect(calls.list.every(u => u.searchParams.get('authorId') === '7')).toBe(true)
  })

  it('shows year, format, file and monitored state on each candidate and filters by title', async () => {
    serve()
    render(<Harness onMerged={vi.fn()} />)
    const row = (await screen.findByRole('radio', { name: /^Mortal Engines/ })).closest('label')!
    expect(within(row).getByText('2004')).toBeInTheDocument()
    expect(within(row).getByText('Ebook + Audiobook')).toBeInTheDocument()
    expect(within(row).getByText('Has files')).toBeInTheDocument()
    expect(within(row).getByText('Not monitored')).toBeInTheDocument()
    const other = screen.getByRole('radio', { name: /Predator/ }).closest('label')!
    expect(within(other).getByText('No files')).toBeInTheDocument()
    expect(within(other).getByText('Monitored')).toBeInTheDocument()

    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'predator' } })
    expect(screen.queryByRole('radio', { name: /^Mortal Engines/ })).toBeNull()
    expect(screen.getByRole('radio', { name: /Predator/ })).toBeInTheDocument()
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'zzz' } })
    expect(screen.getByText('No book matches that title.')).toBeInTheDocument()
  })

  it('says so when the author has no other book', async () => {
    serve({ books: [loser] })
    render(<Harness onMerged={vi.fn()} />)
    expect(await screen.findByText('This author has no other book to merge into.')).toBeInTheDocument()
  })

  it('runs a dry run, not a merge, when a book is chosen and renders what would move', async () => {
    const calls = serve()
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    const moved = await screen.findByTestId('merge-book-moved')
    expect(within(moved).getByText('1 edition')).toBeInTheDocument()
    expect(within(moved).getByText('3 history entries')).toBeInTheDocument()
    expect(within(moved).getByText('1 series membership')).toBeInTheDocument()
    expect(within(moved).getByText(/3 other linked records/)).toBeInTheDocument()
    // A table that moved no rows is not listed.
    expect(within(moved).queryByText(/file/)).toBeNull()
    expect(calls.merges).toEqual([{ winnerId: 2, dryRun: true }])
  })

  it('names the book that disappears and the one that stays in text, and what is dropped', async () => {
    serve()
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    const warning = await screen.findByText('This cannot be undone')
    const box = warning.closest('[role="note"]') as HTMLElement
    expect(box).toHaveTextContent('“Mortal Engines (2003)” will disappear from your library.')
    expect(box).toHaveTextContent('“Mortal Engines” is the book that stays.')
    expect(box).toHaveTextContent('keeps its title and description')
    expect(box).toHaveTextContent('alternate identifiers')
    expect(box).toHaveTextContent('There is no undo')
  })

  it('keeps Merge books disabled until the acknowledgement is ticked, then sends the real merge', async () => {
    const calls = serve()
    const onMerged = vi.fn()
    render(<Harness onMerged={onMerged} />)
    await pickWinner()
    await screen.findByTestId('merge-book-moved')
    expect(mergeButton()).toBeDisabled()
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand that .* will be removed/ }))
    expect(mergeButton()).toBeEnabled()
    fireEvent.click(mergeButton())
    await waitFor(() => expect(onMerged).toHaveBeenCalledTimes(1))
    expect(calls.merges).toEqual([{ winnerId: 2, dryRun: true }, { winnerId: 2, confirmLanguage: false }])
    // The winner's id, not the removed book's, is what the caller navigates to.
    expect(onMerged.mock.calls[0][0]).toBe(2)
  })

  const refusals: Array<[string, string, string]> = [
    ['same_book', 'A book cannot be merged into itself.', 'Choose a different book to keep.'],
    ['not_found', 'One of the two books no longer exists.', 'reload the page'],
    ['excluded', 'is excluded, and an excluded book cannot be merged', 'Un-exclude it'],
    ['different_author', 'belong to different authors', 'same author'],
    ['different_owner', 'belong to different users', 'same library'],
    ['both_have_files', 'Both books have files', 'Delete the files of one of the two books first'],
    ['file_tracked_elsewhere', 'already tracked by a third book', 'Fix match'],
  ]
  it.each(refusals)('explains the %s refusal and keeps Merge books disabled', async (code, what, todo) => {
    serve({ dry: dryResult({ refusals: [{ code, message: `server words for ${code} (12)` }] }) })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    const item = await waitFor(() => {
      const el = document.querySelector(`[data-refusal="${code}"]`)
      expect(el).not.toBeNull()
      return el as HTMLElement
    })
    expect(item).toHaveTextContent(what)
    expect(item).toHaveTextContent(todo)
    // Our own sentence, not the server's text with its internal ids.
    expect(item).not.toHaveTextContent('(12)')
    expect(screen.getByText('This merge cannot go ahead')).toBeInTheDocument()
    // No counts came back, and the dialog does not claim there is nothing to move.
    expect(screen.queryByText(/Nothing else is linked/)).toBeNull()
    expect(screen.queryByText('What moves to the book you keep')).toBeNull()
    expect(screen.getByRole('checkbox', { name: /I understand/ })).toBeDisabled()
    expect(mergeButton()).toBeDisabled()
  })

  it('shows every refusal at once and falls back to the server text for an unknown code', async () => {
    serve({ dry: dryResult({ refusals: [
      { code: 'both_have_files', message: 'both' },
      { code: 'a_future_code', message: 'The server says no for a new reason.' },
    ] }) })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    expect(await screen.findByText('The server says no for a new reason.')).toBeInTheDocument()
    expect(screen.getByText(/Both books have files/)).toBeInTheDocument()
  })

  it('asks for an explicit language confirmation, then asks again for the counts and sends confirmLanguage', async () => {
    const refusal = { code: 'different_language', message: 'x', confirmable: true }
    const calls = serve({
      dry: dryResult({ refusals: [refusal] }),
      dryConfirmed: dryResult({ refusals: [refusal], moved: [{ table: 'editions.book_id', rows: 2 }] }),
    })
    const onMerged = vi.fn()
    render(<Harness onMerged={onMerged} />)
    await pickWinner()
    const language = await screen.findByRole('checkbox', { name: /same book in different languages/ })
    expect(screen.getByText('The books are in different languages')).toBeInTheDocument()
    expect(screen.getByText(/One book is Italian and the other is English/)).toBeInTheDocument()
    // Before the confirmation the server sent no counts: say so, never "nothing".
    expect(screen.getByText(/shown once you confirm the language/)).toBeInTheDocument()
    expect(screen.queryByText(/Nothing else is linked/)).toBeNull()
    // Acknowledged but language not confirmed: still blocked.
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    expect(mergeButton()).toBeDisabled()
    fireEvent.click(language)
    expect(await screen.findByText('2 editions')).toBeInTheDocument()
    expect(mergeButton()).toBeEnabled()
    fireEvent.click(mergeButton())
    await waitFor(() => expect(onMerged).toHaveBeenCalled())
    expect(calls.merges).toEqual([
      { winnerId: 2, dryRun: true },
      { winnerId: 2, confirmLanguage: true, dryRun: true },
      { winnerId: 2, confirmLanguage: true },
    ])
  })

  it('says nothing is linked only when a clean dry run really moves nothing', async () => {
    serve({ dry: dryResult({ moved: undefined }) })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    expect(await screen.findByText(/Nothing else is linked/)).toBeInTheDocument()
  })

  it('shows plain words, drops the stale plan and asks again when the real merge is refused with a 409', async () => {
    serve({
      merge: {
        status: 409,
        body: {
          error: 'book merge refused: both books have files',
          merged: false,
          plan: { winnerId: 2, loserId: 1, refusals: [{ code: 'both_have_files', message: 'both books have files' }] },
        },
      },
    })
    const onMerged = vi.fn()
    render(<Harness onMerged={onMerged} />)
    await pickWinner()
    await screen.findByTestId('merge-book-moved')
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    fireEvent.click(mergeButton())
    expect(await screen.findByText(/The server refused the merge, so nothing was changed/)).toBeInTheDocument()
    expect(screen.queryByText(/book merge refused/)).toBeNull()
    expect(screen.getByText(/Both books have files/)).toBeInTheDocument()
    // The old counts and the old tick are gone, the dialog is still usable.
    expect(screen.queryByTestId('merge-book-moved')).toBeNull()
    expect(screen.getByRole('checkbox', { name: /I understand/ })).not.toBeChecked()
    expect(mergeButton()).toBeDisabled()
    expect(onMerged).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Choose another book' }))
    expect(await screen.findByRole('radio', { name: /Predator/ })).toBeInTheDocument()
  })

  it('clears the acknowledgement and the language tick when another book is chosen', async () => {
    const refusal = { code: 'different_language', message: 'x', confirmable: true }
    serve({
      dry: dryResult({ refusals: [refusal] }),
      dryConfirmed: dryResult({ refusals: [refusal], moved: [{ table: 'editions.book_id', rows: 2 }] }),
    })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    fireEvent.click(await screen.findByRole('checkbox', { name: /same book in different languages/ }))
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    await waitFor(() => expect(mergeButton()).toBeEnabled())
    fireEvent.click(screen.getByRole('button', { name: 'Choose another book' }))
    fireEvent.click(await screen.findByRole('radio', { name: /Predator/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Check this merge' }))
    expect(await screen.findByRole('checkbox', { name: /same book in different languages/ })).not.toBeChecked()
    expect(screen.getByRole('checkbox', { name: /I understand/ })).not.toBeChecked()
    expect(mergeButton()).toBeDisabled()
  })

  it('cannot be closed or backed out of while the merge is in flight', async () => {
    serve({ hang: true })
    const user = userEvent.setup()
    const onClose = vi.fn()
    render(<Harness onMerged={vi.fn()} onClose={onClose} />)
    await pickWinner()
    await screen.findByTestId('merge-book-moved')
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    fireEvent.click(mergeButton())
    await screen.findByRole('button', { name: 'Merging…' })
    await user.keyboard('{Escape}')
    fireEvent.click(document.querySelector('.modal-overlay')!)
    expect(onClose).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Choose another book' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
  })

  it('does not let a language confirmation lift another refusal', async () => {
    serve({ dry: dryResult({ refusals: [
      { code: 'different_language', message: 'x', confirmable: true },
      { code: 'both_have_files', message: 'y' },
    ] }) })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    fireEvent.click(await screen.findByRole('checkbox', { name: /same book in different languages/ }))
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    expect(mergeButton()).toBeDisabled()
  })

  it('tells a non admin that only an administrator can merge, on the dry run', async () => {
    serve({ dry: { status: 403, body: { error: 'admin role required' } } })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    expect(await screen.findByText('Only an administrator can merge books.')).toBeInTheDocument()
    expect(mergeButton()).toBeDisabled()
  })

  it('shows the server message for a refused request and nothing internal for a server fault', async () => {
    serve({ dry: { status: 404, body: { error: 'the book to keep was not found' } } })
    const { unmount } = render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    expect(await screen.findByText('the book to keep was not found')).toBeInTheDocument()
    unmount()

    serve({ dry: { status: 500, body: { error: 'sql: database is locked at books_merge.go:212' } } })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    expect(await screen.findByText('Could not check the merge. Nothing was changed.')).toBeInTheDocument()
    expect(screen.queryByText(/database is locked/)).toBeNull()
  })

  it('reports a failed merge, keeps the dialog open and does not navigate', async () => {
    serve({ merge: { status: 403, body: { error: 'admin role required' } } })
    const onMerged = vi.fn()
    render(<Harness onMerged={onMerged} />)
    await pickWinner()
    await screen.findByTestId('merge-book-moved')
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    fireEvent.click(mergeButton())
    expect(await screen.findByText('Only an administrator can merge books.')).toBeInTheDocument()
    expect(onMerged).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  it('shows a generic sentence when the merge itself hits a server fault', async () => {
    serve({ merge: { status: 500, body: { error: 'constraint failed: FOREIGN KEY' } } })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    await screen.findByTestId('merge-book-moved')
    fireEvent.click(screen.getByRole('checkbox', { name: /I understand/ }))
    fireEvent.click(mergeButton())
    expect(await screen.findByText('The merge failed. Nothing was changed.')).toBeInTheDocument()
    expect(screen.queryByText(/FOREIGN KEY/)).toBeNull()
  })

  it('goes back to the list from the review step', async () => {
    serve()
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    await screen.findByTestId('merge-book-moved')
    fireEvent.click(screen.getByRole('button', { name: 'Choose another book' }))
    expect(await screen.findByRole('radio', { name: /Predator/ })).toBeInTheDocument()
  })

  describe('keyboard and focus', () => {
    it('moves focus into the dialog, closes on Escape and returns focus to the opener', async () => {
      serve()
      const user = userEvent.setup()
      const onClose = vi.fn()
      render(<Harness onMerged={vi.fn()} onClose={onClose} />)
      await screen.findByRole('radio', { name: /Predator/ })
      const dialog = screen.getByRole('dialog')
      expect(dialog.contains(document.activeElement)).toBe(true)

      await user.keyboard('{Escape}')
      expect(onClose).toHaveBeenCalledTimes(1)
      expect(screen.queryByRole('dialog')).toBeNull()
    })

    it('returns focus to the control that opened it', async () => {
      serve()
      const user = userEvent.setup()
      function Opener() {
        const [open, setOpen] = useState(false)
        return (
          <MemoryRouter>
            <button type="button" onClick={() => setOpen(true)}>Open it</button>
            {open && <MergeBookModal book={loser} onClose={() => setOpen(false)} onMerged={vi.fn()} />}
          </MemoryRouter>
        )
      }
      render(<Opener />)
      const trigger = screen.getByRole('button', { name: 'Open it' })
      await user.click(trigger)
      await screen.findByRole('radio', { name: /Predator/ })
      await user.keyboard('{Escape}')
      await waitFor(() => expect(trigger).toHaveFocus())
    })

    it('keeps Tab inside the dialog', async () => {
      serve()
      const user = userEvent.setup()
      render(
        <MemoryRouter>
          <button type="button">Outside</button>
          <MergeBookModal book={loser} onClose={() => {}} onMerged={vi.fn()} />
        </MemoryRouter>,
      )
      await screen.findByRole('radio', { name: /Predator/ })
      const dialog = screen.getByRole('dialog')
      for (let i = 0; i < 12; i++) {
        await user.tab()
        expect(dialog.contains(document.activeElement)).toBe(true)
      }
      for (let i = 0; i < 12; i++) {
        await user.tab({ shift: true })
        expect(dialog.contains(document.activeElement)).toBe(true)
      }
    })

    it('can be driven by keyboard alone: arrow to a book, Enter on Check, Space on the tick', async () => {
      serve()
      const user = userEvent.setup()
      render(<Harness onMerged={vi.fn()} />)
      const radio = await screen.findByRole('radio', { name: /^Mortal Engines/ })
      radio.focus()
      await user.keyboard(' ')
      expect(radio).toBeChecked()
      const check = screen.getByRole('button', { name: 'Check this merge' })
      check.focus()
      await user.keyboard('{Enter}')
      const tick = await screen.findByRole('checkbox', { name: /I understand/ })
      tick.focus()
      await user.keyboard(' ')
      expect(mergeButton()).toBeEnabled()
    })
  })

  describe('the second dry run, after the language is confirmed', () => {
    const refusal = { code: 'different_language', message: 'x', confirmable: true }
    const first = () => dryResult({ refusals: [refusal] })
    const ack = () => screen.getByRole('checkbox', { name: /I understand/ })
    const langBox = () => screen.findByRole('checkbox', { name: /same book in different languages/ })

    it('uses its own refusals: another reason blocks the merge and nothing is claimed about counts', async () => {
      serve({
        dry: first(),
        dryConfirmed: dryResult({ refusals: [refusal, { code: 'both_have_files', message: 'y' }] }),
      })
      render(<Harness onMerged={vi.fn()} />)
      await pickWinner()
      fireEvent.click(await langBox())
      expect(await screen.findByText(/Both books have files/)).toBeInTheDocument()
      expect(screen.queryByText(/Nothing else is linked/)).toBeNull()
      expect(ack()).toBeDisabled()
      expect(mergeButton()).toBeDisabled()
    })

    it('keeps Merge disabled while the counts are still being fetched', async () => {
      let release!: () => void
      const until = new Promise<void>(r => { release = r })
      serve({
        dry: first(),
        dryConfirmed: dryResult({ refusals: [refusal], moved: [{ table: 'editions.book_id', rows: 2 }] }),
        hold: body => (body.confirmLanguage && body.dryRun ? { until } : undefined),
      })
      render(<Harness onMerged={vi.fn()} />)
      await pickWinner()
      fireEvent.click(await langBox())
      fireEvent.click(ack())
      expect(mergeButton()).toBeDisabled()
      release()
      expect(await screen.findByText('2 editions')).toBeInTheDocument()
      expect(mergeButton()).toBeEnabled()
    })

    it('keeps Merge disabled when the counts could not be fetched and offers a retry', async () => {
      let fail = true
      server.use(
        http.post(apiUrl('/book/1/merge'), async ({ request }) => {
          const body = await request.json() as Record<string, unknown>
          if (body.confirmLanguage && body.dryRun) {
            if (fail) return HttpResponse.json({ error: 'sql: boom' }, { status: 500 })
            return HttpResponse.json(dryResult({ refusals: [refusal], moved: [{ table: 'editions.book_id', rows: 2 }] }))
          }
          return HttpResponse.json(first())
        }),
        http.get(apiUrl('/book'), () => HttpResponse.json({ items: [winnerBook], total: 1 })),
      )
      render(<Harness onMerged={vi.fn()} />)
      await pickWinner()
      fireEvent.click(await langBox())
      fireEvent.click(ack())
      expect(await screen.findByText(/Could not check what would move/)).toBeInTheDocument()
      expect(mergeButton()).toBeDisabled()
      fail = false
      fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
      expect(await screen.findByText('2 editions')).toBeInTheDocument()
      expect(mergeButton()).toBeEnabled()
    })

    it('ignores an answer that arrives after the tick was removed', async () => {
      let release!: () => void
      const until = new Promise<void>(r => { release = r })
      serve({
        dry: first(),
        hold: body => (body.confirmLanguage && body.dryRun
          ? { until, answer: dryResult({ refusals: [refusal, { code: 'both_have_files', message: 'y' }] }) }
          : undefined),
      })
      render(<Harness onMerged={vi.fn()} />)
      await pickWinner()
      const box = await langBox()
      fireEvent.click(box)
      fireEvent.click(box)
      release()
      await new Promise(r => setTimeout(r, 50))
      expect(screen.queryByText(/Both books have files/)).toBeNull()
      expect(screen.getByText(/shown once you confirm the language/)).toBeInTheDocument()
    })

    it('clears the language tick after a 409 as well', async () => {
      serve({
        dry: first(),
        dryConfirmed: dryResult({ refusals: [refusal], moved: [{ table: 'editions.book_id', rows: 2 }] }),
        merge: {
          status: 409,
          body: { error: 'book merge refused', merged: false, plan: { winnerId: 2, loserId: 1, refusals: [refusal, { code: 'both_have_files', message: 'y' }] } },
        },
      })
      render(<Harness onMerged={vi.fn()} />)
      await pickWinner()
      fireEvent.click(await langBox())
      fireEvent.click(ack())
      await waitFor(() => expect(mergeButton()).toBeEnabled())
      fireEvent.click(mergeButton())
      expect(await screen.findByText(/Both books have files/)).toBeInTheDocument()
      expect(await langBox()).not.toBeChecked()
    })
  })

  it('ignores a dry run answer that arrives after another book was chosen', async () => {
    let release!: () => void
    const until = new Promise<void>(r => { release = r })
    serve({
      hold: body => (body.winnerId === 2 && body.dryRun
        ? { until, answer: dryResult({ refusals: [{ code: 'both_have_files', message: 'y' }] }) }
        : undefined),
    })
    render(<Harness onMerged={vi.fn()} />)
    await pickWinner()
    fireEvent.click(screen.getByRole('button', { name: 'Choose another book' }))
    fireEvent.click(await screen.findByRole('radio', { name: /Predator/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Check this merge' }))
    expect(await screen.findByText(/“Predator’s Gold” stays/)).toBeInTheDocument()
    release()
    await new Promise(r => setTimeout(r, 50))
    expect(screen.queryByText(/Both books have files/)).toBeNull()
    expect(screen.getByText(/“Predator’s Gold” stays/)).toBeInTheDocument()
  })
})
