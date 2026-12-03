// A text field saves on blur, and a click on the Test or Clear button beside it
// blurs it first. For a secret that is wrong: the typed string would replace the
// working one before anyone knew it was any good. These two keep it unsaved.

import { useCallback, useRef, type MouseEvent } from 'react'

const ATTR = 'data-draft-action'

/**
 * Props for a button that acts on the field of settingKey. Focus moving to it
 * does not save the field. preventDefault covers the browsers that do not focus
 * a clicked button (Safari, Firefox on macOS): there focus stays in the field.
 */
export function draftActionProps(settingKey: string) {
  return {
    [ATTR]: settingKey,
    onMouseDown: (e: MouseEvent) => e.preventDefault(),
  }
}

/**
 * keepDraft for the field of settingKey. hold(value) also stops a later blur
 * from saving that value, for the time between asking to test it and it
 * passing. Enter saves it regardless.
 */
export function useDraftGuard(settingKey: string) {
  const held = useRef('')
  const keepDraft = useCallback((value: string, focusTarget: EventTarget | null) =>
    (held.current !== '' && value === held.current) ||
    (focusTarget instanceof Element && focusTarget.getAttribute(ATTR) === settingKey), [settingKey])
  const hold = useCallback((value: string) => { held.current = value }, [])
  const release = useCallback(() => { held.current = '' }, [])
  return { keepDraft, hold, release }
}
