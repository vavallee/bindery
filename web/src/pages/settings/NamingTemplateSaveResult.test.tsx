import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import NamingTemplateField from './NamingTemplateField'
import { SettingsToastHost } from './autoSave'

// Reproduces the reported case (#1668): saving the Book Naming Template gave no
// feedback whatsoever. It commits on blur or Enter now (#4074) and says so.
function Harness({ save }: { save: (v: string) => Promise<unknown> }) {
  const [value, setValue] = useState('{Author}/{Title}.{ext}')
  return (
    <>
      <SettingsToastHost />
      <NamingTemplateField
        label="Book naming template"
        kind="book"
        placeholder="{Author}/{Title}.{ext}"
        value={value}
        onChange={setValue}
        settingKey="naming.bookTemplate"
        save={save}
      />
    </>
  )
}

const input = () => screen.getByPlaceholderText('{Author}/{Title}.{ext}')

describe('NamingTemplateField save confirmation', () => {
  it('confirms the save on the template field', async () => {
    const save = vi.fn().mockResolvedValue(undefined)
    render(<Harness save={save} />)

    fireEvent.change(input(), { target: { value: '{Title}.{ext}' } })
    expect(screen.getByTestId('commit-status')).toHaveAttribute('data-status', 'dirty')
    fireEvent.keyDown(input(), { key: 'Enter' })
    await waitFor(() => expect(save).toHaveBeenCalledWith('{Title}.{ext}'))
    await waitFor(() => expect(screen.getByTestId('commit-status')).toHaveTextContent('Saved'))
    expect(await screen.findByTestId('settings-toast')).toBeInTheDocument()
  })

  it('shows an error rather than a false confirmation when the save fails, and keeps the typed template', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    render(<Harness save={() => Promise.reject(new Error('server said no'))} />)

    fireEvent.change(input(), { target: { value: '{Title}.{ext}' } })
    fireEvent.blur(input())
    expect(await screen.findByRole('alert')).toBeInTheDocument()
    expect(input()).toHaveValue('{Title}.{ext}')
    fireEvent.keyDown(input(), { key: 'Escape' })
    expect(input()).toHaveValue('{Author}/{Title}.{ext}')
  })

  // An invalid template is never sent, so an unsaved change cannot be mistaken
  // for a saved one.
  it('does not save an invalid template', () => {
    const save = vi.fn()
    render(<Harness save={save} />)

    fireEvent.change(input(), { target: { value: '../{Title}.{ext}' } })
    fireEvent.blur(input())
    fireEvent.keyDown(input(), { key: 'Enter' })
    expect(save).not.toHaveBeenCalled()
    expect(screen.getByTestId('commit-status')).toHaveAttribute('data-status', 'invalid')
  })
})
