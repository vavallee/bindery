import { ReactNode, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, CsvImportStatus, MigrateResult } from '../../api/client'
import { primaryFill } from '../../components/buttons'
import { errorText } from '../../util/errorText'
import { useImportJob } from './useImportJob'

const fetchStatus = () => api.csvImportStatus()

const JOB_ERROR_KEYS = {
  lost: 'settings.import.csvLost',
  failed: 'settings.import.csvFailed',
}

const secondaryButton = 'touch-target px-2 py-1 rounded text-xs font-medium bg-slate-300 dark:bg-zinc-700 text-slate-800 dark:text-zinc-200 hover:bg-slate-400 dark:hover:bg-zinc-600'

export default function CsvImportSection({ renderResult }: {
  renderResult: (r: MigrateResult | undefined, label: string) => ReactNode
}) {
  const { t } = useTranslation()
  const [uploading, setUploading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const { status, running, otherRunning, runError, load, replace, reset } = useImportJob(fetchStatus, JOB_ERROR_KEYS)

  const upload = async (file: File) => {
    setUploading(true)
    setError(null)
    reset()
    try {
      const fd = new FormData()
      fd.append('file', file)
      replace(await api.uploadMigrate<CsvImportStatus>('csv', fd))
    } catch (e) {
      setError(errorText(e, t('settings.import.uploadFailed', 'Upload failed')))
      // A 409 means a run is going, perhaps this user's from another tab.
      void load()
    } finally {
      setUploading(false)
    }
  }

  const cancel = async (what?: 'dismiss' | 'other') => {
    setError(null)
    try {
      await api.csvImportCancel(what)
      if (what === 'dismiss') reset()
      else await load()
    } catch (e) {
      setError(errorText(e, t('common.actionFailed')))
    }
  }

  const busy = uploading || running

  return (
    <section>
      <h3 className="text-base font-semibold mb-2 text-slate-800 dark:text-zinc-200">{t('settings.import.csvHeading')}</h3>
      <p className="text-xs text-fg-muted mb-3">
        {t('settings.import.csvDescription')}
      </p>
      <label className={`inline-flex items-center gap-2 px-3 py-2 ${primaryFill} rounded text-sm font-medium cursor-pointer`}>
        {busy ? t('settings.import.importingCsv') : t('settings.import.uploadCsv')}
        <input
          type="file"
          accept=".csv,.txt,text/csv,text/plain"
          className="hidden"
          disabled={busy}
          onChange={e => { const f = e.target.files?.[0]; if (f) void upload(f); e.currentTarget.value = '' }}
        />
      </label>

      {error && <p className="mt-2 text-xs text-danger">{error}</p>}
      {runError && <p className="mt-2 text-xs text-danger">{t(runError)} {status?.error}</p>}
      {status?.status === 'cancelled' && <p className="mt-2 text-xs text-fg-muted">{t('settings.import.csvCancelled')}</p>}

      {running && status && (
        <div className="mt-3 space-y-2">
          <div className="flex flex-wrap items-center gap-3 text-xs">
            <span role="status">
              {t('settings.import.csvProgress', { done: status.done, total: status.total })}
            </span>
            <progress value={status.done} max={status.total || 1} aria-label={t('settings.import.importingCsv')} />
            <button type="button" onClick={() => void cancel()} className={secondaryButton}>
              {t('common.cancel')}
            </button>
          </div>
          <p className="text-xs text-fg-muted">{t('settings.import.csvBackgroundHint')}</p>
        </div>
      )}

      {otherRunning && (
        <div className="mt-3 flex flex-wrap items-center gap-3 px-3 py-2 rounded text-xs bg-warning-subtle border border-warning-border text-warning-strong">
          <span className="flex-1">{t('settings.import.csvOtherRunning')}</span>
          <button type="button" onClick={() => void cancel('other')} className={secondaryButton}>
            {t('settings.import.csvCancelOther')}
          </button>
        </div>
      )}

      {status?.result && (
        <div className="mt-4 space-y-2">
          {renderResult(status.result, t('settings.import.resultAuthors', 'Authors'))}
          <button type="button" onClick={() => void cancel('dismiss')} className={secondaryButton}>
            {t('settings.import.csvDismiss')}
          </button>
        </div>
      )}
    </section>
  )
}
