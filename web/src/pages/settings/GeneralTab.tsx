import { FormEvent, useEffect, useRef, useState, useId } from 'react'
import { useTranslation } from 'react-i18next'
import { restoreSetting, useAutoSave } from './useAutoSave'
import RichText from '../../components/RichText'
import { useConfirmDialog } from '../../components/useConfirmDialog'
import { api, AuthConfig, AuthStatus, BINDERY_BASE, StorageDirStatus, StorageHealth } from '../../api/client'
import AuthSettings from '../../settings/AuthSettings'
import ThemeToggle from '../../components/ThemeToggle'
import AccentPicker from '../../components/AccentPicker'
import LanguageSwitcher from '../../components/LanguageSwitcher'
import NavVisibilitySettings from './NavVisibilitySettings'
import ClipboardManualFallback from '../../components/ClipboardManualFallback'
import { useClipboardCopy } from '../../components/useClipboardCopy'
import { useAuth } from '../../auth/AuthContext'
import { inputCls } from './formStyles'
import RenameFilesModal from '../../components/RenameFilesModal'
import NamingTemplateField from './NamingTemplateField'
import { audiobookFileTemplateHasPart, renderAudiobookFileName } from './namingTemplate'
import { areAbsolutePathLines, isAbsolutePathOrEmpty } from './fieldRules'
import { CommitInput, CommitTextarea } from './CommitField'
import FieldValue from './FieldValue'
import { fieldValueId } from './fieldValueId'
import DatabaseCheckSection from './DatabaseCheckSection'
import ForgetMissingSection from './ForgetMissingSection'
import { btn, slateFill, primaryFill } from '../../components/buttons'
import { errorText } from '../../util/errorText'
import type { GeneralSection } from './generalSections'

// Tab identifiers used by onNavigate for soft (no-reload) cross-tab links.
// Kept loose (string) so GeneralTab doesn't need to import SettingsPage's Tab
// union; SettingsPage validates the value.
export interface GeneralTabProps {
  onNavigate?: (tab: string) => void
}

// Shared by the General, File Naming, Storage and Schedules tabs (#3990); see
// generalSections.ts for which sections each one shows.
export interface GeneralSettingsProps extends GeneralTabProps {
  sections: GeneralSection[]
}

// Preset values offered by the Hardcover sync-interval picker. Anything else in
// the server's [1h, 168h] range is valid too and gets its own option appended.
const HARDCOVER_SYNC_INTERVAL_PRESETS = ['1h', '3h', '6h', '12h', '24h', '48h', '168h']

// Preset values offered by the library scan interval picker (#3692). The server
// accepts any duration in [15m, 168h].
const LIBRARY_SCAN_INTERVAL_PRESETS = ['15m', '30m', '1h', '3h', '6h', '12h', '24h', '168h']

// Preset values offered by the release discovery picker (#2236). The server
// accepts "off" or any duration in [24h, 720h]; anything else gets its own
// option appended, the same as the Hardcover picker.
const DISCOVERY_INTERVAL_PRESETS = ['off', '24h', '168h', '720h']

// How long the General tab waits for the auth config before it renders
// without the Security section (see the fetch in GeneralTab).
const AUTH_CONFIG_WAIT_MS = 2500

export default function GeneralTab({ onNavigate }: GeneralTabProps = {}) {
  return <GeneralSettings sections={['general']} onNavigate={onNavigate} />
}

export function GeneralSettings({ sections, onNavigate }: GeneralSettingsProps) {
  const has = (s: GeneralSection) => sections.includes(s)
  const showGeneral = has('general')
  const fid = useId()
  const { t } = useTranslation()
  const autoSave = useAutoSave()
  const importModeLabel = (mode: 'auto' | 'move' | 'copy' | 'hardlink' | 'external') => {
    switch (mode) {
      case 'auto': return t('settings.general.importMode.auto', 'Auto')
      case 'move': return t('settings.general.importMode.move', 'Move')
      case 'copy': return t('settings.general.importMode.copy', 'Copy')
      case 'hardlink': return t('settings.general.importMode.hardlink', 'Hardlink')
      case 'external': return t('settings.general.importMode.external', 'External')
    }
  }
  // Display text for the current-value subtitles (#3989). The same labels the
  // controls show, so a subtitle never names a setting key or a raw value.
  const intervalLabel = (v: string) => {
    const m = /^(\d+)(m|h)$/.exec(v)
    if (!m) return v
    const n = Number(m[1])
    if (m[2] === 'm') return t('settings.general.interval.minutes', { count: n })
    return n % 168 === 0 ? t('settings.general.interval.days', { count: n / 24 }) : t('settings.general.interval.hours', { count: n })
  }
  const cadenceLabel = (v: string) => {
    switch (v) {
      case 'off': return t('settings.general.discoveryOff')
      case '24h': return t('settings.general.discoveryDaily')
      case '168h': return t('settings.general.discoveryWeekly')
      case '720h': return t('settings.general.discoveryMonthly')
      default: return intervalLabel(v)
    }
  }
  const contentCheckLabel = (m: 'off' | 'warn' | 'block') =>
    m === 'off' ? t('settings.general.contentCheckOff') : m === 'block' ? t('settings.general.contentCheckBlock') : t('settings.general.contentCheckWarn')
  const { isAdmin } = useAuth()
  const [settings, setSettings] = useState<Record<string, string>>({})
  const [loading, setLoading] = useState(true)
  const [dropErr, setDropErr] = useState<string | null>(null)
  const [audiobookDropErr, setAudiobookDropErr] = useState<string | null>(null)
  const [sourcesErr, setSourcesErr] = useState<string | null>(null)
  const [fileTemplateErr, setFileTemplateErr] = useState<string | null>(null)
  const [langErr, setLangErr] = useState<string | null>(null)
  const [rejectErr, setRejectErr] = useState<string | null>(null)
  const [scanningLibrary, setScanningLibrary] = useState(false)
  const [showReorganize, setShowReorganize] = useState(false)
  const [scanMessage, setScanMessage] = useState<string | null>(null)
  const scanStartedAt = useRef<number>(0)
  // The scan_id the result of the scan we asked for will carry, from the
  // server's 202 (#3014). undefined until the trigger has answered; '' when
  // the server sent none, which falls back to comparing ran_at with the
  // browser clock. Matching on the id is what tells our scan from the one
  // that was already running when the request was queued.
  const awaitedScanId = useRef<string | undefined>(undefined)
  // Whether the last status said a scan was walking or queued. The poll only
  // gives up after two minutes when the server says nothing is happening.
  const scanActive = useRef(false)
  // The give up message, kept in a ref so the poll effect does not restart
  // whenever the translation function changes identity.
  const checkBackMessage = useRef('')
  useEffect(() => { checkBackMessage.current = t('settings.general.scanCheckBack') })
  const [lastScan, setLastScan] = useState<{
    ran_at: string
    files_found: number
    reconciled: number
    unmatched: number
    already_tracked?: number
    tag_read_failed?: number
    // Books (not files) the scan could not match, and how many are ignored.
    // Absent on results persisted before library adoption.
    unmatched_units?: number
    ignored_units?: number
    library_dir?: string
    audiobook_dir?: string
    scanned_paths?: string[]
    no_files_found?: boolean
    scan_error?: string
  } | null>(null)
  const [storage, setStorage] = useState<StorageHealth | null>(null)

  // The Security section's config is fetched here, alongside the settings,
  // and the tab waits for both. Security used to fetch its own config only
  // once it mounted, which was after the settings arrived, so it popped in
  // between Appearance and File Naming a round trip later and pushed every
  // section below it down by its own height. Since phones got the tab select
  // (#3065) that content sits on screen, and the jump was most of the page's
  // layout shift (CLS 0.05 to 0.52 on a throttled Pixel 7).
  //
  // The wait for the auth config is capped: a request that hangs must not
  // keep the whole tab on Loading. Past AUTH_CONFIG_WAIT_MS the tab renders
  // without Security, which then appears whenever the config arrives. That
  // late shift is the rare case, traded for a tab that always opens.
  const [authCfg, setAuthCfg] = useState<AuthConfig | null>(null)

  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined
    const settingsLoaded = api.listSettings()
      .then(list => {
        const map: Record<string, string> = {}
        list.forEach(s => { map[s.key] = s.value })
        setSettings(map)
      })
      .catch(console.error)
    // Only the General tab renders Security, so only it asks for the config.
    const authCfgLoaded = showGeneral ? api.authConfig().then(setAuthCfg).catch(console.error) : Promise.resolve()
    const authCfgCapped = Promise.race([
      authCfgLoaded,
      new Promise<void>(resolve => { timer = setTimeout(resolve, AUTH_CONFIG_WAIT_MS) }),
    ])
    Promise.all([settingsLoaded, authCfgCapped]).finally(() => {
      clearTimeout(timer)
      setLoading(false)
    })
    return () => clearTimeout(timer)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // GET /system/storage is admin only, and both places that read it (the
  // hardlink warning and the Storage section) sit inside the isAdmin block
  // below, so a non admin never asks. Keyed on isAdmin like the scan status.
  const needsStorage = has('naming') || has('storage')
  useEffect(() => {
    if (!isAdmin || !needsStorage) return
    api.getStorage().then(setStorage).catch(console.error)
  }, [isAdmin, needsStorage])

  // The last scan summary names the library roots and the absolute path of
  // every unmatched file, so the endpoint is admin only (#2361) and the panel
  // that renders it sits inside the isAdmin block below. A non admin never
  // asks. Keyed on isAdmin so an admin whose auth status resolves after mount
  // still loads it.
  const needsScanStatus = has('storage')
  useEffect(() => {
    if (!isAdmin || !needsScanStatus) return
    api.libraryScanStatus().then(setLastScan).catch(() => {/* no prior scan yet: 404 */})
  }, [isAdmin, needsScanStatus])

  // The text fields commit on blur or Enter (CommitInput, useCommitField, #4074)
  // and need a request that throws on failure, so the field can put its old
  // value back and the toast can say it failed. saveText writes the value the
  // field committed; the fields that show the server's reason inline pass the
  // setter for that message.
  const saveText = async (key: string, value: string, setErr?: (msg: string | null) => void) => {
    setErr?.(null)
    try {
      await api.setSetting(key, value)
    } catch (err) {
      setErr?.(errorText(err, t('settings.general.saveFailed', 'Save failed')))
      throw err
    }
  }

  useEffect(() => {
    if (!scanningLibrary) return
    const giveUp = () => {
      setScanMessage(checkBackMessage.current)
      setScanningLibrary(false)
    }
    const id = setInterval(async () => {
      try {
        const status = await api.libraryScanStatus()
        scanActive.current = Boolean(status.running || status.queued)
        const target = awaitedScanId.current
        if (target === undefined) return // the trigger has not answered yet
        const ours = target
          ? status.scan_id === target
          : !scanActive.current && new Date(status.ran_at).getTime() >= scanStartedAt.current
        if (ours) {
          setLastScan(status)
          setScanMessage(null)
          setScanningLibrary(false)
          return
        }
      } catch {
        // result not written yet, keep polling
      }
      // Give up after two minutes only while the server reports no scan
      // walking or queued: a big library can take longer than that.
      if (Date.now() - scanStartedAt.current > 120_000 && !scanActive.current) giveUp()
    }, 2000)
    return () => {
      clearInterval(id)
    }
  }, [scanningLibrary])

  const handleScan = async () => {
    scanStartedAt.current = Date.now()
    setScanningLibrary(true)
    setScanMessage(t('settings.general.scanning', 'Scanning…'))
    setLastScan(null)
    awaitedScanId.current = undefined
    scanActive.current = false
    try {
      const res = await api.triggerLibraryScan()
      awaitedScanId.current = res?.scanId ?? ''
      if (res?.queued) {
        setScanMessage(t('settings.general.scanQueued'))
      }
    } catch (err) {
      setScanMessage(t('settings.general.scanFailed', 'Scan failed:') + ' ' + (errorText(err, t('common.unknownError', 'Unknown error'))))
      setScanningLibrary(false)
    }
  }

  // The stored Hardcover sync interval need not be one of the presets below:
  // the API accepts any duration in [1h, 168h]. Surface an out-of-list value as
  // its own option rather than letting the select render blank (#1848).
  const hardcoverSyncInterval = settings['hardcover.sync_interval'] ?? '24h'
  const hardcoverSyncIntervalIsCustom = !HARDCOVER_SYNC_INTERVAL_PRESETS.includes(hardcoverSyncInterval)
  // Same for the library scan interval, [15m, 168h] on the server (#3692).
  const libraryScanInterval = settings['library.scan_interval'] || '6h'
  const libraryScanIntervalIsCustom = !LIBRARY_SCAN_INTERVAL_PRESETS.includes(libraryScanInterval)
  // Discovery ships off (#2236): nothing stored means Off, not the weekly
  // default the other cadences fall back to.
  const discoveryInterval = settings['authors.discovery.interval'] || 'off'
  const discoveryIntervalIsCustom = !DISCOVERY_INTERVAL_PRESETS.includes(discoveryInterval)
  // Series checking ships off too (#2523), for the same reason: it adds books.
  const seriesCheckInterval = settings['series.monitoring.interval'] || 'off'
  const seriesCheckIntervalIsCustom = !DISCOVERY_INTERVAL_PRESETS.includes(seriesCheckInterval)

  // Per format import routing (#1632). import.mode applies to both formats
  // unless import.audiobook.mode overrides it for audiobooks; empty means
  // "same as ebooks". The external section below shows whenever either
  // format is external, with each format's drop folder shown only when that
  // format actually drops.
  const importMode = settings['import.mode'] ?? 'auto'
  const audiobookModeSetting = settings['import.audiobook.mode'] ?? ''
  const audiobookMode = audiobookModeSetting || importMode
  const anyExternal = importMode === 'external' || audiobookMode === 'external'

  // Every tab but General renders one section, so the first one names the page.
  // A caller that mounts several (the tests do) gets the General line.
  const pageDescription = sections.length > 1 || has('general')
    ? t('settings.general.desc.general')
    : has('naming') ? t('settings.general.desc.naming')
    : has('storage') ? t('settings.general.desc.storage')
    : t('settings.general.desc.schedules')

  if (loading) return <div className="text-fg-muted">{t('common.loading')}</div>

  return (
    <div className="space-y-8">
      {/* One line saying what this page is for (#3990). */}
      <p data-testid="settings-page-desc" className="text-sm text-fg-muted">{pageDescription}</p>
      {showGeneral && (<>
      {/* Appearance */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.appearance')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div className="flex items-center justify-between gap-3">
            <div className="min-w-0">
              <label className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.general.theme')}</label>
              <p className="text-xs text-fg-muted mt-1">{t('settings.general.themeHint')}</p>
            </div>
            <ThemeToggle />
          </div>
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-slate-200 dark:border-zinc-800 pt-3 mt-3">
            <div className="min-w-0">
              <span id={`${fid}-accent`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.general.accent')}</span>
              <p className="text-xs text-fg-muted mt-1">{t('settings.general.accentHint')}</p>
            </div>
            <AccentPicker labelledBy={`${fid}-accent`} />
          </div>
          <div className="flex items-center justify-between gap-3 border-t border-slate-200 dark:border-zinc-800 pt-3 mt-3">
            <div className="min-w-0">
              <label htmlFor={`${fid}-lang`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.general.language')}</label>
              <p className="text-xs text-fg-muted mt-1">{t('settings.general.languageHint')}</p>
            </div>
            <LanguageSwitcher id={`${fid}-lang`} />
          </div>
          <NavVisibilitySettings />
        </div>
      </section>

      {/* Security — visible to all authenticated users for their own password
          change; admin-only sub-controls are gated inside the component. */}
      {/* Mounted with its config, so a config that arrives after the cap
          still shows the section rather than an empty one. */}
      {authCfg && <SecuritySection initialCfg={authCfg} />}
      </>)}

      {isAdmin && (<>
      {has('naming') && (<>
      {/* Naming */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.fileNaming')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-3">
          <div id="import.mode">
            <label className="block text-xs text-fg-muted mb-1">{t('settings.general.importMode.label', 'Import Mode')}</label>
            <FieldValue for="import-mode" value={settings['import.mode'] ? importModeLabel(importMode as 'auto') : ''} defaultValue={importModeLabel('auto')} />
            <p className="text-xs text-fg-muted mb-2">
              {/* JSX drops the newline between a text line and a following
                  <strong> on the next line, so each sentence that ends right
                  before one needs an explicit {' '} or it renders glued
                  ("the library.Auto (the default)"). */}
              <RichText text={t('settings.general.importMode.hint', 'How Bindery places completed downloads into the library. <b>Auto</b> (the default) hardlinks when the download folder and library share a volume, otherwise copies — either way the source stays in place so torrent seeding keeps working. <b>Move</b> relocates the source out of the download folder, which breaks seeding. Use <b>Hardlink</b> or <b>Copy</b> to force keeping the source file intact; Hardlink requires the download folder and library to be on the same filesystem/volume. Use <b>External</b> if another tool (Calibre, Grimmory, etc.) manages your library — Bindery grabs the download and stops; your tool processes it, then Bindery reconciles on the next library scan.')} components={{ b: <strong /> }} />
            </p>
            <div role="group" aria-label={t('settings.general.importMode.label', 'Import Mode')} aria-describedby={fieldValueId('import-mode')} className="flex gap-2 flex-wrap">
              {(['auto', 'move', 'copy', 'hardlink', 'external'] as const).map(m => (
                <button
                  key={m}
                  onClick={async () => {
                    setSettings(s => ({ ...s, 'import.mode': m }))
                    await autoSave('import.mode', () => api.setSetting('import.mode', m), { value: importModeLabel(m), previous: settings['import.mode'], next: m, revert: to => restoreSetting(setSettings, 'import.mode', to) })
                  }}
                  className={`touch-target px-3 py-1.5 rounded text-xs font-medium border transition-colors ${
                    importMode === m
                      ? 'bg-accent-fill border-accent-fill text-on-fill'
                      : 'border-slate-300 dark:border-zinc-700 text-fg-muted hover:text-slate-900 dark:hover:text-white'
                  }`}
                >
                  {importModeLabel(m)}
                </button>
              ))}
            </div>
            {/* Hardlink was chosen deliberately but this setup can't hardlink,
                so imports silently degrade to a copy. The same check is shown
                down in Storage, which is too far from the decision to be seen
                — Docker volume mounts look like sibling paths (#1720). `auto`
                handles the fallback correctly, so only this choice warns. */}
            {importMode === 'hardlink' && storage && !storage.hardlinkable && (
              <p data-testid="import-mode-hardlink-warning" className="text-xs text-warning mt-2">
                {t('settings.general.importModeHardlinkWarning')}
                {storage.hardlinkReason && (
                  <span className="block mt-1 text-fg-muted">{storage.hardlinkReason}</span>
                )}
              </p>
            )}
          </div>
          <div id="import.audiobook.mode" className="border-t border-slate-200 dark:border-zinc-800 pt-3">
            <label htmlFor="import-audiobook-mode" className="block text-xs text-fg-muted mb-1">
              {t('settings.general.audiobookImportMode')}
            </label>
            <FieldValue for="import-audiobook-mode" value={audiobookModeSetting ? importModeLabel(audiobookModeSetting as 'auto') : ''} defaultValue={t('settings.general.audiobookImportModeSame')} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.audiobookImportModeHint')}
            </p>
            <select
              id="import-audiobook-mode"
              aria-describedby={fieldValueId('import-audiobook-mode')}
              data-testid="import-audiobook-mode"
              value={audiobookModeSetting}
              onChange={async e => {
                const v = e.target.value
                setSettings(s => ({ ...s, 'import.audiobook.mode': v }))
                await autoSave('import.audiobook.mode', () => api.setSetting('import.audiobook.mode', v), { previous: settings['import.audiobook.mode'], next: v, revert: to => restoreSetting(setSettings, 'import.audiobook.mode', to) })
              }}
              className={`${inputCls} pointer-coarse:min-h-11`}
            >
              <option value="">{t('settings.general.audiobookImportModeSame')}</option>
              {(['auto', 'move', 'copy', 'hardlink', 'external'] as const).map(m => (
                <option key={m} value={m}>{m.charAt(0).toUpperCase() + m.slice(1)}</option>
              ))}
            </select>
          </div>
          {['copy', 'hardlink'].includes(audiobookMode) && (
            <div id="import.audiobook.flatten_multi_disc" className="border-t border-slate-200 dark:border-zinc-800 pt-3">
              <label className="flex items-start gap-2 cursor-pointer pointer-coarse:py-3">
                <input
                  type="checkbox"
                  className="mt-0.5"
                  checked={settings['import.audiobook.flatten_multi_disc'] === 'true'}
                  onChange={async e => {
                    const v = e.target.checked ? 'true' : 'false'
                    setSettings(s => ({ ...s, 'import.audiobook.flatten_multi_disc': v }))
                    await autoSave('import.audiobook.flatten_multi_disc', () => api.setSetting('import.audiobook.flatten_multi_disc', v), { previous: settings['import.audiobook.flatten_multi_disc'], next: v, revert: to => restoreSetting(setSettings, 'import.audiobook.flatten_multi_disc', to) })
                  }}
                />
                <span>
                  <span className="text-xs font-medium text-slate-700 dark:text-zinc-300">
                    {t('settings.general.flattenMultiDisc', 'Flatten multi-disc audiobooks')}
                  </span>
                  <span className="block text-xs text-fg-muted">
                    {t('settings.general.flattenMultiDiscHint', 'When a completed audiobook download has multiple disc folders (Disc 1, CD 2, …), place its tracks into one flat folder named Part 001, Part 002, … so audiobook players sort them correctly. Available only in Copy or Hardlink mode; the source is never moved and torrents keep seeding. Single-disc audiobooks are unaffected.')}
                  </span>
                </span>
              </label>
            </div>
          )}
          <div id="import.ebook.content_check" className="border-t border-slate-200 dark:border-zinc-800 pt-3">
            <label htmlFor="import-ebook-content-check" className="block text-xs text-fg-muted mb-1">
              {t('settings.general.ebookContentCheck')}
            </label>
            <FieldValue for="import-ebook-content-check" value={contentCheckLabel(contentCheckMode(settings['import.ebook.content_check']))} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.ebookContentCheckHint')}
            </p>
            <select
              id="import-ebook-content-check"
              aria-describedby={fieldValueId('import-ebook-content-check')}
              data-testid="import-ebook-content-check"
              value={contentCheckMode(settings['import.ebook.content_check'])}
              onChange={async e => {
                const v = e.target.value
                setSettings(s => ({ ...s, 'import.ebook.content_check': v }))
                await autoSave('import.ebook.content_check', () => api.setSetting('import.ebook.content_check', v), { previous: settings['import.ebook.content_check'], next: v, revert: to => restoreSetting(setSettings, 'import.ebook.content_check', to) })
              }}
              className={`${inputCls} pointer-coarse:min-h-11`}
            >
              <option value="off">{t('settings.general.contentCheckOff')}</option>
              <option value="warn">{t('settings.general.contentCheckWarn')}</option>
              <option value="block">{t('settings.general.contentCheckBlock')}</option>
            </select>
          </div>
          <div id="import.audiobook.content_check" className="border-t border-slate-200 dark:border-zinc-800 pt-3">
            <label htmlFor="import-audiobook-content-check" className="block text-xs text-fg-muted mb-1">
              {t('settings.general.audiobookContentCheck')}
            </label>
            <FieldValue for="import-audiobook-content-check" value={contentCheckLabel(contentCheckMode(settings['import.audiobook.content_check']))} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.audiobookContentCheckHint')}
            </p>
            <select
              id="import-audiobook-content-check"
              aria-describedby={fieldValueId('import-audiobook-content-check')}
              data-testid="import-audiobook-content-check"
              value={contentCheckMode(settings['import.audiobook.content_check'])}
              onChange={async e => {
                const v = e.target.value
                setSettings(s => ({ ...s, 'import.audiobook.content_check': v }))
                await autoSave('import.audiobook.content_check', () => api.setSetting('import.audiobook.content_check', v), { previous: settings['import.audiobook.content_check'], next: v, revert: to => restoreSetting(setSettings, 'import.audiobook.content_check', to) })
              }}
              className={`${inputCls} pointer-coarse:min-h-11`}
            >
              <option value="off">{t('settings.general.contentCheckOff')}</option>
              <option value="warn">{t('settings.general.contentCheckWarn')}</option>
              <option value="block">{t('settings.general.contentCheckBlock')}</option>
            </select>
          </div>
          {anyExternal && (
            <div className="border-t border-slate-200 dark:border-zinc-800 pt-3 space-y-3">
              {importMode === 'external' && (
              <div id="import.drop_folder">
                <label htmlFor={`${fid}-3`} className="block text-xs text-fg-muted mb-1">{t('settings.general.dropFolder', 'Drop folder')}</label>
                <p className="text-xs text-fg-muted mb-2">
                  {t('settings.general.dropFolderHint', 'Optional. In External mode, Bindery renames each finished download into this folder for a watch-folder tool (Calibre-Web-Automated, Storyteller) to ingest, instead of leaving it in the download dir. The source is never moved, so torrents keep seeding. Bindery still reconciles the managed copy on the next library scan. Leave empty to hand off in place.')}
                </p>
                <div className="flex gap-2">
                  <CommitInput id={`${fid}-3`}
                    settingKey="import.drop_folder"
                    name={t('settings.general.dropFolder', 'Drop folder')}
                    value={settings['import.drop_folder'] ?? ''}
                    onChange={v => { setSettings(s => ({ ...s, 'import.drop_folder': v })); setDropErr(null) }}
                    save={v => saveText('import.drop_folder', v, setDropErr)}
                    validate={isAbsolutePathOrEmpty}
                    invalidMessage={t('settings.commit.invalidPath')}
                    placeholder="/cwa-book-ingest"
                    className={inputCls}
                    wrapperClassName="flex-1 min-w-0"
                  />
                </div>
                {dropErr && <p className="text-xs text-danger mt-1">{dropErr}</p>}
              </div>
              )}
              {audiobookMode === 'external' && (
              <div id="import.audiobook.drop_folder">
                <label htmlFor="import-audiobook-drop-folder" className="block text-xs text-fg-muted mb-1">{t('settings.general.audiobookDropFolder')}</label>
                <p className="text-xs text-fg-muted mb-2">
                  {t('settings.general.audiobookDropFolderHint')}
                </p>
                <div className="flex gap-2">
                  <CommitInput
                    id="import-audiobook-drop-folder"
                    data-testid="import-audiobook-drop-folder"
                    settingKey="import.audiobook.drop_folder"
                    name={t('settings.general.audiobookDropFolder')}
                    value={settings['import.audiobook.drop_folder'] ?? ''}
                    onChange={v => { setSettings(s => ({ ...s, 'import.audiobook.drop_folder': v })); setAudiobookDropErr(null) }}
                    save={v => saveText('import.audiobook.drop_folder', v, setAudiobookDropErr)}
                    validate={isAbsolutePathOrEmpty}
                    invalidMessage={t('settings.commit.invalidPath')}
                    placeholder={importMode === 'external' ? (settings['import.drop_folder'] || '/audiobook-ingest') : '/audiobook-ingest'}
                    className={inputCls}
                    wrapperClassName="flex-1 min-w-0"
                  />
                </div>
                {audiobookDropErr && <p className="text-xs text-danger mt-1">{audiobookDropErr}</p>}
              </div>
              )}
              <div className="flex gap-6 flex-wrap">
                <div id="import.drop_layout">
                  <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">{t('settings.general.dropLayout', 'Layout')}</label>
                  <FieldValue for={`${fid}-1`} value={(settings['import.drop_layout'] ?? 'flat') === 'templated' ? t('settings.general.dropLayoutTemplated', 'Templated ({Author}/{Title}…)') : t('settings.general.dropLayoutFlat', 'Flat (file in folder root)')} />
                  <select id={`${fid}-1`} aria-describedby={fieldValueId(`${fid}-1`)}
                    value={settings['import.drop_layout'] ?? 'flat'}
                    onChange={async e => {
                      const v = e.target.value
                      setSettings(s => ({ ...s, 'import.drop_layout': v }))
                      await autoSave('import.drop_layout', () => api.setSetting('import.drop_layout', v), { previous: settings['import.drop_layout'], next: v, revert: to => restoreSetting(setSettings, 'import.drop_layout', to) })
                    }}
                    className={`${inputCls} pointer-coarse:min-h-11`}
                  >
                    <option value="flat">{t('settings.general.dropLayoutFlat', 'Flat (file in folder root)')}</option>
                    <option value="templated">{t('settings.general.dropLayoutTemplated', 'Templated ({Author}/{Title}…)')}</option>
                  </select>
                </div>
                <div id="import.drop_link_mode">
                  <label htmlFor={`${fid}-2`} className="block text-xs text-fg-muted mb-1">{t('settings.general.dropLinkMode', 'Placement')}</label>
                  <FieldValue for={`${fid}-2`} value={(settings['import.drop_link_mode'] ?? 'copy') === 'hardlink' ? t('settings.general.dropLinkHardlink', 'Hardlink (same filesystem)') : t('settings.general.dropLinkCopy', 'Copy')} />
                  <select id={`${fid}-2`} aria-describedby={fieldValueId(`${fid}-2`)}
                    value={settings['import.drop_link_mode'] ?? 'copy'}
                    onChange={async e => {
                      const v = e.target.value
                      setSettings(s => ({ ...s, 'import.drop_link_mode': v }))
                      await autoSave('import.drop_link_mode', () => api.setSetting('import.drop_link_mode', v), { previous: settings['import.drop_link_mode'], next: v, revert: to => restoreSetting(setSettings, 'import.drop_link_mode', to) })
                    }}
                    className={`${inputCls} pointer-coarse:min-h-11`}
                  >
                    <option value="copy">{t('settings.general.dropLinkCopy', 'Copy')}</option>
                    <option value="hardlink">{t('settings.general.dropLinkHardlink', 'Hardlink (same filesystem)')}</option>
                  </select>
                </div>
              </div>
            </div>
          )}
          <div id="import.source_folders" className="border-t border-slate-200 dark:border-zinc-800 pt-3">
            <label htmlFor="import-source-folders" className="block text-xs text-fg-muted mb-1">{t('settings.general.importSources', 'Import source folders')}</label>
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.importSourcesHint', 'Optional. One absolute folder path per line. Import, From a folder can browse and import from these in addition to your root folders. They are not root folders: no author is filed there and Bindery never scans them as a library. Bindery never writes new files there, but in move mode an import removes the imported files from them. Mount a folder read only to make a move fail instead of delete.')}
            </p>
            <div className="flex gap-2 items-start">
              <CommitTextarea
                id="import-source-folders"
                data-testid="import-source-folders"
                settingKey="import.source_folders"
                name={t('settings.general.importSources', 'Import source folders')}
                rows={3}
                value={settings['import.source_folders'] ?? ''}
                onChange={v => { setSettings(s => ({ ...s, 'import.source_folders': v })); setSourcesErr(null) }}
                save={v => saveText('import.source_folders', v, setSourcesErr)}
                validate={areAbsolutePathLines}
                invalidMessage={t('settings.commit.invalidPathLines')}
                placeholder="/old-library"
                className={inputCls + ' font-mono'}
                wrapperClassName="flex-1 min-w-0"
              />
            </div>
            {sourcesErr && <p className="text-xs text-danger mt-1">{sourcesErr}</p>}
          </div>
          <div id="import.write_opf_sidecar" className="border-t border-slate-200 dark:border-zinc-800 pt-3">
            <label className="flex items-start gap-2 cursor-pointer pointer-coarse:py-3">
              <input
                type="checkbox"
                className="mt-0.5"
                checked={settings['import.write_opf_sidecar'] === 'true'}
                onChange={async e => {
                  const v = e.target.checked ? 'true' : 'false'
                  setSettings(s => ({ ...s, 'import.write_opf_sidecar': v }))
                  await autoSave('import.write_opf_sidecar', () => api.setSetting('import.write_opf_sidecar', v), { previous: settings['import.write_opf_sidecar'], next: v, revert: to => restoreSetting(setSettings, 'import.write_opf_sidecar', to) })
                }}
              />
              <span>
                <span className="text-xs font-medium text-slate-700 dark:text-zinc-300">
                  {t('settings.general.writeOPFSidecar', 'Write a metadata.opf sidecar')}
                </span>
                <span className="block text-xs text-fg-muted">
                  {t('settings.general.writeOPFSidecarHint', "Write a Calibre-style metadata.opf file next to each imported book, carrying Bindery's own title, author, series, identifiers, and other catalogue metadata — regardless of what the downloaded file's own embedded tags say. Also refreshed when you run Reorganize. Never modifies the book file itself, only adds this extra file. Off by default.")}
                </span>
              </span>
            </label>
          </div>
          <div id="import.extract_zip" className="border-t border-slate-200 dark:border-zinc-800 pt-3">
            <label className="flex items-start gap-2 cursor-pointer pointer-coarse:py-3">
              <input
                type="checkbox"
                className="mt-0.5"
                checked={settings['import.extract_zip'] === 'true'}
                onChange={async e => {
                  const v = e.target.checked ? 'true' : 'false'
                  setSettings(s => ({ ...s, 'import.extract_zip': v }))
                  await autoSave('import.extract_zip', () => api.setSetting('import.extract_zip', v), { previous: settings['import.extract_zip'], next: v, revert: to => restoreSetting(setSettings, 'import.extract_zip', to) })
                }}
              />
              <span>
                <span className="text-xs font-medium text-slate-700 dark:text-zinc-300">
                  {t('settings.general.extractZip', 'Extract ZIP archives of usenet downloads')}
                </span>
                <span className="block text-xs text-fg-muted">
                  {t('settings.general.extractZipHint', 'When a SABnzbd or NZBGet job holds only a .zip, unpack it in place and import the book inside. Bindery only does this inside its own download folders, never for torrents, and skips password protected files and anything unusually large. RAR and 7z are not unpacked here: the download client or an unpacker such as unpackerr has to do that. Off by default: turn it on to let Bindery unpack zips.')}
                </span>
              </span>
            </label>
          </div>
          <NamingTemplateField
            anchorId="naming.bookTemplate"
            label={t('settings.general.bookTemplate')}
            kind="book"
            placeholder="{Author}/{Title} ({Year})/{Title} - {Author}.{ext}"
            value={settings['naming.bookTemplate'] ?? ''}
            onChange={v => setSettings(s => ({ ...s, 'naming.bookTemplate': v }))}
            settingKey="naming.bookTemplate"
            save={v => saveText('naming.bookTemplate', v)}
          />
          <NamingTemplateField
            anchorId="naming_template_audiobook"
            label={t('settings.general.audiobookTemplate')}
            hint={t('settings.general.audiobookTemplateHint')}
            kind="audiobook"
            placeholder="{Author}/{Title} ({Year})"
            value={settings['naming_template_audiobook'] ?? ''}
            onChange={v => setSettings(s => ({ ...s, 'naming_template_audiobook': v }))}
            settingKey="naming_template_audiobook"
            save={v => saveText('naming_template_audiobook', v)}
          />
          <div id="naming.audiobook_file_template">
            <label htmlFor={`${fid}-4`} className="block text-xs text-fg-muted mb-1">
              {t('settings.general.audiobookFileTemplate', 'Audiobook file naming (per track)')}
            </label>
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.audiobookFileTemplateHint', 'Leave empty to keep the download’s original file layout. Set a template to rename every audiobook track in playback order; it must include {Part}. A single-file audiobook is renamed too, as part 1, unless {Part} sits in a group with its own text, such as {Title}{ - Pt. Part:3}.{ext}, which is left out when there is only one file.')}
            </p>
            <div className="flex flex-wrap gap-2">
              <CommitInput id={`${fid}-4`}
                type="text"
                settingKey="naming.audiobook_file_template"
                name={t('settings.general.audiobookFileTemplate', 'Audiobook file naming (per track)')}
                value={settings['naming.audiobook_file_template'] ?? ''}
                onChange={v => { setSettings(s => ({ ...s, 'naming.audiobook_file_template': v })); setFileTemplateErr(null) }}
                save={v => saveText('naming.audiobook_file_template', v, setFileTemplateErr)}
                validate={v => v === '' || audiobookFileTemplateHasPart(v)}
                invalidMessage={t('settings.general.audiobookFileTemplateNeedsPart')}
                placeholder="{Title} - Part {Part:3}.{ext}"
                className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm font-mono"
              />
            </div>
            {fileTemplateErr && <p className="text-xs text-danger mt-1">{fileTemplateErr}</p>}
            {(settings['naming.audiobook_file_template'] ?? '') !== '' && (
              <p className="text-xs text-fg-muted mt-1.5">
                {t('settings.general.naming.previewLabel')}{' '}
                <code
                  data-testid="naming-preview-audiobook-file"
                  className="font-mono text-[11px] bg-slate-200 dark:bg-zinc-800 text-slate-800 dark:text-zinc-200 px-1.5 py-0.5 rounded break-all"
                >
                  {renderAudiobookFileName(settings['naming.audiobook_file_template'])}
                </code>
              </p>
            )}
          </div>
        </div>
      </section>
      </>)}

      {has('storage') && (<>
      {/* Storage */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.storage')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-3">
          <p className="text-xs text-fg-muted">{t('settings.general.storageHint')}</p>
          <div>
            <label htmlFor={`${fid}-6`} className="block text-xs text-fg-muted mb-1">
              {t('settings.general.downloadDir')} <code className="font-mono bg-slate-200 dark:bg-zinc-800 px-1 rounded">BINDERY_DOWNLOAD_DIR</code>
              <StorageHealthBadge status={dirStatus(storage, 'download')} loading={!storage} />
            </label>
            <input id={`${fid}-6`}
              readOnly
              value={storage?.downloadDir ?? ''}
              className={`${inputCls} font-mono opacity-80 cursor-default`}
            />
          </div>
          <div>
            <label htmlFor={`${fid}-7`} className="block text-xs text-fg-muted mb-1">
              {t('settings.general.audiobookDownloadDir')} <code className="font-mono bg-slate-200 dark:bg-zinc-800 px-1 rounded">BINDERY_AUDIOBOOK_DOWNLOAD_DIR</code>
              {storage?.audiobookDownloadDir && <StorageHealthBadge status={dirStatus(storage, 'audiobook-download')} loading={false} />}
            </label>
            <input id={`${fid}-7`}
              readOnly
              value={storage?.audiobookDownloadDir || (storage?.downloadDir ?? '')}
              placeholder={storage?.downloadDir ?? ''}
              className={`${inputCls} font-mono opacity-80 cursor-default`}
            />
            {storage && !storage.audiobookDownloadDir && (
              <p className="text-xs text-fg-muted mt-1">{t('settings.general.audiobookDownloadDirFallback')}</p>
            )}
          </div>
          <div>
            <label htmlFor={`${fid}-8`} className="block text-xs text-fg-muted mb-1">
              {t('settings.general.libraryDir')} <code className="font-mono bg-slate-200 dark:bg-zinc-800 px-1 rounded">BINDERY_LIBRARY_DIR</code>
              <StorageHealthBadge status={dirStatus(storage, 'library')} loading={!storage} />
            </label>
            <input id={`${fid}-8`}
              readOnly
              value={storage?.libraryDir ?? ''}
              className={`${inputCls} font-mono opacity-80 cursor-default`}
            />
            <p className="text-xs text-fg-muted mt-1">
              {t('settings.general.libraryDirRootFolderNote')}{' '}
              <button
                type="button"
                onClick={() => onNavigate ? onNavigate('rootfolders') : window.location.assign('/settings?tab=rootfolders')}
                className="text-accent-text hover:underline"
              >
                {t('settings.general.libraryDirRootFolderLink')}
              </button>
            </p>
          </div>
          <div>
            <label htmlFor={`${fid}-9`} className="block text-xs text-fg-muted mb-1">
              {t('settings.general.audiobookDir')} <code className="font-mono bg-slate-200 dark:bg-zinc-800 px-1 rounded">BINDERY_AUDIOBOOK_DIR</code>
              {storage?.audiobookDir && <StorageHealthBadge status={dirStatus(storage, 'audiobook')} loading={false} />}
            </label>
            <input id={`${fid}-9`}
              readOnly
              value={storage?.audiobookDir || (storage?.libraryDir ?? '')}
              placeholder={storage?.libraryDir ?? ''}
              className={`${inputCls} font-mono opacity-80 cursor-default`}
            />
            {storage && !storage.audiobookDir && (
              <p className="text-xs text-fg-muted mt-1">{t('settings.general.audiobookDirFallback')}</p>
            )}
          </div>
          {storage && (
            storage.hardlinkable ? (
              <p className="text-xs text-success border-t border-slate-200 dark:border-zinc-800 pt-3">
                {t('settings.general.storageHardlinkOk')}
              </p>
            ) : (
              <p className="text-xs text-warning border-t border-slate-200 dark:border-zinc-800 pt-3">
                {t('settings.general.storageHardlinkWarning')}
                {storage.hardlinkReason && (
                  <span className="block mt-1 text-fg-muted">{storage.hardlinkReason}</span>
                )}
              </p>
            )
          )}
        </div>
      </section>

      {/* Database drift check (#3356): read only, runs only on click. Inside the isAdmin block like Storage, so a non admin never sees it. */}
      <DatabaseCheckSection />

      {/* Bulk forget of tracked files that are gone from disk (#4516): dry run first, admin only. */}
      <ForgetMissingSection />

      {/* Library */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.library')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div className="flex items-center justify-between">
            <div>
              <p className="text-sm text-slate-700 dark:text-zinc-300">{t('settings.general.scanLibrary')}</p>
              <p className="text-xs text-fg-muted mt-0.5">{t('settings.general.scanLibraryHint')}</p>
              {scanMessage && (
                <p className="text-xs text-warning mt-1">{scanMessage}</p>
              )}
            </div>
            <button
              onClick={handleScan}
              disabled={scanningLibrary}
              className={`px-4 py-2 ${slateFill} rounded text-sm font-medium disabled:opacity-50 flex-shrink-0`}
            >
              {scanningLibrary ? t('settings.general.scanning') : t('settings.general.scanLibraryButton')}
            </button>
          </div>
          {lastScan && (
            <div className="mt-3 border-t border-slate-200 dark:border-zinc-800 pt-3 text-xs text-fg-muted">
              <p className="font-medium text-slate-700 dark:text-zinc-300 mb-1">{t('settings.general.lastScan')}</p>
              <div className="flex gap-4">
                <span>{t('settings.general.filesFound')} <span className="font-mono text-slate-800 dark:text-zinc-200">{lastScan.files_found}</span></span>
                <span>{t('settings.general.reconciled')} <span className="font-mono text-success">{lastScan.reconciled}</span></span>
                <span>{t('settings.general.unmatched')} <span className="font-mono text-slate-800 dark:text-zinc-200">{lastScan.unmatched}</span></span>
                {(lastScan.already_tracked ?? 0) > 0 && (
                  <span>{t('settings.general.alreadyTracked')} <span className="font-mono text-slate-800 dark:text-zinc-200">{lastScan.already_tracked}</span></span>
                )}
              </div>
              <p className="mt-1 text-fg-muted">
                {new Date(lastScan.ran_at).toLocaleString()}
              </p>
              {(() => {
                const paths = (lastScan.scanned_paths && lastScan.scanned_paths.length > 0)
                  ? lastScan.scanned_paths
                  : [lastScan.library_dir, lastScan.audiobook_dir].filter((p): p is string => !!p)
                if (paths.length === 0) return null
                return (
                  <p className="mt-1 text-fg-muted">
                    {t('settings.general.scannedPaths')}{' '}
                    {paths.map((p, i) => (
                      <span key={i} className="font-mono text-slate-700 dark:text-zinc-300 break-all">
                        {p}{i < paths.length - 1 ? ', ' : ''}
                      </span>
                    ))}
                  </p>
                )
              })()}
              {lastScan.scan_error ? (
                <p className="mt-2 text-warning">
                  {lastScan.scan_error}
                </p>
              ) : (lastScan.no_files_found ?? lastScan.files_found === 0) && (
                <p className="mt-2 text-warning">
                  {t('settings.general.scanNoFilesWarning', {
                    path: lastScan.library_dir || (lastScan.scanned_paths && lastScan.scanned_paths[0]) || '?',
                  })}
                </p>
              )}
              {/* The unmatched files used to be listed here, capped at 1000
                  per file rows with no way to act on one. They are books to
                  decide about on the Import page now; this only counts them. */}
              {(lastScan.unmatched_units ?? 0) > 0 && (
                <p className="mt-2 flex flex-wrap items-center gap-x-2 text-slate-700 dark:text-zinc-300">
                  <span>{t('settings.general.unmatchedUnits', { count: lastScan.unmatched_units, defaultValue: '{{count}} books need a decision.' })}</span>
                  <a href={`${BINDERY_BASE}/import`} className="font-medium text-accent-text hover:underline inline-block touch-target">
                    {t('settings.general.reviewUnmatched', { count: lastScan.unmatched_units, defaultValue: 'Review {{count}} unmatched books' })}
                  </a>
                </p>
              )}
            </div>
          )}
          {/* #2296: reorganize has had a library scope on the server since
              #1181 but was only ever mounted per author and per book. It sits
              below the scan on purpose: reorganize moves files that are
              already attached to a book, so a file no scan has matched is
              invisible to it. */}
          <div className="mt-3 border-t border-slate-200 dark:border-zinc-800 pt-3 flex items-center justify-between gap-4">
            <div>
              <p className="text-sm text-slate-700 dark:text-zinc-300">{t('settings.general.reorganizeLibrary')}</p>
              <p className="text-xs text-fg-muted mt-0.5">{t('settings.general.reorganizeLibraryHint')}</p>
            </div>
            <button
              type="button"
              onClick={() => setShowReorganize(true)}
              className={`px-4 py-2 ${slateFill} rounded text-sm font-medium disabled:opacity-50 flex-shrink-0`}
            >
              {t('settings.general.reorganizeLibraryButton')}
            </button>
          </div>
        </div>
        {showReorganize && (
          <RenameFilesModal
            scope="library"
            label={t('settings.general.reorganizeLibraryLabel')}
            onClose={() => setShowReorganize(false)}
          />
        )}
      </section>

      {/* Default library location */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.defaultLibraryLocation')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <p className="text-xs text-fg-muted mb-3">
            {t('settings.general.defaultLibraryLocationHint')}
          </p>
          <button
            onClick={() => onNavigate ? onNavigate('rootfolders') : window.location.assign('/settings?tab=rootfolders')}
            className="text-sm text-accent-text hover:underline"
          >
            {t('settings.general.defaultLibraryLocationLink')}
          </button>
        </div>
      </section>
      </>)}

      {has('schedules') && (<>
      {/* Downloads */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.downloads')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-3">
          <div id="search.preferredLanguage">
            <label htmlFor={`${fid}-5`} className="block text-xs text-fg-muted mb-1">{t('settings.general.preferredLanguage')}</label>
            <p className="text-xs text-fg-muted mb-2">{t('settings.general.preferredLanguageHint')}</p>
            <div className="flex flex-wrap gap-2">
              <select id={`${fid}-5`}
                value={settings['search.preferredLanguage'] ?? 'en'}
                onChange={async e => {
                  const v = e.target.value
                  const previous = settings['search.preferredLanguage']
                  setSettings(s => ({ ...s, 'search.preferredLanguage': v }))
                  setLangErr(null)
                  await autoSave('search.preferredLanguage', () => saveText('search.preferredLanguage', v, setLangErr), {
                    name: t('settings.general.preferredLanguage'),
                    previous,
                    next: v,
                    revert: to => restoreSetting(setSettings, 'search.preferredLanguage', to),
                  })
                }}
                className="grow basis-48 min-w-0 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm pointer-coarse:min-h-11"
              >
                <option value="any">{t('settings.general.preferredLanguageAny')}</option>
                <option value="en">{t('settings.general.preferredLanguageEn')}</option>
              </select>
            </div>
            {langErr && <p className="text-xs text-danger mt-1">{langErr}</p>}
          </div>
          {isAdmin && (
            <div id="search.rejectWords">
              <label htmlFor={`${fid}-rejectwords`} className="block text-xs text-fg-muted mb-1">{t('settings.general.rejectWords')}</label>
              <p className="text-xs text-fg-muted mb-2">{t('settings.general.rejectWordsHint')}</p>
              <div className="flex flex-wrap gap-2">
                <CommitTextarea id={`${fid}-rejectwords`}
                  settingKey="search.rejectWords"
                  name={t('settings.general.rejectWords')}
                  rows={2}
                  value={settings['search.rejectWords'] ?? ''}
                  onChange={v => { setSettings(s => ({ ...s, 'search.rejectWords': v })); setRejectErr(null) }}
                  save={v => saveText('search.rejectWords', v, setRejectErr)}
                  placeholder={t('settings.general.rejectWordsPlaceholder')}
                  className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
                />
              </div>
              {rejectErr && <p className="text-xs text-danger mt-1">{rejectErr}</p>}
            </div>
          )}
        </div>
      </section>

      {/* Wanted search interval */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.search')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div id="search.interval">
            <label htmlFor={`${fid}-10`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
              {t('settings.general.searchIntervalLabel')}
            </label>
            <FieldValue for={`${fid}-10`} value={settings['search.interval'] ? intervalLabel(settings['search.interval']) : ''} defaultValue={intervalLabel('12h')} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.searchIntervalHint')}
            </p>
            <select id={`${fid}-10`} aria-describedby={fieldValueId(`${fid}-10`)}
              value={settings['search.interval'] ?? '12h'}
              onChange={async e => {
                const next = e.target.value
                setSettings(s => ({ ...s, 'search.interval': next }))
                await autoSave('search.interval', () => api.setSetting('search.interval', next), { previous: settings['search.interval'], next, revert: to => restoreSetting(setSettings, 'search.interval', to) })
              }}
              className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
            >
              <option value="6h">{t('settings.general.interval.hours', { count: 6 })}</option>
              <option value="12h">{t('settings.general.interval.withDefault', { interval: t('settings.general.interval.hours', { count: 12 }) })}</option>
              <option value="24h">{t('settings.general.interval.hours', { count: 24 })}</option>
              <option value="48h">{t('settings.general.interval.hours', { count: 48 })}</option>
              <option value="72h">{t('settings.general.interval.hours', { count: 72 })}</option>
              <option value="168h">{t('settings.general.interval.days', { count: 7 })}</option>
            </select>
            <p className="text-xs text-fg-muted mt-1">
              {t('settings.general.searchIntervalRestart')}
            </p>
          </div>
        </div>
      </section>

      {/* Hardcover import-list sync interval (#1848). Sits directly under the
          wanted-search interval because both are scheduler cadences read once
          at startup. */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.hardcoverSync', 'Hardcover list sync')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div id="hardcover.sync_interval">
            <label htmlFor={`${fid}-11`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
              {t('settings.general.hardcoverSyncIntervalLabel', 'Hardcover list sync interval')}
            </label>
            <FieldValue for={`${fid}-11`} value={settings['hardcover.sync_interval'] ? intervalLabel(settings['hardcover.sync_interval']) : ''} defaultValue={intervalLabel('24h')} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.hardcoverSyncIntervalHint', 'How often Bindery re-syncs your enabled Hardcover import lists. Lower it if you curate a Hardcover list as your main way of adding books. Use Sync now on the Import tab for an immediate run.')}
            </p>
            <select id={`${fid}-11`} aria-describedby={fieldValueId(`${fid}-11`)}
              data-testid="hardcover-sync-interval"
              value={hardcoverSyncInterval}
              onChange={async e => {
                const next = e.target.value
                setSettings(s => ({ ...s, 'hardcover.sync_interval': next }))
                await autoSave('hardcover.sync_interval', () => api.setSetting('hardcover.sync_interval', next), { previous: settings['hardcover.sync_interval'], next, revert: to => restoreSetting(setSettings, 'hardcover.sync_interval', to) })
              }}
              className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
            >
              <option value="1h">{t('settings.general.interval.hours', { count: 1 })}</option>
              <option value="3h">{t('settings.general.interval.hours', { count: 3 })}</option>
              <option value="6h">{t('settings.general.interval.hours', { count: 6 })}</option>
              <option value="12h">{t('settings.general.interval.hours', { count: 12 })}</option>
              <option value="24h">{t('settings.general.interval.withDefault', { interval: t('settings.general.interval.hours', { count: 24 }) })}</option>
              <option value="48h">{t('settings.general.interval.hours', { count: 48 })}</option>
              <option value="168h">{t('settings.general.interval.days', { count: 7 })}</option>
              {/* The server accepts anything in [1h, 168h], so a value set via
                  the API (36h, say) need not be one of the presets. Without an
                  option to match it the select renders blank, which reads as
                  "unset" while the scheduler is happily honouring it. */}
              {hardcoverSyncIntervalIsCustom && (
                <option value={hardcoverSyncInterval}>{hardcoverSyncInterval}</option>
              )}
            </select>
            <p className="text-xs text-fg-muted mt-1">
              {t('settings.general.searchIntervalRestart')}
            </p>
          </div>
        </div>
      </section>

      {/* Library scan interval (#3692). Another scheduler cadence read once at
          startup, so it sits with the two above. */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.libraryScan', 'Library scan')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div id="library.scan_interval">
            <label htmlFor={`${fid}-12`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
              {t('settings.general.libraryScanIntervalLabel', 'Library scan interval')}
            </label>
            <FieldValue for={`${fid}-12`} value={settings['library.scan_interval'] ? intervalLabel(settings['library.scan_interval']) : ''} defaultValue={intervalLabel('6h')} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.libraryScanIntervalHint')}
            </p>
            <select id={`${fid}-12`} aria-describedby={fieldValueId(`${fid}-12`)}
              data-testid="library-scan-interval"
              value={libraryScanInterval}
              onChange={async e => {
                const next = e.target.value
                setSettings(s => ({ ...s, 'library.scan_interval': next }))
                await autoSave('library.scan_interval', () => api.setSetting('library.scan_interval', next), { previous: settings['library.scan_interval'], next, revert: to => restoreSetting(setSettings, 'library.scan_interval', to) })
              }}
              className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
            >
              <option value="15m">{t('settings.general.interval.minutes', { count: 15 })}</option>
              <option value="30m">{t('settings.general.interval.minutes', { count: 30 })}</option>
              <option value="1h">{t('settings.general.interval.hours', { count: 1 })}</option>
              <option value="3h">{t('settings.general.interval.hours', { count: 3 })}</option>
              <option value="6h">{t('settings.general.interval.withDefault', { interval: t('settings.general.interval.hours', { count: 6 }) })}</option>
              <option value="12h">{t('settings.general.interval.hours', { count: 12 })}</option>
              <option value="24h">{t('settings.general.interval.hours', { count: 24 })}</option>
              <option value="168h">{t('settings.general.interval.days', { count: 7 })}</option>
              {/* The server accepts anything in [15m, 168h], so a value set via
                  the API need not be a preset; keep it visible, not blank. */}
              {libraryScanIntervalIsCustom && (
                <option value={libraryScanInterval}>{libraryScanInterval}</option>
              )}
            </select>
            <p className="text-xs text-fg-muted mt-1">
              {t('settings.general.searchIntervalRestart')}
            </p>
          </div>
        </div>
      </section>

      {/* Unattended release discovery (#2236). Read by the scheduler on every
          hourly tick, so unlike the two intervals above it needs no restart. */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.discovery')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div id="authors.discovery.interval">
            <label htmlFor="discovery-interval" className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
              {t('settings.general.discoveryIntervalLabel')}
            </label>
            <FieldValue for="discovery-interval" value={cadenceLabel(discoveryInterval)} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.discoveryIntervalHint')}
            </p>
            <select
              id="discovery-interval"
              aria-describedby={fieldValueId('discovery-interval')}
              value={discoveryInterval}
              onChange={async e => {
                const next = e.target.value
                setSettings(s => ({ ...s, 'authors.discovery.interval': next }))
                await autoSave('authors.discovery.interval', () => api.setSetting('authors.discovery.interval', next), { previous: settings['authors.discovery.interval'], next, revert: to => restoreSetting(setSettings, 'authors.discovery.interval', to) })
              }}
              className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
            >
              <option value="off">{t('settings.general.discoveryOff')}</option>
              <option value="24h">{t('settings.general.discoveryDaily')}</option>
              <option value="168h">{t('settings.general.discoveryWeekly')}</option>
              <option value="720h">{t('settings.general.discoveryMonthly')}</option>
              {discoveryIntervalIsCustom && (
                <option value={discoveryInterval}>{discoveryInterval}</option>
              )}
            </select>
          </div>
        </div>
      </section>

      {/* Scheduled series checking (#2523). Off by default: before this the
          Monitored toggle on a series did nothing, so turning this on makes
          every series already toggled start adding books. */}
      <section>
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.seriesCheck')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div id="series.monitoring.interval">
            <label htmlFor="series-check-interval" className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
              {t('settings.general.seriesCheckIntervalLabel')}
            </label>
            <FieldValue for="series-check-interval" value={cadenceLabel(seriesCheckInterval)} />
            <p className="text-xs text-fg-muted mb-2">
              {t('settings.general.seriesCheckIntervalHint')}
            </p>
            <select
              id="series-check-interval"
              aria-describedby={fieldValueId('series-check-interval')}
              value={seriesCheckInterval}
              onChange={async e => {
                const next = e.target.value
                setSettings(s => ({ ...s, 'series.monitoring.interval': next }))
                await autoSave('series.monitoring.interval', () => api.setSetting('series.monitoring.interval', next), { previous: settings['series.monitoring.interval'], next, revert: to => restoreSetting(setSettings, 'series.monitoring.interval', to) })
              }}
              className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
            >
              <option value="off">{t('settings.general.discoveryOff')}</option>
              <option value="24h">{t('settings.general.discoveryDaily')}</option>
              <option value="168h">{t('settings.general.discoveryWeekly')}</option>
              <option value="720h">{t('settings.general.discoveryMonthly')}</option>
              {seriesCheckIntervalIsCustom && (
                <option value={seriesCheckInterval}>{seriesCheckInterval}</option>
              )}
            </select>
          </div>
        </div>
      </section>
      </>)}

      </>)}
    </div>
  )
}

// contentCheckMode is the mode the importer will use for a stored content check
// value: off and block as stored, warn for everything else, including an unset
// or unrecognised value, which is how the importer reads it.
function contentCheckMode(stored: string | undefined): 'off' | 'warn' | 'block' {
  return stored === 'off' || stored === 'block' ? stored : 'warn'
}

// dirStatus looks up the health entry for a named directory in the storage
// response. Returns undefined while loading or when the dir is unconfigured.
function dirStatus(storage: StorageHealth | null, name: string): StorageDirStatus | undefined {
  return storage?.dirs.find(d => d.name === name)
}

// StorageHealthBadge renders a green OK / red failing pill next to a configured
// directory, surfacing the exists+writable health Bindery checks at startup
// (#1183) instead of only logging it.
function StorageHealthBadge({ status, loading }: { status: StorageDirStatus | undefined; loading: boolean }) {
  const { t } = useTranslation()
  if (loading) {
    return <span className="ml-2 text-[11px] font-normal text-fg-muted">{t('settings.general.storageHealthChecking')}</span>
  }
  if (!status) return null

  const ok = status.exists && status.writable
  const label = ok
    ? t('settings.general.storageHealthOk')
    : !status.exists
      ? t('settings.general.storageHealthMissing')
      : t('settings.general.storageHealthReadOnly')
  const cls = ok
    ? 'bg-success-subtle text-success-strong'
    : 'bg-danger-subtle text-danger-strong'

  return (
    <span
      title={status.reason || undefined}
      className={`ml-2 inline-block px-1.5 py-0.5 rounded text-[10px] font-medium align-middle ${cls}`}
    >
      {label}
      {!ok && status.reason ? <span className="font-normal"> — {status.reason}</span> : null}
    </span>
  )
}

function SecuritySection({ initialCfg }: { initialCfg: AuthConfig }) {
  const fid = useId()
  const { t } = useTranslation()
  const { confirm, confirmDialog } = useConfirmDialog()
  const { status, refresh, isAdmin } = useAuth()
  const [cfg, setCfg] = useState<AuthConfig | null>(initialCfg)
  const [showKey, setShowKey] = useState(false)
  const [regenerating, setRegenerating] = useState(false)
  const [rotatingSecret, setRotatingSecret] = useState(false)
  const [savingMode, setSavingMode] = useState(false)
  // Server-authored warning about the mode that was just selected, rendered
  // inline under the control and left in place until the next mode change so
  // it cannot be missed the way a toast can.
  const [modeWarning, setModeWarning] = useState('')
  const apiKeyClipboard = useClipboardCopy()

  // GeneralTab loads the first config with the settings, so this only
  // refetches after a change here.
  const loadCfg = () => {
    api.authConfig().then(setCfg).catch(console.error)
  }

  const regenerate = async () => {
    if (!await confirm({
      title: t('settings.general.regenerateApiKeyTitle'),
      body: t('settings.general.regenerateApiKeyConfirm'),
    })) return
    setRegenerating(true)
    try {
      const r = await api.authRegenerateApiKey()
      setCfg(c => c ? { ...c, apiKey: r.apiKey } : c)
      setShowKey(true)
    } catch (e) {
      alert(t('settings.general.auth.regenerateFailed', 'Regenerate failed:') + ' ' + (errorText(e, t('settings.general.auth.unknown', 'unknown'))))
    } finally {
      setRegenerating(false)
    }
  }

  const rotateSessionSecret = async () => {
    if (!await confirm({
      title: t('settings.general.rotateSessionSecretTitle'),
      body: t('settings.general.rotateSessionSecretConfirm'),
      acknowledgeLabel: t('settings.general.rotateSessionSecretAcknowledge'),
    })) return
    setRotatingSecret(true)
    try {
      await api.authRotateSessionSecret()
      alert(t('settings.general.auth.secretRotated', 'Session secret rotated. New logins sign with the new secret; existing sessions remain valid until the next rotation.'))
    } catch (e) {
      alert(t('settings.general.auth.rotateFailed', 'Rotate failed:') + ' ' + (errorText(e, t('settings.general.auth.unknown', 'unknown'))))
    } finally {
      setRotatingSecret(false)
    }
  }

  const setMode = async (mode: AuthStatus['mode']) => {
    setSavingMode(true)
    try {
      const r = await api.authSetMode(mode)
      // A mode with no warning clears any warning left by the previous one.
      setModeWarning(r.warning ?? '')
      await refresh()
      loadCfg()
    } catch (e) {
      alert(t('settings.general.auth.modeChangeFailed', 'Mode change failed:') + ' ' + (errorText(e, t('settings.general.auth.unknown', 'unknown'))))
    } finally {
      setSavingMode(false)
    }
  }

  const copyKey = async () => {
    if (!cfg?.apiKey) return
    await apiKeyClipboard.copy(cfg.apiKey)
  }

  if (!cfg) return null

  return (
    <section>
      {confirmDialog}
      <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.security', 'Security')}</h3>
      <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-5">
        {isAdmin && (<>
        <div>
          <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">{t('settings.general.auth.authMode', 'Authentication Mode')}</label>
          <FieldValue for={`${fid}-1`} value={cfg.mode === 'enabled' ? t('settings.general.auth.modeEnabled', 'Enabled') : cfg.mode === 'local-only' ? t('settings.general.auth.modeLocalOnly', 'Local only (bypass for private IPs)') : t('settings.general.auth.modeDisabled', 'Disabled (no auth)')} />
          <select id={`${fid}-1`} aria-describedby={fieldValueId(`${fid}-1`)}
            value={cfg.mode}
            onChange={e => setMode(e.target.value as AuthStatus['mode'])}
            disabled={savingMode}
            className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm pointer-coarse:min-h-11"
          >
            <option value="enabled">{t('settings.general.auth.modeEnabled', 'Enabled')}</option>
            <option value="local-only">{t('settings.general.auth.modeLocalOnly', 'Local only (bypass for private IPs)')}</option>
            <option value="disabled">{t('settings.general.auth.modeDisabled', 'Disabled (no auth)')}</option>
          </select>
          {cfg.mode === 'enabled' && <p className="text-xs text-fg-muted mt-1">{t('settings.general.auth.modeEnabledHint', 'Always requires login, regardless of network origin.')}</p>}
          {cfg.mode === 'local-only' && <p className="text-xs text-fg-muted mt-1">{t('settings.general.auth.modeLocalOnlyHint', 'Login is bypassed for requests from private / LAN IP ranges. Still requires login from the internet.')}</p>}
          {cfg.mode === 'disabled' && <p className="text-xs text-warning mt-1">{t('settings.general.auth.modeDisabledHint', 'No authentication — only safe when Bindery is behind a trusted reverse proxy that enforces access control.')}</p>}
          {/* Server-authored warning for the mode just chosen (currently
              local-only with no trusted proxy configured). Rendered verbatim so
              the text lives in exactly one place, next to the control that
              caused it, and stays put rather than fading like a toast. */}
          {modeWarning && (
            <p data-testid="auth-mode-warning" role="alert" className="text-xs text-warning mt-1">
              {modeWarning}
            </p>
          )}
        </div>

        <div className="border-t border-slate-200 dark:border-zinc-800 pt-4">
          <label className="block text-xs text-fg-muted mb-1">{t('settings.general.auth.apiKey', 'API Key')}</label>
          <p className="text-xs text-fg-muted mb-2">
            <RichText text={t('settings.general.auth.apiKeyHint', 'Pass as <code>X-Api-Key</code> header or <code>?apikey=</code> query parameter. Used by external integrations (Tautulli, custom scripts, etc.).')} components={{ code: <code className="font-mono" /> }} />
          </p>
          <div className="flex flex-wrap gap-2">
            <code className="flex-1 min-w-[12rem] bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm font-mono text-slate-700 dark:text-zinc-300 truncate">
              {showKey ? cfg.apiKey : '••••••••••••••••••••••••••••••••'}
            </code>
            <button onClick={() => setShowKey(s => !s)} className="touch-target px-3 py-2 bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700 rounded text-xs font-medium">
              {showKey ? t('settings.general.auth.hideKey', 'Hide') : t('settings.general.auth.showKey', 'Show')}
            </button>
            <button onClick={copyKey} className="touch-target px-3 py-2 bg-slate-200 dark:bg-zinc-800 hover:bg-slate-300 dark:hover:bg-zinc-700 rounded text-xs font-medium">
              {apiKeyClipboard.status === 'copied' ? t('common.copied', 'Copied') : t('common.copy', 'Copy')}
            </button>
            {/* Outline, not a filled amber button: a destructive, rarely used
                action should not be the loudest control on the tab. */}
            <button onClick={regenerate} disabled={regenerating} className={`touch-target ${btn.danger} px-3 py-2 text-xs`}>
              {regenerating ? '...' : t('settings.general.auth.regenerate', 'Regenerate')}
            </button>
          </div>
          {apiKeyClipboard.status === 'manual' && (
            <ClipboardManualFallback text={apiKeyClipboard.manualText} className="mt-2" />
          )}
          {!showKey && (
            <p className="text-[11px] text-fg-muted mt-1">
              {t('settings.general.auth.regenerateHint', 'Regenerating invalidates the current key — update all external integrations afterward.')}
            </p>
          )}
        </div>

        <div className="border-t border-slate-200 dark:border-zinc-800 pt-4">
          <label className="block text-xs text-fg-muted mb-1">{t('settings.general.auth.sessionSecret', 'Session Secret')}</label>
          <p className="text-xs text-fg-muted mb-2">
            {t('settings.general.auth.sessionSecretHint', 'Signs session cookies. Rotating it generates a new secret while keeping the previous one valid for a rotation window, so existing logins are not dropped immediately. Rotate twice to fully invalidate sessions signed with the old secret.')}
          </p>
          <button onClick={rotateSessionSecret} disabled={rotatingSecret} className={`touch-target ${btn.danger} px-3 py-2 text-xs`}>
            {rotatingSecret ? '...' : t('settings.general.auth.rotateSecret', 'Rotate session secret')}
          </button>
        </div>
        </>)}

        {status?.authenticated && (
          <div className={isAdmin ? 'border-t border-slate-200 dark:border-zinc-800 pt-4' : ''}>
            <ChangePasswordForm username={cfg.username} />
          </div>
        )}

        {isAdmin && (
          <div className="border-t border-slate-200 dark:border-zinc-800 pt-4">
            <AuthSettings />
          </div>
        )}
      </div>
    </section>
  )
}

function ChangePasswordForm({ username }: { username: string }) {
  const { t } = useTranslation()
  const fid = useId()
  const [current, setCurrent] = useState('')
  const [next, setNext] = useState('')
  const [confirmPw, setConfirmPw] = useState('')
  const [error, setError] = useState('')
  const [success, setSuccess] = useState(false)
  const [submitting, setSubmitting] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    setError('')
    setSuccess(false)
    if (next !== confirmPw) { setError(t('settings.general.password.mismatch', 'New passwords do not match')); return }
    if (next.length < 8) { setError(t('settings.general.password.tooShort', 'Password must be at least 8 characters')); return }
    setSubmitting(true)
    try {
      await api.authChangePassword(current, next)
      setCurrent(''); setNext(''); setConfirmPw('')
      setSuccess(true)
    } catch (e: unknown) {
      setError(errorText(e, t('settings.general.password.changeFailed', 'Change failed')))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <form onSubmit={submit} className="space-y-2">
      <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted"><RichText text={t('settings.general.password.heading', { username, defaultValue: 'Change password for <b>{{username}}</b>' })} components={{ b: <strong /> }} /></label>
      <input id={`${fid}-1`} type="password" autoComplete="current-password" placeholder={t('settings.general.password.current', 'Current password')} value={current} onChange={e => setCurrent(e.target.value)} className={inputCls} />
      <input type="password" autoComplete="new-password" placeholder={t('settings.general.password.new', 'New password')} value={next} onChange={e => setNext(e.target.value)} className={inputCls} />
      <input type="password" autoComplete="new-password" placeholder={t('settings.general.password.confirm', 'Confirm new password')} value={confirmPw} onChange={e => setConfirmPw(e.target.value)} className={inputCls} />
      {error && <div className="text-xs text-danger">{error}</div>}
      {success && <div className="text-xs text-success">{t('settings.general.password.updated', 'Password updated')}</div>}
      <button type="submit" disabled={submitting || !current || !next} className={`touch-target px-3 py-2 ${primaryFill} rounded text-xs font-medium disabled:opacity-50`}>
        {submitting ? t('settings.general.password.updating', 'Updating…') : t('settings.general.password.change', 'Change password')}
      </button>
    </form>
  )
}
