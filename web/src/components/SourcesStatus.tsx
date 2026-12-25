import { useTranslation } from 'react-i18next'

// The state of the second, Soulseek phase of an interactive search (#4604).
export type SourcesPhase = 'idle' | 'pending' | 'error'

// One status line under the indexer results while slskd is still searching,
// or after its phase failed. The region (aria-live, no role, so it does not collide with the page's other status regions) is always in the DOM, so a screen
// reader announces the text when it appears and again when it changes, and the
// words (not a colour or a spinner) carry the state. Nothing renders in the
// idle state.
export default function SourcesStatus({ phase }: { phase: SourcesPhase }) {
  const { t } = useTranslation()
  return (
    <div aria-live="polite" aria-atomic="true" data-testid="sources-status">
      {phase === 'pending' && (
        <p className="mt-3 flex items-center gap-2 text-sm text-fg-muted">
          <span
            aria-hidden="true"
            className="inline-block h-3 w-3 shrink-0 rounded-full border-2 border-current border-t-transparent motion-safe:animate-spin"
          />
          {t('searchSources.pending')}
        </p>
      )}
      {phase === 'error' && (
        <p className="mt-3 px-3 py-2 text-sm rounded border border-danger-border bg-danger-subtle text-danger-strong">
          {t('searchSources.failed')}
        </p>
      )}
    </div>
  )
}
