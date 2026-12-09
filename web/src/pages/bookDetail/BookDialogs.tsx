import { useTranslation } from 'react-i18next'
import ConfirmDialog from '../../components/ConfirmDialog'

// The dialog lists every path the request will remove. The old
// window.confirm named a single path derived from the book's media
// type while a format-less DELETE removed every file on the book.
export function DeleteFilesDialog({ target, confirming, onConfirm, onClose }: {
  target: { format?: 'ebook' | 'audiobook'; paths: string[]; singlePath?: string }
  confirming: boolean
  onConfirm: () => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <ConfirmDialog
      title={target.singlePath
        ? t('bookDetail.deleteThisFile', 'Delete this file')
        : target.format
          ? t('bookDetail.deleteFilesTitle', { format: t(`common.${target.format}`) })
          : t('bookDetail.deleteAllFiles.button')}
      body={
        <div className="space-y-2">
          <p>{t('bookDetail.deleteFilesBody', { count: target.paths.length })}</p>
          <ul className="space-y-1">
            {target.paths.map(p => (
              <li key={p} className="font-mono text-xs break-all text-slate-700 dark:text-zinc-300">
                {p}
              </li>
            ))}
          </ul>
          {!target.singlePath && <p>{t('bookDetail.deleteFilesSiblingNote')}</p>}
          <p>{t('bookDetail.deleteFilesStatusNote')}</p>
        </div>
      }
      // File deletes are recoverable by re-downloading, so the book
      // delete's "cannot be undone" acknowledgement would overstate.
      acknowledgeLabel={t('bookDetail.deleteFilesAcknowledge')}
      confirmLabel={t('bookDetail.deleteFilesConfirm')}
      confirmingLabel={t('bookDetail.deletingFile')}
      confirming={confirming}
      onConfirm={onConfirm}
      onClose={onClose}
    />
  )
}

export function DeregisterFileDialog({ path, confirming, onConfirm, onClose }: {
  path: string
  confirming: boolean
  onConfirm: () => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <ConfirmDialog
      title={t('bookDetail.deregister.button')}
      body={
        <div className="space-y-2">
          <p>{t('bookDetail.deregister.body')}</p>
          <p className="font-mono text-xs break-all text-slate-700 dark:text-zinc-300">
            {path}
          </p>
        </div>
      }
      acknowledgeLabel={t('bookDetail.deregister.acknowledge')}
      confirmLabel={t('bookDetail.deregister.confirm')}
      confirming={confirming}
      onConfirm={onConfirm}
      onClose={onClose}
    />
  )
}

export function RemoveSeriesDialog({ title, confirming, onConfirm, onClose }: {
  title: string
  confirming: boolean
  onConfirm: () => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <ConfirmDialog
      title={t('bookDetail.series.removeTitle')}
      body={
        <p>
          {t('bookDetail.series.removeBody1')}{' '}
          <span className="font-medium text-slate-800 dark:text-zinc-200">{title}</span>{' '}
          {t('bookDetail.series.removeBody2')}
        </p>
      }
      confirmLabel={t('bookDetail.series.remove')}
      confirming={confirming}
      onConfirm={onConfirm}
      onClose={onClose}
    />
  )
}

export function DeleteBookDialog({ bookTitle, confirming, onConfirm, onClose }: {
  bookTitle: string
  confirming: boolean
  onConfirm: () => void
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <ConfirmDialog
      title={t('bookDetail.deleteBook')}
      body={
        <p>
          {t('bookDetail.deleteBookBody1')}{' '}
          <span className="font-medium text-slate-800 dark:text-zinc-200">{bookTitle}</span>{' '}
          {t('bookDetail.deleteBookBody2')}
        </p>
      }
      acknowledgeLabel={t('bookDetail.deleteAcknowledge')}
      confirmLabel={t('bookDetail.deleteBookConfirm')}
      confirmingLabel={t('bookDetail.deletingBook')}
      confirming={confirming}
      onConfirm={onConfirm}
      onClose={onClose}
    />
  )
}
