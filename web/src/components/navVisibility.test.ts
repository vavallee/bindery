import { act, renderHook } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { NAV_HIDDEN_STORAGE_KEY, getHiddenNavKeys, parseHidden, setNavKeyHidden, useHiddenNavKeys } from './navVisibility'
import { navGroupsFor } from './navGroups'

afterEach(() => {
  localStorage.clear()
  vi.restoreAllMocks()
})

describe('navVisibility', () => {
  it('reads nothing hidden by default', () => {
    expect(getHiddenNavKeys().size).toBe(0)
  })

  it('keeps only known hidable keys from storage', () => {
    expect([...parseHidden('["calendar","library","settings",7,"discover"]')]).toEqual(['calendar', 'discover'])
    expect(parseHidden('not json').size).toBe(0)
    expect(parseHidden('{"calendar":true}').size).toBe(0)
  })

  it('stores a choice and clears the key when nothing is hidden', () => {
    setNavKeyHidden('discover', true)
    setNavKeyHidden('dashboard', true)
    expect(JSON.parse(localStorage.getItem(NAV_HIDDEN_STORAGE_KEY)!)).toEqual(['dashboard', 'discover'])
    setNavKeyHidden('discover', false)
    setNavKeyHidden('dashboard', false)
    expect(localStorage.getItem(NAV_HIDDEN_STORAGE_KEY)).toBeNull()
  })

  it('updates subscribers live, without a reload', () => {
    const { result } = renderHook(() => useHiddenNavKeys())
    expect(result.current.has('calendar')).toBe(false)
    act(() => setNavKeyHidden('calendar', true))
    expect(result.current.has('calendar')).toBe(true)
  })

  it('survives blocked storage', () => {
    vi.spyOn(localStorage, 'getItem').mockImplementation(() => { throw new Error('blocked') })
    vi.spyOn(localStorage, 'setItem').mockImplementation(() => { throw new Error('blocked') })
    expect(getHiddenNavKeys().size).toBe(0)
    expect(() => setNavKeyHidden('import', true)).not.toThrow()
  })

  it('drops hidden plain links from the nav but never a group or the requester nav', () => {
    const keys = (entries: { key: string }[]) => entries.map(e => e.key)
    expect(keys(navGroupsFor(false, false))).toEqual(['dashboard', 'library', 'activity', 'import', 'calendar', 'discover'])
    const hidden = new Set(['dashboard', 'calendar', 'library', 'activity'])
    expect(keys(navGroupsFor(true, false, hidden))).toEqual(['library', 'activity', 'import', 'discover'])
    expect(keys(navGroupsFor(false, true, hidden))).toEqual(['requesterLibrary', 'request', 'myRequests'])
  })
})
