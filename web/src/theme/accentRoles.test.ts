import { describe, it, expect } from 'vitest'

// The accent preset (Settings, General, Appearance) promises to recolour
// primary buttons, links, selected items and focus rings. Before the tokens
// (#3994) all of those were raw emerald, and the move to tokens sent some of
// them to the success role, which never follows the accent: a link's hover,
// a selected row or pill, the Calendar's today marker. And a few text links
// used the separate link blue. These checks keep the link and selected roles
// on the accent tokens, while status colours (text-success for a done
// message, the In library badge) stay where they are.

const sources = import.meta.glob('../**/*.{ts,tsx}', { query: '?raw', import: 'default', eager: true }) as Record<string, string>

function code(source: string): string {
  return source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
}

function hits(pattern: RegExp): string[] {
  const out: string[] = []
  for (const [file, source] of Object.entries(sources)) {
    if (/\.test\.tsx?$/.test(file)) continue
    for (const m of code(source).matchAll(pattern)) out.push(`${file}: ${m[0]}`)
  }
  return out
}

describe('links and selected items follow the accent', () => {
  it('scans the source', () => {
    expect(Object.keys(sources).length).toBeGreaterThan(200)
  })

  // A colour that only appears on hover is a link or a control reacting to
  // the pointer; a status does not change when pointed at.
  it('no hover colour is the success green', () => {
    expect(hits(/(?<![\w-])(?:[a-z-]+:)*hover:text-success(?:-strong)?(?![\w-])/g)).toEqual([])
  })

  // text-accent-text is the link colour that follows the preset.
  it('no text link uses the fixed link blue', () => {
    expect(hits(/(?<![\w-])(?:[a-z-]+:)*text-link(?![\w-])/g)).toEqual([])
  })

  // Selected and active states that used the success tint or fill.
  it.each([
    ['pages/CalendarPage.tsx', "isToday ? 'bg-accent-fill text-on-fill'"],
    ['pages/CalendarPage.tsx', "isSelected ? 'bg-row-selected'"],
    ['components/SetupChecklist.tsx', "progress[step.key] ? 'bg-accent-text'"],
    ['components/FilterPopover.tsx', 'rounded-full bg-accent-fill text-on-fill'],
    ['components/import/BookPicker.tsx', "selectedId === b.id ? 'bg-row-selected'"],
    ['components/HardcoverSeriesLinkModal.tsx', "'border-accent-ring bg-row-selected'"],
    ['pages/AuthorDetailPage.tsx', "selected.has(book.id) ? 'bg-row-selected'"],
    ['pages/settings/ABSTab.tsx', "'border-accent-ring bg-row-selected"],
    ['pages/settings/MetadataTab.tsx', "'bg-row-selected border-accent-ring text-accent-text'"],
    ['pages/settings/NotificationsTab.tsx', "'bg-row-selected border-accent-ring text-accent-text'"],
    ['pages/settings/NamingTemplateField.tsx', 'hover:bg-accent-fill hover:border-accent-ring'],
    ['pages/WantedPage.tsx', "? 'bg-row-selected'"],
    ['components/AddSeriesBookModal.tsx', "? 'bg-row-selected ring-1 ring-accent-ring'"],
  ])('%s uses the accent for its selected or active state', (file, snippet) => {
    const source = sources[`../${file}`]
    expect(source, file).toBeDefined()
    expect(source).toContain(snippet)
  })

  // A class string chosen by a selected, checked, active, pressed or picked
  // condition is a selection, so its fill, border or ring is the accent. The
  // success marker reads as a status (Imported, Monitored) and stays fixed
  // under every preset, so a row tinted with it does not look selected under
  // the blue accent. Status badges keyed on a status value do not match.
  it('no selected, checked or active state is tinted with the success colour', () => {
    const selection = /[\w.]*(?:select|checked|active|pressed|picked|chosen)[\w.]*(?:\([^()]*\))?(?:\s*[!=]==?\s*[\w.]+)?\s*\?\s*['"`][^'"`]*?(?<![\w-])(?:[a-z-]+:)*(?:bg|border|ring|outline)-success[\w/-]*/gi
    expect(hits(selection)).toEqual([])
  })

  // The Calendar marked today in the success fill, so with the blue accent
  // the day read as a status while every other selection was blue.
  it('the Calendar has no success fill or tint left on today or the tapped day', () => {
    const calendar = code(sources['../pages/CalendarPage.tsx'])
    expect(calendar).not.toMatch(/isToday \? '[^']*success/)
    expect(calendar).not.toMatch(/isSelected \? '[^']*success/)
  })
})
