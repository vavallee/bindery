import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { describe, expect, it, vi } from 'vitest'
import en from '../i18n/locales/en.json'
import BulkRelinkPanel from './BulkRelinkPanel'
import { api, BulkRelinkStatus } from '../api/client'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, vars: Record<string, unknown> = {}) => {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any
      let node: any = en
      for (const part of key.split('.')) node = node?.[part]
      return typeof node === 'string' ? node.replace(/{{(\w+)}}/g, (_, name) => String(vars[name])) : key
    },
  }),
}))

vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return { ...actual, api: { ...actual.api, bulkRelinkStatus: vi.fn(), relinkAuthorUpstream: vi.fn() } }
})

const status: BulkRelinkStatus = {
  status: 'completed',
  provider: 'hardcover',
  total: 1,
  done: 1,
  skipped: 0,
  failed: 0,
  linked: [],
  review: [{ authorId: 2, authorName: 'Unsure Person', reason: 'confirm', candidates: [{ foreignAuthorId: 'hc:unsure', authorName: 'Unsure Person' }] }],
}

describe('BulkRelinkPanel summary', () => {
  // The server counts only what the run linked, so after a link by hand the
  // zero has to read as the automatic count (#4357).
  it('says its linked count covers automatic links', async () => {
    vi.mocked(api.bulkRelinkStatus).mockResolvedValueOnce(status).mockResolvedValue({ ...status, review: [] })
    vi.mocked(api.relinkAuthorUpstream).mockResolvedValue({} as never)
    render(<MemoryRouter><BulkRelinkPanel runKey={0} onChanged={vi.fn()} /></MemoryRouter>)

    fireEvent.click(await screen.findByRole('button', { name: 'Link Unsure Person to hc:unsure' }))

    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('To review: 0.'))
    expect(screen.getByRole('status')).toHaveTextContent('Linked automatically: 0.')
  })
})
