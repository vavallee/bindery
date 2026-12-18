import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, type PendingRestore } from '../../api/client'
import { errorText } from '../../util/errorText'

// Shown in Backup & Restore while a restore is staged. Staging only queues the
// swap: it happens at the next start, and a restart for an unrelated reason
// would apply it, so the page says so and offers the cancel.
export default function PendingRestoreNotice() {
  const { t, i18n } = useTranslation()
  const [pending, setPending] = useState<PendingRestore | null>(null)
  const [cancelling, setCancelling] = useState(false)

  useEffect(() => {
    api.getPendingRestore().then(p => setPending(p.pending ? p : null)).catch(console.error)
  }, [])

  if (!pending) return null

  const cancel = async () => {
    setCancelling(true)
    try {
      await api.cancelPendingRestore()
      setPending(null)
    } catch (err) {
      alert(t('settings.logs.pendingRestore.cancelFailed') + ' ' + errorText(err, t('common.unknownError', 'Unknown error')))
    } finally {
      setCancelling(false)
    }
  }

  const fmt = (iso?: string) => (iso ? new Date(iso).toLocaleString(i18n.language) : '')

  return (
    <div role="alert" data-testid="pending-restore" className="p-3 border border-amber-400 dark:border-amber-600 rounded-lg bg-amber-50 dark:bg-amber-950 text-sm space-y-1">
      <p className="font-medium text-slate-800 dark:text-zinc-200">{t('settings.logs.pendingRestore.title')}</p>
      <p className="text-slate-700 dark:text-zinc-300">
        {pending.source
          ? t('settings.logs.pendingRestore.body', { source: pending.source })
          : t('settings.logs.pendingRestore.bodyManual')}
      </p>
      {pending.stagedAt && <p className="text-xs text-fg-muted">{t('settings.logs.pendingRestore.staged', { when: fmt(pending.stagedAt) })}</p>}
      {pending.expiresAt && <p className="text-xs text-fg-muted">{t('settings.logs.pendingRestore.expires', { date: fmt(pending.expiresAt) })}</p>}
      {pending.problem && <p className="text-xs text-danger">{t('settings.logs.pendingRestore.problem', { problem: pending.problem })}</p>}
      <button
        onClick={cancel}
        disabled={cancelling}
        className="mt-1 px-3 py-1 text-xs rounded border border-slate-300 dark:border-zinc-600 hover:bg-slate-200 dark:hover:bg-zinc-800 disabled:opacity-50"
      >
        {cancelling ? t('settings.logs.pendingRestore.cancelling') : t('settings.logs.pendingRestore.cancel')}
      </button>
    </div>
  )
}
