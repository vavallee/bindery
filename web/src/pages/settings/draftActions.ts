// A text field saves on blur, and a click on the Test or Clear button beside it
// blurs it first. For a secret that is wrong: the typed string would replace the
// working one before anyone knew it was any good. So the box and its buttons are
// one group: focus moving inside it saves nothing, focus leaving it saves. A
// button can act for several boxes (joinActionProps), wherever it sits.

import { useCallback, useRef, useState, type FocusEvent, type MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'

const ATTR = 'data-draft-group'

export type DraftGuard = ReturnType<typeof useDraftGuard>

/**
 * The group around the field of settingKey: pass the result to CommitInput as
 * `draft` and spread actionProps on each button. hold(value) stops anything but
 * Enter from saving that value, for a text that is being tested, failed its test
 * or was meant to be cleared.
 */
export function useDraftGuard(settingKey: string) {
  const { t } = useTranslation()
  const heldRef = useRef('')
  // Mirrors heldRef so the hint under the box follows it.
  const [held, setHeld] = useState('')
  // CommitInput's "focus has left, commit as a blur would".
  const leaveRef = useRef<(() => void) | null>(null)

  // The attribute lists every group an element belongs to.
  const inGroup = useCallback((el: EventTarget | null) =>
    el instanceof Element && (el.getAttribute(ATTR)?.split(' ').includes(settingKey) ?? false), [settingKey])
  const keepDraft = useCallback((value: string, focusTarget: EventTarget | null) =>
    (heldRef.current !== '' && value === heldRef.current) || inGroup(focusTarget), [inGroup])
  const hold = useCallback((value: string) => { heldRef.current = value; setHeld(value) }, [])
  const release = useCallback(() => { heldRef.current = ''; setHeld('') }, [])

  const fieldProps = { [ATTR]: settingKey }
  const actionProps = {
    [ATTR]: settingKey,
    // Safari and Firefox on macOS do not focus a clicked button, so keep focus
    // where it is. Only inside the group: elsewhere, the click must still blur
    // whatever field it came from.
    onMouseDown: (e: MouseEvent) => { if (inGroup(document.activeElement)) e.preventDefault() },
    onBlur: (e: FocusEvent) => { if (!inGroup(e.relatedTarget)) leaveRef.current?.() },
  }
  const hint = (value: string) => held !== '' && value === held
    ? t('settings.commit.unsavedHeld', 'Unsaved. Only Enter in the box saves this text. Esc undoes.')
    : t('settings.commit.unsavedGroup', 'Unsaved. Press Enter in the box, or move on past it and its buttons, to save. Esc undoes.')

  return { keepDraft, hold, release, leaveRef, fieldProps, actionProps, hint }
}

/** actionProps for one button that tests several boxes. */
export function joinActionProps(...guards: DraftGuard[]) {
  return {
    [ATTR]: guards.map(g => g.fieldProps[ATTR]).join(' '),
    onMouseDown: (e: MouseEvent) => guards.forEach(g => g.actionProps.onMouseDown(e)),
    onBlur: (e: FocusEvent) => guards.forEach(g => g.actionProps.onBlur(e)),
  }
}
