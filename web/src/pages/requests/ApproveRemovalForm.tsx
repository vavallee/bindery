import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { LibraryRequest } from '../../api/client'

interface Props {
  request: LibraryRequest
  onApproved: (updated: LibraryRequest) => void
  onCancel: () => void
}

// The admin's one choice when approving a removal request, inline under the
// row: whether the book's files go too. Off unless ticked, so approving takes
// the book out of the library and leaves the files on disk.
export default function ApproveRemovalForm({ request, onApproved, onCancel }: Props) {
  const { t } = useTranslation()
  const [deleteFiles, setDeleteFiles] = useState(false)
  const [sending, setSending] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async () => {
    setSending(true)
    setError(null)
    try {
      onApproved(await api.approveRequest(request.id, { deleteFiles }))
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : t('requests.admin.approveFailed'))
    } finally {
      setSending(false)
    }
  }

  return (
    <form
      aria-label={t('requests.admin.approveFormLabel', { title: request.title })}
      onSubmit={e => { e.preventDefault(); void submit() }}
      className="mt-3 p-3 rounded-md border border-slate-300 dark:border-zinc-700 bg-slate-100 dark:bg-zinc-900 space-y-3"
    >
      <p className="text-sm">{t('requests.admin.removalExplain')}</p>
      {(request.otherRequesters?.length ?? 0) > 0 && (
        <p className="text-sm text-warning-strong">{t('requests.admin.removalOthersWarning')}</p>
      )}
      <label className="flex items-center gap-2 text-sm pointer-coarse:py-3">
        <input type="checkbox" checked={deleteFiles} onChange={e => setDeleteFiles(e.target.checked)} />
        {t('requests.admin.removalDeleteFiles')}
      </label>
      {error && <p role="alert" className="text-sm text-danger">{error}</p>}
      <div className="flex justify-end gap-2">
        <button type="button" onClick={onCancel} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
        <button type="submit" disabled={sending} className="touch-target px-3 py-1.5 rounded text-sm font-medium bg-danger-fill hover:bg-danger-fill-hover text-on-fill disabled:opacity-50">
          {sending ? t('requests.admin.removing') : t('requests.admin.confirmRemoval')}
        </button>
      </div>
    </form>
  )
}
