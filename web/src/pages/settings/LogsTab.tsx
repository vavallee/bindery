import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { restoreSetting, useAutoSave, useMounted } from './useAutoSave'
import type { TFunction } from 'i18next'
import { useConfirmDialog } from '../../components/useConfirmDialog'
import { api, LogEntry, LogQuery } from '../../api/client'
import { formatBytesZero } from '../../util/format'
import { CommitInput } from './CommitField'
import { isIntInRange } from './fieldRules'
import FieldValue from './FieldValue'
import PendingRestoreNotice from './PendingRestoreNotice'
import { fieldValueId } from './fieldValueId'
import Toggle from './Toggle'
import { usePolling } from '../../components/usePolling'
import { BELOW_SM, useMediaQuery } from '../../components/useMediaQuery'
import { primaryFill } from '../../components/buttons'
import { errorText } from '../../util/errorText'

// The bounds of the log.retention_days descriptor in settings_registry.go.
const RETENTION_MIN = 1
const RETENTION_MAX = 365

// The bounds of the backup.keep descriptor in settings_registry.go.
const KEEP_MIN = 1
const KEEP_MAX = 365

// <input type="datetime-local"> produces "2026-08-12T14:03" — no zone, which
// the API's RFC3339 parse rejects, so the range was silently ignored. The
// picker means local time, so interpret it here and send a real instant.
function toRFC3339(local: string): string | undefined {
  if (!local) return undefined
  const d = new Date(local)
  return isNaN(d.getTime()) ? undefined : d.toISOString()
}

function formatRelativeTime(t: TFunction, iso: string): string {
  const then = Date.parse(iso)
  if (isNaN(then)) return ''
  const diffSec = Math.round((Date.now() - then) / 1000)
  const abs = Math.abs(diffSec)
  if (abs < 60) return diffSec >= 0 ? t('settings.logs.age.justNow', 'just now') : t('settings.logs.age.soon', 'in a moment')
  const mins = Math.round(diffSec / 60)
  if (Math.abs(mins) < 60) return mins >= 0 ? t('settings.logs.age.minutesAgo', { n: mins, defaultValue: '{{n}}m ago' }) : t('settings.logs.age.inMinutes', { n: -mins, defaultValue: 'in {{n}}m' })
  const hrs = Math.round(diffSec / 3600)
  if (Math.abs(hrs) < 24) return hrs >= 0 ? t('settings.logs.age.hoursAgo', { n: hrs, defaultValue: '{{n}}h ago' }) : t('settings.logs.age.inHours', { n: -hrs, defaultValue: 'in {{n}}h' })
  const days = Math.round(diffSec / 86400)
  return days >= 0 ? t('settings.logs.age.daysAgo', { n: days, defaultValue: '{{n}}d ago' }) : t('settings.logs.age.inDays', { n: -days, defaultValue: 'in {{n}}d' })
}

export default function LogsTab() {
  const fid = useId()
  const { t, i18n } = useTranslation()
  const autoSave = useAutoSave()
  const mounted = useMounted()
  const narrow = useMediaQuery(BELOW_SM)
  const { confirm, confirmDialog } = useConfirmDialog()
  const [logEntries, setLogEntries] = useState<LogEntry[]>([])
  const [logLevel, setLogLevel] = useState<string>('info')
  const [logFilter, setLogFilter] = useState<string>('all')
  const [logAutoRefresh, setLogAutoRefresh] = useState(true)
  const [logComponent, setLogComponent] = useState<string>('')
  const [logSearch, setLogSearch] = useState<string>('')
  const [logFrom, setLogFrom] = useState<string>('')
  const [logTo, setLogTo] = useState<string>('')
  const [logPage, setLogPage] = useState(0)
  const logPageSize = 200
  const logBottomRef = useRef<HTMLDivElement>(null)
  const [settings, setSettings] = useState<Record<string, string>>({})
  const [backups, setBackups] = useState<Array<{ name: string; size: number; modTime: string }>>([])
  const [storedRetention, setStoredRetention] = useState('')
  const [creatingBackup, setCreatingBackup] = useState(false)
  const [deletingBackup, setDeletingBackup] = useState<string | null>(null)
  const [backupLabel, setBackupLabel] = useState('')

  // The filter set currently applied on screen. The list request and the
  // download link are built from the same object so the exported file always
  // matches what the table is showing (#1903).
  const filterParams = (): LogQuery => ({
    level: logFilter !== 'all' ? logFilter : undefined,
    component: logComponent || undefined,
    from: toRFC3339(logFrom),
    to: toRFC3339(logTo),
    q: logSearch || undefined,
  })

  // appliedFilters is the filter set the CURRENT table contents were fetched
  // with. The download link is built from it, not from the live inputs: typing
  // a component and clicking Download without pressing Search used to produce a
  // file filtered differently from the screen (#1903).
  const [appliedFilters, setAppliedFilters] = useState<LogQuery>({})

  const fetchLogs = (page = 0, params: LogQuery = filterParams()) => {
    setAppliedFilters(params)
    api.getLogs({
      ...params,
      limit: logPageSize,
      offset: page * logPageSize,
    }).then(entries => {
      setLogEntries(entries ?? [])
      setLogPage(page)
    }).catch(console.error)
  }

  // Throws on failure: the retention field toasts and puts the old value back
  // (#4074).
  const saveRetention = async (value: string) => {
    await api.setSetting('log.retention_days', value)
    setStoredRetention(value)
  }
  // A value saved before the range was enforced is shown as it is, with a note.
  const retentionOutOfRange = storedRetention !== '' && !isIntInRange(storedRetention, RETENTION_MIN, RETENTION_MAX)

  const backupSchedule = settings['backup.schedule'] || 'off'
  const scheduleOptions = [
    { value: 'off', label: t('settings.general.backupScheduleOff') },
    { value: 'daily', label: t('settings.general.backupScheduleDaily') },
    { value: 'weekly', label: t('settings.general.backupScheduleWeekly') },
  ]
  const saveKeep = async (value: string) => {
    await api.setSetting('backup.keep', value)
  }

  const handleBackup = async () => {
    setCreatingBackup(true)
    try {
      const result = await api.createBackup(backupLabel.trim() || undefined)
      setBackups(prev => [result, ...prev])
      setBackupLabel('')
      alert(t('settings.logs.backupCreated', 'Backup created:') + ' ' + result.name)
    } catch (err) {
      alert(t('settings.logs.backupFailed', 'Backup failed:') + ' ' + (errorText(err, t('common.unknownError', 'Unknown error'))))
    } finally {
      setCreatingBackup(false)
    }
  }

  const handleDeleteBackup = async (filename: string) => {
    if (!await confirm({
      title: t('settings.logs.deleteBackupTitle'),
      body: t('settings.logs.deleteBackupConfirm', { filename }),
      confirmLabel: t('common.delete'),
    })) return
    setDeletingBackup(filename)
    try {
      await api.deleteBackup(filename)
      setBackups(prev => prev.filter(b => b.name !== filename))
    } catch (err) {
      alert(t('settings.logs.deleteFailed', 'Delete failed:') + ' ' + (errorText(err, t('common.unknownError', 'Unknown error'))))
    } finally {
      setDeletingBackup(null)
    }
  }

  useEffect(() => {
    api.getLogLevel().then(r => setLogLevel(r.level.toLowerCase())).catch(console.error)
    fetchLogs()
    api.listSettings().then(list => {
      const map: Record<string, string> = {}
      list.forEach(s => { map[s.key] = s.value })
      setSettings(map)
      setStoredRetention(map['log.retention_days'] ?? '')
    }).catch(console.error)
    api.listBackups().then(setBackups).catch(console.error)
  }, []) // eslint-disable-line react-hooks/exhaustive-deps

  // Auto-refresh logs every 5 s while the toggle is on and the tab is visible
  // (#2360). The filter state used to be listed as effect deps purely so the
  // interval captured fresh values; usePolling holds the callback in a ref, so
  // changing a filter no longer restarts the 5 s window.
  usePolling(() => { fetchLogs(logPage) }, 5000, logAutoRefresh)

  return (
    <div>
      {confirmDialog}
      {/* Toolbar row 1: heading + level pills + runtime level + auto-refresh */}
      <div className="flex flex-wrap items-center gap-3 mb-3">
        <h3 className="text-lg font-semibold mr-auto">{t('settings.logs.heading')}</h3>

        {/* Level filter pills. They wrap: five pills and the label in one
            unbreakable row pushed a phone page out to about 406px. */}
        <div className="flex flex-wrap items-center gap-1.5 text-xs" data-testid="log-level-filter">
          <span className="text-[10px] font-medium uppercase text-fg-muted mr-1">{t('settings.logs.viewLabel', 'View')}</span>
          {(['all', 'debug', 'info', 'warn', 'error'] as const).map(f => (
            <button
              key={f}
              // The level goes in explicitly: fetchLogs closes over the state
              // from before setLogFilter, so it would otherwise fetch (and
              // advertise) the previously selected level.
              onClick={() => { setLogFilter(f); fetchLogs(0, { ...filterParams(), level: f !== 'all' ? f : undefined }) }}
              className={`touch-target px-2.5 py-1 rounded font-medium transition-colors ${logFilter === f
                ? f === 'error' ? 'bg-danger-fill text-on-fill'
                  : f === 'warn' ? 'bg-warning-fill text-on-fill'
                  : 'bg-slate-700 dark:bg-zinc-600 text-white'
                : 'bg-slate-200 dark:bg-zinc-800 text-fg-muted hover:text-slate-900 dark:hover:text-white'}`}
            >
              {f.toUpperCase()}
            </button>
          ))}
        </div>

        {/* Runtime log level */}
        <div className="flex items-center gap-2 text-xs">
          <label htmlFor={`${fid}-level`} className="text-fg-muted font-medium">{t('settings.logs.runtimeLevel', 'Runtime level')}</label>
          <FieldValue for={`${fid}-level`} value={logLevel.toUpperCase()} flush />
          <select
            id={`${fid}-level`}
            aria-describedby={fieldValueId(`${fid}-level`)}
            value={logLevel}
            onChange={async e => {
              const l = e.target.value
              // The select only follows the server: it moves after the save lands.
              const res = await autoSave('log.level', () => api.setLogLevel(l).then(() => true), { name: t('settings.logs.runtimeLevel', 'Runtime level'), value: l.toUpperCase() })
              if (res && mounted.current) setLogLevel(l)
            }}
            title={t('settings.logs.runtimeLevelHint', 'Controls which log levels are written to the database')}
            className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 text-xs pointer-coarse:min-h-11"
          >
            {['debug', 'info', 'warn', 'error'].map(l => (
              <option key={l} value={l}>{l.toUpperCase()}</option>
            ))}
          </select>
        </div>

        {/* Auto-refresh toggle */}
        <button
          onClick={() => setLogAutoRefresh(v => !v)}
          className={`touch-target text-xs px-2.5 py-1 rounded border transition-colors ${logAutoRefresh
            ? 'border-accent-ring text-accent-text'
            : 'border-slate-300 dark:border-zinc-700 text-fg-muted'}`}
        >
          {logAutoRefresh ? `⏸ ${t('settings.logs.autoRefresh')}` : `▶ ${t('settings.logs.autoRefresh')}`}
        </button>

        <button
          onClick={() => fetchLogs(0)}
          className="touch-target text-xs px-2.5 py-1 rounded border border-slate-300 dark:border-zinc-700 text-fg-muted hover:text-slate-900 dark:hover:text-white"
        >
          {t('common.refresh')}
        </button>
      </div>

      {/* Toolbar row 2: date range + component + search. Below sm each date
          field takes a full row and may shrink: a datetime input's intrinsic
          width at the 16px touch font ran past a 320px screen. */}
      <div className="flex flex-wrap items-center gap-2 mb-3 text-xs">
        <div className="flex items-center gap-1 w-full sm:w-auto min-w-0">
          <span className="text-fg-muted">{t('settings.logs.from')}</span>
          <input
            type="datetime-local"
            aria-label={t('settings.logs.from')}
            value={logFrom}
            onChange={e => setLogFrom(e.target.value)}
            className="min-w-0 flex-1 sm:flex-none bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 text-xs"
          />
        </div>
        <div className="flex items-center gap-1 w-full sm:w-auto min-w-0">
          <span className="text-fg-muted">{t('settings.logs.to')}</span>
          <input
            type="datetime-local"
            aria-label={t('settings.logs.to')}
            value={logTo}
            onChange={e => setLogTo(e.target.value)}
            className="min-w-0 flex-1 sm:flex-none bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 text-xs"
          />
        </div>
        <input
          type="text"
          placeholder={t('settings.logs.componentPlaceholder')}
          value={logComponent}
          onChange={e => setLogComponent(e.target.value)}
          className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 text-xs w-32"
        />
        <input
          type="text"
          placeholder={t('settings.logs.searchPlaceholder')}
          value={logSearch}
          onChange={e => setLogSearch(e.target.value)}
          className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 text-xs w-48"
        />
        <button
          onClick={() => fetchLogs(0)}
          className="touch-target px-3 py-1 rounded bg-slate-700 dark:bg-zinc-600 text-white hover:bg-slate-600 dark:hover:bg-zinc-500 text-xs"
        >
          {t('common.search')}
        </button>
        <button
          onClick={() => {
            setLogFrom(''); setLogTo(''); setLogComponent(''); setLogSearch(''); setLogFilter('all')
            fetchLogs(0, {})
          }}
          className="touch-target px-2 py-1 rounded border border-slate-300 dark:border-zinc-700 text-fg-muted text-xs"
        >
          {t('settings.logs.clearFilters')}
        </button>
        {/* Download the filtered logs as a text file (#1903). A plain anchor:
            the session cookie authenticates it and the server supplies the
            timestamped filename, so there is nothing to do in JS. */}
        <a
          href={api.logExportURL(appliedFilters)}
          download
          data-testid="download-logs"
          title={t('settings.logs.downloadHint')}
          className="px-2 py-1 rounded border border-slate-300 dark:border-zinc-700 text-fg-muted text-xs hover:text-slate-900 dark:hover:text-white inline-block touch-target"
        >
          ⬇ {t('settings.logs.download')}
        </a>
      </div>

      {/* Log output */}
      <div role="region" aria-label={t('settings.logs.heading')} tabIndex={0} className="focus-visible:outline-2 focus-visible:outline-accent-ring -outline-offset-2 font-mono text-xs bg-slate-50 dark:bg-black rounded-lg border border-slate-200 dark:border-zinc-900 overflow-auto max-h-[60dvh]">
        {(() => {
          const formatAttr = (k: string, v: unknown) => {
            const s = String(v)
            return /[\s=]/.test(s) ? `${k}="${s.replace(/"/g, '\\"')}"` : `${k}=${s}`
          }
          if (logEntries.length === 0) {
            return <p className="text-fg-muted p-4 text-center">{t('settings.logs.noEntries')}</p>
          }
          const rows = logEntries.map((e, i) => {
            const levelCls =
              e.level === 'ERROR' ? 'text-danger' :
              e.level === 'WARN'  ? 'text-warning' :
              e.level === 'DEBUG' ? 'text-fg-muted' :
              // INFO is the normal case, not a success: the row's own text
              // colour, which still sets it apart from the muted DEBUG.
              ''
            // Support both ring buffer (time/msg/attrs) and DB (ts/message/fields) shapes.
            const rawTs = e.ts ?? e.time ?? ''
            const d = new Date(rawTs)
            const ts = rawTs ? d.toLocaleString(i18n.resolvedLanguage, {
              day: '2-digit', month: '2-digit',
              hour: '2-digit', minute: '2-digit', second: '2-digit',
              hour12: false,
            }) : ''
            const msgText = e.message ?? e.msg ?? ''
            const attrsObj = e.fields ?? e.attrs ?? {}
            const attrStr = Object.entries(attrsObj).map(([k, v]) => formatAttr(k, v)).join(' ')
            return { key: e.id ?? i, level: e.level, levelCls, iso: d.toISOString(), ts, component: e.component ?? '', msgText, attrStr }
          })
          // On a phone the fixed table left the message column next to
          // nothing once time, level, component and attrs took their share,
          // so each entry stacks: a header line, then the message, then attrs.
          if (narrow) {
            return (
              <ul>
                {rows.map(r => (
                  <li key={r.key} data-testid="log-entry" className="px-3 py-1.5 border-b border-slate-200 dark:border-zinc-900">
                    <div className="flex flex-wrap items-baseline gap-x-2">
                      <span className="text-fg-muted whitespace-nowrap" title={r.iso}>{r.ts}</span>
                      <span className={`font-semibold ${r.levelCls}`}>{r.level}</span>
                      {r.component && <span className="text-fg-muted">{r.component}</span>}
                    </div>
                    <div className="text-slate-800 dark:text-zinc-200 break-words whitespace-pre-wrap">{r.msgText}</div>
                    {r.attrStr && <div className="text-fg-muted break-words whitespace-pre-wrap">{r.attrStr}</div>}
                  </li>
                ))}
              </ul>
            )
          }
          return (
            <table className="w-full border-collapse table-fixed">
              <colgroup>
                <col className="w-36" />
                <col className="w-14" />
                <col className="w-24" />
                <col />
                <col className="w-2/5" />
              </colgroup>
              <tbody>
                {rows.map(r => (
                  <tr key={r.key} className="border-b border-slate-200 dark:border-zinc-900 hover:bg-slate-100 dark:hover:bg-zinc-900/50">
                    <td className="pl-3 pr-2 py-0.5 text-fg-muted whitespace-nowrap align-top" title={r.iso}>{r.ts}</td>
                    <td className={`pr-2 py-0.5 whitespace-nowrap font-semibold align-top ${r.levelCls}`}>{r.level}</td>
                    <td className="pr-2 py-0.5 text-fg-muted whitespace-nowrap align-top">{r.component}</td>
                    <td className="pr-2 py-0.5 text-slate-800 dark:text-zinc-200 break-words whitespace-pre-wrap align-top">{r.msgText}</td>
                    <td className="pr-3 py-0.5 text-fg-muted break-words whitespace-pre-wrap align-top">{r.attrStr}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )
        })()}
        <div ref={logBottomRef} />
      </div>

      {/* Pagination */}
      <div className="flex items-center gap-3 mt-2 text-xs text-fg-muted">
        <button
          disabled={logPage === 0}
          onClick={() => fetchLogs(logPage - 1)}
          className="touch-target px-2 py-1 rounded border border-slate-300 dark:border-zinc-700 disabled:opacity-40"
        >
          ← {t('common.prev')}
        </button>
        <span>{t('settings.logs.page', { page: logPage + 1 })}</span>
        <button
          disabled={logEntries.length < logPageSize}
          onClick={() => fetchLogs(logPage + 1)}
          className="touch-target px-2 py-1 rounded border border-slate-300 dark:border-zinc-700 disabled:opacity-40"
        >
          {t('common.next')} →
        </button>
      </div>

      <p className="text-xs text-fg-muted mt-2">
        {t('settings.logs.persistNote')} {t('settings.logs.downloadNote')}
      </p>

      {/* Log retention */}
      <section className="mt-8">
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.logRetention')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
          <div id="log.retention_days" className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
            <div className="min-w-0">
              <label htmlFor={`${fid}-retention`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.general.logRetentionLabel')}</label>
              <p className="text-xs text-fg-muted mt-0.5">{t('settings.general.logRetentionHint')}</p>
            </div>
            <CommitInput
              id={`${fid}-retention`}
              type="number"
              min={1}
              max={365}
              settingKey="log.retention_days"
              name={t('settings.general.logRetentionLabel')}
              value={settings['log.retention_days'] ?? '14'}
              onChange={v => setSettings(s => ({ ...s, 'log.retention_days': v }))}
              save={saveRetention}
              validate={v => isIntInRange(v, RETENTION_MIN, RETENTION_MAX)}
              invalidMessage={t('settings.commit.invalidRange', { min: RETENTION_MIN, max: RETENTION_MAX })}
              suffix={<span className="text-sm text-fg-muted">{t('settings.general.days')}</span>}
              // A width that does not depend on the text, so the box stays put
              // when the status appears, and wide enough for it on one line.
              wrapperClassName="w-full sm:w-[28rem] sm:max-w-[60%] shrink-0 sm:text-right"
              className="w-20 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 text-sm text-right"
            />
          </div>
          {retentionOutOfRange && (
            <p className="text-xs text-warning mt-1">
              {t('settings.commit.storedOutOfRange', { value: storedRetention, min: RETENTION_MIN, max: RETENTION_MAX })}
            </p>
          )}
        </div>
      </section>

      {/* Backup */}
      <section className="mt-8">
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.backup')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-3">
          <PendingRestoreNotice />
          {/* Stacks below sm like the retention row above: the label input
              and button cannot shrink, so side by side they widened the page. */}
          <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between sm:gap-0" data-testid="backup-create-row">
            <div className="min-w-0">
              <p className="text-sm text-slate-700 dark:text-zinc-300">{t('settings.general.backupCreate')}</p>
              <p className="text-xs text-fg-muted mt-0.5">{t('settings.general.backupHint')}</p>
            </div>
            <div className="flex flex-wrap items-center gap-2 sm:flex-shrink-0">
              <input
                type="text"
                value={backupLabel}
                onChange={e => setBackupLabel(e.target.value)}
                disabled={creatingBackup}
                placeholder={t('settings.general.backupLabelPlaceholder')}
                maxLength={40}
                className="px-2 py-2 w-40 text-sm rounded border border-slate-300 dark:border-zinc-700 bg-white dark:bg-zinc-950 text-slate-800 dark:text-zinc-200 disabled:opacity-50"
              />
              <button
                onClick={handleBackup}
                disabled={creatingBackup}
                className={`px-4 py-2 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}
              >
                {creatingBackup ? t('settings.general.backupCreating') : t('settings.general.backupButton')}
              </button>
            </div>
          </div>
          {/* A backup is a whole-database copy (VACUUM INTO), so it carries
              every stored credential in plain text. v1.33.0 made the HTTP APIs
              write-only for credentials, which closed the browser and API
              surface and did nothing for a file sitting on disk — it was never
              meant to. Saying so here is the honest minimum: the realistic
              exposure is an operator attaching a backup to a bug report or
              syncing it offsite without knowing what is in it (#2269). */}
          <p className="text-xs text-warning border-t border-slate-200 dark:border-zinc-800 pt-3">
            {t('settings.general.backupSecretsNote')}
          </p>
          {/* Scheduled backups (#4425). Off until chosen. */}
          <div className="border-t border-slate-200 dark:border-zinc-800 pt-3 space-y-3">
            <div id="backup.schedule">
              <label htmlFor={`${fid}-schedule`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
                {t('settings.general.backupScheduleLabel')}
              </label>
              <FieldValue for={`${fid}-schedule`} value={scheduleOptions.find(o => o.value === backupSchedule)?.label ?? backupSchedule} />
              <p className="text-xs text-fg-muted mb-2">{t('settings.general.backupScheduleHint')}</p>
              <select
                id={`${fid}-schedule`}
                aria-describedby={fieldValueId(`${fid}-schedule`)}
                value={backupSchedule}
                onChange={async e => {
                  const next = e.target.value
                  setSettings(s => ({ ...s, 'backup.schedule': next }))
                  await autoSave('backup.schedule', () => api.setSetting('backup.schedule', next), { previous: settings['backup.schedule'], next, revert: to => restoreSetting(setSettings, 'backup.schedule', to) })
                }}
                className="bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm pointer-coarse:min-h-11"
              >
                {scheduleOptions.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
              </select>
            </div>
            <div id="backup.keep">
              <label htmlFor={`${fid}-keep`} className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.general.backupKeepLabel')}</label>
              <p className="text-xs text-fg-muted mt-0.5 mb-2">{t('settings.general.backupKeepHint')}</p>
              <CommitInput
                id={`${fid}-keep`}
                type="number"
                min={KEEP_MIN}
                max={KEEP_MAX}
                settingKey="backup.keep"
                name={t('settings.general.backupKeepLabel')}
                value={settings['backup.keep'] ?? '7'}
                onChange={v => setSettings(s => ({ ...s, 'backup.keep': v }))}
                save={saveKeep}
                validate={v => isIntInRange(v, KEEP_MIN, KEEP_MAX)}
                invalidMessage={t('settings.commit.invalidRange', { min: KEEP_MIN, max: KEEP_MAX })}
                wrapperClassName="min-w-0"
                className="w-20 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1 text-sm"
              />
            </div>
          </div>
          {backups.length > 0 && (
            <div className="mt-3 border-t border-slate-200 dark:border-zinc-800 pt-3">
              <p className="text-xs text-fg-muted mb-2">{t('settings.general.existingBackups')}</p>
              <ul className="space-y-1">
                {backups.map(b => (
                  <li key={b.name} className="flex items-center justify-between text-xs text-fg-muted">
                    <span>
                      <span className="font-mono">{b.name}</span>
                      <span className="ml-2 text-fg-muted">{formatBytesZero(b.size)} · {formatRelativeTime(t, b.modTime)}</span>
                    </span>
                    <button
                      onClick={() => handleDeleteBackup(b.name)}
                      disabled={deletingBackup === b.name}
                      className="ml-4 text-danger hover:underline disabled:opacity-50"
                    >
                      {deletingBackup === b.name ? '…' : t('common.delete')}
                    </button>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      </section>

      {/* Telemetry */}
      <section className="mt-8">
        <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">{t('settings.general.telemetry')}</h3>
        <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-3">
          <div id="telemetry.enabled" className="flex items-start justify-between gap-4">
            <div>
              <label className="block text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.general.telemetryLabel')}</label>
              <FieldValue for="telemetry-enabled" value={(settings['telemetry.enabled'] ?? 'true') !== 'false' ? t('settings.currentValue.enabled', 'On') : t('settings.currentValue.disabled', 'Off')} flush />
              <p className="text-xs text-fg-muted mt-0.5">{t('settings.general.telemetryHint')}</p>
            </div>
            <Toggle
              describedBy={fieldValueId('telemetry-enabled')}
              checked={(settings['telemetry.enabled'] ?? 'true') !== 'false'}
              onChange={async () => {
                const current = (settings['telemetry.enabled'] ?? 'true').toLowerCase()
                const next = current !== 'false' ? 'false' : 'true'
                setSettings(s => ({ ...s, 'telemetry.enabled': next }))
                await autoSave('telemetry.enabled', () => api.setSetting('telemetry.enabled', next), { previous: settings['telemetry.enabled'], next, revert: to => restoreSetting(setSettings, 'telemetry.enabled', to) })
              }}
              title={(settings['telemetry.enabled'] ?? 'true') !== 'false' ? t('common.disable') : t('common.enable')}
            />
          </div>
          <p className="text-xs text-fg-muted">
            {t('settings.general.telemetryDetail')}
          </p>
        </div>
      </section>
    </div>
  )
}
