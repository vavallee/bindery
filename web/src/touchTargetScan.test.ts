import { describe, it, expect } from 'vitest'
import buttonsSource from './components/buttons.ts?raw'

// A static scan for controls that are too short to tap on a touch screen
// (#4540). mobileFollowups.test.ts scans `<button>`. This file scans the other
// element kinds a person taps: links (`<a>`, router `Link` and `NavLink`),
// `<summary>`, `<select>`, and checkboxes and radios.
//
// jsdom does no layout and applies no media queries, so this reads the class
// text of each element in the source, the same way mobileFollowups.test.ts
// does. It can tell that a control carries the class that gives it a 44px
// area on a coarse pointer. It cannot tell how tall the control really is, how
// close its neighbours are, or whether a parent clips the hit area: those need
// a browser, and the allowlists below say which were decided by reading.
const sources = import.meta.glob(['./**/*.tsx', '!./**/*.test.tsx'], {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>

// The text of the opening tag that starts at `from`, up to the `>` that ends it
// (a `>` inside braces, such as an arrow function, does not).
function tagAt(s: string, from: number): string {
  let depth = 0
  let k = from
  for (; k < s.length; k++) {
    const c = s[k]
    if (c === '{') depth++
    else if (c === '}') depth--
    else if (c === '>' && depth === 0 && s[k - 1] !== '=') break
  }
  return s.slice(from, k + 1)
}

// The text of `const name = ...` up to the next declaration or blank line.
function declOf(s: string, name: string): string {
  const d = new RegExp(`(?:const|let) ${name}\\b[^=]*=`).exec(s)
  if (!d) return ''
  const rest = s.slice(d.index + d[0].length)
  const next = /\n\s*\n|\n\s*(?:const|let|export|function|type|interface)\b/.exec(rest)
  return s.slice(d.index, d.index + d[0].length + (next ? next.index : 600))
}

// What decides an element's size: its own tag, plus, one level down, the
// declaration of every identifier its className mentions (selectClass,
// openClass, a `const base = ...` that it interpolates).
function classText(s: string, tag: string): string {
  let text = tag
  const at = tag.indexOf('className=')
  if (at >= 0) {
    // The attribute's value: a quoted string, or a braced expression up to its
    // matching brace.
    const v = at + 'className='.length
    let end: number
    if (tag[v] === '{') {
      let depth = 0
      for (end = v; end < tag.length; end++) {
        if (tag[end] === '{') depth++
        else if (tag[end] === '}' && --depth === 0) break
      }
    } else {
      end = tag.indexOf('"', v + 1)
    }
    for (const id of new Set(tag.slice(v, end + 1).match(/\b[A-Za-z_]\w{3,}\b/g) ?? [])) {
      const d = declOf(s, id)
      if (d) text += ' ' + d
    }
  }
  return text
}

const lineOf = (s: string, at: number) => s.slice(0, at).split('\n').length

// Classes that give a control a 44px area on a coarse pointer: the hit area
// class, padding or a minimum height that applies only to coarse pointers, or a
// fixed height of 44px or more with no breakpoint prefix. py-3 and p-3 are 40px
// around a text-xs line and 44px around a text-sm line.
const hitArea = /touch-target|pointer-coarse:(?:min-h-11|py-(?:3|3\.5|4)\b|p-(?:3|3\.5|4)\b)|(?<![:\w-])(?:min-h-11|h-11|h-12)\b|btnSize\.(?:sm|md|lg)\b/

// The size markers mobileFollowups.test.ts uses for buttons, so a link and a
// button of the same classes get the same answer.
const small = /text-xs|py-0\.5|py-1\b|\bp-1\b|p-0\.5|px-1\b|text-\[1|btnSize\.(sm|lg)\b/

interface Finding {
  where: string
  kind: string
  note: string
}

// An allowlist entry is the file, a piece of the element's own tag, and the
// reason a class cannot or need not fix it. A reason is required. An entry that
// no longer excuses a finding is stale and fails its own test, so a fix cannot
// leave a dead exemption behind.
type Allow = [file: string, mark: string, reason: string]

const used = new Set<Allow>()

function allowed(list: Allow[], file: string, tag: string): boolean {
  const hit = list.find(([f, mark]) => file === `./${f}` && tag.includes(mark))
  if (hit) used.add(hit)
  return hit !== undefined
}

// Text before the tag on the same JSX text run, and after its closing tag, for
// telling a link inside a sentence from a link standing on its own.
function proseAround(s: string, at: number, tag: string): boolean {
  const before = s.slice(Math.max(0, at - 240), at)
  const run = before.slice(Math.max(before.lastIndexOf('>'), before.lastIndexOf('}')) + 1)
  if (/[A-Za-z]{3,}/.test(run)) return true
  // A link handed to a translated sentence as a placeholder component.
  if (/components=\{\{|<Trans\b/.test(before) && /\/>\s*$/.test(tag)) return true
  const after = s.slice(at + tag.length, at + tag.length + 400)
  const close = /<\/(?:a|Link)>/.exec(after)
  const tail = close ? after.slice(close.index + close[0].length) : after
  const next = tail.slice(0, Math.max(0, tail.search(/[<{]/)))
  return /[A-Za-z]{3,}/.test(next)
}

// Links and summaries. A link is fine when it carries a hit area, or is a
// block, flex or grid row or card whose own content sets its height. What is
// left is a bare inline link, which WCAG 2.5.8 exempts when it sits in a
// sentence, and a finding when it stands on its own.
const linkAllow: Allow[] = [
  // Inline in a sentence or a line of text: WCAG 2.5.8 exempts these.
  ['components/AuthorSyncNotice.tsx', 'settings?tab=metadata', 'Followed by the refresh time in the same line of text.'],
  ['components/DuplicateGroupCard.tsx', '`/author/${group.authorId}`', 'The author name inside the group heading sentence.'],
  ['components/WhatsNewToast.tsx', 'releaseHref(version)', 'Ends the sentence "Updated to v...".'],
  ['pages/bookDetail/SearchRegion.tsx', 'to="/settings"', 'Ends the sentence "no indexers, see Settings".'],
  ['pages/settings/DatabaseCheckSection.tsx', 'href={DOCS_URL}', 'Ends the repair note paragraph.'],
  ['pages/WantedPage.tsx', 'safeHref(r.infoUrl)', 'One item in the dot separated line of release details.'],
  ['pages/bookDetail/SearchResults.tsx', 'safeHref(r.infoUrl)', 'One item in the dot separated line of release details.'],
  ['pages/BookDetailPage.tsx', 'book.bookOrbitUrl', 'One item in the dot separated line of book details.'],
  // Known gaps, not exemptions: WCAG 2.5.8 does not excuse these, and a class
  // cannot fix them without a layout change nobody could check in a browser.
  ['components/BookAuthorLink.tsx', '`/book/${book.id}`', 'Known gap: a standalone link in a truncate paragraph, where overflow hidden would clip a touch-target hit area.'],
  ['components/BookAuthorLink.tsx', '`/author/${book.authorId}`', 'Known gap: a standalone link in a truncate paragraph, where overflow hidden would clip a touch-target hit area.'],
  ['components/dashboard/YearRecap.tsx', 'state={{ seriesId: s.id }}', 'Known gap: a standalone link in a truncate list item, where overflow hidden would clip a touch-target hit area.'],
  ['pages/import/AdoptionRow.tsx', '`/book/${item.book.id}`', 'Known gap: a standalone link in a truncate paragraph, where overflow hidden would clip a touch-target hit area.'],
  ['components/BulkRelinkPanel.tsx', '`/author/${item.authorId}`', 'Known gap: author links in a list 4px apart, so hit areas would overlap; needs a row layout with real padding.'],
  ['components/RebindModal.tsx', 'addToLibrary.openBook', 'Known gap: sits 8px under a selectable candidate row whose tap a hit area would take.'],
  // Resolved in another file.
  ['pages/bookDetail/FileSection.tsx', 'actionBtnCls', 'actionBtnCls is btn.secondary plus btnSize.md in bookDetail/styles.ts, and md carries touch-target.'],
]

function linkProblems(): Finding[] {
  const found: Finding[] = []
  for (const [file, s] of Object.entries(sources)) {
    for (const m of s.matchAll(/<(?:a|Link|NavLink|summary)\b/g)) {
      const at = m.index!
      const tag = tagAt(s, at)
      const cls = classText(s, tag)
      if (/\bsr-only\b/.test(cls) || hitArea.test(cls)) continue
      const isSummary = tag.startsWith('<summary')
      const display = /(?<![-:])\b(?:block|flex|grid|inline-flex)\b/.test(cls)
      // A row or card link is as tall as what it holds, unless it is itself
      // small text.
      if (display && !isSummary && !small.test(cls)) continue
      // A button look-alike with real padding.
      if (/\b(?:px|p)-\d/.test(cls) && /\bpy-(?:2|2\.5|3|3\.5|4|5|6)\b/.test(cls)) continue
      if (!isSummary && proseAround(s, at, tag)) continue
      if (allowed(linkAllow, file, tag)) continue
      found.push({
        where: `${file}:${lineOf(s, at)}`,
        kind: isSummary ? 'summary' : 'link',
        note: (/className=(?:"([^"]*)"|\{`([^`]*)`\})/.exec(tag)?.slice(1).find(Boolean) ?? tag.slice(0, 80)).slice(0, 90),
      })
    }
  }
  return found
}

// Selects cannot take the hit area class (a select draws no ::before), so each
// one grows with pointer-coarse:min-h-11, as the Pagination selects do. Every
// select is checked, not only the text-xs ones: py-2 text-sm is about 38px.
function selectProblems(): Finding[] {
  const found: Finding[] = []
  for (const [file, s] of Object.entries(sources)) {
    for (const m of s.matchAll(/<select\b/g)) {
      const at = m.index!
      const tag = tagAt(s, at)
      if (hitArea.test(classText(s, tag))) continue
      found.push({ where: `${file}:${lineOf(s, at)}`, kind: 'select', note: tag.replace(/\s+/g, ' ').slice(0, 90) })
    }
  }
  return found
}

// A checkbox or radio is 16px. The fix is real padding on the label that wraps
// it (pointer-coarse:py-3 or p-3.5), because a tap on a label's padding lands on
// the label and toggles the input. The input's own ::before is not relied on:
// whether every browser draws one on an appearance:none checkbox is untested.
// The shared Checkbox component draws a bare input, so each use of it must sit
// in such a label.
function checkProblems(): Finding[] {
  const found: Finding[] = []
  for (const [file, s] of Object.entries(sources)) {
    for (const m of s.matchAll(/<input\b|<Checkbox\b/g)) {
      const at = m.index!
      const tag = tagAt(s, at)
      const isComponent = tag.startsWith('<Checkbox')
      if (!isComponent && !/type="(?:checkbox|radio)"/.test(tag)) continue
      // The shared component's own input is judged at each place it is used.
      if (file === './components/Checkbox.tsx') continue
      const open = s.lastIndexOf('<label', at)
      const closed = s.lastIndexOf('</label>', at)
      const wrapped = open > closed
      const label = wrapped ? classText(s, tagAt(s, open)) : ''
      if (hitArea.test(label)) continue
      found.push({
        where: `${file}:${lineOf(s, at)}`,
        kind: isComponent ? 'Checkbox' : 'checkbox',
        note: wrapped ? 'inside a label without a hit area' : 'not inside a label',
      })
    }
  }
  return found
}

// A control styled with a `btn` variant and no size has no padding at all, so
// it is as tall as its text. Vertical padding of zero does not count.
function sizelessProblems(): Finding[] {
  const found: Finding[] = []
  for (const [file, s] of Object.entries(sources)) {
    for (const m of s.matchAll(/<(?:button|a|Link)\b/g)) {
      const at = m.index!
      const tag = tagAt(s, at)
      const cls = classText(s, tag)
      if (!/\bbtn\.\w+/.test(cls) || /btnSize\./.test(cls) || /(?<![:\w-])p[y]?-(?!0\b)\d/.test(cls)) continue
      found.push({ where: `${file}:${lineOf(s, at)}`, kind: 'sizeless', note: tag.replace(/\s+/g, ' ').slice(0, 90) })
    }
  }
  return found
}

function byFile(f: Finding[]): string[] {
  return f.map(x => `${x.where} ${x.kind}: ${x.note}`).sort()
}

describe('touch target scan, other element kinds (#4540)', () => {
  it('links and summaries', () => {
    expect(byFile(linkProblems())).toEqual([])
  })

  it('every link allowlist entry still excuses a finding', () => {
    linkProblems()
    expect(linkAllow.filter(e => !used.has(e)).map(e => `${e[0]} ${e[1]}`)).toEqual([])
    expect(linkAllow.filter(e => e[2].trim() === '')).toEqual([])
  })

  it('selects', () => {
    expect(byFile(selectProblems())).toEqual([])
  })

  it('checkboxes and radios', () => {
    expect(byFile(checkProblems())).toEqual([])
  })

  it('a btn variant without a size', () => {
    expect(byFile(sizelessProblems())).toEqual([])
  })

  // A bare checkbox label grows by its padding unless a negative margin of the
  // same size takes it back: without -m-3.5 each one would add 28px to its row
  // (a Wanted row would go from 56px to 84px). The pair must travel together.
  it('a padded checkbox label that adds no layout height keeps its negative margin', () => {
    let count = 0
    const bad: string[] = []
    for (const [file, s] of Object.entries(sources)) {
      for (const m of s.matchAll(/<label className="([^"]*inline-flex[^"]*)"/g)) {
        if (!m[1].includes('pointer-coarse:p-3.5')) continue
        count++
        if (!m[1].includes('pointer-coarse:-m-3.5')) bad.push(`${file}:${lineOf(s, m.index!)}`)
      }
    }
    expect(bad).toEqual([])
    expect(count).toBeGreaterThanOrEqual(17)
  })

  // The checkbox under the Add book modal's Position field is lined up with the
  // input beside it; the label's coarse padding adds 12px above it.
  it('the Primary series row cancels its coarse padding with a smaller top margin', () => {
    expect(sources['./components/AddSeriesBookModal.tsx']).toContain('text-sm mt-6 pointer-coarse:mt-3 pointer-coarse:py-3')
  })

  // The scan trusts btnSize for the buttons and links that use it.
  it('the shared button sizes carry the hit area', () => {
    expect(buttonsSource).toContain("sm: 'touch-target ")
    expect(buttonsSource).toContain("md: 'touch-target ")
    expect(buttonsSource).toContain("lg: 'touch-target ")
  })
})
