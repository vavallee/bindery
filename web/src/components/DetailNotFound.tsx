import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { isUnauthorizedMessage } from '../api/client'
import EmptyState from './EmptyState'
import { btn, btnSize } from './buttons'

// What an author or book detail page shows when there is no record to show.
// With `error` set the load itself failed (network, server), which is not the
// same as the record being gone, so it says that instead, shows the reason and
// offers a retry. While `loading`, or while a 401 is sending the browser to the
// login page, it shows the loading line, so neither flashes a failure.
export default function DetailNotFound({ kind, error, loading, onRetry }: {
  kind: 'author' | 'book'
  error?: string | null
  loading?: boolean
  onRetry?: () => void
}) {
  const { t } = useTranslation()
  if (loading || isUnauthorizedMessage(error)) {
    return <div className="text-fg-muted">{t('common.loading', 'Loading…')}</div>
  }
  const author = kind === 'author'
  const title = error
    ? t(author ? 'detailNotFound.authorLoadFailed' : 'detailNotFound.bookLoadFailed')
    : t(author ? 'authorDetail.notFound' : 'bookDetail.notFound')
  const hint = error || t(author ? 'detailNotFound.authorHint' : 'detailNotFound.bookHint')
  const back = (
    <Link to={author ? '/' : '/books'} className={`${btn.secondary} ${btnSize.md}`}>
      {t(author ? 'detailNotFound.backToAuthors' : 'detailNotFound.backToBooks')}
    </Link>
  )
  return (
    <EmptyState
      title={title}
      hint={hint}
      action={error && onRetry ? (
        <div className="flex gap-2">
          <button type="button" onClick={onRetry} className={`${btn.primary} ${btnSize.md}`}>{t('common.retry')}</button>
          {back}
        </div>
      ) : back}
    />
  )
}
