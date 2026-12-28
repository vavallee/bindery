import { describe, it, expect, beforeEach } from 'vitest'
import { DEFAULT_DRAFT, MAX_FIELD_LENGTH, isPristine, loadClientDraft, saveClientDraft, storableField } from './clientDraft'
import { clearAllDrafts, draftOwner, unlockDrafts } from '../../util/draftStorage'

beforeEach(() => { unlockDrafts('user:admin'); sessionStorage.clear() })

describe('storableField', () => {
  it.each([
    'nas.local', 'nas.local:8080', 'http://nas.local:8080/sab', 'https://[::1]:8080/x', '192.168.1.4',
    'HTTPS://NAS.local:9/x', '[fe80::1]', 'media_sabnzbd_1', 'sab_nzbd:8080', 'http://media_sabnzbd_1:8080/sab', '[fe80::1%eth0]', 'http://[fe80::1%eth0]:8080/x', '[fe80::1%br-lan_0.2]', '[::ffff:192.168.1.4]:80', 'sab-1.lan/a/b_c~d/%20/', 'http://h/', 'h:1', 'h:65535',
  ])('keeps the plain address %j in host and url base', v => {
    expect(storableField('host', v)).toBe(v)
    expect(storableField('urlBase', v)).toBe(v)
  })

  it.each(['/sabnzbd', 'sab/api', 'my_sab', '/', '~sab'])('keeps the bare path %j in url base only', v => {
    expect(storableField('urlBase', v)).toBe(v)
  })

  it.each(['/sabnzbd', 'my~sab', '~sab', '//h', 'sab%20x'])('does not take the bare path %j for a host', v => {
    expect(storableField('host', v)).toBe('')
  })

  it('trims an address before testing and storing it', () => {
    expect(storableField('host', '  nas.local:8080 ')).toBe('nas.local:8080')
  })

  it.each([
    ['userinfo', 'http://u:p@h'],
    ['a lone @', 'my@host'],
    ['a half typed login', 'http://admin:hunter2'],
    ['a port that is not digits', 'admin:hunter2'],
    ['a port of six digits', 'h:123456'],
    ['an empty port', 'h:'],
    ['a query', 'h/api?apikey=abc'],
    ['a fragment', 'h#x'],
    ['a backslash', 'h\\x'],
    ['a space inside', 'h x'],
    ['a newline', 'h\nost'],
    ['a second scheme', 'http://http://h'],
    ['another scheme', 'ftp://h'],
    ['a scheme with one slash', 'http:/h'],
    ['a colon in the path', 'h/a:b'],
    ['an unclosed bracket', '[::1'],
    ['a zone id outside brackets', 'fe80::1%eth0'],
    ['an empty zone id', '[fe80::1%]'],
    ['two zone ids', '[fe80::1%a%b]'],
    ['an @ in the zone id', '[fe80::1%u:p@h]'],
    ['a colon in the zone id', '[fe80::1%admin:hunter2]'],
    ['a slash in the zone id', '[fe80::1%a/b]'],
    ['a zone id with nothing before it', '[%eth0]'],
    ['underscores and a login', 'my_user:hunter2@nas_1'],
    ['a non ASCII letter', 'näs.local'],
    ['a Kelvin sign for a k', 'nas.loca\u212a'],
    ['a full width digit port', 'h:\uff11'],
  ])('stores nothing for a host or url base with %s', (_n, v) => {
    expect(storableField('host', v)).toBe('')
    expect(storableField('urlBase', v)).toBe('')
  })

  it.each(['name', 'category', 'categoryAudiobook', 'pathRemap'] as const)('keeps ordinary text in %s and drops @, scheme, ? and #', k => {
    for (const v of ['My SABnzbd (böx)', '/downloads:/mnt/media', 'C:\\dl:/mnt/dl', 'books & audio']) expect(storableField(k, v)).toBe(v)
    for (const v of ['me@work', 'see http://h/x', 'smb://nas/share', 'books?apikey=abc', 'a#b', 'a\tb', 'a\u0000b', 'a\u0085b']) expect(storableField(k, v)).toBe('')
  })

  it.each(['port', 'priority'] as const)('keeps only digits in %s', k => {
    expect(storableField(k, '8080')).toBe('8080')
    expect(storableField(k, '')).toBe('')
    for (const v of ['80a', '-1', '8 0', '1e3', '\uff11']) expect(storableField(k, v)).toBe('')
  })

  it.each(['name', 'host', 'port', 'urlBase', 'category', 'categoryAudiobook', 'priority', 'pathRemap'] as const)('drops a %s longer than the cap', k => {
    expect(storableField(k, '1'.repeat(MAX_FIELD_LENGTH))).toBe('1'.repeat(MAX_FIELD_LENGTH))
    expect(storableField(k, '1'.repeat(MAX_FIELD_LENGTH + 1))).toBe('')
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
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h' }, draftOwner())
    expect(loadClientDraft()).toBeNull()
    unlockDrafts('user:admin')
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h' }, draftOwner())
    expect(loadClientDraft()?.host).toBe('h')
  })

  it('writes nothing for a form opened under another owner, or under none', () => {
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h' }, 'user:alice')
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h' }, null)
    expect(sessionStorage.getItem('bindery.draft.downloadClient.add')).toBeNull()
    // Not even a removal: a fresh form from the previous owner leaves the
    // current owner's draft alone.
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'mine' }, 'user:admin')
    saveClientDraft({ ...DEFAULT_DRAFT }, 'user:alice')
    expect(loadClientDraft()?.host).toBe('mine')
  })

  it('removes the key when the allowlist leaves nothing but a fresh form', () => {
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h' }, draftOwner())
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'u:p@h' }, draftOwner())
    expect(sessionStorage.getItem('bindery.draft.downloadClient.add')).toBeNull()
  })

  it('applies the allowlist again on load', () => {
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'h', category: 'x' }, draftOwner())
    const o = JSON.parse(sessionStorage.getItem('bindery.draft.downloadClient.add') as string)
    sessionStorage.setItem('bindery.draft.downloadClient.add', JSON.stringify({ ...o, host: 'u:p@h', category: 'c'.repeat(301), port: 'x' }))
    expect(loadClientDraft()).toMatchObject({ host: '', category: '', port: '' })
  })
})
