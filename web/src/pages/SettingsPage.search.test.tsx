import { describe, it, expect, vi, beforeEach } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import SettingsPage from './SettingsPage'
import { api } from '../api/client'
import en from '../i18n/locales/en.json'
import { HEADINGS } from './settings/settingsSearchIndex'

// Settings search (#3059): finds a tab, a section heading or a setting key and
// jumps there. The i18n mock resolves keys against the real en.json (and an
// optional override map standing in for another locale), so the test sees the
// strings a user sees rather than raw keys.
const state = vi.hoisted(() => ({ isAdmin: true, overrides: {} as Record<string, string> }))

vi.mock('../auth/AuthContext', () => ({
  useAuth: () => ({ isAdmin: state.isAdmin, status: { authenticated: true, role: state.isAdmin ? 'admin' : 'user' } }),
}))
vi.mock('react-i18next', async () => {
  const en = (await import('../i18n/locales/en.json')).default as Record<string, unknown>
  const lookup = (key: string): string | undefined => {
    if (state.overrides[key]) return state.overrides[key]
    const v = key.split('.').reduce<unknown>((o, k) => (o as Record<string, unknown> | undefined)?.[k], en)
    return typeof v === 'string' ? v : undefined
  }
  const t = (key: string, opts?: unknown) => {
    const fallback = typeof opts === 'string' ? opts : undefined
    if (opts && typeof opts === 'object') {
      const vars = opts as Record<string, unknown>
      const base = 'count' in vars ? lookup(`${key}_${vars.count === 1 ? 'one' : 'other'}`) : lookup(key)
      return (base ?? key).replace(/\{\{(\w+)\}\}/g, (_m, k) => String(vars[k]))
    }
    return lookup(key) ?? fallback ?? key
  }
  const value = { t, i18n: { changeLanguage: vi.fn() } }
  return { useTranslation: () => value }
})
vi.mock('../api/client', async importOriginal => {
  const actual = await importOriginal<typeof import('../api/client')>()
  return {
    ...actual,
    api: {
      ...actual.api,
      listIndexers: vi.fn().mockResolvedValue([]),
      listDownloadClients: vi.fn().mockResolvedValue([]),
      listProwlarr: vi.fn().mockResolvedValue([]),
      listSettingDescriptors: vi.fn(),
    },
  }
})
vi.mock('../components/ProtocolMismatchWarning', () => ({ default: () => null }))

// The real General tab hides import.mode from non admins; this stub renders it
// anyway, so only the page's own adminOnly guard keeps a deep link off it.
vi.mock('./settings/GeneralTab', () => ({
  default: () => <div><p>general tab</p><div id="import.mode"><input aria-label="import mode" /></div></div>,
}))
// The File Naming, Storage and Schedules tabs were sections of General (#3990).
vi.mock('./settings/NamingTab', () => ({
  default: () => <div><p>naming tab</p><div id="import.mode"><input aria-label="import mode" /></div></div>,
}))
vi.mock('./settings/StorageTab', () => ({ default: () => <p>storage tab</p> }))
vi.mock('./settings/SchedulesTab', () => ({ default: () => <p>schedules tab</p> }))
vi.mock('./settings/AboutTab', () => ({ default: () => <p>about tab</p> }))
vi.mock('./settings/IndexersTab', () => ({ default: () => <p>indexers tab</p> }))
vi.mock('./settings/ClientsTab', () => ({ default: () => <p>clients tab</p> }))
vi.mock('./settings/NotificationsTab', () => ({ default: () => <p>notifications tab</p> }))
vi.mock('./settings/QualityTab', () => ({ default: () => <p>quality tab</p> }))
// Stands in for the tab's anchored field wrappers, rendering late like a tab
// that fetches first.
vi.mock('./settings/MetadataTab', async () => {
  const { useEffect, useState } = await import('react')
  return {
    default: function MetadataStub() {
      const [ready, setReady] = useState(false)
      useEffect(() => { const id = setTimeout(() => setReady(true), 30); return () => clearTimeout(id) }, [])
      return (
        <div>
          <p>metadata tab</p>
          {ready && (
            <div id="metadata.primary_provider">
              <label htmlFor="provider-select">provider</label>
              <select id="provider-select"><option>openlibrary</option></select>
            </div>
          )}
          {ready && <div id="autoGrab.enabled"><button type="button">auto grab</button></div>}
        </div>
      )
    },
  }
})
vi.mock('./settings/RootFoldersTab', () => ({ default: () => <p>rootfolders tab</p> }))
vi.mock('./settings/CalibreTab', () => ({ default: () => <p>calibre tab</p> }))
vi.mock('./settings/ABSTab', () => ({ default: () => <p>abs tab</p> }))
vi.mock('./settings/GrimmoryTab', () => ({ default: () => <p>grimmory tab</p> }))
vi.mock('./settings/ApiKeysTab', () => ({ default: () => <p>api keys tab</p> }))
vi.mock('./settings/ImportTab', () => ({ default: () => <p>import tab</p> }))
vi.mock('./settings/BlocklistTab', () => ({ default: () => <p>blocklist tab</p> }))
vi.mock('./settings/AdvancedTab', () => ({ default: () => <p>advanced tab</p> }))
// The Logs stub renders its Telemetry heading late, as the real tab does after
// its first fetch, so the scroll has to wait for it.
vi.mock('./settings/LogsTab', async () => {
  const { useEffect, useState } = await import('react')
  return {
    default: function LogsStub() {
      const [ready, setReady] = useState(false)
      const [rows, setRows] = useState(false)
      useEffect(() => { const id = setTimeout(() => setReady(true), 30); return () => clearTimeout(id) }, [])
      // The log table arrives after the heading and pushes it down the page.
      useEffect(() => { const id = setTimeout(() => setRows(true), 80); return () => clearTimeout(id) }, [])
      return <div><p>logs tab</p>{rows && <p>log rows</p>}{ready && <h3>{'  Usage Telemetry  '}</h3>}</div>
    },
  }
})

function Where() {
  const l = useLocation()
  return <output data-testid="where">{l.search + l.hash}</output>
}

function renderSettings(entry = '/settings') {
  return render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes><Route path="/settings" element={<SettingsPage />} /></Routes>
      <Where />
    </MemoryRouter>,
  )
}

const box = () => screen.getByRole('combobox', { name: 'Find a setting, tab or section' })
const type = (text: string) => {
  fireEvent.focus(box())
  fireEvent.change(box(), { target: { value: text } })
}
const status = () => document.querySelector('p[role="status"]') as HTMLElement
const optionNames = () => screen.queryAllByRole('option').map(o => o.textContent)

beforeEach(() => {
  state.isAdmin = true
  state.overrides = {}
  vi.mocked(api.listSettingDescriptors).mockResolvedValue([
    { key: 'search.wanted_interval', state: 'active' },
    { key: 'legacy.dead_key', state: 'inert' },
  ] as never)
})

describe('Settings search', () => {
  it('jumps to a tab by its name with Enter on the first result', async () => {
    renderSettings()
    type('blocklist')
    expect(optionNames()[0]).toBe('Blocklist') // later rows are fields whose help text mentions it
    fireEvent.keyDown(box(), { key: 'Enter' })
    expect(await screen.findByText('blocklist tab')).toBeInTheDocument()
    expect(screen.getByTestId('where')).toHaveTextContent('tab=blocklist')
    expect(box()).toHaveValue('')
  })

  it('finds a section heading, switches to its tab and focuses the heading once it renders', async () => {
    renderSettings()
    type('telemetry')
    expect(optionNames()[0]).toBe('Usage TelemetryLogs')
    fireEvent.keyDown(box(), { key: 'Enter' })
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('tab=logs'))
    const heading = await screen.findByRole('heading', { name: 'Usage Telemetry' })
    await waitFor(() => expect(heading).toHaveFocus())
  })

  it('matches a heading in the active language, not just English', () => {
    state.overrides = { 'settings.general.fileNaming': 'Dateibenennung' }
    renderSettings()
    type('dateiben')
    expect(optionNames()).toEqual(['DateibenennungFile Naming'])
    type('file naming')
    expect(optionNames()).not.toContain('File namingFile Naming')
  })

  it('finds an active setting key and opens Advanced, ignoring inert keys', async () => {
    renderSettings()
    fireEvent.focus(box())
    await waitFor(() => expect(api.listSettingDescriptors).toHaveBeenCalledTimes(1))
    type('wanted_int')
    await waitFor(() => expect(optionNames()).toEqual(['search.wanted_intervalAdvanced']))
    type('dead_key')
    expect(optionNames()).toEqual([])
    type('wanted_int')
    fireEvent.keyDown(box(), { key: 'Enter' })
    expect(await screen.findByText('advanced tab')).toBeInTheDocument()
  })

  it('moves with the arrow keys, exposes the active option and announces the count', () => {
    renderSettings()
    type('log')
    const options = screen.getAllByRole('option')
    expect(options.length).toBeGreaterThan(1)
    expect(box()).toHaveAttribute('aria-activedescendant', options[0].id)
    fireEvent.keyDown(box(), { key: 'ArrowDown' })
    expect(box()).toHaveAttribute('aria-activedescendant', options[1].id)
    expect(options[1]).toHaveAttribute('aria-selected', 'true')
    expect(status()).toHaveTextContent(/\d+ results/)
  })

  it('clears with Escape and says when nothing matches', () => {
    renderSettings()
    type('zzzz')
    expect(status()).toHaveTextContent('No matching tab or section')
    fireEvent.keyDown(box(), { key: 'Escape' })
    expect(box()).toHaveValue('')
    expect(status()).toHaveTextContent('')
  })

  it('focuses the box on / unless typing in a field', () => {
    renderSettings()
    fireEvent.keyDown(document.body, { key: '/' })
    expect(box()).toHaveFocus()
  })

  describe('field results (#3059)', () => {
    it('finds a field by its label and lands on it, highlighted and focused, with the anchor in the URL', async () => {
      renderSettings()
      type('primary metadata')
      expect(optionNames()).toEqual(['Primary metadata providerMetadata Profiles'])
      fireEvent.keyDown(box(), { key: 'Enter' })
      await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('?tab=metadata#metadata.primary_provider'))
      const field = await waitFor(() => {
        const el = document.getElementById('metadata.primary_provider')
        expect(el).not.toBeNull()
        return el as HTMLElement
      })
      await waitFor(() => expect(field.querySelector('select')).toHaveFocus())
      expect(field).toHaveClass('ring-2')
    })

    it('removes the highlight after a moment', async () => {
      renderSettings('/settings#metadata.primary_provider')
      const field = await waitFor(() => {
        const el = document.getElementById('metadata.primary_provider')
        expect(el).toHaveClass('ring-2')
        return el as HTMLElement
      })
      await waitFor(() => expect(field).not.toHaveClass('ring-2'), { timeout: 4000 })
    }, 10000)

    it('finds a field by its setting key, once, even when the Advanced list also has the key', async () => {
      vi.mocked(api.listSettingDescriptors).mockResolvedValue([{ key: 'metadata.primary_provider', state: 'active' }] as never)
      renderSettings()
      fireEvent.focus(box())
      await waitFor(() => expect(api.listSettingDescriptors).toHaveBeenCalledTimes(1))
      type('metadata.primary')
      await waitFor(() => expect(optionNames()).toEqual(['Primary metadata providerMetadata Profiles']))
    })

    it('finds a field by its help text', () => {
      renderSettings()
      type('legal deposit')
      expect(optionNames()).toContain('Primary metadata providerMetadata Profiles')
      type('ab') // too short to search help text
      expect(optionNames().every(n => !n?.startsWith('Primary metadata provider'))).toBe(true)
    })

    it('matches a field label in the active language', () => {
      state.overrides = { 'settings.general.metadataProviderLabel': 'Primärer Metadatenanbieter' }
      renderSettings()
      type('metadatenanb')
      expect(optionNames()).toEqual(['Primärer MetadatenanbieterMetadata Profiles'])
      type('primary metadata')
      expect(optionNames().some(n => n?.startsWith('Primärer'))).toBe(false)
    })

    it('opens the field a URL hash names, on the tab it lives on', async () => {
      renderSettings('/settings#metadata.primary_provider')
      expect(await screen.findByText('metadata tab')).toBeInTheDocument()
      await waitFor(() => expect(document.getElementById('metadata.primary_provider')).toHaveClass('ring-2'))
    })

    it('moves the ring when a second field is picked quickly, and clears both after the timeout', async () => {
      renderSettings()
      type('primary metadata')
      fireEvent.keyDown(box(), { key: 'Enter' })
      const a = await waitFor(() => {
        const el = document.getElementById('metadata.primary_provider')
        expect(el).toHaveClass('ring-2')
        return el as HTMLElement
      })
      type('autoGrab.enabled')
      fireEvent.keyDown(box(), { key: 'Enter' })
      const b = document.getElementById('autoGrab.enabled') as HTMLElement
      await waitFor(() => expect(b).toHaveClass('ring-2'))
      expect(a).not.toHaveClass('ring-2')
      await waitFor(() => expect(b).not.toHaveClass('ring-2'), { timeout: 4000 })
      expect(a).not.toHaveClass('ring-2')
    }, 10000)

    it('keeps the hash and corrects the tab when ?tab= disagrees with the field', async () => {
      renderSettings('/settings?tab=general#autoGrab.enabled')
      expect(await screen.findByText('metadata tab')).toBeInTheDocument()
      await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('?tab=metadata#autoGrab.enabled'))
      await waitFor(() => expect(document.getElementById('autoGrab.enabled')).toHaveClass('ring-2'))
    })

    it('sends an old General link for a moved setting to its new tab and keeps the hash (#3990)', async () => {
      renderSettings('/settings?tab=general#import.mode')
      expect(await screen.findByText('naming tab')).toBeInTheDocument()
      await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('?tab=naming#import.mode'))
      await waitFor(() => expect(document.getElementById('import.mode')).toHaveClass('ring-2'))
    })

    it('marks the open settings page with aria-current (#3990)', async () => {
      renderSettings('/settings?tab=storage')
      expect(await screen.findByText('storage tab')).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'Storage' })).toHaveAttribute('aria-current', 'page')
      expect(screen.getByRole('link', { name: 'General' })).not.toHaveAttribute('aria-current')
    })

    it('does not land a non admin on an admin only field of a tab they can open', async () => {
      state.isAdmin = false
      renderSettings('/settings#import.mode')
      const field = await waitFor(() => {
        const el = document.getElementById('import.mode')
        expect(el).not.toBeNull()
        return el as HTMLElement
      })
      await new Promise(r => setTimeout(r, 100))
      expect(field).not.toHaveClass('ring-2')
      expect(field.querySelector('input')).not.toHaveFocus()
    })

    it('ignores a hash that is not a field', async () => {
      renderSettings('/settings#nothing-here')
      expect(await screen.findByText('general tab')).toBeInTheDocument()
      expect(screen.queryByText('metadata tab')).toBeNull()
    })

    it('gives a non admin no results from admin tabs or admin only settings, and ignores their deep links', async () => {
      state.isAdmin = false
      renderSettings('/settings#metadata.primary_provider')
      expect(await screen.findByText('general tab')).toBeInTheDocument()
      expect(screen.queryByText('metadata tab')).toBeNull()
      for (const q of ['primary metadata', 'metadata.primary_provider', 'import mode', 'telemetry', 'calibre.library_path', 'rejectWords', 'wikidata']) {
        type(q)
        expect(optionNames(), q).toEqual([])
      }
    })
  })

  it('never offers admin tabs, headings or keys to a non admin', () => {
    state.isAdmin = false
    renderSettings()
    type('telemetry')
    expect(optionNames()).toEqual([])
    type('blocklist')
    expect(optionNames()).toEqual([])
    type('appearance')
    expect(optionNames()).toEqual(['AppearanceGeneral'])
    type('security')
    expect(optionNames()).toEqual(['SecurityGeneral'])
    fireEvent.focus(box())
    expect(api.listSettingDescriptors).not.toHaveBeenCalled()
  })

  // GeneralTab renders everything from File Naming down inside an isAdmin
  // block, so offering those headings to a non admin is a dead end.
  it('does not offer a non admin the General sections that tab hides from them', () => {
    // Written out by hand: deriving it from the adminOnly flags would let a
    // dropped flag remove its own entry from the test. These are the sections
    // GeneralTab renders inside its isAdmin block.
    const ADMIN_ONLY = [
      'settings.general.fileNaming', 'settings.general.downloads', 'settings.general.storage', 'settings.general.dbCheck', 'settings.general.forgetMissing',
      'settings.general.library', 'settings.general.search', 'settings.general.hardcoverSync',
      'settings.general.libraryScan', 'settings.general.discovery', 'settings.general.seriesCheck', 'settings.general.defaultLibraryLocation',
    ]
    const EVERYONE = ['settings.general.appearance']
    expect(HEADINGS.filter(h => h.adminOnly).map(h => h.key)).toEqual(ADMIN_ONLY)
    const text = (k: string) => k.split('.').reduce<unknown>((o, p) => (o as Record<string, unknown>)[p], en) as string
    const general = [...ADMIN_ONLY, ...EVERYONE]
    state.isAdmin = false
    renderSettings()
    for (const k of general) {
      type(text(k))
      const offered = optionNames().some(n => n?.startsWith(text(k)))
      expect(offered, k).toBe(EVERYONE.includes(k))
    }
    cleanup()
    state.isAdmin = true
    renderSettings()
    for (const k of general) {
      type(text(k))
      expect(optionNames().some(n => n?.startsWith(text(k))), k).toBe(true)
    }
  })

  it('closes the list on blur and reopens it on focus, but a click on a result still picks', async () => {
    renderSettings()
    fireEvent.focus(box())
    type('log')
    expect(optionNames().length).toBeGreaterThan(0)
    fireEvent.blur(box())
    expect(optionNames()).toEqual([])
    expect(box()).toHaveAttribute('aria-expanded', 'false')
    fireEvent.focus(box())
    const options = screen.getAllByRole('option')
    // mousedown must not move focus off the input, or blur would hide the
    // option before the click lands.
    expect(fireEvent.mouseDown(options[0])).toBe(false)
    // Nor may a mouse down on the list's own box (scrollbar, padding) or the
    // note under it; those are outside the rows.
    expect(fireEvent.mouseDown(screen.getByRole('listbox'))).toBe(false)
    expect(fireEvent.mouseDown(screen.getByRole('listbox').parentElement as HTMLElement)).toBe(false)
    fireEvent.click(options[0])
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('tab=logs'))
  })

  // Chromium makes a scrollable container keyboard focusable. With 8 results
  // the list scrolls, so Tab from the input would land on the list, blur the
  // input, hide the list and drop focus to the body: one Tab press lost.
  it('keeps the scrollable result list out of the Tab order', () => {
    renderSettings()
    type('e')
    expect(screen.getAllByRole('option')).toHaveLength(8)
    expect(screen.getByRole('listbox')).toHaveAttribute('tabindex', '-1')
  })

  it('wires aria-expanded and aria-controls to the listbox', () => {
    renderSettings()
    expect(box()).toHaveAttribute('aria-expanded', 'false')
    fireEvent.focus(box())
    type('log')
    expect(box()).toHaveAttribute('aria-expanded', 'true')
    expect(box().getAttribute('aria-controls')).toBe(screen.getByRole('listbox').id)
  })

  it('wraps the arrow keys in both directions and Enter picks the active option, not the first', async () => {
    renderSettings()
    fireEvent.focus(box())
    type('hardcover')
    const options = screen.getAllByRole('option')
    const last = options[options.length - 1]
    fireEvent.keyDown(box(), { key: 'ArrowUp' })
    expect(box()).toHaveAttribute('aria-activedescendant', last.id)
    fireEvent.keyDown(box(), { key: 'ArrowDown' })
    expect(box()).toHaveAttribute('aria-activedescendant', options[0].id)
    fireEvent.keyDown(box(), { key: 'ArrowDown' })
    expect(options[1]).toHaveAttribute('aria-selected', 'true')
    expect(options[0]).toHaveAttribute('aria-selected', 'false')
    expect(options[0].textContent).toBe('Hardcover list syncSchedules')
    expect(options[1].textContent).toMatch(/Import/)
    fireEvent.keyDown(box(), { key: 'Enter' })
    await waitFor(() => expect(screen.getByTestId('where')).toHaveTextContent('tab=import'))
  })

  it('matches across repeated spaces and scrolls the picked heading into view', async () => {
    const scroll = vi.fn()
    Element.prototype.scrollIntoView = scroll
    renderSettings()
    type('usage    telemetry')
    expect(optionNames()[0]).toBe('Usage TelemetryLogs')
    fireEvent.keyDown(box(), { key: 'Enter' })
    const heading = await screen.findByRole('heading', { name: 'Usage Telemetry' })
    await waitFor(() => expect(scroll).toHaveBeenCalledTimes(1))
    expect(scroll.mock.contexts[0]).toBe(heading)
  })

  it('scrolls the heading into view again when the tab grows after it landed', async () => {
    const scroll = vi.fn()
    Element.prototype.scrollIntoView = scroll
    renderSettings()
    type('telemetry')
    fireEvent.keyDown(box(), { key: 'Enter' })
    const heading = await screen.findByRole('heading', { name: 'Usage Telemetry' })
    await screen.findByText('log rows')
    await waitFor(() => expect(scroll.mock.calls.length).toBeGreaterThanOrEqual(2))
    expect(scroll.mock.contexts.every(c => c === heading)).toBe(true)
  })

  it('stops re-scrolling once the person scrolls themselves', async () => {
    const scroll = vi.fn()
    Element.prototype.scrollIntoView = scroll
    renderSettings()
    type('telemetry')
    fireEvent.keyDown(box(), { key: 'Enter' })
    await screen.findByRole('heading', { name: 'Usage Telemetry' })
    await waitFor(() => expect(scroll).toHaveBeenCalledTimes(1))
    fireEvent.wheel(window)
    await screen.findByText('log rows')
    expect(scroll).toHaveBeenCalledTimes(1)
  })

  it('says when more results matched than are shown', () => {
    renderSettings()
    fireEvent.focus(box())
    type('e')
    expect(optionNames()).toHaveLength(8)
    expect(screen.getByText(/^Showing 8 of \d+/)).toBeInTheDocument()
    expect(status()).toHaveTextContent(/results, showing the first 8/)
  })

  it('retries loading setting keys after a failed fetch', async () => {
    vi.mocked(api.listSettingDescriptors).mockRejectedValueOnce(new Error('boom'))
    renderSettings()
    fireEvent.focus(box())
    await waitFor(() => expect(api.listSettingDescriptors).toHaveBeenCalledTimes(1))
    await Promise.resolve()
    fireEvent.blur(box())
    fireEvent.focus(box())
    await waitFor(() => expect(api.listSettingDescriptors).toHaveBeenCalledTimes(2))
    fireEvent.blur(box())
    fireEvent.focus(box())
    expect(api.listSettingDescriptors).toHaveBeenCalledTimes(2)
  })

  it('keeps the list open for a mouse down on the more results note', () => {
    renderSettings()
    type('e')
    const note = screen.getByText(/^Showing 8 of \d+/)
    expect(fireEvent.mouseDown(note)).toBe(false)
  })

  it('goes back to the first result when the query changes', () => {
    renderSettings()
    type('hardcover')
    fireEvent.keyDown(box(), { key: 'ArrowDown' })
    expect(screen.getAllByRole('option')[1]).toHaveAttribute('aria-selected', 'true')
    type('hardcove')
    const options = screen.getAllByRole('option')
    expect(options[0]).toHaveAttribute('aria-selected', 'true')
    expect(box()).toHaveAttribute('aria-activedescendant', options[0].id)
  })

  it('marks the active row with more than colour and keeps every row tall enough to tap', () => {
    renderSettings()
    type('hardcover')
    const [first, second] = screen.getAllByRole('option')
    for (const row of [first, second]) expect(row).toHaveClass('min-h-11', 'border-l-4')
    expect(first).toHaveClass('border-accent-ring', 'forced-colors:outline')
    expect(second).toHaveClass('border-transparent')
    expect(second).not.toHaveClass('forced-colors:outline')
  })

  describe('the / shortcut', () => {
    it.each([
      ['ctrl', { ctrlKey: true }],
      ['meta', { metaKey: true }],
      ['alt', { altKey: true }],
      ['key repeat', { repeat: true }],
      ['IME composition', { isComposing: true }],
    ])('ignores %s', (_n, init) => {
      renderSettings()
      fireEvent.keyDown(document.body, { key: '/', ...init })
      expect(box()).not.toHaveFocus()
    })

    it('takes the slash for itself: focuses the box and stops the key reaching the page', () => {
      renderSettings()
      expect(fireEvent.keyDown(document.body, { key: '/' })).toBe(false)
      expect(box()).toHaveFocus()
    })

    it.each(['textarea', 'select'])('ignores a %s target and leaves the key alone', tag => {
      renderSettings()
      const other = document.createElement(tag)
      document.body.appendChild(other)
      expect(fireEvent.keyDown(other, { key: '/' })).toBe(true)
      expect(box()).not.toHaveFocus()
      other.remove()
    })

    it('ignores a form field target', () => {
      renderSettings()
      const other = document.createElement('input')
      document.body.appendChild(other)
      fireEvent.keyDown(other, { key: '/' })
      expect(box()).not.toHaveFocus()
      other.remove()
    })

    it('ignores a contenteditable target', () => {
      renderSettings()
      const div = document.createElement('div')
      div.setAttribute('contenteditable', 'true')
      document.body.appendChild(div)
      fireEvent.keyDown(div, { key: '/' })
      expect(box()).not.toHaveFocus()
      div.remove()
    })

    it.each([['role', 'role', 'dialog'], ['aria-modal', 'aria-modal', 'true']])('ignores a target inside a modal (%s)', (_n, attr, val) => {
      renderSettings()
      const modal = document.createElement('div')
      modal.setAttribute(attr, val)
      const btn = document.createElement('button')
      modal.appendChild(btn)
      document.body.appendChild(modal)
      fireEvent.keyDown(btn, { key: '/' })
      expect(box()).not.toHaveFocus()
      modal.remove()
    })
  })
})
