import { describe, it, expect, beforeEach } from 'vitest'
import { DEFAULT_DRAFT, loadClientDraft, saveClientDraft, type ClientDraft } from './clientDraft'
import { draftOwner, unlockDrafts } from '../../util/draftStorage'

// Negative cases from the v1.58.1 web security review (#4737). Everything goes
// through saveClientDraft and the raw stored JSON, the way the form does.

const KEY = 'bindery.draft.downloadClient.add'
const PW = 'S3cr3tPw'
const FIELDS = ['name', 'host', 'port', 'urlBase', 'category', 'categoryAudiobook', 'priority', 'pathRemap'] as const
const FREE_TEXT = ['name', 'category', 'categoryAudiobook', 'pathRemap'] as const

beforeEach(() => { sessionStorage.clear(); unlockDrafts('user:alice') })

// Stored JSON after saving a draft with one field set. The category differs
// from the default too, so a draft is always written.
function storedWith(field: (typeof FIELDS)[number], value: string): string {
  const d: ClientDraft = { ...DEFAULT_DRAFT, category: 'kept', categoryAudiobook: 'kept2', [field]: value }
  saveClientDraft(d, draftOwner())
  const raw = sessionStorage.getItem(KEY)
  expect(raw).not.toBeNull()
  return raw as string
}

// Each of these carries the password next to something that marks it as a
// login or an API URL.
const LEAKS = [
  // Finding 2: userinfo where the old parser did not expect the authority.
  'admin:12/S3cr3tPw@nas.local',
  'admin:2024#S3cr3tPw@nas.local',
  'admin:1?S3cr3tPw@nas.local',
  'http://admin:/S3cr3tPw@nas.local',
  'http://admin:#S3cr3tPw@nas.local',
  'http://admin:99\\S3cr3tPw@nas.local',
  'admin/x:S3cr3tPw@nas.local',
  'http://http://admin:S3cr3tPw@nas.local:8080/sab',
  '1http://admin:S3cr3tPw@nas.local',
  'http//admin:S3cr3tPw@nas.local',
  'http;//admin:S3cr3tPw@nas.local',
  '///admin:S3cr3tPw@nas.local',
  '\\\\admin:S3cr3tPw@nas.local',
  '/admin:S3cr3tPw@nas.local',
  '\\admin:S3cr3tPw@nas.local',
  'localhost:8080/admin:S3cr3tPw@x',
  'nas.local/x admin:S3cr3tPw@y',
  'admin:pa/ssS3cr3tPw@nas.local',
  'admin:7pa/ssS3cr3tPw@nas.local',
  'http://admin:7/kQS3cr3tPw@sab.lan:8080',
  // Finding 3, with a scheme: typed up to just before the "@".
  'http://admin:S3cr3tPw',
  'https://admin:S3cr3tPw',
  // Finding 4: free text shapes.
  'admin:S3cr3tPw@nas.local',
  'user:S3cr3tPw@nas:/share',
  '//admin:S3cr3tPw@nas/share',
  '\\\\admin:S3cr3tPw@nas\\share',
  'http://admin:pa/ssS3cr3tPw@nas.local',
  'smb://admin:12/S3cr3tPw@nas/share',
  'http://admin:pa ssS3cr3tPw@nas.local',
  'http://admin:pa\tssS3cr3tPw@nas.local',
  'http://admin:pa?ssS3cr3tPw@nas.local',
  'http://admin:pa#ssS3cr3tPw@nas.local',
  'http:/admin:S3cr3tPw@nas.local',
  'http:\\\\admin:S3cr3tPw@nas.local',
  'books?apikey=S3cr3tPw',
  'nfs://nas/x;user=admin;pw=S3cr3tPw',
  // Finding 5: API URLs.
  'nas.local/sabnzbd/api?apikey=S3cr3tPw&mode=x',
  'http://nas.local/?u=admin&p=S3cr3tPw',
  'nas.local#S3cr3tPw',
  // The plain shapes, and a few more.
  'http://admin:S3cr3tPw@nas.local:8080/sab',
  'HTTP://admin:S3cr3tPw@nas.local',
  'see http://admin:S3cr3tPw@nas.local/x',
  'http://admin:S3cr3tPw@[::1]:8080',
  'admin@S3cr3tPw',
  'S3cr3tPw@nas.local',
  ' http://admin:S3cr3tPw@nas.local ',
  'http://admin:S3cr3tPw@nas.local\n',
  'nas.local:8080@S3cr3tPw',
  'http://nas.local:8080/sab\u0000S3cr3tPw@x',
  // Underscores and IPv6 zone ids are allowed in a host; a login is still not.
  'my_admin:S3cr3tPw@media_sabnzbd_1',
  'http://my_admin:S3cr3tPw@media_sabnzbd_1:8080',
  'http://my_admin:S3cr3tPw',
  '[fe80::1%admin:S3cr3tPw@nas]',
  'http://[fe80::1%eth0]:8080/x?p=S3cr3tPw',
  'http://admin:S3cr3tPw@[fe80::1%eth0]:8080',
  '[fe80::1%eth0%admin:S3cr3tPw@x]',
  'admin_S3cr3tPw@nas',
]

describe('a login or API URL typed into any text field is not stored', () => {
  it('covers at least 40 inputs, each carrying the password', () => {
    expect(LEAKS.length).toBeGreaterThanOrEqual(40)
    for (const v of LEAKS) expect(v).toContain(PW)
  })

  describe.each(FIELDS)('in %s', field => {
    it.each(LEAKS)('%j', input => {
      expect(storedWith(field, input)).not.toContain(PW)
    })
  })

  // Finding 3 without a scheme. In host and URL base what follows the colon
  // must be a port, so it is not stored.
  it.each(['host', 'urlBase', 'port', 'priority'] as const)('a login with no @ yet typed into %s is not stored', field => {
    for (const v of ['admin:S3cr3tPw', 'my_admin:S3cr3tPw', '[fe80::1%eth0]:S3cr3tPw', '[fe80::1%admin:S3cr3tPw]', '[fe80::1%eth0:S3cr3tPw]']) {
      expect(storedWith(field, v)).not.toContain(PW)
    }
  })

  // Known limit, stated so nobody reads the table above as covering it: free
  // text with a colon and nothing else ("C:\\dl:/mnt/dl", "Books: audio") is
  // ordinary, so word:word is kept there until the "@" is typed.
  it.each(FREE_TEXT)('word:word in %s is ordinary text and is kept', field => {
    expect(JSON.parse(storedWith(field, 'admin:S3cr3tPw'))[field]).toBe('admin:S3cr3tPw')
    expect(storedWith(field, 'admin:S3cr3tPw@')).not.toContain(PW)
  })
})

describe('plain addresses are kept unchanged', () => {
  it.each(['nas.local', 'nas.local:8080', 'http://nas.local:8080/sab', 'https://[::1]:8080/x', '192.168.1.4', 'media_sabnzbd_1', 'http://media_sabnzbd_1:8080/sab', '[fe80::1%eth0]', 'http://[fe80::1%eth0]:8080'])('%j', v => {
    expect(JSON.parse(storedWith('host', v)).host).toBe(v)
    expect(JSON.parse(storedWith('urlBase', v)).urlBase).toBe(v)
    expect(loadClientDraft()?.urlBase).toBe(v)
  })
})

describe('a query string is not stored', () => {
  it.each(['host', 'urlBase', 'category', 'name', 'pathRemap'] as const)('?apikey=abc in %s', field => {
    for (const v of ['?apikey=abc', 'nas.local/api?apikey=abc', 'books?apikey=abc']) {
      const raw = storedWith(field, v)
      expect(raw).not.toContain('apikey')
      expect(JSON.parse(raw)[field]).toBe('')
    }
  })
})

describe('long input', () => {
  it.each(FIELDS)('a 40,000 character %s saves in under 50 ms and is stored as ""', field => {
    // Letters with a scheme at the end: the worst case for a scan that
    // restarts at every character.
    const big = 'a'.repeat(40000)
    for (const v of [big, big + '://u:p@h', '1'.repeat(40000)]) {
      const d: ClientDraft = { ...DEFAULT_DRAFT, category: 'kept', categoryAudiobook: 'kept2', [field]: v }
      const t0 = performance.now()
      saveClientDraft(d, draftOwner())
      const ms = performance.now() - t0
      expect(ms).toBeLessThan(50)
      expect(JSON.parse(sessionStorage.getItem(KEY) as string)[field]).toBe('')
    }
  })

  it('40,000 characters in every text field at once saves in under 50 ms', () => {
    const big = 'a'.repeat(40000)
    const d: ClientDraft = { ...DEFAULT_DRAFT }
    for (const f of FIELDS) d[f] = big
    const t0 = performance.now()
    saveClientDraft(d, draftOwner())
    expect(performance.now() - t0).toBeLessThan(50)
    expect(sessionStorage.getItem(KEY) as string).not.toContain('aaaa')
  })
})

describe('the draft belongs to one user', () => {
  it('is not loaded for another user and the key is removed', () => {
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'alice-nas.lan', pathRemap: '/alice:/mnt' }, draftOwner())
    const raw = sessionStorage.getItem(KEY) as string
    expect(loadClientDraft()?.host).toBe('alice-nas.lan')

    // Bob's status arrives with no signed out status in between (proxy sign
    // in, or a sign out and in again in another tab).
    unlockDrafts('user:bob')
    expect(sessionStorage.getItem(KEY)).toBeNull()
    expect(loadClientDraft()).toBeNull()

    // The same after a reload, when nothing in memory remembers Alice and
    // only the stored draft names her.
    sessionStorage.setItem(KEY, raw)
    expect(loadClientDraft()).toBeNull()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('is loaded again for the same user', () => {
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'alice-nas.lan' }, draftOwner())
    unlockDrafts('user:alice')
    expect(loadClientDraft()?.host).toBe('alice-nas.lan')
  })

  it('keeps a user called anonymous apart from a tab with no user', () => {
    unlockDrafts('anonymous')
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'open.lan' }, draftOwner())
    const raw = sessionStorage.getItem(KEY) as string
    expect(loadClientDraft()?.host).toBe('open.lan')
    unlockDrafts('user:anonymous')
    sessionStorage.setItem(KEY, raw)
    expect(loadClientDraft()).toBeNull()
  })

  it('discards a draft with no owner', () => {
    saveClientDraft({ ...DEFAULT_DRAFT, host: 'alice-nas.lan' }, draftOwner())
    const o = JSON.parse(sessionStorage.getItem(KEY) as string)
    delete o.owner
    sessionStorage.setItem(KEY, JSON.stringify(o))
    expect(loadClientDraft()).toBeNull()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })

  it('discards a draft written by the previous version', () => {
    const v1 = { v: 1, type: 'sabnzbd', name: 'Old', host: 'old-host', port: '8080', useSSL: false, urlBase: '', category: 'books', categoryAudiobook: '', enabledForBooks: true, enabledForAudiobooks: true, priority: '0', pathRemap: '', removeOnImport: false }
    sessionStorage.setItem(KEY, JSON.stringify(v1))
    expect(loadClientDraft()).toBeNull()
    expect(sessionStorage.getItem(KEY)).toBeNull()
  })
})
