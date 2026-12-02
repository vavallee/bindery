// useCommitField is the one save model for Settings fields that hold text
// (#4074, #3991). A discrete control (toggle, select, radio, checkbox) saves
// the moment it changes, through useAutoSave. A text control cannot: a half
// typed folder path or API key must never be persisted mid keystroke. So a
// text field saves on COMMIT:
//
//   - blur, or Enter in a single line field (Ctrl or Cmd + Enter in a
//     textarea, where Enter is a newline);
//   - only when the value differs from the last saved one;
//   - only when the field's own validation passes;
//   - with the same toast as every other setting, and the control put back on
//     the last saved value when the request fails.
//
// Escape puts the saved value back without a request. While the value differs
// from the saved one the field reports "dirty" so it can say it is unsaved.
//
// The value is never put into a toast or a log: only the field name is.

import { useCallback, useEffect, useRef, useState, type KeyboardEvent } from 'react'
import { useAutoSave } from './useAutoSave'
import { useSaveResult } from './useSaveResult'

export type CommitStatus = 'idle' | 'dirty' | 'saving' | 'saved' | 'error'

export interface UseCommitFieldOptions {
  /** Setting key. It keys the toast name lookup and the revert bookkeeping. */
  settingKey: string
  /** Name shown in the toast when the key is not in the Settings search index. */
  name?: string
  /** Current value of the control (the parent owns the state). */
  value: string
  /** Writes the value into the parent's state. */
  onChange: (value: string) => void
  /**
   * Puts the control back on the saved value after Escape or a failed save.
   * Defaults to onChange; give one when onChange does more (clears an inline
   * error) that a revert must not undo.
   */
  onRevert?: (value: string) => void
  /** The request. Must throw or reject when the save fails. */
  save: (value: string) => Promise<unknown>
  /** False blocks the commit and leaves the field dirty. */
  validate?: (value: string) => boolean
  /** Textarea: Enter is a newline, Ctrl or Cmd + Enter commits. */
  multiline?: boolean
  /**
   * The value the server holds, when the parent tracks it apart from the
   * edited value. Otherwise the hook remembers the last value it loaded or
   * saved itself.
   */
  saved?: string
  /** Blocks commits entirely (a field the person cannot edit right now). */
  disabled?: boolean
}

export function useCommitField({
  settingKey,
  name,
  value,
  onChange,
  onRevert,
  save,
  validate,
  multiline = false,
  saved,
  disabled = false,
}: UseCommitFieldOptions) {
  const autoSave = useAutoSave()
  const [result, runSave] = useSaveResult()
  const [saving, setSaving] = useState(false)

  const baseline = useRef(value)
  // True once the person has typed since the baseline was taken. Until then a
  // changed value is the page loading or refreshing, and becomes the baseline.
  const touched = useRef(false)
  const inFlight = useRef(false)
  if (saved !== undefined && !inFlight.current) baseline.current = saved

  // Always the latest props, so a handler that runs from a stale closure (an
  // Enter then a blur in one tick) still reads current values.
  const latest = useRef({ value, onChange, onRevert, save, validate })
  latest.current = { value, onChange, onRevert, save, validate }

  useEffect(() => {
    if (saved === undefined && !touched.current && !inFlight.current) baseline.current = value
  }, [value, saved])

  const revertTo = (v: string) => (latest.current.onRevert ?? latest.current.onChange)(v)

  const commit = useCallback(async (next: string) => {
    const { validate: valid, save: doSave } = latest.current
    if (disabled || inFlight.current) return
    if (next === baseline.current) { touched.current = false; return }
    if (valid && !valid(next)) return
    const previous = baseline.current
    inFlight.current = true
    setSaving(true)
    // Claimed up front, so a blur that follows Enter sees nothing left to save.
    baseline.current = next
    let ok = false
    await runSave(async () => {
      await autoSave(settingKey, () => doSave(next), {
        name,
        previous,
        next,
        rethrow: true,
        // The revert below runs once, whatever the outcome, and only when
        // nothing newer was typed while the request was in flight.
        revert: () => {},
      })
      ok = true
    })
    inFlight.current = false
    setSaving(false)
    if (ok) {
      touched.current = latest.current.value !== next
    } else {
      baseline.current = previous
      if (latest.current.value === next) {
        touched.current = false
        revertTo(previous)
      }
    }
  }, [autoSave, runSave, settingKey, name, disabled])

  const setValue = (next: string) => {
    touched.current = true
    latest.current.onChange(next)
  }

  const dirty = value !== baseline.current && !saving

  const status: CommitStatus = saving
    ? 'saving'
    : result === 'error'
      ? 'error'
      : dirty
        ? 'dirty'
        : result === 'saved'
          ? 'saved'
          : 'idle'

  const bind = {
    value,
    onChange: (e: { target: { value: string } }) => setValue(e.target.value),
    onBlur: (e: { currentTarget: { value: string } }) => { void commit(e.currentTarget.value) },
    onKeyDown: (e: KeyboardEvent<HTMLInputElement | HTMLTextAreaElement>) => {
      if (e.key === 'Escape') {
        if (e.currentTarget.value !== baseline.current) {
          e.preventDefault()
          touched.current = false
          revertTo(baseline.current)
        }
        return
      }
      if (e.key !== 'Enter' || e.nativeEvent.isComposing) return
      if (multiline && !(e.ctrlKey || e.metaKey)) return
      e.preventDefault()
      void commit(e.currentTarget.value)
    },
    'aria-invalid': validate && value !== baseline.current && !validate(value) ? true : undefined,
  }

  return { bind, status, dirty, setValue, commit: () => commit(latest.current.value) }
}
