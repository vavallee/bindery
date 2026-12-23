import { useCallback, useEffect, useRef, useState, useId } from 'react'
import { useTranslation } from 'react-i18next'
import { restoreSetting, useAutoSave } from './useAutoSave'
import RichText from '../../components/RichText'
import Alert from '../../components/Alert'
import {
  api,
  CalibreImportProgress,
  CalibreImportRun,
  CalibreRollbackResult,
  CalibreSyncProgress,
  type SettingSaveResult,
} from '../../api/client'
import Toggle from './Toggle'
import FieldValue from './FieldValue'
import { fieldValueId } from './fieldValueId'
import { CommitInput } from './CommitField'
import { sameServiceURL } from './serviceUrl'
import { isAbsolutePathOrEmpty } from './fieldRules'
import CalibreDeliveryPanel from './CalibreDeliveryPanel'
import { secretInputAttrs, urlInputAttrs } from '../../util/inputAttrs'
import { useModal } from '../../components/useModal'
import { primaryFill, slateFill } from '../../components/buttons'
import { errorText } from '../../util/errorText'

// The code the server puts on a calibredb mode it cannot run because there is
// no calibredb where Bindery runs (#1940), on a Test failure and on a save.
const CALIBREDB_MISSING = 'calibredb_missing'

// calibredbMissingReason returns the server's reason when err is a Test
// failure for a missing calibredb, and null for any other failure.
function calibredbMissingReason(err: unknown): string | null {
  // Read off the body the way the warning below is, rather than by class, so
  // an error from any request helper shape is understood.
  const body = (err as { body?: { code?: unknown } } | null)?.body
  if (body?.code !== CALIBREDB_MISSING) return null
  return err instanceof Error ? err.message : ''
}

// The library import summary, one phrase per count, each with its plural forms.
const CALIBRE_IMPORT_STATS = [
  ['authorsAdded', 'settings.calibre.import.stats.authorsAdded'],
  ['booksAdded', 'settings.calibre.import.stats.booksAdded'],
  ['editionsAdded', 'settings.calibre.import.stats.editionsAdded'],
  ['duplicatesMerged', 'settings.calibre.import.stats.duplicatesMerged'],
  ['skipped', 'settings.calibre.import.stats.skipped'],
] as const

export default function CalibreTab() {
  const { t } = useTranslation()
  const [settings, setSettings] = useState<Record<string, string>>({})
  const [loading, setLoading] = useState(true)

  useEffect(() => {
    api.listSettings()
      .then(list => {
        const map: Record<string, string> = {}
        list.forEach(s => { map[s.key] = s.value })
        setSettings(map)
      })
      .catch(console.error)
      .finally(() => setLoading(false))
  }, [])

  const saveSetting = async (key: string, onSaved?: (res: SettingSaveResult | undefined) => void, value?: string): Promise<string | null> => {
    try {
      const res = await api.setSetting(key, value ?? settings[key] ?? '')
      onSaved?.(res)
      return null
    } catch (err) {
      const fallback = t('settings.calibre.errors.save', 'Save failed')
      return errorText(err, fallback) || fallback
    }
  }

  if (loading) return <div className="text-fg-muted">{t('common.loading', 'Loading…')}</div>

  return (
    <div className="space-y-8">
      <CalibreSection settings={settings} setSettings={setSettings} saveSetting={saveSetting} />
    </div>
  )
}

// CalibreSection renders the calibre.* settings fields plus a Test button
// that hits /calibre/test.
function CalibreSection({
  settings,
  setSettings,
  saveSetting,
}: {
  settings: Record<string, string>
  setSettings: (fn: (prev: Record<string, string>) => Record<string, string>) => void
  saveSetting: (key: string, onSaved?: (res: SettingSaveResult | undefined) => void, value?: string) => Promise<string | null>
}) {
  const fid = useId()
  const { t } = useTranslation()
  const autoSave = useAutoSave()
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<{ ok: boolean; msg: string; detail?: string; warning?: string; note?: string } | null>(null)
  const [saveError, setSaveError] = useState<{ key: string; msg: string } | null>(null)
  const [importProgress, setImportProgress] = useState<CalibreImportProgress | null>(null)
  const [importError, setImportError] = useState<string | null>(null)
  const [syncProgress, setSyncProgress] = useState<CalibreSyncProgress | null>(null)
  const [syncError, setSyncError] = useState<string | null>(null)
  const [syncModalOpen, setSyncModalOpen] = useState(false)
  const [bridgeReachable, setBridgeReachable] = useState<boolean | null>(null)
  // Set when calibredb mode is on and there is no calibredb where Bindery
  // runs, as on the official image (#1940). Holds the server's reason.
  const [calibredbMissing, setCalibredbMissing] = useState<string | null>(null)
  // Whether a plugin API key is saved. The key is never sent to the browser,
  // so /system/status says. null is unknown, which still warns.
  const [keySaved, setKeySaved] = useState<boolean | null>(null)
  // Recent imports + rollback (issue #643).
  const [runs, setRuns] = useState<CalibreImportRun[]>([])
  const [rollbackRun, setRollbackRun] = useState<CalibreImportRun | null>(null)

  // Throws on failure: the commit fields (CommitInput) toast and keep the typed
  // text on a rejected promise, and the message stays inline (#4074).
  // pendingSaves holds the saves still in flight. A click on Test blurs the field it comes from, so
  // Test waits for that save instead of probing the old configuration.
  const pendingSaves = useRef<Promise<unknown> | null>(null)
  const saveSettingWithErrorThrowing = (key: string, value: string, onSaved?: (res: SettingSaveResult | undefined) => void) => {
    const run = (async () => {
      // Only this field's: saving the next one must not hide why the last failed.
      setSaveError(e => (e?.key === key ? null : e))
      setTestResult(null)
      const err = await saveSetting(key, onSaved, value)
      if (err !== null) {
        setSaveError({ key, msg: err })
        throw new Error(err)
      }
    })()
    const pending: Promise<unknown> = Promise.all([pendingSaves.current, run.catch(() => undefined)])
      .then(() => { if (pendingSaves.current === pending) pendingSaves.current = null })
    pendingSaves.current = pending
    return run
  }
  // Escape puts the saved value back, so a refused save has nothing left to explain.
  const undoEdit = (key: string, value: string) => {
    setSaveError(e => (e?.key === key ? null : e))
    setSettings(s => ({ ...s, [key]: value }))
  }
  // The Bridge connection (URL, API key, push path remap) is a form with one
  // Save button, like the indexer and download client forms: the three only
  // make sense together, and the URL save drops the key saved for the old one.
  // null and '' mean nothing typed.
  const [bridge, setBridge] = useState<{ url: string | null; key: string; remap: string | null }>({ url: null, key: '', remap: null })
  const [saving, setSaving] = useState(false)
  const savingRef = useRef(false)
  // Re-probe after a saved key; a saved URL is already in settings.
  const [savedKeyRevision, setSavedKeyRevision] = useState(0)

  // Legacy fallback: a pre-migration DB with `calibre.enabled=true` but no
  // mode set should still render as 'calibredb' so the user's existing
  // setup is visible in the UI.
  const rawMode = settings['calibre.mode'] ?? ''
  const legacyEnabled = (settings['calibre.enabled'] ?? 'false').toLowerCase() === 'true'
  const mode: 'off' | 'calibredb' | 'plugin' =
    rawMode === 'calibredb' || rawMode === 'off' || rawMode === 'plugin'
      ? rawMode
      : legacyEnabled
      ? 'calibredb'
      : 'off'
  // Pull (#2833) only applies in plugin mode: the plugin connects to
  // Bindery, so there is no plugin URL to reach and no path to remap.
  const transport: 'push' | 'pull' = settings['calibre.plugin_transport'] === 'pull' ? 'pull' : 'push'
  const pulling = mode === 'plugin' && transport === 'pull'
  const libraryImportEnabled = (settings['calibre.library_import_enabled'] ?? 'false').toLowerCase() === 'true'
  const syncOnStartup = (settings['calibre.sync_on_startup'] ?? 'false').toLowerCase() === 'true'
  const lastImportAt = settings['calibre.last_import_at'] ?? ''

  // Hydrate progress on mount so navigating back mid-import still shows
  // the live bar instead of a dead "Import library" button.
  const refreshRuns = useCallback(() => {
    api.calibreRuns(10).then(setRuns).catch(() => {})
  }, [])

  useEffect(() => {
    api.calibreImportStatus().then(setImportProgress).catch(() => {})
    api.calibreSyncStatus().then(p => {
      setSyncProgress(p)
      // If Push all is still queueing when the tab mounts, surface the
      // modal so the user can watch it finish. Books merely waiting for
      // Calibre do not reopen it: that can last as long as Calibre stays
      // closed, and the delivery queue section shows it anyway.
      if (p.queueing) setSyncModalOpen(true)
    }).catch(() => {})
    refreshRuns()
  }, [refreshRuns])

  // Refresh runs after an import finishes so the new run shows up without
  // requiring a manual click.
  useEffect(() => {
    if (!importProgress) return
    if (importProgress.running) return
    refreshRuns()
  }, [importProgress, refreshRuns])

  // Silently probe plugin reachability so the "Push all to Calibre"
  // button can enable/disable without the user having to click Test
  // first. Re-probes when the mode changes or a URL or key is saved. settings
  // holds only saved values for these, so typing never probes.
  const savedURL = settings['calibre.plugin_url'] ?? ''
  useEffect(() => {
    if (mode !== 'plugin' || pulling || !savedURL) {
      setBridgeReachable(null)
      return
    }
    let cancelled = false
    api.testCalibre()
      .then(() => { if (!cancelled) setBridgeReachable(true) })
      .catch(() => { if (!cancelled) setBridgeReachable(false) })
    return () => { cancelled = true }
  }, [mode, pulling, savedURL, savedKeyRevision])

  useEffect(() => {
    if (mode !== 'plugin') return
    const load = async () => {
      try {
        const configured = (await api.status())?.calibrePluginKeyConfigured
        // A save made meanwhile knows better than this answer.
        if (configured !== undefined) setKeySaved(current => current ?? configured)
      } catch { /* unknown: keep warning */ }
    }
    void load()
  }, [mode])

  // calibredb mode on a Bindery with no calibredb saves and then drops every
  // import without a word (#1940), so check whenever the tab shows that mode,
  // not only when the user thinks to press Test.
  useEffect(() => {
    if (mode !== 'calibredb') {
      setCalibredbMissing(null)
      return
    }
    let cancelled = false
    api.testCalibre()
      .then(() => { if (!cancelled) setCalibredbMissing(null) })
      .catch(err => {
        if (cancelled) return
        const missing = calibredbMissingReason(err)
        if (missing) setCalibredbMissing(missing)
      })
    return () => { cancelled = true }
  }, [mode])

  // Poll while an import is running.
  useEffect(() => {
    if (!importProgress?.running) return
    const id = setInterval(() => {
      api.calibreImportStatus().then(setImportProgress).catch(() => {})
    }, 1000)
    return () => clearInterval(id)
  }, [importProgress?.running])

  // Poll while a bulk sync is running: every 2s while the modal is open or
  // the run is still queueing, and slowly while books merely wait for
  // Calibre with the modal closed.
  const syncFast = syncModalOpen || !!syncProgress?.queueing
  useEffect(() => {
    if (!syncProgress?.running) return
    const id = setInterval(() => {
      api.calibreSyncStatus().then(setSyncProgress).catch(() => {})
    }, syncFast ? 2000 : 15000)
    return () => clearInterval(id)
  }, [syncProgress?.running, syncFast])

  const startImport = async () => {
    setImportError(null)
    try {
      const p = await api.calibreImportStart()
      setImportProgress(p)
    } catch (err) {
      setImportError(errorText(err, t('settings.calibre.errors.importStart', 'Import failed to start')))
    }
  }

  const startSync = async () => {
    setSyncError(null)
    setSyncModalOpen(true)
    try {
      const p = await api.calibreSyncStart()
      setSyncProgress(p)
    } catch (err) {
      setSyncError(err instanceof Error ? err.message : t('settings.calibre.pushAll.startFailed'))
    }
  }

  // In pull there is nothing to probe: the plugin connects to Bindery. The
  // useful answer is when it last did.
  const reportLastCheckIn = async () => {
    try {
      const s = await api.calibreDeliverySummary()
      const seen = s.pull?.lastSeen
      if (!seen) {
        setTestResult({ ok: false, msg: t('settings.calibre.transport.testNeverCheckedIn') })
        return
      }
      const time = new Date(seen).toLocaleString()
      setTestResult({
        ok: true,
        msg: s.pull?.pluginVersion
          ? t('settings.calibre.transport.testLastCheckInVersion', { time, version: s.pull.pluginVersion })
          : t('settings.calibre.transport.testLastCheckIn', { time }),
      })
    } catch (err) {
      setTestResult({
        ok: false,
        msg: t('settings.calibre.transport.testFailed', { error: err instanceof Error ? err.message : String(err) }),
      })
    }
  }

  // A calibredb mode or binary path save says whether calibredb can run
  // (#1940): set the banner from its warning, or clear it when there is none.
  const applyCalibredbWarning = (res: SettingSaveResult | undefined) => {
    setCalibredbMissing(res?.warningCode === CALIBREDB_MISSING ? (res.warning ?? '') : null)
  }

  const savedRemap = settings['calibre.push_path_remap'] ?? ''
  const urlValue = bridge.url ?? savedURL
  // Pull has neither a URL nor a remap: only the key is on the form.
  const urlDirty = !pulling && bridge.url !== null && bridge.url.trim() !== savedURL
  const keyDirty = bridge.key.trim() !== ''
  const remapDirty = !pulling && bridge.remap !== null && bridge.remap !== savedRemap
  const dirty = urlDirty || keyDirty || remapDirty
  // A key belongs to a URL, so it is never saved without one.
  const keyWithoutURL = mode === 'plugin' && !pulling && keyDirty && urlValue.trim() === ''
  const urlMoves = urlDirty && !sameServiceURL(savedURL, urlValue)

  const runTest = async () => {
    // A typed key with an emptied URL box must not go to the saved URL.
    if (testing || savingRef.current || keyWithoutURL) return
    setTesting(true)
    if (pendingSaves.current) await pendingSaves.current
    setTestResult(null)
    if (pulling) {
      await reportLastCheckIn()
      setTesting(false)
      return
    }
    const isPlugin = mode === 'plugin'
    const url = isPlugin && urlDirty ? urlValue.trim() : ''
    const key = isPlugin ? bridge.key.trim() : ''
    const typed = url !== '' || key !== ''
    const emptyURL = isPlugin && urlDirty && urlValue.trim() === ''
    const notes = (passed: boolean, withheld: unknown) => [
      isPlugin && remapDirty ? t('settings.calibre.test.unsavedRemap', 'The typed push path remap is not saved, so the saved one was tested.') : '',
      emptyURL ? t('settings.calibre.test.emptyUrl', 'The Plugin URL box is empty, so the saved URL was tested.') : '',
      withheld ? t('settings.calibre.test.savedKeyWithheld', 'The saved API key is only sent to the saved URL, so no key was sent. Type the key in the API key box to test this URL with it.') : '',
      url && passed ? t('settings.calibre.test.typedUrlPassed', 'The typed URL is not saved yet. Press Save to keep it.') : '',
      url && !passed ? t('settings.calibre.test.typedUrlFailed', 'The saved URL was not changed.') : '',
      key && passed ? t('settings.calibre.test.typedKeyPassed', 'The typed key is not saved yet. Press Save to keep it.') : '',
      key && !passed ? t('settings.calibre.test.typedKeyFailed', 'The saved key was not changed.') : '',
    ].filter(Boolean).join(' ') || undefined
    try {
      const r = await api.testCalibre(typed ? { ...(url ? { pluginUrl: url } : {}), ...(key ? { apiKey: key } : {}) } : undefined)
      const prefix = isPlugin ? t('settings.calibre.test.pluginReachable', '✓ Plugin reachable') : t('settings.calibre.test.calibredbReachable', '✓ calibredb reachable')
      const detail = r.version || r.message
      setTestResult({
        ok: true,
        msg: detail ? `${prefix} — ${detail}` : prefix,
        // The version wins the headline, which used to hide what the path
        // probe found. Show it underneath whenever a book was checked, or
        // when the probe says only the root was (#2831).
        detail: r.version && r.message && r.message !== 'plugin reachable' ? r.message : undefined,
        warning: r.warning || undefined,
        note: notes(true, r.savedKeyWithheld),
      })
      // Mirror into bridgeReachable so the Push-all button flips to enabled
      // on a successful manual test, without waiting for the silent probe
      // to re-fire (which only follows mode changes and saves).
      // A typed URL or key says nothing about whether the saved pair works.
      if (isPlugin) { if (!typed) setBridgeReachable(true) }
      // calibredb answered, so whatever the banner said no longer holds.
      else setCalibredbMissing(null)
    } catch (err) {
      const reason = errorText(err, t('settings.calibre.test.failed', 'Test failed'))
      const missing = calibredbMissingReason(err)
      if (missing) setCalibredbMissing(missing)
      const prefix = isPlugin ? t('settings.calibre.test.pluginUnreachable', '✗ Could not reach plugin') : t('settings.calibre.test.calibredbUnreachable', '✗ calibredb unreachable')
      const body = (err as { body?: { warning?: unknown; savedKeyWithheld?: unknown } } | null)?.body
      const warning = typeof body?.warning === 'string' && body.warning ? body.warning : undefined
      const note = notes(false, body?.savedKeyWithheld)
      setTestResult({ ok: false, msg: `${prefix} — ${reason}`, warning, note })
      if (isPlugin && !typed) setBridgeReachable(false)
    } finally {
      setTesting(false)
    }
  }

  // One request at a time, only what changed, stopping at the first failure:
  // the URL first (it drops the old key), then the key for it, then the remap.
  const saveBridge = async () => {
    if (savingRef.current || testing || !dirty || keyWithoutURL) return
    savingRef.current = true
    setSaving(true)
    setSaveError(null)
    setTestResult(null)
    const steps = [
      { field: 'url', key: 'calibre.plugin_url', name: t('settings.calibre.fields.pluginUrl', 'Plugin URL'), value: urlDirty ? urlValue.trim() : null },
      { field: 'key', key: 'calibre.plugin_api_key', name: t('settings.calibre.fields.apiKey', 'API key'), value: keyDirty ? bridge.key.trim() : null },
      { field: 'remap', key: 'calibre.push_path_remap', name: t('settings.calibre.fields.pushRemap', 'Push path remap'), value: remapDirty ? bridge.remap : null },
    ] as const
    let moved = false
    for (const step of steps) {
      const value = step.value
      if (value === null) continue
      let error: string | null = null
      await autoSave(step.key, async () => {
        error = await saveSetting(step.key, undefined, value)
        if (error !== null) throw new Error(error)
      }, { name: step.name })
      if (error !== null) {
        const after = step.key === 'calibre.plugin_url' && keyDirty
          ? t('settings.calibre.form.keyNotSent', 'The API key was not sent.')
          : step.key === 'calibre.plugin_api_key' && moved
            ? t('settings.calibre.form.keyLost', 'The new URL was saved, which removed the old key. Press Save to try the new key again.')
            : ''
        setSaveError({ key: step.key, msg: [error, after].filter(Boolean).join(' ') })
        break
      }
      // A moved URL takes the saved key with it, if there was one.
      if (step.key === 'calibre.plugin_url' && urlMoves) {
        moved = keySaved !== false
        setKeySaved(false)
      }
      if (step.key === 'calibre.plugin_api_key') {
        setKeySaved(true)
        setSavedKeyRevision(n => n + 1)
      }
      else setSettings(current => ({ ...current, [step.key]: value }))
      setBridge(current => ({ ...current, [step.field]: step.field === 'key' ? '' : null }))
    }
    savingRef.current = false
    setSaving(false)
  }

  const cancelBridge = () => {
    setBridge({ url: null, key: '', remap: null })
    setSaveError(null)
    setTestResult(null)
  }

  const setMode = async (next: 'off' | 'calibredb' | 'plugin') => {
    // Typed connection fields belong to the form they were typed into.
    setBridge({ url: null, key: '', remap: null })
    setSaveError(null)
    setSettings(s => ({ ...s, 'calibre.mode': next }))
    setCalibredbMissing(null)
    const label = {
      off: t('settings.calibre.mode.off', 'Off'),
      calibredb: t('settings.calibre.mode.calibredb', 'calibredb CLI'),
      plugin: t('settings.calibre.mode.plugin', 'Calibre Bridge plugin'),
    }[next]
    const res = await autoSave('calibre.mode', () => api.setSetting('calibre.mode', next), {
      value: label,
      previous: settings['calibre.mode'],
      next,
      revert: to => restoreSetting(setSettings, 'calibre.mode', to),
    })
    if (res) applyCalibredbWarning(res)
  }

  const setTransport = async (next: 'push' | 'pull') => {
    // A key typed for one transport must not be saved under the other.
    setBridge({ url: null, key: '', remap: null })
    setTestResult(null)
    setSaveError(null)
    setSettings(s => ({ ...s, 'calibre.plugin_transport': next }))
    await autoSave('calibre.plugin_transport', () => api.setSetting('calibre.plugin_transport', next), { value: t(next === 'push' ? 'settings.calibre.transport.push' : 'settings.calibre.transport.pull'), previous: settings['calibre.plugin_transport'], next, revert: to => restoreSetting(setSettings, 'calibre.plugin_transport', to) })
  }

  return (
    <section>
      <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">Calibre</h3>
      <p className="text-xs text-fg-muted mb-3">
        <RichText text={t('settings.calibre.intro', 'Calibre only knows about books recorded in its <code>metadata.db</code>; a file placed in its library folder is invisible to Calibre and to CWA. There are three ways to hand a book over: register it with Calibre after import (Write integration below), copy it into a CWA ingest folder (the CWA section below), or let CWA or Calibre own the library and feed it from a drop folder (Import Mode External, on the File Naming tab). Neither the write integration nor the CWA mirror runs in External import mode. The <guide>Calibre integration guide</guide> compares them.')} components={{ code: <code className="text-[11px] bg-slate-200 dark:bg-zinc-800 px-1 rounded" />, guide: <a href="https://github.com/vavallee/bindery/blob/main/docs/Calibre-Integration-Wiki.md" target="_blank" rel="noopener noreferrer" className="text-accent-text underline" /> }} />
      </p>
      <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-4">

        {/* Shared library path — used by both write integration and library import */}
        <div id="calibre.library_path">
          <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">{t('settings.calibre.fields.libraryPath', 'Library path')}</label>
          <p className="text-xs text-fg-muted mb-2">
            <RichText text={t('settings.calibre.fields.libraryPathHint', 'Directory containing <code>metadata.db</code>. Used by both the write integration and library import.')} components={{ code: <code className="text-[11px] bg-slate-200 dark:bg-zinc-800 px-1 rounded" /> }} />
          </p>
          <div className="flex flex-wrap gap-2">
            <CommitInput id={`${fid}-1`}
              settingKey="calibre.library_path"
              name={t('settings.calibre.fields.libraryPath', 'Library path')}
              value={settings['calibre.library_path'] ?? ''}
              onChange={v => setSettings(s => ({ ...s, 'calibre.library_path': v }))}
              onRevert={v => undoEdit('calibre.library_path', v)}
              save={v => saveSettingWithErrorThrowing('calibre.library_path', v)}
              validate={isAbsolutePathOrEmpty}
              invalidMessage={t('settings.commit.invalidPath')}
              placeholder="/data/calibre-library"
              className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
            />
          </div>
          {saveError?.key === 'calibre.library_path' && (
            <p className="text-xs text-danger mt-1">{saveError.msg}</p>
          )}
        </div>

        <div id="calibre.mode" className="pt-1 border-t border-slate-200 dark:border-zinc-800">
          <label className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-2 mt-3">{t('settings.calibre.mode.heading', 'Write integration')}</label>
          <FieldValue for="calibre-mode" value={mode === 'calibredb' ? t('settings.calibre.mode.calibredb', 'calibredb CLI') : mode === 'plugin' ? t('settings.calibre.mode.plugin', 'Calibre Bridge plugin') : t('settings.calibre.mode.off', 'Off')} />
          <div role="radiogroup" aria-label={t('settings.calibre.mode.heading', 'Write integration')} aria-describedby={fieldValueId('calibre-mode')} className="space-y-1.5">
            {([
              { v: 'off', label: t('settings.calibre.mode.off', 'Off'), desc: t('settings.calibre.mode.offDesc', 'No Calibre call on import. The file lands in the Bindery library only.') },
              { v: 'calibredb', label: t('settings.calibre.mode.calibredb', 'calibredb CLI'), desc: t('settings.calibre.mode.calibredbDesc', 'Run calibredb add --with-library after each import. Calibre copies the file into its own library, so it exists twice. Needs calibredb inside the Bindery container or process; the official distroless image does not ship it.') },
              { v: 'plugin', label: t('settings.calibre.mode.plugin', 'Calibre Bridge plugin'), desc: t('settings.calibre.mode.pluginDesc', 'Hand each import to the Bindery Bridge plugin running inside Calibre, in another container or host. With the push transport only the path and metadata are sent, so Calibre must see the Bindery library; with pull the plugin downloads each book from Bindery itself.') },
            ] as const).map(opt => (
              <label key={opt.v} className="flex items-start gap-2 cursor-pointer pointer-coarse:py-3">
                <input
                  type="radio"
                  name="calibre-mode"
                  value={opt.v}
                  checked={mode === opt.v}
                  onChange={() => setMode(opt.v)}
                  className="mt-1"
                />
                <div>
                  <div className="text-sm text-slate-800 dark:text-zinc-200">{opt.label}</div>
                  <div className="text-xs text-fg-muted">{opt.desc}</div>
                </div>
              </label>
            ))}
          </div>
        </div>

        {mode === 'calibredb' && calibredbMissing !== null && (
          <Alert tier="error" className="text-xs" title={t('settings.calibre.calibredbMissing.title')}>
            <p>{t('settings.calibre.calibredbMissing.body')}</p>
            {calibredbMissing && <p className="mt-1 font-mono break-words">{calibredbMissing}</p>}
            <button
              type="button"
              onClick={() => setMode('plugin')}
              className="mt-2 text-accent-text underline"
            >
              {t('settings.calibre.calibredbMissing.switchToBridge')}
            </button>
          </Alert>
        )}

        {mode === 'calibredb' && (
          <div id="calibre.binary_path">
            <label htmlFor={`${fid}-2`} className="block text-xs text-fg-muted mb-1">{t('settings.calibre.fields.binaryPath', 'Binary path (optional)')}</label>
            <p className="text-xs text-fg-muted mb-2"><RichText text={t('settings.calibre.fields.binaryPathHint', 'Leave blank to resolve <code>calibredb</code> on PATH. Set explicitly when running in a container that bundles Calibre at a pinned location.')} components={{ code: <code className="text-[11px] bg-slate-200 dark:bg-zinc-800 px-1 rounded" /> }} /></p>
            <div className="flex flex-wrap gap-2">
              <CommitInput id={`${fid}-2`}
                settingKey="calibre.binary_path"
                name={t('settings.calibre.fields.binaryPath', 'Binary path (optional)')}
                value={settings['calibre.binary_path'] ?? ''}
                onChange={v => setSettings(s => ({ ...s, 'calibre.binary_path': v }))}
                onRevert={v => undoEdit('calibre.binary_path', v)}
                save={v => saveSettingWithErrorThrowing('calibre.binary_path', v, applyCalibredbWarning)}
                validate={isAbsolutePathOrEmpty}
                invalidMessage={t('settings.commit.invalidPath')}
                placeholder="/usr/bin/calibredb"
                className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
              />
            </div>
            {saveError?.key === 'calibre.binary_path' && (
              <p className="text-xs text-danger mt-1">{saveError.msg}</p>
            )}
          </div>
        )}

        {mode === 'plugin' && (
          <div id="calibre.plugin_transport" data-testid="calibre-transport">
            <label className="block text-xs text-fg-muted mb-1">{t('settings.calibre.transport.label')}</label>
            <FieldValue for="calibre-transport" value={transport === 'pull' ? t('settings.calibre.transport.pull') : t('settings.calibre.transport.push')} />
            <div role="radiogroup" aria-label={t('settings.calibre.transport.label')} aria-describedby={fieldValueId('calibre-transport')} className="space-y-1.5">
              {([
                { v: 'push', label: t('settings.calibre.transport.push'), desc: t('settings.calibre.transport.pushDesc') },
                { v: 'pull', label: t('settings.calibre.transport.pull'), desc: t('settings.calibre.transport.pullDesc') },
              ] as const).map(opt => (
                <label key={opt.v} className="flex items-start gap-2 cursor-pointer pointer-coarse:py-3">
                  <input
                    type="radio"
                    name="calibre-transport"
                    value={opt.v}
                    checked={transport === opt.v}
                    onChange={() => setTransport(opt.v)}
                    className="mt-1"
                  />
                  <div>
                    <div className="text-sm text-slate-800 dark:text-zinc-200">{opt.label}</div>
                    <div className="text-xs text-fg-muted">{opt.desc}</div>
                  </div>
                </label>
              ))}
            </div>
          </div>
        )}

        {mode !== 'off' && (
          <form noValidate onSubmit={e => { e.preventDefault(); void saveBridge() }} className="space-y-4">
          {mode === 'plugin' && !pulling && (
            <div id="calibre.plugin_url">
              <label htmlFor={`${fid}-3`} className="block text-xs text-fg-muted mb-1">{t('settings.calibre.fields.pluginUrl', 'Plugin URL')}</label>
              <p className="text-xs text-fg-muted mb-2">
                {t('settings.calibre.fields.pluginUrlHint', 'Base URL of the Bindery Bridge plugin’s HTTP server running inside Calibre.')}
              </p>
              <div className="flex flex-wrap gap-2">
                <input id={`${fid}-3`}
                  {...urlInputAttrs}
                  value={urlValue}
                  readOnly={saving}
                  onChange={e => setBridge(current => ({ ...current, url: e.target.value }))}
                  placeholder="http://calibre.default.svc:8099"
                  className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
                />
              </div>
              {saveError?.key === 'calibre.plugin_url' && (
                <p className="text-xs text-danger mt-1">{saveError.msg}</p>
              )}
            </div>
          )}

          {mode === 'plugin' && (
            <div id="calibre.plugin_api_key">
              <label htmlFor={`${fid}-4`} className="block text-xs text-fg-muted mb-1">{t('settings.calibre.fields.apiKey', 'API key')}</label>
              <p className="text-xs text-fg-muted mb-2">
                {pulling
                  ? t('settings.calibre.transport.apiKeyPullHelp')
                  : t('settings.calibre.fields.apiKeyHint', 'Bearer token configured in the plugin’s Calibre Preferences dialog.')}
              </p>
              <div className="flex flex-wrap gap-2">
                <input id={`${fid}-4`}
                  {...secretInputAttrs}
                  type="password"
                  value={bridge.key}
                  readOnly={saving}
                  onChange={e => setBridge(current => ({ ...current, key: e.target.value }))}
                  placeholder={t('settings.calibre.fields.apiKeyPlaceholder', 'plugin api key')}
                  className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
                />
              </div>
              {keyWithoutURL ? (
                <p role="alert" className="text-xs text-danger mt-1">{t('settings.calibre.form.keyNeedsUrl', 'Enter a Plugin URL, or empty this box. A key is only saved or tested with the URL it belongs to.')}</p>
              ) : keySaved !== false && urlDirty && urlValue.trim() === '' ? (
                <p className="text-xs text-warning mt-1">{t('settings.calibre.form.emptyUrlRemoves', 'Saving with an empty Plugin URL removes the saved URL and its API key.')}</p>
              ) : keySaved !== false && urlMoves && !keyDirty ? (
                <p className="text-xs text-warning mt-1">{t('settings.calibre.form.enterKeyAgain', 'Saving a new Plugin URL removes the saved API key. Enter the key again before you press Save.')}</p>
              ) : null}
              {saveError?.key === 'calibre.plugin_api_key' && (
                <p className="text-xs text-danger mt-1">{saveError.msg}</p>
              )}
            </div>
          )}

          {mode === 'plugin' && !pulling && (
            <div id="calibre.push_path_remap">
              <label htmlFor={`${fid}-5`} className="block text-xs text-fg-muted mb-1">{t('settings.calibre.fields.pushRemap', 'Push path remap')}</label>
              <p className="text-xs text-fg-muted mb-2">
                <RichText text={t('settings.calibre.fields.pushRemapHint', { pair: 'from:to', linux: '/books:/mnt/user/media/books', windows: '/books:\\\\nas\\media\\books', defaultValue: 'Optional. If the Calibre container mounts your library at a different path than Bindery, map Bindery’s prefix to Calibre’s as <code>{{pair}}</code> pairs (comma separated), e.g. <code>{{linux}}</code>. For Calibre on Windows, map to a network share, e.g. <code>{{windows}}</code>; a share address is more reliable than a mapped drive letter, which the running Calibre may not see. Leave empty when both containers see the library at the same path.' })} components={{ code: <code className="font-mono" /> }} />
              </p>
              <div className="flex flex-wrap gap-2">
                <input id={`${fid}-5`}
                  value={bridge.remap ?? savedRemap}
                  readOnly={saving}
                  onChange={e => setBridge(current => ({ ...current, remap: e.target.value }))}
                  placeholder="/books:/mnt/user/media/books"
                  className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
                />
              </div>
              {saveError?.key === 'calibre.push_path_remap' && (
                <p className="text-xs text-danger mt-1">{saveError.msg}</p>
              )}
            </div>
          )}

          {mode === 'plugin' && (
            <p role="status" className="text-xs text-warning">
              {dirty ? t('settings.calibre.form.unsaved', 'Unsaved changes. Nothing here is saved until you press Save.') : ''}
            </p>
          )}
          <div className="flex items-center justify-between pt-1 border-t border-slate-200 dark:border-zinc-800">
            <div className="text-xs">
              {testResult && (
                <span className={testResult.ok ? 'text-success' : 'text-danger'}>
                  {testResult.msg}
                </span>
              )}
              {testResult?.detail && (
                <p data-testid="calibre-test-detail" className="text-fg-muted mt-1 break-all">
                  {testResult.detail}
                </p>
              )}
              {testResult?.note && <p className="text-fg-muted mt-1">{testResult.note}</p>}
              {testResult?.warning && (
                <p data-testid="calibre-test-warning" className="text-warning mt-1">
                  {testResult.warning}
                </p>
              )}
            </div>
            <div className="flex items-center gap-2 flex-shrink-0">
              {mode === 'plugin' && dirty && (
                <button type="button" onClick={cancelBridge} disabled={saving} className="px-3 py-2 text-sm text-fg-muted disabled:opacity-50">
                  {t('common.cancel', 'Cancel')}
                </button>
              )}
              <button
                type="button"
                onClick={runTest}
                disabled={testing || saving || keyWithoutURL}
                className={`px-4 py-2 ${slateFill} rounded text-sm font-medium disabled:opacity-50`}
              >
                {testing ? t('common.testing', 'Testing…') : t('settings.calibre.test.button', 'Test connection')}
              </button>
              {mode === 'plugin' && (
                <button type="submit" disabled={!dirty || keyWithoutURL || saving || testing} className={`px-4 py-2 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}>
                  {saving ? t('common.saving', 'Saving…') : t('common.save', 'Save')}
                </button>
              )}
            </div>
          </div>
          </form>
        )}

        {/* Bulk push: Bindery → Calibre (plugin only). Queues every imported
            book the delivery queue does not already hold; the delivery
            worker sends them, so Calibre does not have to be open now. */}
        {mode === 'plugin' && (
          <div className="pt-3 border-t border-slate-200 dark:border-zinc-800">
            <div className="flex items-center justify-between gap-4">
              <div>
                <label className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.calibre.pushAll.label')}</label>
                <p className="text-xs text-fg-muted mt-0.5">
                  {t('settings.calibre.pushAll.description')}
                </p>
                {bridgeReachable === false && (
                  <p className="text-xs text-warning mt-1">{t('settings.calibre.pushAll.bridgeUnreachable')}</p>
                )}
              </div>
              <button
                onClick={startSync}
                disabled={!!syncProgress?.queueing || (!pulling && !savedURL)}
                className="px-4 py-2 bg-info-fill hover:bg-info-fill-hover text-on-fill rounded text-sm font-medium disabled:opacity-50 flex-shrink-0"
                title={!pulling && !savedURL ? t('settings.calibre.pushAll.needPluginUrl') : ''}
              >
                {syncProgress?.queueing ? t('settings.calibre.pushAll.queueing') : t('settings.calibre.pushAll.label')}
              </button>
            </div>
          </div>
        )}

        {(mode === 'calibredb' || mode === 'plugin') && (
          <CalibreDeliveryPanel refreshKey={`${syncProgress?.running}-${syncProgress?.stats?.processed}`} />
        )}

        {/* Library import (read side): Calibre → Bindery */}
        <div className="pt-3 border-t border-slate-200 dark:border-zinc-800 space-y-3">
          <div id="calibre.library_import_enabled" className="flex items-center justify-between">
            <div>
              <label className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.calibre.import.heading', 'Library import')}</label>
              <FieldValue for="calibre-library-import" value={libraryImportEnabled ? t('settings.currentValue.enabled', 'On') : t('settings.currentValue.disabled', 'Off')} flush />
              <p className="text-xs text-fg-muted mt-0.5">
                {t('settings.calibre.import.hint', 'Read your existing Calibre library and import books, authors, and editions into Bindery. Works independently of the write mode above.')}
              </p>
            </div>
            <Toggle
              describedBy={fieldValueId('calibre-library-import')}
              checked={libraryImportEnabled}
              onChange={async () => {
                const next = libraryImportEnabled ? 'false' : 'true'
                setSettings(s => ({ ...s, 'calibre.library_import_enabled': next }))
                await autoSave('calibre.library_import_enabled', () => api.setSetting('calibre.library_import_enabled', next), { previous: settings['calibre.library_import_enabled'], next, revert: to => restoreSetting(setSettings, 'calibre.library_import_enabled', to) })
              }}
              title={libraryImportEnabled ? t('settings.calibre.import.disable', 'Disable library import') : t('settings.calibre.import.enable', 'Enable library import')}
            />
          </div>

          {libraryImportEnabled && (
            <>
              <div id="calibre.sync_on_startup" className="flex items-center justify-between">
                <div>
                  <label className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.calibre.import.syncOnStartup', 'Sync on startup')}</label>
                  <FieldValue for="calibre-sync-on-startup" value={syncOnStartup ? t('settings.currentValue.enabled', 'On') : t('settings.currentValue.disabled', 'Off')} flush />
                  <p className="text-xs text-fg-muted mt-0.5">{t('settings.calibre.import.syncOnStartupHint', 'Re-import each time Bindery starts. Safe to leave on — imports are incremental and idempotent.')}</p>
                </div>
                <Toggle
                  describedBy={fieldValueId('calibre-sync-on-startup')}
                  checked={syncOnStartup}
                  onChange={async () => {
                    const next = syncOnStartup ? 'false' : 'true'
                    setSettings(s => ({ ...s, 'calibre.sync_on_startup': next }))
                    await autoSave('calibre.sync_on_startup', () => api.setSetting('calibre.sync_on_startup', next), { previous: settings['calibre.sync_on_startup'], next, revert: to => restoreSetting(setSettings, 'calibre.sync_on_startup', to) })
                  }}
                  title={syncOnStartup ? t('common.disable', 'Disable') : t('common.enable', 'Enable')}
                />
              </div>

              <div className="flex items-center justify-between">
                <div className="text-xs text-fg-muted">
                  {lastImportAt ? (
                    <>{t('settings.calibre.import.lastImport', 'Last import:')} <span className="text-slate-800 dark:text-zinc-200">{new Date(lastImportAt).toLocaleString()}</span></>
                  ) : (
                    <>{t('settings.calibre.import.never', 'Never imported.')}</>
                  )}
                </div>
                <button
                  onClick={startImport}
                  disabled={importProgress?.running || !settings['calibre.library_path']}
                  className="px-4 py-2 bg-info-fill hover:bg-info-fill-hover text-on-fill rounded text-sm font-medium disabled:opacity-50 flex-shrink-0"
                >
                  {importProgress?.running ? t('settings.calibre.import.running', 'Importing…') : t('settings.calibre.import.start', 'Import library')}
                </button>
              </div>

              {importError && (
                <p className="text-xs text-danger">{importError}</p>
              )}

              {importProgress && (importProgress.running || importProgress.stats || importProgress.error) && (
                <div className="rounded border border-slate-200 dark:border-zinc-800 bg-slate-50 dark:bg-zinc-950 px-3 py-2 space-y-2">
                  {importProgress.running && (
                    <>
                      <div className="flex justify-between text-xs text-fg-muted">
                        <span>{importProgress.message || t('settings.calibre.import.working', 'Working…')}</span>
                        <span>{importProgress.processed} / {importProgress.total || '?'}</span>
                      </div>
                      <div className="h-1.5 bg-slate-200 dark:bg-zinc-800 rounded overflow-hidden">
                        <div
                          className="h-full bg-info-fill transition-[width] duration-300"
                          style={{
                            width: importProgress.total > 0
                              ? `${Math.min(100, (importProgress.processed / importProgress.total) * 100)}%`
                              : '0%',
                          }}
                        />
                      </div>
                    </>
                  )}
                  {!importProgress.running && importProgress.error && (
                    <p className="text-xs text-danger">{t('settings.calibre.import.failed', { error: importProgress.error, defaultValue: 'Import failed: {{error}}' })}</p>
                  )}
                  {!importProgress.running && importProgress.stats && (
                    <p className="text-xs text-slate-700 dark:text-zinc-300">
                      {t('settings.calibre.import.complete', 'Import complete')} —{' '}
                      {CALIBRE_IMPORT_STATS.map(([field, key], i) => {
                        const count = new Map(Object.entries(importProgress.stats!)).get(field)
                        return (
                          <span key={field}>
                            <span className="font-medium">{count}</span> {t(key, { count })}
                            {i < CALIBRE_IMPORT_STATS.length - 1 ? ', ' : '.'}
                          </span>
                        )
                      })}
                    </p>
                  )}
                </div>
              )}

              <CalibreRunsList
                runs={runs}
                onRefresh={refreshRuns}
                onRollback={setRollbackRun}
              />
            </>
          )}
        </div>
      </div>

      <div className="bg-slate-100 dark:bg-zinc-900 rounded-lg p-5 border border-slate-300 dark:border-zinc-800">
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">Calibre-Web-Automated (CWA)</h3>
        <p className="text-xs text-fg-muted mb-4">
          <RichText text={t('settings.calibre.cwa.intro', 'When set, every successful ebook import is also copied into this directory so a sibling <cwa>CWA</cwa> container can ingest it. Bindery keeps its own copy. Audiobooks are not mirrored. This mirror is independent of the write integration above, and it does nothing in External import mode; use the Drop folder on the File Naming tab for that setup. Leave blank to disable.')} components={{ cwa: <a href="https://github.com/crocodilestick/Calibre-Web-Automated" target="_blank" rel="noopener noreferrer" className="text-accent-text underline" /> }} />
        </p>
        <div id="cwa.ingest_path">
          <label htmlFor={`${fid}-6`} className="block text-xs text-fg-muted mb-1">{t('settings.calibre.cwa.ingestPath', 'Ingest folder path')}</label>
          <p className="text-xs text-fg-muted mb-2"><RichText text={t('settings.calibre.cwa.ingestPathHint', { path: '/cwa-book-ingest', defaultValue: 'Mount the same path into both containers. CWA’s docs use <code>{{path}}</code>.' })} components={{ code: <code className="text-[11px] bg-slate-200 dark:bg-zinc-800 px-1 rounded" /> }} /></p>
          <div className="flex flex-wrap gap-2">
            <CommitInput id={`${fid}-6`}
              settingKey="cwa.ingest_path"
              name={t('settings.calibre.cwa.ingestPath', 'Ingest folder path')}
              value={settings['cwa.ingest_path'] ?? ''}
              onChange={v => setSettings(s => ({ ...s, 'cwa.ingest_path': v }))}
              onRevert={v => undoEdit('cwa.ingest_path', v)}
              save={v => saveSettingWithErrorThrowing('cwa.ingest_path', v)}
              validate={isAbsolutePathOrEmpty}
              invalidMessage={t('settings.commit.invalidPath')}
              placeholder="/cwa-book-ingest"
              className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
            />
          </div>
          {saveError?.key === 'cwa.ingest_path' && (
            <p className="text-xs text-danger mt-1">{saveError.msg}</p>
          )}
        </div>
      </div>

      {syncModalOpen && (
        <CalibreSyncModal
          progress={syncProgress}
          error={syncError}
          onClose={() => setSyncModalOpen(false)}
        />
      )}

      {rollbackRun && (
        <CalibreRollbackModal
          run={rollbackRun}
          onClose={() => setRollbackRun(null)}
          onApplied={() => {
            refreshRuns()
          }}
        />
      )}
    </section>
  )
}

// CalibreRunsList renders the "Recent imports" panel inside the Library
// import block. Each run gets a per-row Rollback button that pops the
// CalibreRollbackModal.
function CalibreRunsList({
  runs,
  onRefresh,
  onRollback,
}: {
  runs: CalibreImportRun[]
  onRefresh: () => void
  onRollback: (run: CalibreImportRun) => void
}) {
  const { t } = useTranslation()

  const statusLabel = (status: string) => {
    switch (status) {
      case 'running':
        return t('settings.calibre.runs.statusRunning')
      case 'completed':
        return t('settings.calibre.runs.statusCompleted')
      case 'failed':
        return t('settings.calibre.runs.statusFailed')
      case 'rolled_back':
        return t('settings.calibre.runs.statusRolledBack')
      default:
        return status
    }
  }

  return (
    <div className="rounded border border-slate-200 dark:border-zinc-800 bg-slate-50 dark:bg-zinc-950 px-3 py-3 space-y-3">
      <div className="flex items-center justify-between gap-3">
        <div>
          <p className="text-sm font-medium text-slate-800 dark:text-zinc-200">
            {t('settings.calibre.runs.heading')}
          </p>
          <p className="text-xs text-fg-muted">
            {t('settings.calibre.runs.description')}
          </p>
        </div>
        <button
          onClick={onRefresh}
          className="px-3 py-2 bg-slate-700 hover:bg-slate-600 rounded text-sm font-medium text-white"
        >
          {t('settings.calibre.runs.refresh')}
        </button>
      </div>

      {runs.length === 0 && (
        <p className="text-sm text-fg-muted">
          {t('settings.calibre.runs.empty')}
        </p>
      )}

      {runs.slice(0, 10).map(run => {
        const rolledBack = run.status === 'rolled_back'
        const running = run.status === 'running'
        return (
          <div
            key={run.id}
            className={`rounded border px-3 py-2 ${
              rolledBack
                ? 'border-slate-200 dark:border-zinc-800 bg-slate-100/70 dark:bg-zinc-900/50 opacity-75'
                : 'border-slate-200 dark:border-zinc-800 bg-white/70 dark:bg-zinc-950/40'
            }`}
          >
            <div className="flex items-center justify-between gap-3">
              <div className="min-w-0">
                <p className="text-sm font-medium text-slate-800 dark:text-zinc-200 truncate">
                  {t('settings.calibre.runs.runLabel', { runId: run.id, status: statusLabel(run.status) })}
                </p>
                <p className="text-[11px] text-fg-muted">
                  {t('settings.calibre.runs.startedAt', {
                    startedAt: new Date(run.startedAt).toLocaleString(),
                  })}
                  {run.libraryPath ? ` · ${run.libraryPath}` : ''}
                </p>
              </div>
              <button
                onClick={() => onRollback(run)}
                disabled={rolledBack || running}
                className={`touch-target px-3 py-1.5 rounded text-xs font-medium text-white disabled:opacity-50 ${
                  rolledBack ? 'bg-slate-500 cursor-not-allowed' : 'bg-warning-fill hover:bg-warning-fill-hover'
                }`}
                title={rolledBack ? t('settings.calibre.runs.rolledBack') : ''}
              >
                {rolledBack ? t('settings.calibre.runs.rolledBack') : t('settings.calibre.runs.rollback')}
              </button>
            </div>
          </div>
        )
      })}
    </div>
  )
}

// CalibreRollbackModal shows the rollback preview, lets the admin confirm,
// and surfaces the resulting per-action list. Apply uses amber styling
// rather than red because rollback restores Bindery state — it does not
// delete on-disk files. Exported for its own test.
export function CalibreRollbackModal({
  run,
  onClose,
  onApplied,
}: {
  run: CalibreImportRun
  onClose: () => void
  onApplied: () => void
}) {
  const { t } = useTranslation()
  const [preview, setPreview] = useState<CalibreRollbackResult | null>(null)
  const [previewLoading, setPreviewLoading] = useState(true)
  const [applied, setApplied] = useState<CalibreRollbackResult | null>(null)
  const [applying, setApplying] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    setPreviewLoading(true)
    setError(null)
    api.calibreRunRollbackPreview(run.id)
      .then(setPreview)
      .catch(err => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setPreviewLoading(false))
  }, [run.id])

  const apply = async () => {
    setApplying(true)
    setError(null)
    try {
      const result = await api.calibreRunRollback(run.id)
      setApplied(result)
      onApplied()
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err))
    } finally {
      setApplying(false)
    }
  }

  const display = applied ?? preview
  // An older server sends actions: null for a run with nothing to undo.
  const actions = display?.actions ?? []
  const nothingToRollBack = !!preview && !applied && (preview.actions ?? []).length === 0
  const closable = !applying
  const { titleId, panelProps } = useModal({ onClose, canClose: closable })

  return (
    <div className="modal-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
      <div {...panelProps} className="w-full max-w-2xl rounded-lg bg-white dark:bg-zinc-900 border border-slate-200 dark:border-zinc-800 shadow-xl modal-max-h flex flex-col">
        <div className="shrink-0 flex items-center justify-between px-4 py-3 border-b border-slate-200 dark:border-zinc-800">
          <h3 id={titleId} className="text-base font-semibold text-slate-800 dark:text-zinc-100">
            {t('settings.calibre.runs.modalTitle', { runId: run.id })}
          </h3>
          <button
            onClick={closable ? onClose : undefined}
            disabled={!closable}
            className="text-fg-muted hover:text-slate-700 dark:hover:text-zinc-200 disabled:opacity-40"
            aria-label={t('common.close')}
            title={closable ? '' : t('settings.calibre.runs.applying')}
          >
            ✕
          </button>
        </div>
        <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
          <p className="text-xs text-fg-muted">{t('settings.calibre.runs.modalIntro')}</p>

          {previewLoading && (
            <p className="text-sm text-fg-muted">{t('settings.calibre.runs.previewing')}</p>
          )}

          {error && (
            <p className="text-sm text-danger">
              {t('settings.calibre.runs.error', { error })}
            </p>
          )}

          {display && (
            <>
              <div className="grid grid-cols-2 gap-2 text-xs">
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.runs.actionsPlanned', { count: display.stats.actionsPlanned })}</div>
                </div>
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.runs.entitiesDeleted', { count: display.stats.entitiesDeleted })}</div>
                </div>
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.runs.provenanceUnlinked', { count: display.stats.provenanceUnlinked })}</div>
                </div>
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.runs.skipped', { count: display.stats.skipped })}</div>
                </div>
              </div>

              {display.stats.filesAffected > 0 && (
                <Alert
                  tier="warning"
                  className="text-xs"
                  title={t('settings.calibre.runs.filesAffected', { count: display.stats.filesAffected })}
                >
                  {display.filesOnDiskWarning || t('settings.calibre.runs.filesOnDiskWarning')}
                </Alert>
              )}

              <div>
                <p className="text-xs font-semibold uppercase tracking-wide text-slate-700 dark:text-zinc-300 mb-1">
                  {t('settings.calibre.runs.actionsHeading')}
                </p>
                {nothingToRollBack ? (
                  <p className="text-xs text-fg-muted" data-testid="calibre-rollback-nothing">
                    {display.dryRun ? t('settings.calibre.runs.nothingToRollBackDryRun') : t('settings.calibre.runs.nothingToRollBack')}
                  </p>
                ) : actions.length === 0 ? (
                  <p className="text-xs text-fg-muted">{t('settings.calibre.runs.noActions')}</p>
                ) : (
                  <div className="max-h-64 overflow-y-auto rounded border border-slate-200 dark:border-zinc-800">
                    <table className="w-full text-xs">
                      <tbody>
                        {actions.map(action => (
                          <tr
                            key={`${action.entityType}-${action.externalId}-${action.localId}-${action.action}`}
                            className="border-t border-slate-200 dark:border-zinc-800"
                          >
                            <td className="px-2 py-1 text-slate-800 dark:text-zinc-200 font-medium">
                              {action.action}
                            </td>
                            <td className="px-2 py-1 text-fg-muted">{action.entityType}</td>
                            <td className="px-2 py-1 text-fg-muted truncate">
                              {action.displayName || action.externalId}
                            </td>
                            <td className="px-2 py-1 text-fg-muted truncate">
                              {action.reason || ''}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>

              {applied && (
                <p className="text-xs text-success">
                  {t('settings.calibre.runs.appliedSummary', {
                    deleted: applied.stats.entitiesDeleted,
                    unlinked: applied.stats.provenanceUnlinked,
                    skipped: applied.stats.skipped,
                    failed: applied.stats.failed,
                  })}
                </p>
              )}
            </>
          )}
        </div>
        <div className="shrink-0 px-4 py-3 border-t border-slate-200 dark:border-zinc-800 flex justify-end gap-2">
          <button
            onClick={closable ? onClose : undefined}
            disabled={!closable}
            className="touch-target px-3 py-1.5 bg-slate-600 hover:bg-slate-500 rounded text-sm font-medium text-white disabled:opacity-50"
          >
            {t('settings.calibre.runs.cancel')}
          </button>
          {!applied && (
            <button
              onClick={apply}
              disabled={applying || previewLoading || !!error || nothingToRollBack}
              className="touch-target px-3 py-1.5 bg-warning-fill hover:bg-warning-fill-hover rounded text-sm font-medium text-on-fill disabled:opacity-50"
            >
              {applying ? t('settings.calibre.runs.applying') : t('settings.calibre.runs.applyRollback')}
            </button>
          )}
        </div>
      </div>
    </div>
  )
}

// CalibreSyncModal renders the live progress of a bulk "Push all to
// Calibre" job, read from the delivery queue. It can be closed at any time:
// the queue keeps delivering without it. Once finished, the user dismisses it
// explicitly so they can read the per-book error and skip lists.
// Exported for its own test.
export function CalibreSyncModal({
  progress,
  error,
  onClose,
}: {
  progress: CalibreSyncProgress | null
  error: string | null
  onClose: () => void
}) {
  const stats = progress?.stats
  const total = stats?.total ?? 0
  const processed = stats?.processed ?? 0
  const pct = total > 0 ? Math.min(100, (processed / total) * 100) : 0
  const running = !!progress?.running
  const { t } = useTranslation()
  // Closing only hides the progress; the push carries on in the background.
  const { titleId, panelProps } = useModal({ onClose })
  return (
    <div className="modal-overlay fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
      <div {...panelProps} className="w-full max-w-xl rounded-lg bg-white dark:bg-zinc-900 border border-slate-200 dark:border-zinc-800 shadow-xl modal-max-h flex flex-col">
        <div className="shrink-0 flex items-center justify-between px-4 py-3 border-b border-slate-200 dark:border-zinc-800">
          <h3 id={titleId} className="text-base font-semibold text-slate-800 dark:text-zinc-100">{t('settings.calibre.pushAll.label')}</h3>
          <button
            onClick={onClose}
            className="text-fg-muted hover:text-slate-700 dark:hover:text-zinc-200 disabled:opacity-40"
            aria-label={t('settings.calibre.pushAll.close')}
            title={running ? t('settings.calibre.pushAll.closeRunningHint') : t('settings.calibre.pushAll.close')}
          >
            ✕
          </button>
        </div>
        <div className="flex-1 min-h-0 overflow-y-auto p-4 space-y-3">
          {error && (
            <p className="text-xs text-danger">{error}</p>
          )}
          {progress && (
            <>
              <div className="flex justify-between text-xs text-fg-muted">
                <span>{progress.message || (running ? t('settings.calibre.pushAll.working') : t('settings.calibre.pushAll.idle'))}</span>
                <span>{processed} / {total || '?'}</span>
              </div>
              <div className="h-1.5 bg-slate-200 dark:bg-zinc-800 rounded overflow-hidden">
                <div className="h-full bg-info-fill transition-[width] duration-300" style={{ width: `${pct}%` }} />
              </div>
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-2 text-xs">
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.pushAll.pushed')}</div>
                  <div className="font-semibold text-success">{stats?.pushed ?? 0}</div>
                </div>
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.pushAll.alreadyInCalibre')}</div>
                  <div className="font-semibold text-slate-700 dark:text-zinc-300">{stats?.alreadyInCalibre ?? 0}</div>
                </div>
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.pushAll.failed')}</div>
                  <div className="font-semibold text-danger">{stats?.failed ?? 0}</div>
                </div>
                <div className="rounded border border-slate-200 dark:border-zinc-800 px-2 py-1.5">
                  <div className="text-fg-muted">{t('settings.calibre.pushAll.skipped')}</div>
                  <div
                    data-testid="calibre-sync-skipped"
                    className="font-semibold text-warning"
                  >
                    {stats?.skipped ?? 0}
                  </div>
                </div>
              </div>
              {!running && progress.error && (
                <p className="text-xs text-danger">{t('settings.calibre.pushAll.syncFailed', { error: progress.error })}</p>
              )}
              {!running && progress.finishedAt && !progress.error && (
                <p className="text-xs text-success">
                  {t('settings.calibre.pushAll.done', {
                    pushed: stats?.pushed ?? 0,
                    already: stats?.alreadyInCalibre ?? 0,
                    failed: stats?.failed ?? 0,
                    skipped: stats?.skipped ?? 0,
                  })}
                </p>
              )}
              {progress.errors && progress.errors.length > 0 && (
                <div className="mt-2 max-h-48 overflow-y-auto rounded border border-slate-200 dark:border-zinc-800">
                  <table className="w-full text-xs">
                    <thead className="bg-slate-100 dark:bg-zinc-800 sticky top-0">
                      <tr>
                        <th className="text-left px-2 py-1 text-fg-muted font-medium">{t('settings.calibre.pushAll.errorTitle')}</th>
                        <th className="text-left px-2 py-1 text-fg-muted font-medium">{t('settings.calibre.pushAll.errorReason')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {progress.errors.map((e, i) => (
                        <tr key={`${e.bookId}-${i}`} className="border-t border-slate-200 dark:border-zinc-800">
                          <td className="px-2 py-1 text-slate-800 dark:text-zinc-200">{e.title || `#${e.bookId}`}</td>
                          <td className="px-2 py-1 text-danger">{e.reason}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              {progress.skips && progress.skips.length > 0 && (
                <div
                  data-testid="calibre-sync-skip-table"
                  className="mt-2 max-h-48 overflow-y-auto rounded border border-slate-200 dark:border-zinc-800"
                >
                  <table className="w-full text-xs">
                    <thead className="bg-slate-100 dark:bg-zinc-800 sticky top-0">
                      <tr>
                        <th className="text-left px-2 py-1 text-fg-muted font-medium">{t('settings.calibre.pushAll.skipTitle')}</th>
                        <th className="text-left px-2 py-1 text-fg-muted font-medium">{t('settings.calibre.pushAll.skipReason')}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {progress.skips.map((s, i) => (
                        <tr key={`skip-${s.bookId}-${i}`} className="border-t border-slate-200 dark:border-zinc-800">
                          <td className="px-2 py-1 text-slate-800 dark:text-zinc-200">{s.title || `#${s.bookId}`}</td>
                          <td className="px-2 py-1 text-warning">{s.reason}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </>
          )}
        </div>
        <div className="shrink-0 px-4 py-3 border-t border-slate-200 dark:border-zinc-800 flex justify-end">
          {/* Closable while running: after the queueing, the run waits on
              Calibre, which can take as long as Calibre stays closed. The
              delivery queue carries on without the modal. */}
          <button
            onClick={onClose}
            className="touch-target px-3 py-1.5 bg-slate-600 hover:bg-slate-500 rounded text-sm font-medium disabled:opacity-50 text-white"
          >
            {running ? t('settings.calibre.pushAll.closeAndKeepGoing') : t('settings.calibre.pushAll.close')}
          </button>
        </div>
      </div>
    </div>
  )
}
