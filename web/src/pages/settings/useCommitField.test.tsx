import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, fireEvent, waitFor, act } from '@testing-library/react'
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
  type,
  showField = true,
}: {
  type?: 'password'
  showField?: boolean
  initial?: string
  save: (v: string) => Promise<unknown>
  validate?: (v: string) => boolean
  multiline?: boolean
}) {
  const [value, setValue] = useState(initial)
  const common = { type, settingKey: 'import.drop_folder', name: 'Drop folder', value, onChange: setValue, save, validate, 'aria-label': 'field' }
  return (
    <>
      <SettingsToastHost />
      {showField && (multiline ? <CommitTextarea {...common} /> : <CommitInput {...common} />)}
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
    expect(status()).toHaveAttribute('data-status', 'invalid')
  })

  // A tester typed a template, the save failed, and the text was thrown away.
  it('keeps the typed text and toasts an alert when the save fails, for Enter to retry', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const save = vi.fn().mockRejectedValueOnce(new Error('no such folder')).mockResolvedValue(undefined)
    render(<Harness save={save} />)
    type('/nope')
    fireEvent.blur(screen.getByLabelText('field'))
    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save Drop folder")
    expect(screen.getByLabelText('field')).toHaveValue('/nope')
    expect(status()).toHaveAttribute('data-status', 'error')
    expect(status()).toHaveTextContent('Your text is still here')
    // Leaving the field again does not resend what just failed.
    fireEvent.blur(screen.getByLabelText('field'))
    expect(save).toHaveBeenCalledTimes(1)
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2))
    expect(save).toHaveBeenLastCalledWith('/nope')
  })

  it('Escape after a failed save goes back to the saved value', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const save = vi.fn().mockRejectedValue(new Error('x'))
    render(<Harness save={save} />)
    type('new')
    fireEvent.blur(screen.getByLabelText('field'))
    await screen.findByRole('alert')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Escape' })
    expect(screen.getByLabelText('field')).toHaveValue('old')
    expect(status()).toBeNull()
    fireEvent.blur(screen.getByLabelText('field'))
    expect(save).toHaveBeenCalledTimes(1)
  })

  it('does not resend a failed value when the field unmounts', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const save = vi.fn().mockRejectedValue(new Error('rejected'))
    const view = render(<Harness save={save} />)
    type('bad')
    fireEvent.blur(screen.getByLabelText('field'))
    await screen.findByRole('alert')
    view.unmount()
    await new Promise(r => setTimeout(r, 20))
    expect(save).toHaveBeenCalledTimes(1)
  })

  // The parent keeps the value, so a field hidden and shown again would take
  // the rejected text for the stored one.
  function Toggled(props: Parameters<typeof Harness>[0]) {
    const [value, setValue] = useState('old')
    const [shown, setShown] = useState(true)
    return (
      <>
        <button onClick={() => setShown(s => !s)}>toggle</button>
        {shown && <CommitInput type={props.type} settingKey="k" aria-label="field" value={value} onChange={setValue} save={props.save} validate={props.validate} />}
      </>
    )
  }
  const remount = () => {
    fireEvent.click(screen.getByText('toggle'))
    fireEvent.click(screen.getByText('toggle'))
  }

  it.each([
    ['a failed save', undefined],
    ['a failed secret save', 'password' as const],
  ])('shows the stored value when remounted after %s', async (_, inputType) => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    render(<Toggled type={inputType} save={vi.fn().mockRejectedValue(new Error('x'))} />)
    type('bad')
    fireEvent.blur(screen.getByLabelText('field'))
    await waitFor(() => expect(status()).toHaveAttribute('data-status', 'error'))
    remount()
    expect(screen.getByLabelText('field')).toHaveValue('old')
    expect(status()).toBeNull()
  })

  it('shows the stored value when remounted after an invalid edit', () => {
    render(<Toggled save={vi.fn()} validate={v => v !== 'bad'} />)
    type('bad')
    remount()
    expect(screen.getByLabelText('field')).toHaveValue('old')
  })

  it('shows the stored value when a save fails after the field is hidden', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    let fail!: () => void
    render(<Toggled save={() => new Promise<void>((_, rej) => { fail = () => rej(new Error('x')) })} />)
    type('bad')
    fireEvent.click(screen.getByText('toggle'))
    await act(async () => { fail() })
    fireEvent.click(screen.getByText('toggle'))
    expect(screen.getByLabelText('field')).toHaveValue('old')
  })

  it('sends a changed value on blur again after a failure', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const save = vi.fn().mockRejectedValueOnce(new Error('x')).mockResolvedValue(undefined)
    render(<Harness save={save} />)
    type('bad')
    fireEvent.blur(screen.getByLabelText('field'))
    await screen.findByRole('alert')
    type('good')
    expect(status()).toHaveAttribute('data-status', 'dirty')
    fireEvent.blur(screen.getByLabelText('field'))
    await waitFor(() => expect(save).toHaveBeenLastCalledWith('good'))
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

  // Without the queue, the blur that arrives while the Enter save is in flight
  // is dropped and "ab" stays unsaved forever.
  it('saves what was typed after a commit started, once that commit lands', async () => {
    let release!: () => void
    const save = vi.fn()
      .mockImplementationOnce(() => new Promise<void>(res => { release = res }))
      .mockResolvedValue(undefined)
    render(<Harness save={save} initial="" />)
    const el = screen.getByLabelText('field')
    type('a')
    fireEvent.keyDown(el, { key: 'Enter' })
    type('ab')
    fireEvent.blur(el)
    expect(save).toHaveBeenCalledTimes(1)
    release()
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2))
    expect(save).toHaveBeenLastCalledWith('ab')
  })

  it('does not send text typed during a save until the field is left', async () => {
    let release!: () => void
    const save = vi.fn().mockImplementationOnce(() => new Promise<void>(res => { release = res })).mockResolvedValue(undefined)
    render(<Harness save={save} initial="" />)
    type('a')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    type('ab')
    release()
    await screen.findByTestId('settings-toast')
    expect(save).toHaveBeenCalledTimes(1)
    expect(status()).toHaveAttribute('data-status', 'dirty')
  })

  it('keeps a secret that failed to save, still unsaved, so a retry works', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    const save = vi.fn().mockRejectedValueOnce(new Error('offline')).mockResolvedValue(undefined)
    render(<Harness save={save} type="password" initial="" />)
    type('s3cret-key')
    fireEvent.blur(screen.getByLabelText('field'))
    expect(await screen.findByRole('alert')).toHaveTextContent("Couldn't save")
    expect(screen.getByLabelText('field')).toHaveValue('s3cret-key')
    expect(status()).toHaveTextContent('Your text is still here')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2))
    expect(save).toHaveBeenLastCalledWith('s3cret-key')
  })

  it('says the text is kept, and Enter retries, when more was typed during a failing save', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    let fail!: () => void
    const save = vi.fn()
      .mockImplementationOnce(() => new Promise<void>((_, rej) => { fail = () => rej(new Error('offline')) }))
      .mockResolvedValue(undefined)
    render(<Harness save={save} initial="" />)
    type('a')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    type('ab')
    fail()
    await screen.findByRole('alert')
    expect(screen.getByLabelText('field')).toHaveValue('ab')
    expect(status()).toHaveTextContent('Your text is still here')
    expect(status()).not.toHaveTextContent('previous value is back')
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Enter' })
    await waitFor(() => expect(save).toHaveBeenCalledTimes(2))
    expect(save).toHaveBeenLastCalledWith('ab')
  })

  it('flushes a valid edit when the field unmounts, but not a secret or an invalid one', async () => {
    const save = vi.fn().mockResolvedValue(undefined)
    const plain = render(<Harness save={save} validate={v => v.startsWith('/')} />)
    type('/kept')
    plain.unmount()
    await waitFor(() => expect(save).toHaveBeenCalledWith('/kept'))

    save.mockClear()
    const bad = render(<Harness save={save} validate={v => v.startsWith('/')} />)
    type('half')
    bad.unmount()
    const secret = render(<Harness save={save} type="password" />)
    type('pasted-key')
    secret.unmount()
    const untouched = render(<Harness save={save} />)
    untouched.unmount()
    await new Promise(r => setTimeout(r, 20))
    expect(save).not.toHaveBeenCalled()
  })

  it('announces unsaved and invalid in a polite live region, once per state and not per keystroke', () => {
    render(<Harness save={vi.fn()} validate={v => v.startsWith('/')} />)
    const live = screen.getByTestId('commit-announce')
    expect(live).toHaveAttribute('role', 'status')
    expect(live).toHaveAttribute('aria-live', 'polite')
    expect(live).toBeEmptyDOMElement()
    type('/a')
    const first = live.textContent
    expect(first).toMatch(/Unsaved/)
    type('/ab')
    expect(live.textContent).toBe(first)
    type('x')
    expect(live.textContent).toMatch(/not valid/)
    fireEvent.keyDown(screen.getByLabelText('field'), { key: 'Escape' })
    expect(live).toBeEmptyDOMElement()
  })

  it('shows a late loaded value as saved, with no render that says unsaved', () => {
    const seen: (string | undefined)[] = []
    function Late() {
      const [v, setV] = useState('')
      return (
        <>
          <button onClick={() => setV('/loaded')}>load</button>
          <CommitInput settingKey="k" aria-label="field" value={v} onChange={setV} save={vi.fn()} />
          <Spy />
        </>
      )
    }
    function Spy() {
      seen.push(document.querySelector('[data-testid="commit-status"]')?.getAttribute('data-status') ?? undefined)
      return null
    }
    render(<Late />)
    fireEvent.click(screen.getByText('load'))
    expect(screen.getByLabelText('field')).toHaveValue('/loaded')
    expect(screen.queryByTestId('commit-status')).toBeNull()
    expect(seen).not.toContain('dirty')
  })
})
