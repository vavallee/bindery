import { describe, it, expect, vi, beforeEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { useState } from 'react'

// i18n: echo the key (plus interpolated options) so assertions are stable.
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      if (!options) return key
      let out = key
      for (const [k, v] of Object.entries(options)) {
        out += ` ${k}=${String(v)}`
      }
      return out
    },
  }),
}))

import NamingTemplateField from './NamingTemplateField'
import { renderTemplate, validateTemplate, SAMPLE_BOOK } from './namingTemplate'

// Controlled wrapper so onChange actually updates the rendered value, the way
// GeneralTab wires it.
const save = vi.fn().mockResolvedValue(undefined)

function Harness({ kind = 'book' as const, initial = '' }: { kind?: 'book' | 'audiobook'; initial?: string }) {
  const [value, setValue] = useState(initial)
  return (
    <NamingTemplateField
      label="Book Template"
      kind={kind}
      placeholder="placeholder"
      value={value}
      onChange={setValue}
      settingKey="naming.bookTemplate"
      save={save}
    />
  )
}

describe('namingTemplate renderer (renamer.go mirror)', () => {
  it('renders the default ebook template against the sample book', () => {
    const out = renderTemplate('{Author}/{Title} ({Year})/{Title} - {Author}.{ext}', 'book')
    expect(out).toBe('Jane Doe/Sample Book (2024)/Sample Book - Jane Doe.epub')
  })

  it('renders all tokens', () => {
    const out = renderTemplate('{Author}|{SortAuthor}|{Title}|{Year}|{ASIN}|{Series}|{SeriesNumber}|{Genre}|{Lang}|{Narrator}|{ext}', 'book')
    // "|" is stripped by sanitize only inside a substituted field, not in the
    // literal template, so the separators survive between tokens.
    expect(out).toBe('Jane Doe|Doe, Jane|Sample Book|2024|B01ABCDEFG|Demo Series|2|Fantasy|en|Michael Kramer|epub')
  })

  it('renders the {Lang} token and collapses its glue when empty', () => {
    expect(renderTemplate('{Title} [{Lang}]', 'book')).toBe('Sample Book [en]')
    const noLang = { ...SAMPLE_BOOK, lang: '' }
    expect(renderTemplate('{Lang}/{Title}.{ext}', 'book', noLang)).toBe('Sample Book.epub')
  })

  it('renders {ext} as empty for the audiobook (folder) kind', () => {
    expect(renderTemplate('{Title}.{ext}', 'audiobook')).toBe('Sample Book.')
    expect(renderTemplate('{Title}.{ext}', 'book')).toBe('Sample Book.epub')
  })

  it('sanitizes characters that would break a path inside a field', () => {
    const out = renderTemplate('{Title}', 'book', { ...SAMPLE_BOOK, title: 'A: B / C? <D>' })
    // ":" boundary -> " - ", "/" -> "-", "?<>" stripped; result is one segment
    expect(out).toBe('A - B - C D')
  })

  it('drops dangling leading separators when a leading token is empty', () => {
    const noSeries = { ...SAMPLE_BOOK, series: '', seriesNumber: '' }
    // Discord report: "{SeriesNumber} - {Title}" with no number must not yield " - Title".
    expect(
      renderTemplate('{Author}/{Series}/{SeriesNumber} - {Title}.{ext}', 'book', noSeries),
    ).toBe('Jane Doe/Sample Book.epub')
    // Consecutive empty leading tokens collapse.
    expect(
      renderTemplate('{Author}/{Series} - {SeriesNumber} - {Title}.{ext}', 'book', noSeries),
    ).toBe('Jane Doe/Sample Book.epub')
    // Interior/trailing glue is preserved (empty {Year} still yields "()").
    expect(
      renderTemplate('{Title} ({Year})', 'book', { ...SAMPLE_BOOK, year: '' }),
    ).toBe('Sample Book ()')
  })

  // #1127 conditional groups + width modifiers — every case here is pinned
  // identically in renamer_preview_test.go. Keep the two in lockstep.
  it('renders conditional groups with literal text alongside the token', () => {
    expect(renderTemplate('{Title}{ - Series}.{ext}', 'book')).toBe('Sample Book - Demo Series.epub')
    const noSeries = { ...SAMPLE_BOOK, series: '', seriesNumber: '' }
    expect(renderTemplate('{Title}{ - Series}.{ext}', 'book', noSeries)).toBe('Sample Book.epub')
    // Conditional-only segment is dropped entirely when its tokens are empty.
    expect(renderTemplate('{Vol SeriesNumber}/{Title}.{ext}', 'book', noSeries)).toBe('Sample Book.epub')
    // Non-keyword words inside the group stay literal.
    expect(renderTemplate('{Vol SeriesNumber}', 'book')).toBe('Vol 2')
    // A group with no known token stays verbatim.
    expect(renderTemplate('{ - Titel}', 'book')).toBe('{ - Titel}')
  })

  it('zero-pads numeric values via the :N width modifier', () => {
    expect(renderTemplate('{SeriesNumber:2} - {Title}', 'book')).toBe('02 - Sample Book')
    expect(renderTemplate('{Title}{ #SeriesNumber:3}', 'book')).toBe('Sample Book #002')
    // Width on a non-numeric value is a no-op.
    expect(renderTemplate('{Series:2}', 'book')).toBe('Demo Series')
    // Width does not invent a value for an empty token.
    const noSeries = { ...SAMPLE_BOOK, series: '', seriesNumber: '' }
    expect(renderTemplate('{SeriesNumber:2} - {Title}', 'book', noSeries)).toBe('Sample Book')
    // 3+ digit modifiers keep the historical default-text meaning.
    const noYear = { ...SAMPLE_BOOK, year: '' }
    expect(renderTemplate('{Year:2024}', 'book', noYear)).toBe('2024')
    expect(renderTemplate('{Year:20}', 'book', noYear)).toBe('')
  })

  // #1690 — a single token carrying BOTH a width and trailing literal text.
  // SIMPLE_GROUP_RE's modifier capture is greedy, so '{SeriesNumber:3 - }' used
  // to parse as one token with the modifier '3 - ': parseWidth rejected it for
  // length and, the value being non-empty, the default branch never ran, so the
  // padding and the literal were both dropped. With an empty series it was
  // worse — the modifier text itself rendered as the default, putting a literal
  // '3 -' in every standalone book's name. Mirrors TestRenamerWidthThenLiteral.
  it('renders both the width and the trailing literal in one group', () => {
    expect(renderTemplate('{SeriesNumber:3 - }{Title}', 'book')).toBe('002 - Sample Book')
    // The multi-token spelling always worked; the single-token one now agrees.
    expect(renderTemplate('{Series SeriesNumber:3 - }{Title}', 'book')).toBe('Demo Series 002 - Sample Book')
    expect(renderTemplate('{SeriesNumber - }{Title}', 'book')).toBe('2 - Sample Book')
    expect(renderTemplate('{Title}{ - SeriesNumber:3}', 'book')).toBe('Sample Book - 002')
    expect(renderTemplate('{SeriesNumber:3}-{Title}', 'book')).toBe('002-Sample Book')

    // Empty value collapses the whole group — no modifier text leaks through.
    const noSeries = { ...SAMPLE_BOOK, series: '', seriesNumber: '' }
    expect(renderTemplate('{SeriesNumber:3 - }{Title}', 'book', noSeries)).toBe('Sample Book')
    expect(renderTemplate('{SeriesNumber:12 vol }{Title}', 'book', noSeries)).toBe('Sample Book')

    // The boundary the fix must not cross: an all-digit modifier stays default
    // text, so '{Year:2024}' is not re-read as width 20 plus the literal '24'.
    const noYear = { ...SAMPLE_BOOK, year: '' }
    expect(renderTemplate('{Year:2024}', 'book', noYear)).toBe('2024')
  })

  it('accepts conditional groups and widths in validation', () => {
    expect(validateTemplate('{Title}{ - Series}.{ext}').unknownTokens).toEqual([])
    expect(validateTemplate('{SeriesNumber:2} - {Title}').unknownTokens).toEqual([])
    expect(validateTemplate('{ - Titel}').unknownTokens).toEqual(['{ - Titel}'])
    // #1690: a width-then-literal group is scanned for its token rather than
    // judged on the leading word alone.
    expect(validateTemplate('{SeriesNumber:3 - }{Title}').unknownTokens).toEqual([])
  })

  it('renders the {Genre} token and {Token:default} fallback', () => {
    expect(renderTemplate('{Genre}/{Title}.{ext}', 'book')).toBe('Fantasy/Sample Book.epub')
    const noGenre = { ...SAMPLE_BOOK, genre: '' }
    // Empty genre drops the segment...
    expect(renderTemplate('{Genre}/{Title}.{ext}', 'book', noGenre)).toBe('Sample Book.epub')
    // ...unless a default is given (mirrors Calibre's ifempty(Unsorted)).
    expect(renderTemplate('{Genre:Unsorted}/{Title}.{ext}', 'book', noGenre)).toBe('Unsorted/Sample Book.epub')
    // Default is ignored when the token has a value.
    expect(renderTemplate('{Genre:Unsorted}/{Title}.{ext}', 'book')).toBe('Fantasy/Sample Book.epub')
  })

  it('treats {Genre:Unsorted} as a known token in validation', () => {
    expect(validateTemplate('{Genre:Unsorted}/{Author}/{Title}.{ext}').unknownTokens).toEqual([])
    expect(validateTemplate('{Bogus:x}').unknownTokens).toEqual(['{Bogus:x}'])
  })
})

describe('validateTemplate', () => {
  it('flags unknown tokens (case-sensitive)', () => {
    const r = validateTemplate('{author}/{Title}.{ext}')
    expect(r.unknownTokens).toEqual(['{author}'])
    expect(r.empty).toBe(false)
    expect(r.traversal).toBe(false)
  })

  it('flags empty templates', () => {
    expect(validateTemplate('   ').empty).toBe(true)
  })

  it('flags traversal segments', () => {
    expect(validateTemplate('../{Title}').traversal).toBe(true)
    expect(validateTemplate('{Author}/../etc').traversal).toBe(true)
    expect(validateTemplate('{Author}/{Title}').traversal).toBe(false)
  })

  it('accepts a fully valid template', () => {
    const r = validateTemplate('{Author}/{Title} ({Year}).{ext}')
    expect(r.unknownTokens).toEqual([])
    expect(r.empty).toBe(false)
    expect(r.traversal).toBe(false)
  })
})

describe('validateTemplate {ext} checks (#3217)', () => {
  it('flags {ext} in an audiobook template only', () => {
    expect(validateTemplate('{Title}.{ext}', 'audiobook').extInAudiobook).toBe(true)
    expect(validateTemplate('{Title}{ .ext}', 'audiobook').extInAudiobook).toBe(true)
    expect(validateTemplate('{Author}/{Title}', 'audiobook').extInAudiobook).toBe(false)
    expect(validateTemplate('{Title}.{ext}', 'book').extInAudiobook).toBe(false)
  })

  it('flags an ebook {ext} with no dot before it', () => {
    expect(validateTemplate('{Author}/{Title}{ext}').extNeedsDot).toBe(true)
    expect(validateTemplate('{Title} {ext}').extNeedsDot).toBe(true)
    expect(validateTemplate('{Title}.{ext}').extNeedsDot).toBe(false)
    expect(validateTemplate('{Title}{ext}', 'audiobook').extNeedsDot).toBe(false)
  })
})

describe('NamingTemplateField component', () => {
  beforeEach(() => { vi.clearAllMocks(); save.mockResolvedValue(undefined) })

  it('does not save an audiobook template with {ext} and explains why', () => {
    render(<Harness kind="audiobook" initial="{Author} - {Title}" />)
    fireEvent.change(screen.getByPlaceholderText('placeholder'), { target: { value: '{Author} - {Title}.{ext}' } })
    fireEvent.blur(screen.getByPlaceholderText('placeholder'))
    expect(screen.getByRole('alert').textContent).toContain('errorExtInAudiobook')
    expect(save).not.toHaveBeenCalled()
  })

  it('warns about a missing dot before {ext} without blocking the save', async () => {
    render(<Harness initial="{Author}/{Title}.{ext}" />)
    fireEvent.change(screen.getByPlaceholderText('placeholder'), { target: { value: '{Author}/{Title}{ext}' } })
    expect(screen.getByRole('alert').textContent).toContain('warnExtNeedsDot')
    fireEvent.blur(screen.getByPlaceholderText('placeholder'))
    await waitFor(() => expect(save).toHaveBeenCalledWith('{Author}/{Title}{ext}'))
  })

  it('shows a live preview that updates as you type', () => {
    render(<Harness initial="{Author}/{Title}.{ext}" />)
    const preview = screen.getByTestId('naming-preview-book')
    expect(preview.textContent).toBe('Jane Doe/Sample Book.epub')

    const input = screen.getByPlaceholderText('placeholder')
    fireEvent.change(input, { target: { value: '{Title} - {Author}.{ext}' } })
    expect(screen.getByTestId('naming-preview-book').textContent).toBe('Sample Book - Jane Doe.epub')
  })

  it('inserts a token at the caret when a picker chip is clicked', () => {
    render(<Harness initial="A.{ext}" />)
    const input = screen.getByPlaceholderText('placeholder') as HTMLInputElement
    // Place caret after "A"
    input.setSelectionRange(1, 1)
    fireEvent.click(screen.getByRole('button', { name: '{Title}' }))
    expect(input.value).toBe('A{Title}.{ext}')
  })

  it('warns on an unknown token and does not save it', () => {
    render(<Harness initial="{Title}" />)
    fireEvent.change(screen.getByPlaceholderText('placeholder'), { target: { value: '{Bogus}/{Title}' } })
    expect(screen.getByText(/errorUnknownTokens.*\{Bogus\}/)).toBeTruthy()
    fireEvent.blur(screen.getByPlaceholderText('placeholder'))
    expect(save).not.toHaveBeenCalled()
  })

  it('treats an empty template as using the default: saved, neutral, not invalid (#4740)', async () => {
    render(<Harness initial="{Title}" />)
    const input = screen.getByPlaceholderText('placeholder')
    fireEvent.change(input, { target: { value: '' } })
    expect(screen.queryByRole('alert')).toBeNull()
    expect(input).toHaveAttribute('aria-invalid', 'false')
    expect(screen.getByTestId('naming-default-book')).toHaveTextContent('settings.general.naming.usingDefault')
    fireEvent.blur(input)
    await waitFor(() => expect(save).toHaveBeenCalledWith(''))
  })

  it('still blocks and announces a whitespace only template', () => {
    render(<Harness initial="{Title}" />)
    const input = screen.getByPlaceholderText('placeholder')
    fireEvent.change(input, { target: { value: '   ' } })
    expect(screen.getByRole('alert')).toHaveTextContent('settings.general.naming.hintEmpty')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    fireEvent.blur(input)
    expect(save).not.toHaveBeenCalled()
  })

  it('keeps focus in the template when a token chip is pressed, so picking one is not a commit', () => {
    render(<Harness initial="{Title}" />)
    const chip = screen.getByRole('button', { name: '{Author}' })
    expect(fireEvent.mouseDown(chip)).toBe(false) // default prevented
  })

  it('greys out {ext} for the audiobook template and ignores clicks on it', () => {
    render(<Harness kind="audiobook" initial="{Title}" />)
    const extChip = screen.getByRole('button', { name: '{ext}' }) as HTMLButtonElement
    expect(extChip).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(extChip)
    expect((screen.getByPlaceholderText('placeholder') as HTMLInputElement).value).toBe('{Title}')
  })

  // A token's meaning lived only in its title tooltip, which a touch screen
  // never shows. Tapping a token now also writes its meaning under the picker,
  // shown on coarse pointers only so a desktop looks the same as before.
  it('shows the meaning of a tapped token inline on touch screens', () => {
    render(<Harness kind="book" initial="" />)
    expect(screen.queryByTestId('naming-token-meaning-book')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: '{Title}' }))
    const meaning = screen.getByTestId('naming-token-meaning-book')
    expect(meaning).toHaveTextContent('settings.general.naming.tokenTitle')
    expect(meaning).toHaveClass('hidden', 'pointer-coarse:block')
  })

  it('tells a touch user why a greyed token does nothing', () => {
    render(<Harness kind="audiobook" initial="{Title}" />)
    fireEvent.click(screen.getByRole('button', { name: '{ext}' }))
    expect(screen.getByTestId('naming-token-meaning-audiobook')).toHaveTextContent('settings.general.naming.tokenIgnoredAudiobook')
  })

  it('lets the template input shrink on a narrow screen', () => {
    render(<Harness kind="book" initial="{Title}" />)
    const input = screen.getByPlaceholderText('placeholder')
    expect(input).toHaveClass('min-w-0', 'basis-48', 'grow')
    expect(input.parentElement).toHaveClass('flex-wrap')
  })
})
