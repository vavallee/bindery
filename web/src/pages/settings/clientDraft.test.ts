import { describe, it, expect, beforeEach } from 'vitest'
import { DEFAULT_DRAFT, isPristine, loadClientDraft, sanitizeUrlish, saveClientDraft, stripSchemeUserinfo } from './clientDraft'
import { clearAllDrafts, unlockDrafts } from '../../util/draftStorage'

beforeEach(() => { unlockDrafts(); sessionStorage.clear() })

describe('sanitizeUrlish', () => {
  it.each([
    ['http://u:p@h', 'http://h'],
    ['//u:p@h', '//h'],
    ['HTTPS://u:p@H:9/x', 'HTTPS://H:9/x'],
    ['  http://u:p@h', '  http://h'],
    ['my@host', 'host'],
    ['u:p@h:8080', 'h:8080'],
    ['http://u%40x:p@h', 'http://h'],
    ['http://u:p@[::1]:8080', 'http://[::1]:8080'],
    ['u:p@[::1]', '[::1]'],
    ['http://a@b@h', 'http://h'],
    ['http:/u:pw@h', 'http:/h'],
    ['http:///u:pw@h', 'http:///h'],
    ['http:/\\u:pw@h', 'http:/\\h'],
    ['http://h/a?x=a@b', 'http://h/a?x=a@b'],
    ['http://h/@x', 'http://h/@x'],
    ['/sab@x', '/sab@x'],
    ['http://h:8080#a@b', 'http://h:8080#a@b'],
    ['plain-host', 'plain-host'],
  ])('%j becomes %j', (input, want) => {
    expect(sanitizeUrlish(input)).toBe(want)
  })

  it.each([
    ['control character', 'h\nost'],
    ['tab', 'u:p@h\tx'],
    ['space inside userinfo', 'u p@h'],
    ['slash inside userinfo', 'http://u:p/w@h'],
  ])('refuses to persist %s', (_n, input) => {
    expect(sanitizeUrlish(input)).toBe('')
  })
})

describe('stripSchemeUserinfo', () => {
  it('only touches a scheme://user:pass@ pattern', () => {
    expect(stripSchemeUserinfo('see http://u:p@h/x')).toBe('see http://h/x')
    expect(stripSchemeUserinfo('/mnt/@data')).toBe('/mnt/@data')
    expect(stripSchemeUserinfo('me@work books')).toBe('me@work books')
  })
})

describe('isPristine', () => {
  const base = DEFAULT_DRAFT
  it('treats a type change alone as pristine', () => {
    expect(isPristine({ ...base, type: 'qbittorrent', name: 'qBittorrent', port: '8080' })).toBe(true)
    expect(isPristine({ ...base, type: 'slskd', name: 'slskd', port: '5030' })).toBe(true)
  })
  it.each([
    ['port', { port: '9999' }],
    ['category', { category: 'audio' }],
    ['path remap', { pathRemap: '/a:/b' }],
    ['name', { name: 'Mine' }],
    ['host', { host: 'h' }],
    ['priority', { priority: '3' }],
  ])('keeps a %s-only draft', (_n, o) => {
    expect(isPristine({ ...base, ...o })).toBe(false)
  })
  it('compares against the selected type, not sabnzbd', () => {
    expect(isPristine({ ...base, type: 'nzbget', name: 'SABnzbd', port: '8080' })).toBe(false)
  })
})

describe('saveClientDraft', () => {
  it('is a no-op while locked and writes again after unlock', () => {
    clearAllDrafts()
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h' })
    expect(loadClientDraft()).toBeNull()
    unlockDrafts()
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h' })
    expect(loadClientDraft()?.host).toBe('h')
  })
})
