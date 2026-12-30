import AxeBuilder from '@axe-core/playwright'
import { expect, type Page } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

// One entry of a11y-allowlist.json.
export interface AllowEntry {
  /** The axe rule id, such as "color-contrast". */
  rule: string
  /** Only this route, as a regular expression on the URL path. Omit for every route. */
  route?: string
  /** Only nodes whose selector contains this text. Omit for every node. */
  selector?: string
  reason: string
  /** The GitHub issue that tracks the fix. */
  issue: number
}

export interface A11yOptions {
  /** Limit the scan to this selector. */
  include?: string
  /** Leave these selectors out of the scan. */
  exclude?: string[]
  /** Impacts that fail the test. Defaults to serious and critical. */
  impacts?: string[]
}

const allowlistPath = path.resolve(import.meta.dirname, '../a11y-allowlist.json')

export function loadAllowlist(file = allowlistPath): AllowEntry[] {
  const { entries } = JSON.parse(fs.readFileSync(file, 'utf8')) as { entries: AllowEntry[] }
  entries.forEach((e, i) => {
    if (!e.rule || !e.reason?.trim() || !Number.isInteger(e.issue) || e.issue <= 0) {
      throw new Error(`${path.basename(file)} entry ${i} needs a rule, a reason and an issue number: ${JSON.stringify(e)}`)
    }
  })
  return entries
}

/**
 * Run axe on the page and fail on serious and critical findings that the
 * allowlist does not cover. Scans for WCAG 2.0 to 2.2 A and AA plus the axe
 * best practices.
 */
export async function assertA11y(page: Page, opts: A11yOptions = {}): Promise<void> {
  const allow = loadAllowlist()
  const failing = new Set(opts.impacts ?? ['serious', 'critical'])
  let axe = new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
  if (opts.include) axe = axe.include(opts.include)
  for (const selector of opts.exclude ?? []) axe = axe.exclude(selector)
  const { violations } = await axe.analyze()
  const route = new URL(page.url()).pathname

  const lines: string[] = []
  for (const v of violations) {
    if (!v.impact || !failing.has(v.impact)) continue
    const nodes = v.nodes.filter(n => !allow.some(a =>
      a.rule === v.id &&
      (!a.route || new RegExp(a.route).test(route)) &&
      (!a.selector || n.target.join(' ').includes(a.selector))))
    if (nodes.length === 0) continue
    lines.push(`${v.impact} ${v.id}: ${v.help} (${v.helpUrl})`)
    for (const n of nodes.slice(0, 5)) lines.push(`    ${n.target.join(' ')}  ${n.html.slice(0, 120)}`)
    if (nodes.length > 5) lines.push(`    and ${nodes.length - 5} more`)
  }
  expect(lines, `accessibility findings on ${route}:\n${lines.join('\n')}`).toEqual([])
}
