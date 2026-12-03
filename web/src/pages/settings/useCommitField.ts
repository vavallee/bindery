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
//   - with the same toast as every other setting. When the request fails the
//     typed text stays in the box, still unsaved: Enter retries it, and
//     neither a blur nor leaving the page sends that same value again.
//
// Escape puts the saved value back without a request. While the value differs
// from the saved one the field reports "dirty" so it can say it is unsaved.
//
// The value is never put into a toast or a log: only the field name is.

import { useCallback, useEffect, useRef, useState, type KeyboardEvent, type MutableRefObject } from 'react'
import { useAutoSave, useMounted } from './useAutoSave'
import { useSaveResult } from './useSaveResult'
import type { SectionField } from './draftSection'

export type CommitStatus = 'idle' | 'dirty' | 'invalid' | 'saving' | 'saved' | 'error'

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
   * Puts the control back on the saved value after Escape. Defaults to
   * onChange; give one when onChange does more (clears an inline error) that a
   * revert must not undo.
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
  /** A secret (API key, token, password): leaving the page never flushes it. */
  secret?: boolean
  /**
   * True when this blur must leave the text unsaved: focus is moving to a
   * button that tests or clears it (see draftActions.ts). Enter still saves.
   */
  keepDraft?: (value: string, focusTarget: EventTarget | null) => boolean
  /** Filled with "focus has left the field and its buttons": commit as a blur. */
  leaveRef?: MutableRefObject<(() => void) | null>
  /**
   * The field is saved together with others (draftSection.ts): a blur and the
   * unmount do nothing here, and Enter asks the section.
   */
  section?: SectionField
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
  secret = false,
  keepDraft,
  leaveRef,
  section,
}: UseCommitFieldOptions) {
  const autoSave = useAutoSave()
  const mounted = useMounted()
  const [result, runSave] = useSaveResult()
  const [saving, setSaving] = useState(false)
  // The last save failed and nothing has been typed or undone since.
  const [failed, setFailed] = useState(false)
  // The value that save sent: only Enter sends it again.
  const failedValue = useRef<string | null>(null)
  const clearFailure = () => {
    failedValue.current = null
    setFailed(false)
  }

  const baseline = useRef(value)
  // True once the person has typed since the baseline was taken. Until then a
  // changed value is the page loading or refreshing, and becomes the baseline.
  const touched = useRef(false)
  const inFlight = useRef(false)
  // A commit asked for (blur, Enter) while one was in flight: run it after.
  const queued = useRef(false)
  // Set during render, not in an effect, so a value that arrives from the
  // server is the saved one from its first render and never shows as unsaved.
  if (!inFlight.current) {
    if (saved !== undefined) baseline.current = saved
    else if (!touched.current) baseline.current = value
  }

  // Always the latest props, so a handler that runs from a stale closure (an
  // Enter then a blur in one tick) still reads current values.
  const latest = useRef({ value, onChange, onRevert, save, validate })
  latest.current = { value, onChange, onRevert, save, validate }

  const revertTo = (v: string) => (latest.current.onRevert ?? latest.current.onChange)(v)

  // Resolves false when next is still not the saved value.
  const commit = useCallback(async (next: string): Promise<boolean> => {
    const { validate: valid, save: doSave } = latest.current
    if (disabled) return false
    if (inFlight.current) { queued.current = true; return false }
    if (next === baseline.current) { touched.current = false; return true }
    if (valid && !valid(next)) return false
    clearFailure()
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
      })
      ok = true
    })
    inFlight.current = false
    setSaving(false)
    if (ok) {
      touched.current = latest.current.value !== next
    } else {
      // The typed text stays, so nothing has to be typed or pasted again.
      baseline.current = previous
      touched.current = true
      failedValue.current = next
      setFailed(true)
      // Nobody is left to see it as unsaved: show what is stored next time.
      if (!mounted.current) revertTo(previous)
    }
    // The person left the field, or pressed Enter, while this was in flight:
    // what they typed after it started still needs its own save.
    if (queued.current) {
      queued.current = false
      const v = latest.current.value
      if (ok && v !== baseline.current) void commit(v)
    }
    return ok
  }, [autoSave, runSave, settingKey, name, disabled, mounted])

  // Leaving the page (a tab change, a route change) with the cursor in a field
  // that has an edit must not lose it. Flushed best effort for plain fields
  // that pass validation. Never for a secret: a half pasted key is not worth
  // sending on the way out, nor a value held by a test. What is not flushed is put back to the saved value,
  // because the parent may keep it and a remounted field would show it as saved.
  const commitRef = useRef(commit)
  commitRef.current = commit
  useEffect(() => {
    if (section) {
      return section.register({
        value: () => latest.current.value,
        dirty: () => inFlight.current || latest.current.value !== baseline.current,
        saving: () => inFlight.current,
        sendable: () => latest.current.value !== failedValue.current && (latest.current.validate?.(latest.current.value) ?? true),
        commit: () => commitRef.current(latest.current.value),
        revert: () => revertTo(baseline.current),
      })
    }
    return () => {
      const { value: v, validate: valid } = latest.current
      if (disabled || !touched.current || inFlight.current || v === baseline.current) return
      if (secret || v === failedValue.current || (valid && !valid(v))) revertTo(baseline.current)
      else void commit(v)
    }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const setValue = (next: string) => {
    touched.current = true
    clearFailure()
    latest.current.onChange(next)
  }

  const dirty = value !== baseline.current && !saving
  const invalid = dirty && !!validate && !validate(value)

  const status: CommitStatus = saving
    ? 'saving'
    : failed && dirty
      ? 'error'
      : invalid
        ? 'invalid'
        : dirty
          ? 'dirty'
        : result === 'saved'
          ? 'saved'
          : 'idle'

  // A blur, from the box or from the last of its buttons.
  const leave = (v: string, focusTarget: EventTarget | null) => {
    if (v === failedValue.current || keepDraft?.(v, focusTarget)) return
    void commit(v)
  }
  if (leaveRef) leaveRef.current = () => leave(latest.current.value, null)

  const bind = {
    value,
    onChange: (e: { target: { value: string } }) => setValue(e.target.value),
    onBlur: (e: { currentTarget: { value: string }; relatedTarget?: EventTarget | null }) => {
      if (!section) leave(e.currentTarget.value, e.relatedTarget ?? null)
    },
    onKeyDown: (e: KeyboardEvent<HTMLInputElement | HTMLTextAreaElement>) => {
      if (e.key === 'Escape') {
        if (e.currentTarget.value !== baseline.current) {
          e.preventDefault()
          touched.current = false
          clearFailure()
          revertTo(baseline.current)
          section?.escape()
        }
        return
      }
      if (e.key !== 'Enter' || e.nativeEvent.isComposing) return
      if (multiline && !(e.ctrlKey || e.metaKey)) return
      e.preventDefault()
      if (section) section.enter()
      else void commit(e.currentTarget.value)
    },
    'aria-invalid': invalid ? true : undefined,
  }

  return { bind, status, dirty, kept: failed, setValue, commit: () => commit(latest.current.value) }
}
