import { useTranslation } from 'react-i18next'
import { HistoryEvent } from '../../api/client'
import Section from '../../components/Section'
import { decodeEntities } from '../../util/decodeEntities'
import { FAILURE_EVENT_TYPES, humanizeEventType, isHeldEvent, parseEventData } from '../../util/historyEvents'

// Small coloured dot for a history row, by event type.
const eventDotColors: Record<string, string> = {
  grabbed: 'bg-progress-marker',
  bookImported: 'bg-success-marker',
  imported: 'bg-success-marker',
  downloadFailed: 'bg-danger-marker',
  importFailed: 'bg-danger-marker',
  deleted: 'bg-danger-marker',
  renamed: 'bg-purple-500',
  bookFileRenamed: 'bg-purple-500',
  ignored: 'bg-slate-400 dark:bg-zinc-600',
}

export default function HistorySection({ events, onReject }: { events: HistoryEvent[]; onReject: (event: HistoryEvent) => void }) {
  const { t } = useTranslation()
  return (
    <Section title={t('bookDetail.historyHeading')} cardClassName="divide-y divide-slate-200 dark:divide-zinc-800">
      <>
        {events.map(ev => {
          const parsed = parseEventData(ev.data)
          const failure = FAILURE_EVENT_TYPES.has(ev.eventType) && typeof parsed.message === 'string' ? parsed.message.trim() : ''
          return (
          <div key={ev.id} className="flex items-center gap-3 px-4 py-2.5 text-sm">
            <span
              aria-hidden
              className={`w-2 h-2 rounded-full flex-shrink-0 ${eventDotColors[ev.eventType] ?? 'bg-slate-400 dark:bg-zinc-600'}`}
            />
            {/* The event is the line you scan; the release name is detail,
                so it sits under it, smaller and muted, instead of beside it
                at the same weight. */}
            <span className="flex flex-col min-w-0">
              <span className="font-medium text-slate-700 dark:text-zinc-300">
                {isHeldEvent(ev.eventType, parsed)
                  ? t('history.events.downloadHeld', { defaultValue: 'Held for pair' })
                  : t(`bookDetail.event.${ev.eventType}`, {
                      defaultValue: t(`history.events.${ev.eventType}`, { defaultValue: humanizeEventType(ev.eventType) }),
                    })}
              </span>
              {failure && (
                <span className="text-[11px] text-danger truncate" title={failure}>
                  {failure.length > 200 ? `${failure.slice(0, 200)}…` : failure}
                </span>
              )}
              {ev.sourceTitle && (
                <span className="font-mono text-[11px] text-fg-muted truncate" title={decodeEntities(ev.sourceTitle)}>
                  {decodeEntities(ev.sourceTitle)}
                </span>
              )}
            </span>
            <span className="ml-auto text-xs text-fg-muted whitespace-nowrap flex-shrink-0">
              {new Date(ev.createdAt).toLocaleString()}
            </span>
            {ev.eventType === 'bookImported' && !ev.rejected && (
              <button
                type="button"
                onClick={() => onReject(ev)}
                title={t('history.rejectImportHint')}
                className="touch-target text-xs text-warning hover:text-warning-strong transition-colors flex-shrink-0"
              >
                {t('history.rejectImport')}
              </button>
            )}
          </div>
          )
        })}
      </>
    </Section>
  )
}
