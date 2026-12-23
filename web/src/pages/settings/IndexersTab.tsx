import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import Alert from '../../components/Alert'
import { useConfirmDialog } from '../../components/useConfirmDialog'
import { api, DownloadClient, Indexer, IndexerTestResult, ProwlarrInstance } from '../../api/client'
// client.ts re-exports types only, so the helper comes from its own module.
import { indexerNeedsAttention, indexerQueryCap } from '../../api/indexers'
import { inputCls } from './formStyles'
import { parseCats, parsePriority } from './helpers'
import Toggle from './Toggle'
import { dangerLink, primaryFill } from '../../components/buttons'
import { secretInputAttrs, urlInputAttrs } from '../../util/inputAttrs'
import { errorText } from '../../util/errorText'

// IndexerTestResultBanner renders a probe result with the same ok/warn/fail
// semantics as the saved-row Test feedback (ok=true + 0 results → amber warn).
function IndexerTestResultBanner({ r }: { r: IndexerTestResult }) {
  const { t } = useTranslation()
  const warn = r.ok && r.searchResults === 0
  const colorCls = !r.ok
    ? 'bg-danger-subtle text-danger-strong'
    : warn
      ? 'bg-warning-subtle text-warning-strong'
      : 'bg-success-subtle text-success-strong'
  const dotCls = !r.ok ? 'bg-danger-marker' : warn ? 'bg-warning-marker' : 'bg-success-marker'
  return (
    <div role="status" className={`px-3 py-2 rounded text-xs flex items-center gap-2 ${colorCls}`}>
      <span className={`inline-block w-2 h-2 rounded-full flex-shrink-0 ${dotCls}`} />
      {!r.ok ? (
        <span>{t('settings.indexers.testFail', { error: r.error ?? t('common.unknownError', 'Unknown error') })}</span>
      ) : warn ? (
        <span>{t('settings.indexers.testWarn', { status: r.status, categories: r.categories, latency: r.latencyMs })}{r.searchError ? ` — ${r.searchError}` : ''}</span>
      ) : (
        <span>{t('settings.indexers.testOk', { status: r.status, categories: r.categories, latency: r.latencyMs, results: r.searchResults })}</span>
      )}
    </div>
  )
}

// SeedRatioField renders the per-indexer seed-ratio override (#883) as a
// numeric input plus an "unlimited" toggle, so users never have to learn the
// -1 sentinel. It round-trips three shapes:
//   - null/undefined → no override (input empty, toggle off)
//   - >= 0           → that ratio (input shows it, toggle off)
//   - -1             → unlimited (input disabled/blank, toggle on)
function SeedRatioField({ value, onChange, source }: { value: number | null | undefined; onChange: (v: number | null) => void; source?: string }) {
  const fid = useId()
  const { t } = useTranslation()
  const unlimited = value === -1
  // Text mirror of the numeric input so a half-typed "1." doesn't get clobbered.
  const [text, setText] = useState(value != null && value >= 0 ? String(value) : '')

  const handleText = (raw: string) => {
    setText(raw)
    if (raw.trim() === '') {
      onChange(null)
      return
    }
    const n = Number(raw)
    if (!Number.isNaN(n) && n >= 0) onChange(n)
  }

  const toggleUnlimited = () => {
    if (unlimited) {
      onChange(null)
      setText('')
    } else {
      onChange(-1)
    }
  }

  return (
    <div>
      <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">{t('settings.indexers.form.seedRatio')}</label>
      <div className="flex items-center gap-3">
        <input id={`${fid}-1`}
          type="number"
          min="0"
          step="0.1"
          value={unlimited ? '' : text}
          disabled={unlimited}
          onChange={e => handleText(e.target.value)}
          placeholder={t('settings.indexers.form.seedRatioPlaceholder')}
          className={`${inputCls} flex-1 disabled:opacity-50`}
        />
        <label className="flex items-center gap-1.5 text-xs text-fg-muted whitespace-nowrap pointer-coarse:py-3">
          <input type="checkbox" checked={unlimited} onChange={toggleUnlimited} />
          {t('settings.indexers.form.seedRatioUnlimited')}
        </label>
      </div>
      {source === 'prowlarr' && (
        <p className="text-xs text-warning mt-1">{t('settings.indexers.form.seedRatioFromProwlarr')}</p>
      )}
      <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.seedRatioHint')}</p>
    </div>
  )
}

// MinutesField is one whole-minute seed time override (#2206). Blank means no
// override. Anything below one minute is not a limit the server accepts, so it
// reads as blank too, and the text settles onto that on blur so the field never
// shows a value that will not be saved. Fractions round down, as the daily
// query limit does.
function MinutesField({ label, placeholder, value, onChange }: { label: string; placeholder: string; value: number | null | undefined; onChange: (v: number | null) => void }) {
  const fid = useId()
  const [text, setText] = useState(value != null && value >= 1 ? String(value) : '')

  const parse = (raw: string): number | null => {
    if (raw.trim() === '') return null
    const n = Math.floor(Number(raw))
    return Number.isFinite(n) && n >= 1 ? n : null
  }

  const handleText = (raw: string) => {
    setText(raw)
    onChange(parse(raw))
  }

  const normalise = () => {
    const n = parse(text)
    setText(n == null ? '' : String(n))
  }

  return (
    <div className="flex-1">
      <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">{label}</label>
      <input id={`${fid}-1`}
        type="number"
        min="1"
        step="1"
        value={text}
        onChange={e => handleText(e.target.value)}
        onBlur={normalise}
        placeholder={placeholder}
        aria-label={label}
        className={inputCls}
      />
    </div>
  )
}

// SeedTimeFields renders the total and inactive seed time overrides (#2206)
// next to the seed ratio. The hint names which clients honour which limit,
// because unlike the ratio they are not supported everywhere.
function SeedTimeFields({ seedTime, onSeedTime, inactive, onInactive, source }: {
  seedTime: number | null | undefined
  onSeedTime: (v: number | null) => void
  inactive: number | null | undefined
  onInactive: (v: number | null) => void
  source?: string
}) {
  const { t } = useTranslation()
  return (
    <div>
      <div className="flex gap-3">
        <MinutesField
          label={t('settings.indexers.form.seedTime')}
          placeholder={t('settings.indexers.form.seedTimePlaceholder')}
          value={seedTime}
          onChange={onSeedTime}
        />
        <MinutesField
          label={t('settings.indexers.form.inactiveSeedTime')}
          placeholder={t('settings.indexers.form.inactiveSeedTimePlaceholder')}
          value={inactive}
          onChange={onInactive}
        />
      </div>
      {source === 'prowlarr' && (
        <p className="text-xs text-warning mt-1">{t('settings.indexers.form.seedTimeFromProwlarr')}</p>
      )}
      <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.seedTimeHint')}</p>
    </div>
  )
}

// DailyQueryLimitField caps how many requests Bindery sends this indexer in a
// rolling 24 hours (#2312). Blank means no cap, which is what every indexer had
// before the field existed.
//
// It keeps a text mirror of the numeric input for the same reason
// SeedRatioField does: parsing on every keystroke would clobber a partially
// typed number.
function DailyQueryLimitField({ value, onChange }: { value: number | null | undefined; onChange: (v: number | null) => void }) {
  const fid = useId()
  const { t } = useTranslation()
  const [text, setText] = useState(value != null && value > 0 ? String(value) : '')

  // A request is not divisible, so a typed 1.5 is rounded down rather than
  // ignored. Ignoring it left the field showing 1.5 while the state still held
  // the old value, and Save then wrote the old value with no feedback.
  const handleText = (raw: string) => {
    setText(raw)
    if (raw.trim() === '') {
      onChange(null)
      return
    }
    const n = Number(raw)
    if (Number.isFinite(n) && n >= 0) onChange(Math.floor(n))
  }

  // Settle the visible text onto what will actually be saved, so the field
  // never disagrees with the value behind it.
  const normalise = () => {
    if (text.trim() === '') return
    const n = Number(text)
    if (Number.isFinite(n) && n >= 0) setText(String(Math.floor(n)))
  }

  return (
    <div>
      <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">{t('settings.indexers.form.dailyQueryLimit')}</label>
      <input id={`${fid}-1`}
        type="number"
        min="0"
        step="1"
        value={text}
        onChange={e => handleText(e.target.value)}
        onBlur={normalise}
        placeholder={t('settings.indexers.form.dailyQueryLimitPlaceholder')}
        className={inputCls}
      />
      <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.dailyQueryLimitHint')}</p>
    </div>
  )
}

const TORRENT_CLIENT_TYPES = ['qbittorrent', 'transmission', 'deluge', 'rtorrent']

// clientProtocol mirrors the backend's db.ClientProtocol.
function clientProtocol(clientType: string): 'torrent' | 'usenet' | 'soulseek' {
  if (clientType === 'slskd') return 'soulseek'
  return TORRENT_CLIENT_TYPES.includes(clientType) ? 'torrent' : 'usenet'
}

function indexerProtocol(indexerType: string): 'torrent' | 'usenet' {
  return indexerType === 'torznab' ? 'torrent' : 'usenet'
}

// DownloadClientField pins an indexer to one download client (#3080). It lists
// only enabled clients of the indexer's protocol. A client the indexer is
// already pinned to stays listed even when it is disabled or of the other
// protocol, marked as such, so the form does not show a blank that hides the
// real saved value.
function DownloadClientField({ value, onChange, indexerType, clients }: {
  value: number | null | undefined
  onChange: (v: number | null) => void
  indexerType: string
  clients: DownloadClient[]
}) {
  const { t } = useTranslation()
  const protocol = indexerProtocol(indexerType)
  const options = clients.filter(c => c.id === value || (c.enabled && clientProtocol(c.type) === protocol))
  const optionLabel = (c: DownloadClient) => {
    if (!c.enabled) return t('settings.indexers.form.downloadClientDisabledOption', { name: c.name })
    if (clientProtocol(c.type) !== protocol) return t('settings.indexers.form.downloadClientWrongProtocolOption', { name: c.name })
    return c.name
  }
  return (
    <div>
      <label className="block text-xs text-fg-muted mb-1">{t('settings.indexers.form.downloadClient')}</label>
      <select
        aria-label={t('settings.indexers.form.downloadClient')}
        value={value ?? ''}
        onChange={e => onChange(e.target.value === '' ? null : Number(e.target.value))}
        className={`${inputCls} pointer-coarse:min-h-11`}
      >
        <option value="">{t('settings.indexers.form.downloadClientDefault')}</option>
        {options.map(c => (
          <option key={c.id} value={c.id}>
            {optionLabel(c)}
          </option>
        ))}
      </select>
      <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.downloadClientHint')}</p>
    </div>
  )
}

// clearPinOnProtocolChange drops a pin that the indexer's new type cannot use,
// so switching a form from torrent to usenet does not carry a torrent client
// along into a save the server would refuse.
function clearPinOnProtocolChange(current: number | null, newType: string, clients: DownloadClient[]): number | null {
  if (current == null) return null
  const c = clients.find(x => x.id === current)
  return c && clientProtocol(c.type) === indexerProtocol(newType) ? current : null
}

// FreeleechOnlyField gates automatic grabbing to freeleech releases. It sits
// next to the seed-ratio override because both are tracker-economics knobs.
function FreeleechOnlyField({ value, onChange }: { value: boolean; onChange: (v: boolean) => void }) {
  const { t } = useTranslation()
  return (
    <div>
      <label className="flex items-center gap-1.5 text-xs text-fg-muted pointer-coarse:py-3">
        <input type="checkbox" checked={value} onChange={e => onChange(e.target.checked)} />
        {t('settings.indexers.form.freeleechOnly')}
      </label>
      <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.freeleechOnlyHint')}</p>
    </div>
  )
}

// ParentCategoriesField opts the indexer in to searching the broad Books /
// Audio parent alongside its subcategories. It sits directly under Categories
// because that is the list it widens, and mirrors FreeleechOnlyField's markup.
function ParentCategoriesField({ value, onChange }: { value: boolean; onChange: (v: boolean) => void }) {
  const { t } = useTranslation()
  return (
    <div>
      <label className="flex items-center gap-1.5 text-xs text-fg-muted pointer-coarse:py-3">
        <input type="checkbox" checked={value} onChange={e => onChange(e.target.checked)} />
        {t('settings.indexers.form.includeParentCategories')}
      </label>
      <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.includeParentCategoriesHint')}</p>
    </div>
  )
}

// indexers/prowlarrInstances are owned by SettingsPage so they can be fetched
// eagerly on page mount (matching the pre-refactor monolith), not on tab open.
interface Props {
  indexers: Indexer[]
  setIndexers: React.Dispatch<React.SetStateAction<Indexer[]>>
  prowlarrInstances: ProwlarrInstance[]
  setProwlarrInstances: React.Dispatch<React.SetStateAction<ProwlarrInstance[]>>
}

export default function IndexersTab({ indexers, setIndexers, prowlarrInstances, setProwlarrInstances }: Props) {
  const { confirm, confirmDialog } = useConfirmDialog()
  const { t } = useTranslation()
  const [showAddProwlarr, setShowAddProwlarr] = useState(false)
  const [editingProwlarr, setEditingProwlarr] = useState<number | null>(null)
  const [prowlarrSyncResult, setProwlarrSyncResult] = useState<Record<number, string>>({})
  const [showAddIndexer, setShowAddIndexer] = useState(false)
  const [editingIndexer, setEditingIndexer] = useState<number | null>(null)
  const [indexerTestResults, setIndexerTestResults] = useState<Record<number, IndexerTestResult & { testing?: boolean }>>({})
  const [confirmDeleteIndexer, setConfirmDeleteIndexer] = useState<number | null>(null)
  const [prowlarrTestResult, setProwlarrTestResult] = useState<Record<number, { ok: boolean; msg: string }>>({})
  // null until the list has loaded, and left null if loading fails, so a pin
  // is never reported missing or disabled on the strength of a list that is not
  // there.
  const [clients, setClients] = useState<DownloadClient[] | null>(null)
  // A passing test of a saved indexer clears its stored failure on the server
  // (#4449), so drop the row's copy too. A failed search part clears nothing.
  const noteTestResult = (id: number, r: IndexerTestResult) => {
    if (!r.ok || r.searchError) return
    setIndexers(prev => prev.map(i => i.id === id ? { ...i, lastError: undefined, lastErrorCode: undefined, lastFailureAt: undefined } : i))
  }
  useEffect(() => {
    let live = true
    Promise.resolve()
      .then(() => api.listDownloadClients())
      .then(list => { if (live) setClients(list ?? []) })
      .catch(() => { /* leave clients null: no warning without a list */ })
    return () => { live = false }
  }, [])

  return (
    <div>
      {confirmDialog}
      <div className="flex justify-between items-center mb-4">
        <h3 className="text-lg font-semibold">{t('settings.indexers.heading')}</h3>
        <button onClick={() => setShowAddIndexer(true)} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-xs font-medium`}>
          {t('settings.indexers.addButton')}
        </button>
      </div>
      {indexers.length === 0 ? (
        <p className="text-fg-muted text-sm">{t('settings.indexers.empty')}</p>
      ) : (
        <div className="space-y-2">
          {indexers.map(idx => (
            <div key={idx.id}>
              <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
                <div className="flex items-center gap-3 min-w-0">
                  <Toggle
                    checked={idx.enabled}
                    onChange={async () => {
                      const updated = await api.updateIndexer(idx.id, { ...idx, enabled: !idx.enabled })
                      setIndexers(indexers.map(i => i.id === idx.id ? updated : i))
                    }}
                    title={idx.enabled ? t('common.disable') : t('common.enable')}
                  />
                  <div className="min-w-0">
                    <div className="flex items-center gap-2 min-w-0">
                      <h4 className={`font-medium text-sm truncate ${!idx.enabled ? 'text-fg-muted' : ''}`}>{idx.name}</h4>
                      {/* Synced from Prowlarr: managed there, said here, so
                          the direct and proxied indexers are told apart by
                          more than their URL. */}
                      {idx.prowlarrInstanceId != null && (
                        <span className="shrink-0 inline-flex items-center px-1.5 py-0.5 rounded text-[10px] font-medium bg-orange-100 text-orange-800 dark:bg-orange-950 dark:text-orange-300">
                          Prowlarr
                        </span>
                      )}
                    </div>
                    <p className="text-xs text-fg-muted truncate">{idx.url}</p>
                  </div>
                </div>
                <div className="flex items-center gap-3 pointer-coarse:gap-6 flex-shrink-0 flex-wrap">
                  <button onClick={() => setEditingIndexer(editingIndexer === idx.id ? null : idx.id)} className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white">{t('common.edit')}</button>
                  <button
                    disabled={indexerTestResults[idx.id]?.testing}
                    onClick={async () => {
                      setIndexerTestResults(prev => ({ ...prev, [idx.id]: { ...(prev[idx.id] ?? { ok: false, status: 0, categories: 0, bookSearch: false, latencyMs: 0, searchResults: 0 }), testing: true } }))
                      try {
                        const r = await api.testIndexer(idx.id)
                        noteTestResult(idx.id, r)
                        setIndexerTestResults(prev => ({ ...prev, [idx.id]: { ...r, testing: false } }))
                      } catch (err: unknown) {
                        setIndexerTestResults(prev => ({ ...prev, [idx.id]: { ok: false, status: 0, categories: 0, bookSearch: false, latencyMs: 0, searchResults: 0, error: errorText(err, t('settings.indexers.requestFailed', 'Request failed')), testing: false } }))
                      }
                    }}
                    className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white disabled:opacity-50"
                  >
                    {indexerTestResults[idx.id]?.testing ? t('common.testing') : t('common.test')}
                  </button>
                  {confirmDeleteIndexer === idx.id ? (
                    <span className="flex items-center gap-1.5 pointer-coarse:gap-7">
                      <span className="text-xs text-fg-muted">{t('common.delete')}?</span>
                      <button
                        onClick={async () => {
                          await api.deleteIndexer(idx.id)
                          setIndexers(indexers.filter(i => i.id !== idx.id))
                          setConfirmDeleteIndexer(null)
                        }}
                        className={`touch-target text-xs font-medium ${dangerLink}`}
                      >{t('common.yes')}</button>
                      <button onClick={() => setConfirmDeleteIndexer(null)} className="touch-target text-xs text-fg-muted hover:text-slate-700 dark:hover:text-zinc-300">{t('common.no')}</button>
                    </span>
                  ) : (
                    <button onClick={() => setConfirmDeleteIndexer(idx.id)} className={`touch-target text-xs ${dangerLink}`}>
                      {t('common.delete')}
                    </button>
                  )}
                </div>
              </div>
              {/* A pin to a client that cannot take grabs (#3080). Grabs from
                  this indexer fail loudly instead of going to another client,
                  so the row says so before anyone has to find out the hard
                  way. */}
              {(() => {
                if (idx.downloadClientId == null || clients === null) return null
                const pinned = clients.find(c => c.id === idx.downloadClientId)
                const wrongProtocol = pinned != null && clientProtocol(pinned.type) !== indexerProtocol(idx.type)
                if (pinned?.enabled && !wrongProtocol) return null
                return (
                  <div
                    role="status"
                    className="mt-2 px-3 py-2 rounded text-xs flex items-center gap-2 bg-warning-subtle text-warning-strong"
                  >
                    <span className="inline-block w-2 h-2 rounded-full flex-shrink-0 bg-warning-marker" />
                    <span>
                      {!pinned
                        ? t('settings.indexers.pinnedClientMissing')
                        : !pinned.enabled
                          ? t('settings.indexers.pinnedClientDisabled', { name: pinned.name })
                          : t('settings.indexers.pinnedClientWrongProtocol', { name: pinned.name })}
                    </span>
                  </div>
                )
              })()}
              {/* How much of the daily query cap is spent (#2312). Only
                  rendered for indexers that have one, and amber once the cap
                  is reached, because from that point Bindery is skipping the
                  indexer entirely and the row should say so rather than look
                  idle. */}
              {(() => {
                const cap = indexerQueryCap(idx)
                if (!cap) return null
                return (
                  <div
                    role="status"
                    className={`mt-2 px-3 py-2 rounded text-xs flex items-center gap-2 ${
                      cap.reached
                        ? 'bg-warning-subtle text-warning-strong'
                        : 'text-fg-muted'
                    }`}
                  >
                    {cap.reached && <span className="inline-block w-2 h-2 rounded-full flex-shrink-0 bg-warning-marker" />}
                    <span>
                      {cap.reached
                        ? t('settings.indexers.quotaReached', { limit: cap.limit })
                        : t('settings.indexers.quotaUsage', { used: cap.used, limit: cap.limit })}
                    </span>
                  </div>
                )
              })()}
              {/* Stored health from the last real search (#1935). Unlike the
                  Test result below it survives a reload, so a suspended
                  account or a revoked key is visible without anyone pressing
                  anything. A rate limit is deliberately amber rather than red:
                  it clears on its own and the indexer is already benched for
                  it (#1934). */}
              {/* A live cooldown outranks the stored failure below: it says
                  when searches resume, which is the question a rate limit
                  raises, and the stored error is the same message. */}
              {idx.cooldownUntil ? (
                <div
                  role="status"
                  className="mt-2 px-3 py-2 rounded text-xs flex items-center gap-2 bg-warning-subtle text-warning-strong"
                >
                  <span className="inline-block w-2 h-2 rounded-full flex-shrink-0 bg-warning-marker" />
                  <span>
                    {t('settings.indexers.cooldown', {
                      until: new Date(idx.cooldownUntil).toLocaleString(),
                      error: idx.cooldownReason ?? '',
                    })}
                  </span>
                </div>
              ) : idx.lastError && (
                <div
                  role="status"
                  className={`mt-2 px-3 py-2 rounded text-xs flex items-center gap-2 ${
                    indexerNeedsAttention(idx)
                      ? 'bg-danger-subtle text-danger-strong'
                      : 'bg-warning-subtle text-warning-strong'
                  }`}
                >
                  <span className={`inline-block w-2 h-2 rounded-full flex-shrink-0 ${indexerNeedsAttention(idx) ? 'bg-danger-marker' : 'bg-warning-marker'}`} />
                  <span>
                    {indexerNeedsAttention(idx)
                      ? t('settings.indexers.healthAuthFail', { error: idx.lastError })
                      : t('settings.indexers.healthFail', { error: idx.lastError })}
                    {idx.lastFailureAt ? ` (${new Date(idx.lastFailureAt).toLocaleString()})` : ''}
                  </span>
                </div>
              )}
              {indexerTestResults[idx.id] && !indexerTestResults[idx.id].testing && (() => {
                const r = indexerTestResults[idx.id]
                const warn = r.ok && r.searchResults === 0
                const colorCls = !r.ok
                  ? 'bg-danger-subtle text-danger-strong'
                  : warn
                    ? 'bg-warning-subtle text-warning-strong'
                    : 'bg-success-subtle text-success-strong'
                const dotCls = !r.ok ? 'bg-danger-marker' : warn ? 'bg-warning-marker' : 'bg-success-marker'
                return (
                  <div role="status" className={`mt-2 px-3 py-2 rounded text-xs flex items-center gap-2 ${colorCls}`}>
                    <span className={`inline-block w-2 h-2 rounded-full flex-shrink-0 ${dotCls}`} />
                    {!r.ok ? (
                      <span>{t('settings.indexers.testFail', { error: r.error ?? t('common.unknownError', 'Unknown error') })}</span>
                    ) : warn ? (
                      <span>{t('settings.indexers.testWarn', { status: r.status, categories: r.categories, latency: r.latencyMs })}{r.searchError ? ` — ${r.searchError}` : ''}</span>
                    ) : (
                      <span>{t('settings.indexers.testOk', { status: r.status, categories: r.categories, latency: r.latencyMs, results: r.searchResults })}</span>
                    )}
                  </div>
                )
              })()}
              {editingIndexer === idx.id && (
                <EditIndexerForm
                  indexer={idx}
                  clients={clients ?? []}
                  onClose={() => setEditingIndexer(null)}
                  onSavedTested={(r) => noteTestResult(idx.id, r)}
                  onSaved={(updated) => { setIndexers(indexers.map(i => i.id === updated.id ? updated : i)); setEditingIndexer(null) }}
                />
              )}
            </div>
          ))}
        </div>
      )}
      {showAddIndexer && (
        <AddIndexerForm
          clients={clients ?? []}
          onClose={() => setShowAddIndexer(false)}
          onAdded={(idx) => { setIndexers([...indexers, idx]); setShowAddIndexer(false) }}
        />
      )}

      {/* Prowlarr sync */}
      <div className="mt-8 border-t border-slate-200 dark:border-zinc-800 pt-6">
        <div className="flex justify-between items-center mb-4">
          <div>
            <h4 className="text-base font-semibold">{t('settings.prowlarr.heading')}</h4>
            <p className="text-xs text-fg-muted mt-0.5">{t('settings.prowlarr.description')}</p>
          </div>
          {prowlarrInstances.length === 0 && (
            <button onClick={() => setShowAddProwlarr(true)} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-xs font-medium`}>
              {t('settings.prowlarr.addButton')}
            </button>
          )}
        </div>
        <div className="space-y-2">
          {prowlarrInstances.map(p => (
            <div key={p.id} className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
              <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
                <div className="min-w-0">
                  <h5 className="font-medium text-sm truncate">{p.name}</h5>
                  <p className="text-xs text-fg-muted truncate">{p.url}</p>
                  {p.lastSyncAt && (
                    <p className="text-xs text-fg-muted mt-0.5">
                      {t('settings.prowlarr.lastSynced', {
                        at: new Date(p.lastSyncAt).toLocaleString(),
                        count: indexers.filter(i => i.prowlarrInstanceId === p.id).length,
                      })}
                    </p>
                  )}
                  {prowlarrSyncResult[p.id] && (
                    <p className="text-xs text-accent-text mt-0.5">{prowlarrSyncResult[p.id]}</p>
                  )}
                  {prowlarrTestResult[p.id] && (
                    <p className={`text-xs mt-0.5 ${prowlarrTestResult[p.id].ok ? 'text-success' : 'text-danger'}`}>{prowlarrTestResult[p.id].msg}</p>
                  )}
                </div>
                <div className="flex items-center gap-3 flex-shrink-0 flex-wrap">
                  <button onClick={() => setEditingProwlarr(editingProwlarr === p.id ? null : p.id)} className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white">
                    {t('settings.prowlarr.edit')}
                  </button>
                  <button
                    onClick={async () => {
                      try {
                        const r = await api.testProwlarr(p.id)
                        setProwlarrTestResult(prev => ({ ...prev, [p.id]: { ok: r.ok, msg: r.ok ? t('settings.prowlarr.connectedVersion', { version: r.version }) : t('settings.prowlarr.connFailed', { error: r.error }) } }))
                      } catch (err: unknown) {
                        setProwlarrTestResult(prev => ({ ...prev, [p.id]: { ok: false, msg: err instanceof Error ? err.message : t('settings.prowlarr.connFailedGeneric') } }))
                      }
                    }}
                    className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white"
                  >
                    {t('settings.prowlarr.test')}
                  </button>
                  <button
                    onClick={async () => {
                      try {
                        const r = await api.syncProwlarr(p.id)
                        setProwlarrSyncResult(prev => ({ ...prev, [p.id]: t('settings.prowlarr.synced', { added: r.added, updated: r.updated, removed: r.removed }) }))
                        api.listIndexers().then(setIndexers).catch(console.error)
                        api.listProwlarr().then(r => setProwlarrInstances(r ?? [])).catch(console.error)
                      } catch (err: unknown) {
                        setProwlarrSyncResult(prev => ({ ...prev, [p.id]: t('settings.prowlarr.syncFailed', { error: err instanceof Error ? err.message : t('settings.prowlarr.unknownError') }) }))
                      }
                    }}
                    className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white"
                  >
                    {t('settings.prowlarr.syncNow')}
                  </button>
                  <button
                    onClick={async () => {
                      if (!await confirm({
                        title: t('common.confirmTitle'),
                        body: t('settings.prowlarr.confirmDelete', { name: p.name }),
                        confirmLabel: t('common.delete'),
                      })) return
                      await api.deleteProwlarr(p.id)
                      setProwlarrInstances(prev => prev.filter(i => i.id !== p.id))
                      api.listIndexers().then(setIndexers).catch(console.error)
                    }}
                    className={`touch-target text-xs ${dangerLink}`}
                  >
                    {t('settings.prowlarr.delete')}
                  </button>
                </div>
              </div>
              {editingProwlarr === p.id && (
                <EditProwlarrForm
                  instance={p}
                  onClose={() => setEditingProwlarr(null)}
                  onSaved={(updated) => {
                    setProwlarrInstances(prev => prev.map(i => i.id === updated.id ? updated : i))
                    setEditingProwlarr(null)
                    api.listIndexers().then(setIndexers).catch(console.error)
                  }}
                />
              )}
            </div>
          ))}
        </div>
        {showAddProwlarr && (
          <AddProwlarrForm
            onClose={() => setShowAddProwlarr(false)}
            onAdded={(p) => {
              setProwlarrInstances(prev => [...prev, p])
              setShowAddProwlarr(false)
              api.listIndexers().then(setIndexers).catch(console.error)
            }}
          />
        )}
      </div>
    </div>
  )
}

function EditIndexerForm({ indexer, clients, onClose, onSaved, onSavedTested }: { indexer: Indexer; clients: DownloadClient[]; onClose: () => void; onSaved: (idx: Indexer) => void; onSavedTested: (r: IndexerTestResult) => void }) {
  const fid = useId()
  const { t } = useTranslation()
  const [name, setName] = useState(indexer.name)
  const [type, setType] = useState(indexer.type || 'newznab')
  const [url, setUrl] = useState(indexer.url)
  // The API never returns the stored key (#2212). Empty means "keep existing":
  // the payload omits apiKey when blank so the backend leaves the column alone.
  const [apiKey, setApiKey] = useState('')
  const [categories, setCategories] = useState((indexer.categories ?? [7020]).join(', '))
  const [includeParentCategories, setIncludeParentCategories] = useState(indexer.includeParentCategories ?? false)
  const [priority, setPriority] = useState(String(indexer.priority ?? 0))
  const [seedRatio, setSeedRatio] = useState<number | null>(indexer.seedRatio ?? null)
  const [seedTimeMinutes, setSeedTimeMinutes] = useState<number | null>(indexer.seedTimeMinutes ?? null)
  const [inactiveSeedTimeMinutes, setInactiveSeedTimeMinutes] = useState<number | null>(indexer.inactiveSeedTimeMinutes ?? null)
  const [freeleechOnly, setFreeleechOnly] = useState(indexer.freeleechOnly ?? false)
  const [dailyQueryLimit, setDailyQueryLimit] = useState<number | null>(indexer.dailyQueryLimit ?? null)
  const [downloadClientId, setDownloadClientId] = useState<number | null>(indexer.downloadClientId ?? null)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<IndexerTestResult | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const labelCls = 'block text-xs text-fg-muted mb-1'

  const submit = async () => {
    setSaving(true)
    setError(null)
    try {
      const payload: Partial<Indexer> = { ...indexer, name, type, url, categories: parseCats(categories), includeParentCategories, priority: parsePriority(priority), seedRatio, seedTimeMinutes, inactiveSeedTimeMinutes, freeleechOnly, dailyQueryLimit, downloadClientId }
      delete payload.apiKey
      if (apiKey) payload.apiKey = apiKey
      const updated = await api.updateIndexer(indexer.id, payload)
      onSaved(updated)
    } catch (err: unknown) {
      setError(errorText(err, t('settings.indexers.saveFailed')))
    } finally {
      setSaving(false)
    }
  }

  const handleTest = async () => {
    setTesting(true)
    setTestResult(null)
    setError(null)
    try {
      // A blank field means "keep the stored key", which the inline
      // test-by-config endpoint has no access to. Testing by id makes the
      // server use the stored key instead of probing with no key at all and
      // reporting a failure the user cannot explain. A typed key is still
      // tested inline so it can be validated before saving.
      const r = apiKey
        ? await api.testIndexerConfig({ name, type, url, apiKey, categories: parseCats(categories) })
        : await api.testIndexer(indexer.id)
      // Only the by id test probes what is saved.
      if (!apiKey) onSavedTested(r)
      setTestResult(r)
    } catch (err: unknown) {
      setTestResult({ ok: false, status: 0, categories: 0, bookSearch: false, latencyMs: 0, searchResults: 0, error: errorText(err, t('settings.indexers.requestFailed', 'Request failed')) })
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="mt-1 p-4 border border-slate-300 dark:border-zinc-700 rounded-lg bg-slate-200/50 dark:bg-zinc-800/50 space-y-3">
      <div className="flex gap-2">
        <div className="flex-1">
          <label htmlFor={`${fid}-1`} className={labelCls}>{t('settings.indexers.form.name')}</label>
          <input id={`${fid}-1`} value={name} onChange={e => setName(e.target.value)} placeholder={t('settings.indexers.form.namePlaceholder')} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
        </div>
        <div className="w-48">
          <label htmlFor={`${fid}-2`} className={labelCls}>{t('settings.indexers.form.type')}</label>
          <select id={`${fid}-2`} value={type} onChange={e => { setType(e.target.value); setDownloadClientId(clearPinOnProtocolChange(downloadClientId, e.target.value, clients)) }} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm pointer-coarse:min-h-11">
            <option value="newznab">{t('settings.indexers.form.typeNewznabUsenet')}</option>
            <option value="torznab">{t('settings.indexers.form.typeTorznabTorrent')}</option>
          </select>
        </div>
      </div>
      <div>
        <label htmlFor={`${fid}-3`} className={labelCls}>{t('settings.indexers.form.url')}</label>
        <input id={`${fid}-3`} {...urlInputAttrs} value={url} onChange={e => setUrl(e.target.value)} placeholder={t('settings.indexers.form.urlPlaceholder')} className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.urlHintEdit')}</p>
      </div>
      <div>
        <label htmlFor={`${fid}-4`} className={labelCls}>{t('settings.indexers.form.apiKeyEditLabel')}</label>
        <input id={`${fid}-4`} {...secretInputAttrs} value={apiKey} onChange={e => setApiKey(e.target.value)} placeholder="••••••••" type="password" className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.apiKeyEditHint')}</p>
      </div>
      <div>
        <label htmlFor={`${fid}-5`} className={labelCls}>{t('settings.indexers.form.categories')}</label>
        <input id={`${fid}-5`} value={categories} onChange={e => setCategories(e.target.value)} placeholder={t('settings.indexers.form.categoriesPlaceholder')} className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.categoriesHint')}</p>
      </div>
      <ParentCategoriesField value={includeParentCategories} onChange={setIncludeParentCategories} />
      <div>
        <label htmlFor={`${fid}-6`} className={labelCls}>{t('settings.indexers.form.priority')}</label>
        <input id={`${fid}-6`} type="number" value={priority} onChange={e => setPriority(e.target.value)} placeholder="0" className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.priorityHint')}</p>
      </div>
      <SeedRatioField value={seedRatio} onChange={setSeedRatio} source={indexer.seedRatioSource} />
      <SeedTimeFields seedTime={seedTimeMinutes} onSeedTime={setSeedTimeMinutes} inactive={inactiveSeedTimeMinutes} onInactive={setInactiveSeedTimeMinutes} source={indexer.seedTimeSource} />
      <FreeleechOnlyField value={freeleechOnly} onChange={setFreeleechOnly} />
      <DailyQueryLimitField value={dailyQueryLimit} onChange={setDailyQueryLimit} />
      <DownloadClientField value={downloadClientId} onChange={setDownloadClientId} indexerType={type} clients={clients} />
      {testResult && <IndexerTestResultBanner r={testResult} />}
      {error && <Alert tier="error" className="break-words">{error}</Alert>}
      <div className="flex gap-2 justify-end">
        <button onClick={onClose} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
        <button onClick={handleTest} disabled={testing || !url} className="touch-target px-3 py-1.5 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white disabled:opacity-50">{testing ? t('common.testing') : t('common.test')}</button>
        <button onClick={submit} disabled={saving} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}>{saving ? t('common.saving') : t('common.save')}</button>
      </div>
    </div>
  )
}

function AddIndexerForm({ clients, onClose, onAdded }: { clients: DownloadClient[]; onClose: () => void; onAdded: (idx: Indexer) => void }) {
  const fid = useId()
  const { t } = useTranslation()
  const [name, setName] = useState('')
  const [type, setType] = useState<'newznab' | 'torznab'>('newznab')
  const [url, setUrl] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [categories, setCategories] = useState('7020')
  const [includeParentCategories, setIncludeParentCategories] = useState(false)
  const [priority, setPriority] = useState('0')
  const [seedRatio, setSeedRatio] = useState<number | null>(null)
  const [seedTimeMinutes, setSeedTimeMinutes] = useState<number | null>(null)
  const [inactiveSeedTimeMinutes, setInactiveSeedTimeMinutes] = useState<number | null>(null)
  const [freeleechOnly, setFreeleechOnly] = useState(false)
  const [dailyQueryLimit, setDailyQueryLimit] = useState<number | null>(null)
  const [downloadClientId, setDownloadClientId] = useState<number | null>(null)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<IndexerTestResult | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const labelCls = 'block text-xs text-fg-muted mb-1'

  const submit = async () => {
    setSaving(true)
    setError(null)
    try {
      const idx = await api.addIndexer({ name, url, apiKey, type, categories: parseCats(categories), includeParentCategories, priority: parsePriority(priority), enabled: true, seedRatio, seedTimeMinutes, inactiveSeedTimeMinutes, freeleechOnly, dailyQueryLimit, downloadClientId })
      onAdded(idx)
    } catch (err: unknown) {
      setError(errorText(err, t('settings.indexers.saveFailed')))
    } finally {
      setSaving(false)
    }
  }

  const handleTest = async () => {
    setTesting(true)
    setTestResult(null)
    setError(null)
    try {
      const r = await api.testIndexerConfig({ name, type, url, apiKey, categories: parseCats(categories) })
      setTestResult(r)
    } catch (err: unknown) {
      setTestResult({ ok: false, status: 0, categories: 0, bookSearch: false, latencyMs: 0, searchResults: 0, error: errorText(err, t('settings.indexers.requestFailed', 'Request failed')) })
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="mt-4 p-4 border border-slate-300 dark:border-zinc-700 rounded-lg bg-slate-200/50 dark:bg-zinc-800/50 space-y-3">
      <div className="flex gap-2">
        <div className="flex-1">
          <label htmlFor={`${fid}-1`} className={labelCls}>{t('settings.indexers.form.name')}</label>
          <input id={`${fid}-1`} value={name} onChange={e => setName(e.target.value)} placeholder={t('settings.indexers.form.namePlaceholderExample')} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
        </div>
        <div className="w-40">
          <label htmlFor={`${fid}-2`} className={labelCls}>{t('settings.indexers.form.type')}</label>
          <select id={`${fid}-2`} value={type} onChange={e => { setType(e.target.value as 'newznab' | 'torznab'); setDownloadClientId(clearPinOnProtocolChange(downloadClientId, e.target.value, clients)) }} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm pointer-coarse:min-h-11">
            <option value="newznab">{t('settings.indexers.form.typeNewznab')}</option>
            <option value="torznab">{t('settings.indexers.form.typeTorznab')}</option>
          </select>
        </div>
      </div>
      <div>
        <label htmlFor={`${fid}-3`} className={labelCls}>{t('settings.indexers.form.url')}</label>
        <input id={`${fid}-3`} {...urlInputAttrs} value={url} onChange={e => setUrl(e.target.value)} placeholder={t('settings.indexers.form.urlPlaceholderExample')} className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.urlHintAdd')}</p>
      </div>
      <div>
        <label htmlFor={`${fid}-4`} className={labelCls}>{t('settings.indexers.form.apiKey')}</label>
        <input id={`${fid}-4`} {...secretInputAttrs} value={apiKey} onChange={e => setApiKey(e.target.value)} placeholder={t('settings.indexers.form.apiKey')} type="password" className={inputCls} />
      </div>
      <div>
        <label htmlFor={`${fid}-5`} className={labelCls}>{t('settings.indexers.form.categories')}</label>
        <input id={`${fid}-5`} value={categories} onChange={e => setCategories(e.target.value)} placeholder={t('settings.indexers.form.categoriesPlaceholder')} className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.categoriesHint')}</p>
      </div>
      <ParentCategoriesField value={includeParentCategories} onChange={setIncludeParentCategories} />
      <div>
        <label htmlFor={`${fid}-6`} className={labelCls}>{t('settings.indexers.form.priority')}</label>
        <input id={`${fid}-6`} type="number" value={priority} onChange={e => setPriority(e.target.value)} placeholder="0" className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.indexers.form.priorityHint')}</p>
      </div>
      <SeedRatioField value={seedRatio} onChange={setSeedRatio} />
      <SeedTimeFields seedTime={seedTimeMinutes} onSeedTime={setSeedTimeMinutes} inactive={inactiveSeedTimeMinutes} onInactive={setInactiveSeedTimeMinutes} />
      <FreeleechOnlyField value={freeleechOnly} onChange={setFreeleechOnly} />
      <DailyQueryLimitField value={dailyQueryLimit} onChange={setDailyQueryLimit} />
      <DownloadClientField value={downloadClientId} onChange={setDownloadClientId} indexerType={type} clients={clients} />
      {testResult && <IndexerTestResultBanner r={testResult} />}
      {error && <Alert tier="error" className="break-words">{error}</Alert>}
      <div className="flex gap-2 justify-end">
        <button onClick={onClose} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
        <button onClick={handleTest} disabled={testing || !url} className="touch-target px-3 py-1.5 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white disabled:opacity-50">{testing ? t('common.testing') : t('common.test')}</button>
        <button onClick={submit} disabled={saving} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}>{saving ? t('common.saving') : t('common.save')}</button>
      </div>
    </div>
  )
}

function EditProwlarrForm({ instance, onClose, onSaved }: { instance: ProwlarrInstance; onClose: () => void; onSaved: (p: ProwlarrInstance) => void }) {
  const fid = useId()
  const { t } = useTranslation()
  const [name, setName] = useState(instance.name)
  const [url, setUrl] = useState(instance.url)
  // Empty means "keep existing key" — payload omits apiKey when blank so the
  // backend's struct-decode leaves the column alone (#820).
  const [apiKey, setApiKey] = useState('')
  const [syncOnStartup, setSyncOnStartup] = useState(instance.syncOnStartup)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const urlChanged = url.trim() !== instance.url.trim()
  const labelCls = 'block text-xs text-fg-muted mb-1'

  const submit = async () => {
    setSaving(true)
    setError(null)
    try {
      const payload: Partial<ProwlarrInstance> = { name, url, syncOnStartup, enabled: instance.enabled }
      if (apiKey) payload.apiKey = apiKey
      const updated = await api.updateProwlarr(instance.id, payload)
      onSaved(updated)
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : t('settings.prowlarr.saveFailed'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="mt-3 p-4 border border-slate-300 dark:border-zinc-700 rounded-lg bg-slate-200/50 dark:bg-zinc-800/50 space-y-3">
      <div>
        <label htmlFor={`${fid}-1`} className={labelCls}>{t('settings.indexers.form.name')}</label>
        <input id={`${fid}-1`} value={name} onChange={e => setName(e.target.value)} placeholder={t('settings.prowlarr.namePlaceholder')} className={inputCls} />
      </div>
      <div>
        <label htmlFor={`${fid}-2`} className={labelCls}>{t('settings.indexers.form.url')}</label>
        <input id={`${fid}-2`} {...urlInputAttrs} value={url} onChange={e => setUrl(e.target.value)} placeholder={t('settings.prowlarr.urlPlaceholder')} className={inputCls} />
        {urlChanged && (
          <p className="text-xs text-warning mt-1">{t('settings.prowlarr.urlChangeWarning')}</p>
        )}
      </div>
      <div>
        <label htmlFor={`${fid}-3`} className={labelCls}>{t('settings.prowlarr.apiKeyEditLabel')}</label>
        <input id={`${fid}-3`} {...secretInputAttrs} value={apiKey} onChange={e => setApiKey(e.target.value)} placeholder="••••••••" type="password" className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.prowlarr.apiKeyEditHint')}</p>
      </div>
      <div className="flex items-center gap-2">
        <Toggle checked={syncOnStartup} onChange={() => setSyncOnStartup(!syncOnStartup)} />
        <span className="text-xs text-fg-muted">{t('settings.prowlarr.syncOnStartup')}</span>
      </div>
      {error && (
        <div className="text-xs text-danger break-words">{error}</div>
      )}
      <div className="flex gap-2 justify-end">
        <button onClick={onClose} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
        <button onClick={submit} disabled={!url || saving} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}>
          {saving ? t('common.saving') : t('common.save')}
        </button>
      </div>
    </div>
  )
}

function AddProwlarrForm({ onClose, onAdded }: { onClose: () => void; onAdded: (p: ProwlarrInstance) => void }) {
  const fid = useId()
  const { t } = useTranslation()
  const [name, setName] = useState('Prowlarr')
  const [url, setUrl] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [syncOnStartup, setSyncOnStartup] = useState(true)
  const [syncing, setSyncing] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const labelCls = 'block text-xs text-fg-muted mb-1'

  const submit = async () => {
    setSyncing(true)
    setError(null)
    let p: ProwlarrInstance
    try {
      p = await api.addProwlarr({ name, url, apiKey, syncOnStartup, enabled: true })
    } catch (e: unknown) {
      setError(e instanceof Error ? e.message : t('settings.prowlarr.saveFailed'))
      setSyncing(false)
      return
    }
    // Save succeeded — auto-sync so indexers appear right away. Sync failures
    // are non-fatal: the instance is already persisted, the user can retry sync
    // from the row's button.
    try {
      await api.syncProwlarr(p.id)
      const updated = await api.listProwlarr()
      onAdded(updated.find(i => i.id === p.id) ?? p)
    } catch {
      onAdded(p)
    } finally {
      setSyncing(false)
    }
  }

  return (
    <div className="mt-4 p-4 border border-slate-300 dark:border-zinc-700 rounded-lg bg-slate-200/50 dark:bg-zinc-800/50 space-y-3">
      <div className="flex gap-2">
        <div className="flex-1">
          <label htmlFor={`${fid}-1`} className={labelCls}>{t('settings.indexers.form.name')}</label>
          <input id={`${fid}-1`} value={name} onChange={e => setName(e.target.value)} placeholder={t('settings.prowlarr.namePlaceholder')} className={inputCls} />
        </div>
      </div>
      <div>
        <label htmlFor={`${fid}-2`} className={labelCls}>{t('settings.indexers.form.url')}</label>
        <input id={`${fid}-2`} {...urlInputAttrs} value={url} onChange={e => setUrl(e.target.value)} placeholder={t('settings.prowlarr.urlPlaceholder')} className={inputCls} />
      </div>
      <div>
        <label htmlFor={`${fid}-3`} className={labelCls}>{t('settings.indexers.form.apiKey')}</label>
        <input id={`${fid}-3`} {...secretInputAttrs} value={apiKey} onChange={e => setApiKey(e.target.value)} placeholder={t('settings.prowlarr.apiKeyPlaceholder')} type="password" className={inputCls} />
      </div>
      <div className="flex items-center gap-2">
        <Toggle checked={syncOnStartup} onChange={() => setSyncOnStartup(!syncOnStartup)} />
        <span className="text-xs text-fg-muted">{t('settings.prowlarr.syncOnStartup')}</span>
      </div>
      {error && (
        <div className="text-xs text-danger break-words">{error}</div>
      )}
      <div className="flex gap-2 justify-end">
        <button onClick={onClose} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
        <button onClick={submit} disabled={!url || !apiKey || syncing} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}>
          {syncing ? t('settings.prowlarr.savingAndSyncing') : t('settings.prowlarr.saveAndSync')}
        </button>
      </div>
    </div>
  )
}
