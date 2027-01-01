import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import EmptyState from './EmptyState'
import { btn, btnSize } from './buttons'

// What a list page shows when loading it failed. Rendering the page's normal
// empty state instead reads as a lost library, so this names the failure, shows
// the reason when there is one, and offers Retry. `error` is the message to
// show (request() already words network failures and timeouts in plain
// language); callers pass `err.message`.
export default function LoadError({ title, error, onRetry, retryable = true, children }: {
  title: string
  error?: string | null
  onRetry?: () => void
  /** False for an answer a retry cannot change (a 403): the reason is shown, Retry is not. */
  retryable?: boolean
  children?: ReactNode
}) {
  const { t } = useTranslation()
  return (
    <div role="alert" data-load-error>
      <EmptyState
        title={title}
        headingLevel={2}
        hint={error || t('loadError.hint', 'This is a problem loading the page, not an empty library. Nothing has been removed.')}
        action={onRetry && retryable ? (
          <button type="button" onClick={onRetry} className={`${btn.primary} ${btnSize.md}`}>{t('common.retry', 'Retry')}</button>
        ) : undefined}
      >
        {children}
      </EmptyState>
    </div>
  )
}
