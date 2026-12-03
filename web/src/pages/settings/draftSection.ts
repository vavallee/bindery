// Fields that only make sense together, such as a plugin's URL and the key it
// issued. Saving them one at a time as focus moves puts a new key against the
// old address, or lets the URL save (which drops the stored key) land after the
// key's. So the whole section is one draft: nothing in it saves while focus
// stays inside, and leaving it, or Enter in one of its boxes, saves what changed
// one request at a time, the URL first and the key only once the URL is saved.

import { useCallback, useMemo, useRef, useState, type FocusEvent, type MouseEvent } from 'react'

const ATTR = 'data-draft-section'

/** What a field of the section lets the section do. See useCommitField. */
export interface FieldHandle {
  value: () => string
  /** Differs from what is saved, or is being saved. */
  dirty: () => boolean
  saving: () => boolean
  /** Valid, and not the value whose save just failed. */
  sendable: () => boolean
  /** Saves the current value. Resolves false when it is still unsaved. */
  commit: () => Promise<boolean>
  /** Puts the saved value back in the box. */
  revert: () => void
}

export interface SectionField {
  /** Returns what to call when the field unmounts. */
  register: (handle: FieldHandle) => () => void
  enter: () => void
  escape: () => void
}

export function useDraftSection(urlKey: string, secretKey: string, otherKeys: string[]) {
  const order = useRef([urlKey, secretKey, ...otherKeys])
  const fields = useRef(new Map<string, FieldHandle>())
  // Values a test is trying or has failed: only Enter saves them.
  const heldRef = useRef(new Map<string, string>())
  const [held, setHeld] = useState<ReadonlyMap<string, string>>(heldRef.current)
  // Fields a save already under way has still to reach.
  const queued = useRef(new Set<FieldHandle>())
  // Saves run one at a time. null when none is under way.
  const chain = useRef<Promise<unknown> | null>(null)
  const enqueue = useCallback((step: () => Promise<unknown>) => {
    const next: Promise<unknown> = (chain.current ?? Promise.resolve()).then(step)
      .finally(() => { if (chain.current === next) chain.current = null })
    chain.current = next
  }, [])
  // The secret was typed and its field went away unsaved.
  const droppedSecret = useRef(false)

  const publish = useCallback(() => setHeld(new Map(heldRef.current)), [])
  const hold = useCallback((keys: string[]) => {
    for (const key of keys) {
      const field = fields.current.get(key)
      if (field?.dirty()) heldRef.current.set(key, field.value())
    }
    publish()
  }, [publish])
  const release = useCallback(() => { heldRef.current.clear(); publish() }, [publish])

  const save = useCallback((explicit: boolean) => {
    const url = fields.current.get(urlKey)
    const secret = fields.current.get(secretKey)
    // What there is to save is taken now: the fields may be gone later.
    const batch = order.current.flatMap(key => {
      const field = fields.current.get(key)
      return field?.dirty() ? [{ key, field, value: field.value() }] : []
    })
    batch.forEach(b => queued.current.add(b.field))
    if (batch.length === 0) return
    enqueue(async () => {
      for (const { key, field, value } of batch) {
        queued.current.delete(field)
        // A new URL drops the stored key, so on leaving it waits unless the
        // typed key can follow it.
        const keyStays = key === urlKey && !!secret?.dirty()
          && (heldRef.current.get(secretKey) === secret.value() || !secret.sendable())
        // Typed again since: that edit is saved when focus leaves again.
        const skip = field.value() !== value || !field.dirty()
          || (!explicit && (heldRef.current.get(key) === value || !field.sendable() || keyStays))
          || (key === secretKey && !!url?.dirty())
        if (!skip && await field.commit()) heldRef.current.delete(key)
        // Left unsaved by a field that is gone: do not show it as saved later.
        else if (fields.current.get(key) !== field && field.dirty()) field.revert()
      }
      publish()
    })
  }, [urlKey, secretKey, publish, enqueue])

  // Leaving without a blur (a route change): the same order, never the secret,
  // and not the URL either while a secret typed for it would be lost.
  const unmount = useCallback((key: string, field: FieldHandle) => {
    if (fields.current.get(key) === field) fields.current.delete(key)
    if (!field.dirty() || field.saving() || queued.current.has(field)) return
    if (key === secretKey) droppedSecret.current = true
    const secretTyped = key === urlKey && (droppedSecret.current || !!fields.current.get(secretKey)?.dirty())
    if (key !== secretKey && !secretTyped && heldRef.current.get(key) !== field.value() && field.sendable()) {
      enqueue(field.commit)
      return
    }
    field.revert()
    // The URL typed for this key is gone, so a blur must not save the key.
    if (secretTyped) hold([secretKey])
  }, [urlKey, secretKey, hold, enqueue])

  const sectionFields = useMemo(() => new Map<string, SectionField>(order.current.map(key => [key, {
    register: (field: FieldHandle) => {
      fields.current.set(key, field)
      if (key === secretKey) droppedSecret.current = false
      return () => unmount(key, field)
    },
    enter: () => save(true),
    escape: () => {
      heldRef.current.delete(key)
      if (key === urlKey) hold([secretKey])
      else publish()
    },
  }])), [urlKey, secretKey, unmount, save, hold, publish])

  return {
    field: (key: string) => sectionFields.get(key),
    hold,
    release,
    dirty: (key: string) => !!fields.current.get(key)?.dirty(),
    /** Resolves when the saves under way are done; null when there are none. */
    settled: () => chain.current,
    isHeld: (key: string, value: string) => held.get(key) === value,
    sectionProps: {
      [ATTR]: true,
      onBlur: (e: FocusEvent<HTMLElement>) => {
        if (!e.currentTarget.contains(e.relatedTarget)) save(false)
      },
    },
    // Safari and Firefox on macOS do not focus a clicked button, so keep focus
    // where it is rather than let it look like leaving.
    actionProps: {
      onMouseDown: (e: MouseEvent<HTMLElement>) => {
        if (e.currentTarget.closest(`[${ATTR}]`)?.contains(document.activeElement)) e.preventDefault()
      },
    },
  }
}
