import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, type ForgetMissingResult } from '../../api/client'
import { slateFill } from '../../components/buttons'

type Format = 'ebook' | 'audiobook' | 'both'

// ForgetMissingSection is the bulk "forget missing files" action (#4516). It
// is a two step flow: a dry run that counts and shows examples, then a confirm
// that sends the dry run's count back so only what was shown is forgotten. A
// library folder that looks unmounted blocks the confirm. Admin only; rendered
// by GeneralTab inside its admin block.
export default function ForgetMissingSection() {
  const { t } = useTranslation()
  const [format, setFormat] = useState<Format>('ebook')
  const [busy, setBusy] = useState(false)
  const [dry, setDry] = useState<ForgetMissingResult | null>(null)
  const [done, setDone] = useState<ForgetMissingResult | null>(null)
  const [error, setError] = useState('')

  const messageOf = (e: unknown) => (e instanceof Error && e.message ? e.message : '')

  const check = async () => {
    setBusy(true)
    setError('')
    setDone(null)
    try {
      setDry(await api.forgetMissingFiles({ format, dryRun: true }))
    } catch (e) {
      setDry(null)
      setError(messageOf(e))
    } finally {
      setBusy(false)
    }
  }

  const confirm = async () => {
    if (!dry) return
    setBusy(true)
    setError('')
    try {
      setDone(await api.forgetMissingFiles({
        format,
        dryRun: false,
        expectedFiles: dry.files,
        expectedHash: dry.setHash,
        confirmToken: dry.pendingToken,
        confirmCount: dry.pendingCount,
      }))
      setDry(null)
    } catch (e) {
      // A refused apply (the count moved, a root went away) changed nothing.
      setDry(null)
      setError(messageOf(e))
    } finally {
      setBusy(false)
    }
  }

  const blocked = !!dry && dry.blockedRoots.length > 0
  const tooMany = !!dry && dry.files > dry.max

  return (
    <section>
      <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.forgetMissing')}</h3>
      <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-3">
        <p className="text-xs text-fg-muted">{t('settings.general.forgetMissingHint')}</p>
        <div className="flex items-center gap-3">
          <label className="text-xs text-slate-700 dark:text-zinc-300" htmlFor="forget-missing-format">
            {t('settings.general.forgetMissingFormat')}
          </label>
          <select
            id="forget-missing-format"
            value={format}
            onChange={e => { setFormat(e.target.value as Format); setDry(null); setDone(null) }}
            disabled={busy}
            className="px-2 py-1.5 rounded text-sm bg-white dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 pointer-coarse:min-h-11"
          >
            <option value="ebook">{t('settings.general.forgetMissingFormatEbook')}</option>
            <option value="audiobook">{t('settings.general.forgetMissingFormatAudiobook')}</option>
            <option value="both">{t('settings.general.forgetMissingFormatBoth')}</option>
          </select>
          <button
            type="button"
            onClick={check}
            disabled={busy}
            className={`px-4 py-2 ${slateFill} rounded text-sm font-medium disabled:opacity-50`}
          >
            {busy && !dry ? t('settings.general.forgetMissingChecking') : t('settings.general.forgetMissingCheck')}
          </button>
        </div>

        {error && (
          <p role="alert" className="text-xs text-danger">{t('settings.general.forgetMissingFailed', { message: error })}</p>
        )}

        {dry && blocked && (
          <p role="alert" className="text-xs text-danger">
            {t('settings.general.forgetMissingBlocked', { roots: dry.blockedRoots.join(', ') })}
          </p>
        )}

        {dry && !blocked && dry.files === 0 && (
          <p role="status" className="text-xs text-success">{t('settings.general.forgetMissingNone')}</p>
        )}

        {dry && dry.outsideRoots > 0 && (
          <p className="text-xs text-fg-muted">{t('settings.general.forgetMissingOutside', { count: dry.outsideRoots })}</p>
        )}

        {dry && !blocked && dry.files > 0 && (
          <div className="space-y-2" data-testid="forget-missing-dry">
            <p role="status" className="text-xs text-warning">
              {t('settings.general.forgetMissingFound', { files: dry.files, books: dry.books, wanted: dry.booksToWanted, search: dry.booksToSearch })}
            </p>
            {dry.booksToSearch > 0 && (
              <p className="text-xs text-warning">{t('settings.general.forgetMissingSearchWarning', { search: dry.booksToSearch })}</p>
            )}
            {dry.pendingCount > 0 && (
              <div className="text-xs text-warning" data-testid="forget-missing-pending">
                <p role="alert">{t('settings.general.forgetMissingPending', { count: dry.pendingCount })}</p>
                <ul
                  className="font-mono break-all max-h-48 overflow-y-auto border border-slate-300 dark:border-zinc-700 rounded p-2"
                  tabIndex={0}
                  aria-label={t('settings.general.forgetMissingPendingList')}
                >
                  {dry.pendingConfirmations.map(p => <li key={p}>{p}</li>)}
                </ul>
              </div>
            )}
            <p className="text-xs text-fg-muted">{t('settings.general.forgetMissingSampleTitle')}</p>
            <ul className="text-xs font-mono break-all text-slate-800 dark:text-zinc-200">
              {dry.sample.map(s => (
                <li key={`${s.bookId}:${s.path}`}>{s.title}: {s.path}</li>
              ))}
            </ul>
            {tooMany ? (
              <p role="alert" className="text-xs text-danger">{t('settings.general.forgetMissingTooMany', { max: dry.max })}</p>
            ) : (
              <div className="flex gap-2">
                <button
                  type="button"
                  onClick={confirm}
                  disabled={busy}
                  className="touch-target px-3 py-1.5 rounded text-xs font-medium bg-danger-fill-hover hover:bg-danger-fill text-on-fill disabled:opacity-50"
                >
                  {busy ? t('settings.general.forgetMissingConfirming') : t('settings.general.forgetMissingConfirm', { files: dry.files })}
                </button>
                <button
                  type="button"
                  onClick={() => setDry(null)}
                  disabled={busy}
                  className={`touch-target px-3 py-1.5 ${slateFill} rounded text-xs font-medium disabled:opacity-50`}
                >
                  {t('settings.general.forgetMissingCancel')}
                </button>
              </div>
            )}
          </div>
        )}

        {done && (
          <p role="status" className="text-xs text-success" data-testid="forget-missing-done">
            {t('settings.general.forgetMissingDone', { files: done.files, books: done.books, wanted: done.returnedToWanted })}
          </p>
        )}
      </div>
    </section>
  )
}
