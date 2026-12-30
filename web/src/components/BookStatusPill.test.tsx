import { describe, it, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import BookStatusPill from './BookStatusPill'
import en from '../i18n/locales/en.json'

// The real English strings with {{var}} interpolation.
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, o?: Record<string, unknown>) => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      let node: any = en
      for (const part of key.split('.')) node = node?.[part]
      let str: string = typeof node === 'string' ? node : String(o?.defaultValue ?? key)
      for (const [k, v] of Object.entries(o ?? {})) str = str.replace(`{{${k}}}`, String(v))
      return str
    },
  }),
}))

const partial = { mediaType: 'both', ebookFilePath: '/lib/a.epub', audiobookFilePath: '' }

describe('BookStatusPill (#4759)', () => {
  it('shows Partly in library as the status and Not monitored as a separate tag', () => {
    render(<BookStatusPill status="wanted" monitored={false} files={partial} className="x" />)
    expect(screen.getByText('Partly in library')).toBeInTheDocument()
    expect(screen.getByText('Not monitored')).toBeInTheDocument()
    expect(screen.getByText('Partly in library')).not.toBe(screen.getByText('Not monitored'))
  })

  it('spaces the tag off the pill, since table cells give the two no gap', () => {
    render(<BookStatusPill status="wanted" monitored={false} files={partial} className="x" />)
    expect(screen.getByText('Not monitored')).toHaveClass('ml-1')
    expect(screen.getByText('Partly in library')).not.toHaveClass('ml-1')
  })

  it('names the present and missing format in the description', () => {
    render(<BookStatusPill status="wanted" monitored={false} files={partial} className="x" />)
    expect(screen.getByText('Partly in library')).toHaveAttribute('title', expect.stringMatching(/On disk: Ebook\. Missing: Audiobook\./))
  })

  it('drops the tag on the book page, where the Monitored switch already says it', () => {
    render(<BookStatusPill status="wanted" monitored={false} files={partial} showMonitoringTag={false} className="x" />)
    expect(screen.getByText('Partly in library')).toBeInTheDocument()
    expect(screen.queryByText('Not monitored')).not.toBeInTheDocument()
  })

  it('shows only Not monitored when nothing is on disk', () => {
    render(<BookStatusPill status="wanted" monitored={false} files={{ mediaType: 'both' }} className="x" />)
    expect(screen.getAllByText('Not monitored')).toHaveLength(1)
    expect(screen.queryByText('Partly in library')).not.toBeInTheDocument()
  })

  it('shows Wanted and no tag for a monitored book', () => {
    render(<BookStatusPill status="wanted" monitored files={partial} className="x" />)
    expect(screen.getByText('Wanted')).toBeInTheDocument()
    expect(screen.queryByText('Not monitored')).not.toBeInTheDocument()
  })
})
