import { useEffect, useRef, useState, useId } from 'react'
import { useTranslation } from 'react-i18next'
import { api, BINDERY_BASE, HardcoverTestResult, SystemStatus } from '../../api/client'
import ClipboardManualFallback from '../../components/ClipboardManualFallback'
import { useClipboardCopy } from '../../components/useClipboardCopy'
import { CommitInput } from './CommitField'
import Toggle from './Toggle'
import FieldValue from './FieldValue'
import { fieldValueId } from './fieldValueId'
import { secretInputAttrs } from '../../util/inputAttrs'
import { slateFill } from '../../components/buttons'
import { errorText } from '../../util/errorText'
import { useDraftGuard } from './draftActions'
import { restoreSetting, useAutoSave } from './useAutoSave'

export default function ApiKeysTab() {
  const fid = useId()
  const { t } = useTranslation()
  const autoSave = useAutoSave()
  const opdsClipboard = useClipboardCopy()
  const [settings, setSettings] = useState<Record<string, string>>({})
  const [loading, setLoading] = useState(true)
  const [hardcoverToken, setHardcoverToken] = useState('')
  // What the token box holds right now, for handlers that resume after a save.
  const hardcoverDraft = useRef('')
  const setHardcoverDraft = (value: string) => {
    hardcoverDraft.current = value
    setHardcoverToken(value)
  }
  const hardcoverGuard = useDraftGuard('hardcover.api_token')
  const googleGuard = useDraftGuard('googlebooks.apiKey')
  const [clearError, setClearError] = useState<{ key: string; msg: string } | null>(null)
  // candidate: the result is for a typed token that is not saved.
  const [hardcoverTestResult, setHardcoverTestResult] = useState<(HardcoverTestResult & { testing?: boolean; candidate?: boolean }) | null>(null)
  const [systemStatus, setSystemStatus] = useState<SystemStatus | null>(null)
  const [saving, setSaving] = useState<string | null>(null)

  useEffect(() => {
    api.listSettings()
      .then(list => {
        const map: Record<string, string> = {}
        list.forEach(s => { map[s.key] = s.value })
        setSettings(map)
      })
      .catch(console.error)
      .finally(() => setLoading(false))
    api.status().then(setSystemStatus).catch(console.error)
  }, [])

  const refreshSystemStatus = async () => {
    try {
      setSystemStatus(await api.status())
    } catch (err) {
      console.error(err)
    }
  }

  // The commit requests throw on failure so the field can toast and keep the
  // typed text (#4074). A saved secret empties its box: the key is write only.
  // Clear and Test are not disabled while a key saves: they wait for it.
  const googleSave = useRef<Promise<unknown>>(Promise.resolve())
  const saveGoogleKey = (value: string) => {
    const run = (async () => {
      setSaving('googlebooks.apiKey')
      setClearError(null)
      try {
        await api.setSetting('googlebooks.apiKey', value)
        // Write only: the saved key is never shown, so the box empties (#4074).
        setSettings(s => ({ ...s, 'googlebooks.apiKey': '' }))
        googleGuard.release()
        await refreshSystemStatus()
      } finally {
        setSaving(null)
      }
    })()
    googleSave.current = run.catch(() => undefined)
    return run
  }

  const tokenSave = useRef<Promise<unknown>>(Promise.resolve())
  const saveHardcoverToken = (value: string) => {
    const run = (async () => {
      setSaving('hardcover.api_token')
      setHardcoverTestResult(null)
      setClearError(null)
      try {
        await api.setSetting('hardcover.api_token', value.trim())
        setHardcoverDraft('')
        hardcoverGuard.release()
        await refreshSystemStatus()
      } finally {
        setSaving(null)
      }
    })()
    tokenSave.current = run.catch(() => undefined)
    return run
  }

  // The server refuses a DELETE of a secret, so clearing is a write of "".
  const clearKey = async (key: string, name: string, empty: () => void) => {
    setSaving(key)
    setClearError(null)
    try {
      await autoSave(key, () => api.setSetting(key, ''), {
        name,
        rethrow: true,
        success: field => t('settings.toast.cleared', '{{name}} cleared', { name: field }),
      })
      empty()
      await refreshSystemStatus()
    } catch (err) {
      setClearError({ key, msg: errorText(err, t('settings.apiKeys.clearFailed', 'The saved value was not cleared.')) })
    } finally {
      setSaving(null)
    }
  }

  // Clear holds the typed text first, so a blur while it runs, or after it is
  // refused, does not save that text over the stored value.
  const clearHardcoverToken = async () => {
    hardcoverGuard.hold(hardcoverDraft.current)
    await tokenSave.current
    setHardcoverTestResult(null)
    await clearKey('hardcover.api_token', t('settings.general.hardcoverApiToken', 'Hardcover API Token'), () => { setHardcoverDraft(''); hardcoverGuard.release() })
  }

  const clearGoogleKey = async () => {
    googleGuard.hold(settings['googlebooks.apiKey'] ?? '')
    await googleSave.current
    await clearKey('googlebooks.apiKey', t('settings.general.googleBooksKey'), () => { setSettings(s => ({ ...s, 'googlebooks.apiKey': '' })); googleGuard.release() })
  }

  // A typed token is tested as it is, without saving it, and a blur does not
  // save it until it has passed. With an empty box the saved token is tested.
  const testHardcover = async () => {
    hardcoverGuard.hold(hardcoverDraft.current)
    await tokenSave.current
    const typed = hardcoverDraft.current
    const candidate = typed.trim()
    const base = { ok: false, tokenConfigured: hardcoverTokenConfigured, searchResults: 0, catalogOk: false, candidate: candidate !== '' }
    setHardcoverTestResult({ ...base, testing: true })
    let result: typeof base & Partial<HardcoverTestResult>
    try {
      result = { ...base, ...await api.testHardcover(candidate || undefined) }
    } catch (err) {
      result = { ...base, error: errorText(err, t('settings.apiKeys.hardcoverTestFailed', 'Hardcover API test failed')) }
    }
    // The box changed while this ran: the answer is about something else.
    if (hardcoverDraft.current !== typed) {
      setHardcoverTestResult(null)
      return
    }
    if (result.ok) hardcoverGuard.release()
    setHardcoverTestResult(result)
    await refreshSystemStatus()
  }

  const toggleEnhancedHardcover = async () => {
    const current = (settings['hardcover.enhanced_series_enabled'] ?? 'false').toLowerCase()
    const next = current === 'true' ? 'false' : 'true'
    setSettings(s => ({ ...s, 'hardcover.enhanced_series_enabled': next }))
    setSaving('hardcover.enhanced_series_enabled')
    try {
      await autoSave('hardcover.enhanced_series_enabled', () => api.setSetting('hardcover.enhanced_series_enabled', next), {
        rethrow: true,
        previous: settings['hardcover.enhanced_series_enabled'],
        next,
        revert: to => restoreSetting(setSettings, 'hardcover.enhanced_series_enabled', to),
      })
      await refreshSystemStatus()
    } catch (err) {
      console.error(err)
    } finally {
      setSaving(null)
    }
  }

  if (loading) return <div className="text-fg-muted">{t('common.loading')}</div>

  const hardcoverTokenConfigured = systemStatus?.hardcoverTokenConfigured ?? false
  const googleKeyConfigured = systemStatus?.googleBooksKeyConfigured ?? false
  const enhancedHardcoverAdminEnabled = (settings['hardcover.enhanced_series_enabled'] ?? 'false').toLowerCase() === 'true'
  const enhancedHardcoverEnabled = systemStatus?.enhancedHardcoverApi ?? false
  const enhancedHardcoverReason = systemStatus?.enhancedHardcoverDisabledReason
  const enhancedHardcoverStatus = enhancedHardcoverEnabled
    ? t('settings.general.enhancedHardcoverStatusEnabled', 'Enabled')
    : enhancedHardcoverReason === 'env_disabled'
      ? t('settings.general.enhancedHardcoverStatusEnvDisabled', 'Disabled by BINDERY_ENHANCED_HARDCOVER_API=false.')
      : enhancedHardcoverReason === 'missing_token'
        ? t('settings.general.enhancedHardcoverStatusMissingToken', 'Add a Hardcover API token to enable this feature.')
        : t('settings.general.enhancedHardcoverStatusAdminDisabled', 'Turn this on to enable enhanced series features.')

  return (
    <div className="space-y-8">
      {/* API Keys */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.apiKeys')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-4">
          <div id="googlebooks.apiKey">
            <div className="flex items-center justify-between gap-3 mb-1">
              <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted">{t('settings.general.googleBooksKey')}</label>
              <span id={`${fid}-gb-key-state`} className={`text-[11px] font-medium ${googleKeyConfigured ? 'text-accent-text' : 'text-fg-muted'}`}>
                {googleKeyConfigured
                  ? t('settings.general.googleBooksKeyConfigured', 'Key configured')
                  : t('settings.general.googleBooksKeyNotConfigured', 'No key configured')}
              </span>
            </div>
            <div className="flex flex-wrap gap-2">
              {/* A typed key commits on blur or Enter. An empty key is never sent
                  (the saved key is hidden, so empty means no change). */}
              <CommitInput id={`${fid}-1`}
                {...secretInputAttrs}
                aria-describedby={`${fid}-gb-key-state`}
                draft={googleGuard}
                settingKey="googlebooks.apiKey"
                name={t('settings.general.googleBooksKey')}
                value={settings['googlebooks.apiKey'] ?? ''}
                onChange={v => setSettings(s => ({ ...s, 'googlebooks.apiKey': v }))}
                save={saveGoogleKey}
                saved=""
                validate={v => v.trim() !== ''}
                // Until the status is known, assume a key may be saved.
                placeholder={systemStatus?.googleBooksKeyConfigured === false
                  ? t('settings.general.googleBooksKeyPlaceholder', 'Paste a Google Books API key')
                  : t('settings.general.googleBooksKeyHiddenPlaceholder', 'Saved key is hidden. Enter a new key to replace it.')}
                type="password"
                className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
              />
              {googleKeyConfigured && (
                <button
                  {...googleGuard.actionProps}
                  onClick={clearGoogleKey}
                  className="touch-target px-3 py-2 bg-slate-300 dark:bg-zinc-700 hover:bg-slate-400 dark:hover:bg-zinc-600 rounded text-xs font-medium disabled:opacity-50"
                  aria-label={t('settings.general.googleBooksClearKey', 'Clear Google Books API key')}
                >
                  {t('common.clear', 'Clear')}
                </button>
              )}
            </div>
            {clearError?.key === 'googlebooks.apiKey' && <p className="mt-1 text-xs text-danger">{clearError.msg}</p>}
          </div>

          <div className="border-t border-slate-200 dark:border-zinc-800 pt-4 space-y-3">
            {systemStatus?.hardcoverPausedUntil && Date.parse(systemStatus.hardcoverPausedUntil) > Date.now() && (
              <p role="status" className="text-sm text-warning">
                {t('settings.general.hardcoverPausedUntil', { time: new Date(systemStatus.hardcoverPausedUntil).toLocaleString() })}
              </p>
            )}
            {systemStatus?.hardcoverTokenRejected && (
              <p role="alert" className="text-sm text-danger">
                {t('settings.general.hardcoverTokenRejected')}
              </p>
            )}
            <div id="hardcover.api_token">
              <div className="flex items-center justify-between gap-3 mb-1">
                <label className="block text-xs text-fg-muted">
                  {t('settings.general.hardcoverApiToken', 'Hardcover API Token')}
                </label>
                <span id={`${fid}-hc-token-state`} className={`text-[11px] font-medium ${hardcoverTokenConfigured ? 'text-success' : 'text-fg-muted'}`}>
                  {hardcoverTokenConfigured
                    ? t('settings.general.hardcoverTokenConfigured', 'Token configured')
                    : t('settings.general.hardcoverTokenNotConfigured', 'No token configured')}
                </span>
              </div>
              <div className="flex flex-wrap gap-2">
                <CommitInput
                  {...secretInputAttrs}
                  id={`${fid}-hc-token`}
                  aria-describedby={`${fid}-hc-token-state`}
                  settingKey="hardcover.api_token"
                  name={t('settings.general.hardcoverApiToken', 'Hardcover API Token')}
                  draft={hardcoverGuard}
                  value={hardcoverToken}
                  onChange={v => { setHardcoverDraft(v); setHardcoverTestResult(null) }}
                  save={saveHardcoverToken}
                  saved=""
                  validate={v => v.trim() !== ''}
                  placeholder={hardcoverTokenConfigured
                    ? t('settings.general.hardcoverApiTokenConfiguredPlaceholder', 'Saved token is hidden. Enter a new token to rotate it.')
                    : t('settings.general.hardcoverApiTokenPlaceholder', 'Paste a Hardcover API token')}
                  type="password"
                  className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
                />
                {hardcoverTokenConfigured && (
                  <button
                    {...hardcoverGuard.actionProps}
                    onClick={clearHardcoverToken}
                    className="touch-target px-3 py-2 bg-slate-300 dark:bg-zinc-700 hover:bg-slate-400 dark:hover:bg-zinc-600 rounded text-xs font-medium disabled:opacity-50"
                    aria-label={t('settings.general.hardcoverClearToken', 'Clear Hardcover API token')}
                  >
                    {t('common.clear', 'Clear')}
                  </button>
                )}
                <button
                  {...hardcoverGuard.actionProps}
                  // aria-disabled while testing: a disabled button drops focus,
                  // and focus leaving the group is what saves the box.
                  onClick={hardcoverTestResult?.testing ? undefined : testHardcover}
                  aria-disabled={hardcoverTestResult?.testing || undefined}
                  disabled={!hardcoverTokenConfigured && !hardcoverToken.trim()}
                  className="touch-target px-3 py-2 bg-slate-300 dark:bg-zinc-700 hover:bg-slate-400 dark:hover:bg-zinc-600 rounded text-xs font-medium disabled:opacity-50 aria-disabled:opacity-50"
                  aria-label={t('settings.general.hardcoverTestApi', 'Test Hardcover API')}
                >
                  {hardcoverTestResult?.testing ? t('common.testing', 'Testing…') : t('common.test', 'Test')}
                </button>
              </div>
              <a
                href="https://hardcover.app/account/api"
                target="_blank"
                rel="noopener noreferrer"
                className="inline-block mt-1 text-xs text-accent-text hover:underline touch-target"
              >
                {t('settings.general.hardcoverApiTokenLink', 'Create or copy a Hardcover API token')}
              </a>
              {hardcoverTestResult && !hardcoverTestResult.testing && (
                <p className={`mt-1 text-xs ${hardcoverTestResult.ok ? 'text-success' : 'text-danger'}`}>
                  {hardcoverTestResult.ok
                    ? (hardcoverTestResult.message || t('settings.general.hardcoverTestOk', 'Hardcover API connected.'))
                    : (hardcoverTestResult.error || t('settings.general.hardcoverTestFailed', 'Hardcover API test failed.'))}
                </p>
              )}
              {hardcoverTestResult?.candidate && !hardcoverTestResult.testing && (
                <p className="mt-1 text-xs text-fg-muted">
                  {hardcoverTestResult.ok
                    ? t('settings.apiKeys.candidatePassed', 'The typed token works but is not saved yet. Press Enter in the box to save it.')
                    : t('settings.apiKeys.candidateFailed', 'The saved token was not changed.')}
                </p>
              )}
              {clearError?.key === 'hardcover.api_token' && <p className="mt-1 text-xs text-danger">{clearError.msg}</p>}
            </div>

            <div id="hardcover.enhanced_series_enabled" className="flex items-center justify-between gap-4">
              <div className="min-w-0">
                <label className="block text-sm font-medium text-slate-800 dark:text-zinc-200">
                  {t('settings.general.enhancedHardcoverSeries', 'Enhanced Hardcover series')}
                </label>
                <FieldValue for="enhanced-hardcover-series" value={enhancedHardcoverAdminEnabled ? t('settings.currentValue.enabled', 'On') : t('settings.currentValue.disabled', 'Off')} flush />
                <p className="text-xs text-fg-muted mt-0.5">
                  {t('settings.general.enhancedHardcoverSeriesHint', 'Use Hardcover-backed series matching, catalog diffs, and missing-book fill.')}
                </p>
                <p className={`text-xs mt-1 ${enhancedHardcoverEnabled ? 'text-success' : 'text-fg-muted'}`}>
                  {enhancedHardcoverStatus}
                </p>
              </div>
              <Toggle
                describedBy={fieldValueId('enhanced-hardcover-series')}
                checked={enhancedHardcoverAdminEnabled}
                onChange={toggleEnhancedHardcover}
                disabled={saving === 'hardcover.enhanced_series_enabled'}
                title={enhancedHardcoverAdminEnabled ? t('common.disable') : t('common.enable')}
              />
            </div>
          </div>
        </div>
      </section>

      {/* OPDS */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.opds')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div>
            <span className="block text-xs font-medium text-fg-muted mb-1">{t('settings.general.opdsFeedUrl')}</span>
            <div className="flex items-center gap-2">
              <code className="flex-1 text-xs bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 px-2 py-1.5 rounded font-mono break-all">
                {window.location.origin}{BINDERY_BASE}/opds
              </code>
              <button
                onClick={() => opdsClipboard.copy(window.location.origin + BINDERY_BASE + '/opds')}
                className={`touch-target px-3 py-1.5 ${slateFill} rounded text-xs font-medium flex-shrink-0`}
              >
                {opdsClipboard.status === 'copied' ? t('common.copied', 'Copied') : t('settings.general.copy')}
              </button>
            </div>
            {opdsClipboard.status === 'manual' && (
              <ClipboardManualFallback text={opdsClipboard.manualText} className="mt-2" />
            )}
            <p className="text-xs text-fg-muted mt-1.5">{t('settings.general.opdsHint')}</p>
          </div>
        </div>
      </section>
    </div>
  )
}
