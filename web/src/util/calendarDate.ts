// The API stores release dates as UTC midnight timestamps
// (e.g. "2014-01-01T00:00:00Z"). They are calendar dates, not instants, so they
// must be read back in UTC. Reading them in the browser's zone shifts them to
// the previous day for anyone west of UTC (Dec 31 instead of Jan 1).
// Do not use these for real instants such as createdAt or last-seen times.

// calendarYear returns the UTC year of a calendar date, or null when the value
// is empty or unparseable.
export function calendarYear(value?: string | null): number | null {
  if (!value) return null
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? null : d.getUTCFullYear()
}

// formatCalendarDate renders a calendar date in the given locale
// (undefined means the browser default), using the UTC day.
export function formatCalendarDate(
  value: string | null | undefined,
  locale?: string | string[],
  options: Intl.DateTimeFormatOptions = { year: 'numeric', month: 'short', day: 'numeric' },
): string | null {
  if (!value) return null
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return null
  return d.toLocaleDateString(locale, { ...options, timeZone: 'UTC' })
}

// formatPublishedDate renders a release date for display. Providers that know
// only the year are stored as January 1 at UTC midnight, and the API has no
// field that says so, so that exact value is shown as the year alone instead
// of as a January 1 release. A book that really came out on January 1 loses
// its day on screen; the stored date is not changed.
export function formatPublishedDate(
  value: string | null | undefined,
  locale?: string | string[],
): string | null {
  if (!value) return null
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return null
  const yearOnly =
    d.getUTCMonth() === 0 && d.getUTCDate() === 1 &&
    d.getUTCHours() === 0 && d.getUTCMinutes() === 0 && d.getUTCSeconds() === 0 && d.getUTCMilliseconds() === 0
  if (yearOnly) return d.toLocaleDateString(locale, { year: 'numeric', timeZone: 'UTC' })
  return formatCalendarDate(value, locale)
}
