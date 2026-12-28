import { useTranslation } from 'react-i18next'
import { bookStatusBadge, type BookFilesOnDisk } from './bookStatus'

interface Props {
  status: string
  monitored: boolean
  files?: BookFilesOnDisk
  /** Sizing and layout classes for the main pill. */
  className: string
  /** Show the small "Not monitored" tag beside a files-first label. The book
   *  page turns it off: its Monitored switch already says so (#4759). */
  showMonitoringTag?: boolean
  /** Put the description on the pill's title. */
  withTitle?: boolean
}

// The status pill plus, when the main label is about files on disk and the book
// is not monitored, a separate muted tag for the monitoring fact. The tag is
// text, not colour alone. The two are fragment siblings, so the tag carries its
// own left margin: in a table cell there is no flex gap to space them.
export default function BookStatusPill({ status, monitored, files, className, showMonitoringTag = true, withTitle = true }: Props) {
  const { t } = useTranslation()
  const badge = bookStatusBadge(status, monitored, t, files)
  return (
    <>
      <span title={withTitle ? badge.description : undefined} className={`${className} ${badge.colorClass}`}>
        {badge.label}
      </span>
      {showMonitoringTag && badge.unmonitoredTag && (
        <span
          title={badge.unmonitoredTag.description}
          className="ml-1 shrink-0 px-1.5 py-0.5 rounded text-[10px] font-medium border border-slate-400 dark:border-zinc-600 text-slate-600 dark:text-zinc-300"
        >
          {badge.unmonitoredTag.label}
        </span>
      )}
    </>
  )
}
