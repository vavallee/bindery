import { describe, it, expect } from 'vitest'
import buttonsSource from './components/buttons.ts?raw'

// Guards for the second real browser phone audit (#3052). jsdom does no
// layout and applies no media queries, so what a test can check is the class
// that decides the layout on a phone, read from the source the same way
// mobilePolish.test.ts does.
const sources = import.meta.glob(['./**/*.tsx', '!./**/*.test.tsx'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

function src(file: string): string {
  const s = sources[`./${file}`]
  if (s === undefined) throw new Error(`no source for ${file}`)
  return s
}

// The class attribute of the element whose content is exactly `content`.
function classOf(file: string, content: string): string {
  const s = src(file)
  const at = s.lastIndexOf(`>${content}<`)
  if (at < 0) throw new Error(`${content} not found in ${file}`)
  const open = s.lastIndexOf('<', at)
  const m = /className=(?:"([^"]*)"|\{`([^`]*)`\})/.exec(s.slice(open, at))
  return m ? (m[1] ?? m[2]) : ''
}

// The first class attribute after `marker`, an attribute that comes before
// className on the same element.
function classNear(file: string, marker: string): string {
  const s = src(file)
  const at = s.indexOf(marker)
  if (at < 0) throw new Error(`${marker} not found in ${file}`)
  const m = /className=(?:"([^"]*)"|\{`([^`]*)`\})/.exec(s.slice(at, at + 400))
  return m ? (m[1] ?? m[2]) : ''
}

const words = (cls: string) => cls.split(/\s+/)

describe('Logs date range fits a 320px screen', () => {
  // A datetime input's intrinsic width at the 16px touch font ran 6px past a
  // Galaxy S9+ screen.
  it.each(["aria-label={t('settings.logs.from')}", "aria-label={t('settings.logs.to')}"])('%s', marker => {
    expect(words(classNear('pages/settings/LogsTab.tsx', marker))).toEqual(expect.arrayContaining(['min-w-0', 'flex-1', 'sm:flex-none']))
  })

  it('gives each date field a row of its own below sm', () => {
    const s = src('pages/settings/LogsTab.tsx')
    expect(s.match(/<div className="flex items-center gap-1 w-full sm:w-auto min-w-0">/g)).toHaveLength(2)
  })
})

describe('Queue Match picker fits a 320px screen', () => {
  // As flex items with min-width auto, the actions row and the picker took
  // the search input's intrinsic width as their minimum, which made the page
  // 526px wide and clipped Search and Remove.
  it('the row actions may shrink', () => {
    expect(words(classNear('pages/QueuePage.tsx', 'data-testid="queue-row-actions"'))).toContain('min-w-0')
  })

  it('the open picker may shrink', () => {
    expect(src('pages/QueuePage.tsx')).toContain('<div className="w-full min-w-0 sm:w-64 p-2')
  })
})

describe('remaining small controls get a 44px hit area on touch screens', () => {
  it.each([
    ['pages/QueuePage.tsx', "\n                        {t('queue.retryAllFailed', 'Retry all failed')}\n                      "],
    ['pages/QueuePage.tsx', "\n                      {t('queue.clearAllFailed', 'Clear all failed')}\n                    "],
    ['pages/settings/IndexersTab.tsx', "\n          {t('settings.indexers.addButton')}\n        "],
    ['pages/BooksPage.tsx', "\n                      {t('books.download')}\n                    "],
    ['pages/SeriesPage.tsx', "\n                    {t('series.rename')}\n                  "],
    ['pages/SeriesPage.tsx', "\n                    {t('common.delete')}\n                  "],
    ['pages/SeriesPage.tsx', "\n                      {filling === series.id ? t('series.fill.queuing') : t('series.fill.button')}\n                    "],
  ])('%s %s', (file, content) => {
    expect(words(classOf(file, content))).toContain('touch-target')
  })

  // The class list of exactly one element: from the `<` that opens the tag
  // holding `marker` to the line that closes that tag, so a neighbouring
  // element's touch-target can never satisfy it.
  it.each([
    'data-testid="wanted-view-unmonitored-authors"',
    'data-testid="wanted-monitor-authors"',
    'onClick={() => unmonitor(book)}',
    'onClick={() => searchBook(book)}',
  ])('the Wanted control %s (#4540)', marker => {
    const s = src('pages/WantedPage.tsx')
    const at = s.indexOf(marker)
    expect(at).toBeGreaterThan(-1)
    const start = s.lastIndexOf('\n', s.lastIndexOf('<', at))
    const close = /\n\s*\/?>\s*\n/.exec(s.slice(at))
    const tag = s.slice(start, at + (close ? close.index : 0))
    const cls = /className=(?:"([^"]*)"|\{`([^`]*)`\})/.exec(tag)
    expect(cls).not.toBeNull()
    expect(words((cls![1] ?? cls![2]))).toContain('touch-target')
  })

  it('the Shortlisted switch on Series', () => {
    const s = src('pages/SeriesPage.tsx')
    const at = s.indexOf("title={t('series.shortlist.hint')}")
    expect(s.slice(at, at + 120)).toContain('className="touch-target"')
  })

  it('the queue time toggle, with room above and below for its hit area', () => {
    expect(classNear('pages/QueuePage.tsx', 'detail={ts.absolute}')).toContain('touch-target')
    expect(src('pages/QueuePage.tsx')).toContain('gap-x-3 gap-y-1 mt-1 text-xs pointer-coarse:my-3.5 pointer-coarse:gap-y-5')
  })

  it('the Sort and Filters triggers', () => {
    expect(src('components/FilterPopover.tsx')).toContain('className={`touch-target ${btn.secondary} ${btnSize.sm}`}')
  })

  it('the bulk action bar buttons', () => {
    const s = src('components/BulkActionBar.tsx')
    expect(s).toContain('`touch-target px-3 py-1.5 rounded text-xs')
    expect(s).toContain("const clearClass = 'touch-target ")
  })

  it('the Series action row leaves room between wrapped rows', () => {
    expect(src('pages/SeriesPage.tsx')).toContain('<div className="px-4 pb-3 flex items-center gap-3 pointer-coarse:gap-y-5 flex-wrap"')
  })
})

describe('Sign in controls get a 44px hit area on touch screens (#4540)', () => {
  it('the submit button and the Remember me label', () => {
    const s = src('pages/LoginPage.tsx')
    expect(s).toContain('transition-colors touch-target"')
    expect(s).toContain('<label className="touch-target flex items-center gap-2 text-sm text-fg-muted">')
  })
})

describe('Users and Search controls get a 44px hit area on touch screens (#4540)', () => {
  // The table's wrapper scrolls sideways, so the row buttons grow by padding
  // (text-xs is 16px tall, so py-3.5 makes 44px) and not by the overhang.
  it.each(["{t('users.resetPassword')}", "{t('common.delete')}"])('Users row button %s grows by padding', content => {
    const s = src('pages/UsersPage.tsx')
    const at = s.indexOf(content)
    const open = s.lastIndexOf('<button', at)
    expect(s.slice(open, at)).toContain('pointer-coarse:py-3.5')
  })

  it('the Users Create button', () => {
    expect(words(classOf('pages/UsersPage.tsx', "\n            {creating ? t('common.saving') : t('users.createButton')}\n          "))).toContain('touch-target')
  })

  it('the Search submit button', () => {
    expect(words(classOf('pages/SearchPage.tsx', "\n          {searching ? t('search.searching') : t('search.submit')}\n        "))).toContain('touch-target')
  })

  it('the Grab button on each result', () => {
    expect(words(classOf('pages/SearchPage.tsx', "\n                    {grabbing === r.guid ? t('search.grabbing') : t('search.grab')}\n                  "))).toContain('touch-target')
  })
})

describe('every small button gets a 44px hit area on touch screens (#4540)', () => {
  it('the shared small and large button sizes carry touch-target', () => {
    const s = buttonsSource
    expect(s).toContain("sm: 'touch-target px-2.5 py-1 text-xs'")
    expect(s).toContain("lg: 'touch-target px-3 py-2 text-xs'")
  })

  // Table cells are left out on purpose: a hit area taller than the row would
  // overlap its neighbours, and those buttons need a mobile variant first.
  const small = /text-xs|py-0\.5|py-1\b|\bp-1\b|p-0\.5|px-1\b|text-\[1/
  function smallButtonsWithoutTouchTarget(): string[] {
    const found: string[] = []
    for (const [file, s] of Object.entries(sources)) {
      for (const m of s.matchAll(/<button\b/g)) {
        let depth = 0
        let k = m.index!
        for (; k < s.length; k++) {
          const c = s[k]
          if (c === '{') depth++
          else if (c === '}') depth--
          else if (c === '>' && depth === 0 && s[k - 1] !== '=') break
        }
        const tag = s.slice(m.index!, k)
        if (!/className=(\{`|")/.test(tag) || tag.includes('btnSize') || tag.includes('touch-target') || tag.includes('absolute')) continue
        if (!small.test(tag)) continue
        const pre = s.slice(0, m.index!)
        if (pre.lastIndexOf('<td') > pre.lastIndexOf('</td>') || pre.lastIndexOf('<th') > pre.lastIndexOf('</th>')) continue
        found.push(`${file}:${pre.split('\n').length}`)
      }
    }
    return found
  }

  it('no small button outside a table lacks touch-target', () => {
    expect(smallButtonsWithoutTouchTarget()).toEqual([])
  })

  it.each([
    ['pages/QueuePage.tsx', 'flex items-center gap-2 text-xs text-fg-muted cursor-pointer'],
    ['pages/import/FolderImportRow.tsx', 'flex items-center gap-2 text-xs cursor-pointer'],
    ['pages/import/FolderImportView.tsx', 'ml-auto flex items-center gap-1.5 text-xs text-fg-muted cursor-pointer'],
    ['pages/settings/FormatList.tsx', 'flex items-center gap-2 cursor-pointer text-xs flex-1 min-w-0'],
  ])('the checkbox label in %s', (file, cls) => {
    expect(src(file)).toContain(`className="touch-target ${cls}`)
  })

  it('the call to action links on Search, getting started and the setup banner', () => {
    expect(src('pages/SearchPage.tsx').match(/touch-target inline-block px-3 py-1\.5/g)).toHaveLength(3)
    expect(src('components/GettingStartedGuidance.tsx').match(/touch-target inline-block px-3 py-1\.5/g)).toHaveLength(3)
    expect(src('components/SetupBanner.tsx')).toContain('className="touch-target px-3 py-1.5 rounded-md bg-warning-fill')
  })
})
