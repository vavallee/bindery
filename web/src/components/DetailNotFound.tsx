import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import EmptyState from './EmptyState'
import { btn, btnSize } from './buttons'

// What an author or book detail page shows when there is no record to show.
// With `error` set the load itself failed (network, server), which is not the
// same as the record being gone, so it says that instead and shows the reason.
export default function DetailNotFound({ kind, error }: { kind: 'author' | 'book'; error?: string | null }) {
  const { t } = useTranslation()
  const author = kind === 'author'
  const title = error
    ? t(author ? 'detailNotFound.authorLoadFailed' : 'detailNotFound.bookLoadFailed')
    : t(author ? 'authorDetail.notFound' : 'bookDetail.notFound')
  const hint = error || t(author ? 'detailNotFound.authorHint' : 'detailNotFound.bookHint')
  return (
    <EmptyState
      title={title}
      hint={hint}
      action={
        <Link to={author ? '/' : '/books'} className={`${btn.secondary} ${btnSize.md}`}>
          {t(author ? 'detailNotFound.backToAuthors' : 'detailNotFound.backToBooks')}
        </Link>
      }
    />
  )
}
