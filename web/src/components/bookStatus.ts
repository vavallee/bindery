// Shared status-badge logic for library books, used by the book detail page and
// the book/author list views so every surface agrees with the Wanted page.
//
// `status` and `monitored` are orthogonal: `status` is the acquisition
// lifecycle (every book starts `wanted`), while `monitored` is whether Bindery
// actively pursues it. The Wanted page lists `status=wanted AND monitored`, so a
// backlist book (`wanted` + unmonitored) must NOT read "Wanted" on its detail
// page or in lists — otherwise the pill and the Wanted page disagree (#977).

// Text shades are the AA-safe pair for each tinted background: amber-700 and
// emerald-700 on their `/20` tints fall just under 4.5:1 on a light card
// (3.99 and 4.20), so light uses the -800 step; zinc-400 on zinc-700 is 4.07,
// so dark muted uses zinc-300. See bookStatus.test.ts.
const statusColors: Record<string, string> = {
  wanted: 'bg-warning-marker/20 text-warning-strong',
  imported: 'bg-success-marker/20 text-success-strong',
  skipped: 'bg-slate-300 dark:bg-zinc-700 text-slate-600 dark:text-zinc-300',
}

// Muted slate, used for the not-monitored state and any unknown status.
const mutedColor = 'bg-slate-300 dark:bg-zinc-700 text-slate-600 dark:text-zinc-300'

import type { TFunction } from 'i18next'

// One sentence per pill saying what the state means for the user, in the
// terms they ask about: is a file missing, and will Bindery go and get it.
// "Wanted" versus "monitored" is the single most asked question in support,
// and the legend used to show the four swatches with no explanation at all.
const statusDescriptions: Record<string, [string, string]> = {
  wanted: ['bookStatus.wantedDescription', 'A format is missing and Bindery will search for it on the next sweep.'],
  imported: ['bookStatus.importedDescription', 'Every format this book wants is on disk. A book with only some of its formats reads Wanted, and the In library filter still lists it.'],
  skipped: ['bookStatus.skippedDescription', 'Blocklisted or excluded. Bindery will not search for it and it stays off the Wanted page.'],
}

// What a book has on disk, as the list and detail responses carry it. Only
// the per-format paths matter here.
export interface BookFilesOnDisk {
  mediaType?: string
  ebookFilePath?: string
  audiobookFilePath?: string
}

export interface BookStatusBadge {
  label: string
  colorClass: string
  description: string
  /** Set when the book is unmonitored but the main label is about files: a
   *  small separate tag says so, so monitoring is never the main status. */
  unmonitoredTag?: { label: string; description: string }
}

// bookStatusBadge returns the label, colour classes and a one-line
// description for a book's status pill, made monitored-aware. Pass i18next's
// `t`. Callers supply their own sizing/layout classes and append `colorClass`;
// `description` goes on the pill's title and in the legend.
//
// Pass `files` where the data is at hand. A wanted, unmonitored book that
// already has one of its formats on disk reads "Partly in library" instead of
// "Not monitored" (#4759): what is on disk comes first, and the monitoring
// fact moves to `unmonitoredTag`. A monitored book keeps reading Wanted, which
// is what the Wanted page lists, and "In library" still means every wanted
// format is on disk.
export function bookStatusBadge(
  status: string,
  monitored: boolean,
  t: TFunction,
  files?: BookFilesOnDisk,
): BookStatusBadge {
  if (status === 'wanted' && !monitored) {
    const notMonitored = {
      label: t('bookStatus.notMonitored', { defaultValue: 'Not monitored' }),
      description: t('bookStatus.notMonitoredDescription', { defaultValue: 'A format is missing, but Bindery will not search for it. Turn monitoring on to fetch it.' }),
    }
    const onDisk = formatsOnDisk(files)
    // With nothing missing there is no "Missing:" clause to write (stale data:
    // status still wanted while every wanted format has a path), so the plain
    // Not monitored result stands.
    if (onDisk.present.length > 0 && onDisk.missing.length > 0) {
      return {
        label: t('bookStatus.partlyInLibrary', { defaultValue: 'Partly in library' }),
        colorClass: statusColors.wanted,
        description: t('bookStatus.partlyInLibraryDescription', {
          present: onDisk.present.map(f => t(`common.${f}`)).join(', '),
          missing: onDisk.missing.map(f => t(`common.${f}`)).join(', '),
          defaultValue: 'On disk: {{present}}. Missing: {{missing}}. Bindery will not search for it. Turn monitoring on to fetch it.',
        }),
        unmonitoredTag: notMonitored,
      }
    }
    return { ...notMonitored, colorClass: mutedColor }
  }
  const [key, fallback] = statusDescriptions[status] ?? ['', '']
  return {
    label: t(`bookStatus.${status}`, { defaultValue: status }),
    colorClass: statusColors[status] ?? mutedColor,
    description: key ? t(key, { defaultValue: fallback }) : '',
  }
}

// Which of the formats the book wants are on disk and which are not. `missing`
// is empty only when every wanted format is present, which a wanted book never
// is; it can still be empty for stale data, and bookStatusBadge then falls
// back to the plain Not monitored result.
function formatsOnDisk(files?: BookFilesOnDisk): { present: Array<'ebook' | 'audiobook'>; missing: Array<'ebook' | 'audiobook'> } {
  const present: Array<'ebook' | 'audiobook'> = []
  const missing: Array<'ebook' | 'audiobook'> = []
  if (!files) return { present, missing }
  const wantsEbook = files.mediaType !== 'audiobook'
  const wantsAudio = files.mediaType === 'audiobook' || files.mediaType === 'both'
  if (files.ebookFilePath) present.push('ebook')
  else if (wantsEbook) missing.push('ebook')
  if (files.audiobookFilePath) present.push('audiobook')
  else if (wantsAudio) missing.push('audiobook')
  return { present, missing }
}
