import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { SettingsToastHost } from './autoSave'
import { CommitInput, CommitTextarea } from './CommitField'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: unknown, opts?: Record<string, string>) => {
      if (typeof fallback !== 'string') return key
      return fallback.replace(/\{\{(\w+)\}\}/g, (_, k) => opts?.[k] ?? '')
    },
  }),
}))

afterEach(() => { vi.restoreAllMocks() })

function Harness({
  initial = 'old',
  save,
  validate,
  multiline = false,
}: {
  initial?: string
  save: (v: string) => Promise<unknown>
  validate?: (v: string) => boolean
  multiline?: boolean
}) {
  const [value, setValue] = useState(initial)
  const common = { settingKey: 'import.drop_folder', name: 'Drop folder', value, onChange: setValue, save, validate, 'aria-label': 'field' }
  return (
    <>
      <SettingsToastHost />
      {multiline ? <CommitTextarea {...common} /> : <CommitInput {...common} />}
      <button>elsewhere</button>
    </>
  )
}

const type = (v: string) => fireEvent.change(screen.getByLabelText('field'), { target: { value: v } })
const status = () => screen.queryByTestId('commit-status')

describe('useCommitField (#4074)', () => {
  it('does not save while typing, and shows the field as unsaved', () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} />)
    type('new')
    expect(save).not.toHaveBeenCalled()
    expect(status()).toHaveAttribute('data-status', 'dirty')
    expect(status()).toHaveTextContent('Unsaved')
  })

  it('commits on blur with a toast that names the field and not the value', async () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} />)
    type('/secret/path')
    fireEvent.blur(screen.getByLabelText('field'))
    await waitFor(() => expect(save).toHaveBeenCalledWith('/secret/path'))
    const toast = await screen.findByTestId('settings-toast')
    expect(toast).toHaveTextContent('Drop folder saved')
    expect(toast).not.toHaveTextContent('/secret/path')
    await waitFor(() => expect(status()).toHaveAttribute('data-status', 'saved'))
  })

  it('commits on Enter', async () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} />)
    type('new')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    await waitFor(() => expect(save).toHaveBeenCalledWith('new'))
  })

  it('saves once when Enter is followed by a blur', async () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} />)
    type('new')
    const el = screen.getByLabelText('field')
    fireEvent.keyDown(el, { key: 'Enter' })
    fireEvent.blur(el)
    await screen.findByTestId('settings-toast')
    fireEvent.blur(el)
    expect(save).toHaveBeenCalledTimes(1)
  })

  it('Escape puts the saved value back and sends nothing', () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} />)
    type('new')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Escape' })
    expect(screen.getByLabelText('field')).toHaveValue('old')
    fireEvent.blur(screen.getByLabelText('field'))
    expect(save).not.toHaveBeenCalled()
    expect(status()).toBeNull()
  })

  it('does not save an unchanged value', () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} />)
    fireEvent.blur(screen.getByLabelText('field'))
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    type('new')
    type('old')
    fireEvent.blur(screen.getByLabelText('field'))
    expect(save).not.toHaveBeenCalled()
  })

  it('does not save a value that fails validation and flags it', () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} validate={v => v.startsWith('/')} />)
    type('relative')
    expect(screen.getByLabelText('field')).toHaveAttribute('aria-invalid', 'true')
    fireEvent.blur(screen.getByLabelText('field'))
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    expect(save).not.toHaveBeenCalled()
    expect(status()).toHaveAttribute('data-status', 'dirty')
  })

  it('puts the old value back and toasts an alert when the save fails', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const save = vi.fn().mockRejectedValue(new Error('no such folder'))
    render(<Harness save={save} />)
    type('/nope')
    fireEvent.blur(screen.getByLabelText('field'))
    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save Drop folder")
    await waitFor(() => expect(screen.getByLabelText('field')).toHaveValue('old'))
    expect(status()).toHaveAttribute('data-status', 'error')
    // The restored value is the saved one again, so a blur does not retry.
    fireEvent.blur(screen.getByLabelText('field'))
    expect(save).toHaveBeenCalledTimes(1)
  })

  it('a textarea keeps Enter for the newline and commits on Ctrl+Enter or blur', async () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} multiline />)
    type('a\nb')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    expect(save).not.toHaveBeenCalled()
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(save).toHaveBeenCalledWith('a\nb'))
  })
})
