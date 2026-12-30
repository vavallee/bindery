import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import { api, DiagnoseResult, DownloadClient, DownloadClientUpdate, RemapCandidate } from '../../api/client'
import { inputCls } from './formStyles'
import Toggle from './Toggle'
import PathRemapField from './PathRemapField'
import RichText from '../../components/RichText'
import { addRemapRule, downloadClientPathRemapHelp, rtorrentScgiIgnoredFields, supportsRemapAssistant } from './helpers'
import { dangerLink, primaryFill } from '../../components/buttons'
import ClientDiagnosePanel from './ClientDiagnosePanel'
import RemapAssistant from './RemapAssistant'
import { literalInputAttrs, portInputAttrs, secretInputAttrs, urlInputAttrs } from '../../util/inputAttrs'
import { errorText } from '../../util/errorText'
import { draftOwner, useDraftOwner } from '../../util/draftStorage'
import { DEFAULT_DRAFT, clearClientDraft, isPristine, loadClientDraft, saveClientDraft, type ClientDraft, type ClientType } from './clientDraft'

// clients is owned by SettingsPage so it can be fetched eagerly on page mount
// (matching the pre-refactor monolith), not on tab open.
interface Props {
  clients: DownloadClient[]
  setClients: React.Dispatch<React.SetStateAction<DownloadClient[]>>
}

// loopbackTestHint appends the single most common cause of a failed
// connection test — Bindery running in Docker while the client address says
// localhost, which inside the container is the container itself. Docs-only
// knowledge until now (QUICKSTART.md); surfacing it here turns a dead-end
// "connection refused" into a one-line fix. Only fires for connection-shaped
// failures so an auth error on localhost doesn't get a misleading hint.
function isLoopbackConnFailure(host: string, error: string): boolean {
  const loopback = host === 'localhost' || host === '127.0.0.1' || host === '::1'
  return loopback && /refused|timeout|timed out|not responding|unreachable|no route|EOF|connect/i.test(error)
}

// The English help text stays in helpers.ts and is the default here.
function remapHelp(t: TFunction, type: string) {
  const key = type === 'qbittorrent' ? 'settings.clients.remapHelp.qbittorrent'
    : type === 'rtorrent' ? 'settings.clients.remapHelp.rtorrent'
      : type === 'slskd' ? 'settings.clients.remapHelp.slskd'
        : 'settings.clients.remapHelp.other'
  return t(key, downloadClientPathRemapHelp(type))
}

// rtorrentScgiIgnoredFields names the fields by their English labels.
function scgiFieldLabel(t: TFunction, field: string) {
  if (field === 'Use SSL') return t('settings.clients.useSsl', 'Use SSL')
  if (field === 'Username') return t('settings.clients.username', 'Username')
  return t('settings.clients.password', 'Password')
}

export default function ClientsTab({ clients, setClients }: Props) {
  const { t } = useTranslation()
  const [showAddClient, setShowAddClient] = useState(() => { const d = loadClientDraft(); return d !== null && !isPristine(d) })
  // The add form belongs to the draft owner it was opened under (#4737). When
  // the owner changes (another user, a sign out, or the first status answer
  // arriving after this tab rendered) the form is remounted through its key,
  // so nothing the previous owner typed stays on screen or gets saved, and it
  // is open only if the new owner has a draft of their own.
  const owner = useDraftOwner()
  const shownFor = useRef(owner)
  useEffect(() => {
    if (shownFor.current === owner) return
    shownFor.current = owner
    const d = loadClientDraft()
    setShowAddClient(d !== null && !isPristine(d))
  }, [owner])
  const [editingClient, setEditingClient] = useState<number | null>(null)
  const [clientTestResult, setClientTestResult] = useState<Record<number, { ok: boolean; msg: string; warn?: string; assist?: { remotePath: string; candidates: RemapCandidate[]; note?: 'samePath' | 'unsupportedChars' } }>>({})
  const [confirmDeleteClient, setConfirmDeleteClient] = useState<number | null>(null)
  // Diagnose runs only for a saved client (it takes the id, never a form).
  const [diagnosing, setDiagnosing] = useState<number | null>(null)
  const [diagnosis, setDiagnosis] = useState<Record<number, { result?: DiagnoseResult; error?: string }>>({})

  const runDiagnose = async (id: number) => {
    setDiagnosing(id)
    try {
      const result = await api.diagnoseDownloadClient(id)
      setDiagnosis(prev => ({ ...prev, [id]: { result } }))
    } catch (err: unknown) {
      const error = err instanceof Error ? err.message : t('settings.clients.unknownError')
      setDiagnosis(prev => ({ ...prev, [id]: { error } }))
    } finally {
      setDiagnosing(null)
    }
  }

  const runTest = async (c: DownloadClient) => {
    try {
      const result = await api.testDownloadClient(c.id)
      if (result.health) {
        setClients(prev => prev.map(x => x.id === c.id ? { ...x, health: result.health } : x))
      }
      const warn = result.pathVisibility?.status === 'warning'
        ? (result.pathVisibility.message || t('settings.clients.pathNotVisible'))
        : undefined
      const remotePath = result.pathVisibility?.remotePath
      const candidates = result.remapCandidates ?? []
      const assist = warn && remotePath && (candidates.length > 0 || result.remapNote)
        ? { remotePath, candidates, note: result.remapNote }
        : undefined
      setClientTestResult(prev => ({ ...prev, [c.id]: { ok: true, msg: t('common.connOk'), warn, assist } }))
    } catch (err: unknown) {
      const error = err instanceof Error ? err.message : t('settings.clients.unknownError')
      const warn = isLoopbackConnFailure(c.host, error) ? t('settings.clients.loopbackHint') : undefined
      setClientTestResult(prev => ({ ...prev, [c.id]: { ok: false, msg: t('common.connFail', { error }), warn } }))
    }
  }

  // The assistant's save is the ordinary update call, followed by a fresh Test.
  // It sends only pathRemap: the server merges onto the stored row, so no other
  // field or credential is touched and a stale list cannot overwrite them. The
  // new value is built from the list's copy of the remap, so a remap edited
  // elsewhere since this page loaded would be replaced.
  const applyRemap = async (c: DownloadClient, remotePath: string, local: string) => {
    const updated = await api.updateDownloadClient(c.id, { pathRemap: addRemapRule(c.pathRemap || '', remotePath, local) })
    setClients(prev => prev.map(x => x.id === updated.id ? updated : x))
    await runTest(updated)
    setRefocusTest(c.id)
  }

  // The panel unmounts when the re-test passes, taking the focused Apply button
  // with it, so hand focus to the row's Test button.
  const [refocusTest, setRefocusTest] = useState<number | null>(null)
  useEffect(() => {
    if (refocusTest === null) return
    if (!clientTestResult[refocusTest]?.assist) {
      document.getElementById(`client-test-${refocusTest}`)?.focus()
    }
    setRefocusTest(null)
  }, [refocusTest, clientTestResult])

  const closeDiagnosis = (id: number) => setDiagnosis(prev => {
    const next = { ...prev }
    delete next[id]
    return next
  })

  // The API already returns clients ORDER BY priority, but that order goes
  // stale the moment a client is added, edited, or reordered without a full
  // refetch (setClients just appends/replaces in place) — sort on every
  // render so the list always reflects the order grabs are actually tried in.
  const sortedClients = [...clients].sort((a, b) => a.priority - b.priority)

  return (
    <div>
      <div className="flex justify-between items-center mb-4">
        <h3 className="text-lg font-semibold">{t('settings.clients.heading')}</h3>
        <button onClick={() => setShowAddClient(true)} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-xs font-medium`}>
          {t('settings.clients.addButton')}
        </button>
      </div>
      {clients.length === 0 ? (
        <p className="text-fg-muted text-sm">{t('settings.clients.empty')}</p>
      ) : (
        <div className="space-y-2">
          {sortedClients.map(c => (
            <div key={c.id}>
              <div className="flex items-center justify-between p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
                <div className="flex items-center gap-3 min-w-0">
                  <Toggle
                    checked={c.enabled}
                    onChange={async () => {
                      const updated = await api.updateDownloadClient(c.id, { ...c, enabled: !c.enabled })
                      setClients(clients.map(x => x.id === c.id ? updated : x))
                    }}
                    title={c.enabled ? t('common.disable') : t('common.enable')}
                  />
                  <div className="min-w-0">
                    <h4 className={`font-medium text-sm ${!c.enabled ? 'text-fg-muted' : ''}`}>{c.name}</h4>
                    <p className="text-xs text-fg-muted">{c.host}:{c.port} ({c.category}) · {t('settings.clients.priorityLabel')}: {c.priority}</p>
                  </div>
                </div>
                <div className="flex items-center gap-3 flex-shrink-0">
                  <button onClick={() => setEditingClient(editingClient === c.id ? null : c.id)} className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white">{t('common.edit')}</button>
                  <button
                    id={`client-test-${c.id}`}
                    onClick={() => { void runTest(c) }}
                    className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white"
                  >
                    {t('common.test')}
                  </button>
                  <button
                    onClick={() => { void runDiagnose(c.id) }}
                    disabled={diagnosing === c.id}
                    aria-expanded={!!diagnosis[c.id]?.result}
                    className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white disabled:opacity-50"
                  >
                    {diagnosing === c.id ? t('settings.clients.diagnose.running') : t('settings.clients.diagnose.button')}
                  </button>
                  {confirmDeleteClient === c.id ? (
                    <span className="flex items-center gap-1.5 pointer-coarse:gap-7">
                      <span className="text-xs text-fg-muted">{t('common.delete')}?</span>
                      <button
                        onClick={async () => {
                          await api.deleteDownloadClient(c.id)
                          setClients(clients.filter(x => x.id !== c.id))
                          setConfirmDeleteClient(null)
                        }}
                        className={`touch-target text-xs font-medium ${dangerLink}`}
                      >{t('common.yes')}</button>
                      <button onClick={() => setConfirmDeleteClient(null)} className="touch-target text-xs text-fg-muted hover:text-slate-700 dark:hover:text-zinc-300">{t('common.no')}</button>
                    </span>
                  ) : (
                    <button onClick={() => setConfirmDeleteClient(c.id)} className={`touch-target text-xs ${dangerLink}`}>
                      {t('common.delete')}
                    </button>
                  )}
                </div>
              </div>
              {/* Stored health for every client type, not just qBittorrent
                  (#2029). "unknown" means the client exposes no completed path
                  to introspect, which is worth saying plainly but is not an
                  error, so it renders muted rather than red. */}
              {c.health?.status === 'error' && (
                <div className="mt-1 px-3 py-2 bg-danger-subtle text-danger-strong border border-danger-border rounded text-xs">
                  {c.health.message}
                </div>
              )}
              {c.health?.status === 'unknown' && c.health.message && (
                <div className="mt-1 px-3 py-2 bg-slate-100 text-slate-600 dark:bg-zinc-800/50 dark:text-zinc-400 border border-slate-200 dark:border-zinc-700 rounded text-xs">
                  {c.health.message}
                </div>
              )}
              {editingClient === c.id && (
                <EditClientForm
                  client={c}
                  onClose={() => setEditingClient(null)}
                  onSaved={(updated) => { setClients(clients.map(x => x.id === updated.id ? updated : x)); setEditingClient(null) }}
                />
              )}
              {clientTestResult[c.id] && (
                <div role="status" className={`mt-1 px-3 py-1.5 rounded text-xs flex items-center gap-2 ${clientTestResult[c.id].ok ? 'bg-success-subtle text-success-strong' : 'bg-danger-subtle text-danger-strong'}`}>
                  <span className={`inline-block w-2 h-2 rounded-full flex-shrink-0 ${clientTestResult[c.id].ok ? 'bg-success-marker' : 'bg-danger-marker'}`} />
                  {clientTestResult[c.id].msg}
                </div>
              )}
              {clientTestResult[c.id]?.warn && (
                <div role="alert" className="mt-1 px-3 py-1.5 rounded text-xs flex items-start gap-2 bg-warning-subtle text-warning-strong">
                  <span className="inline-block w-2 h-2 mt-1 rounded-full flex-shrink-0 bg-warning-marker" />
                  {clientTestResult[c.id].warn}
                </div>
              )}
              {clientTestResult[c.id]?.assist && supportsRemapAssistant(c.type) && (
                <RemapAssistant
                  key={clientTestResult[c.id].assist!.remotePath}
                  clientId={c.id}
                  clientType={c.type}
                  remotePath={clientTestResult[c.id].assist!.remotePath}
                  candidates={clientTestResult[c.id].assist!.candidates}
                  note={clientTestResult[c.id].assist!.note}
                  onApply={local => applyRemap(c, clientTestResult[c.id].assist!.remotePath, local)}
                />
              )}
              {diagnosis[c.id]?.error && (
                <div role="alert" className="mt-1 px-3 py-1.5 rounded text-xs flex items-center gap-2 bg-danger-subtle text-danger-strong">
                  <span className="inline-block w-2 h-2 rounded-full flex-shrink-0 bg-danger-marker" />
                  {t('settings.clients.diagnose.failed', { error: diagnosis[c.id].error })}
                </div>
              )}
              {diagnosis[c.id]?.result && (
                <ClientDiagnosePanel result={diagnosis[c.id].result as DiagnoseResult} onClose={() => closeDiagnosis(c.id)} />
              )}
            </div>
          ))}
        </div>
      )}
      {showAddClient && (
        <AddClientForm
          key={owner ?? ''}
          onClose={() => setShowAddClient(false)}
          onAdded={(c) => { setClients([...clients, c]); setShowAddClient(false) }}
        />
      )}
    </div>
  )
}

// ProxyAuthFields is the optional HTTP basic auth pair for a qBittorrent that
// sits behind a reverse proxy wanting credentials before the request reaches it
// (a seedbox, for example) (#3693). Collapsed unless the client already has one.
function ProxyAuthFields({ idPrefix, username, setUsername, password, setPassword, passwordStored, defaultOpen }: {
  idPrefix: string
  username: string
  setUsername: (v: string) => void
  password: string
  setPassword: (v: string) => void
  passwordStored: boolean
  defaultOpen: boolean
}) {
  const { t } = useTranslation()
  const labelCls = 'block text-xs text-fg-muted mb-1'
  return (
    <details open={defaultOpen || undefined} className="text-sm">
      <summary className="cursor-pointer text-xs text-fg-muted pointer-coarse:py-3.5">{t('settings.clients.proxyAuthSummary')}</summary>
      <div className="mt-2 space-y-2">
        <p className="text-xs text-fg-muted">{t('settings.clients.proxyAuthHelp')}</p>
        <div>
          <label htmlFor={`${idPrefix}-proxy-user`} className={labelCls}>{t('settings.clients.proxyUsername')}</label>
          <input id={`${idPrefix}-proxy-user`} {...literalInputAttrs} value={username} onChange={e => setUsername(e.target.value)} className={inputCls} />
        </div>
        <div>
          <label htmlFor={`${idPrefix}-proxy-pass`} className={labelCls}>{t('settings.clients.proxyPassword')}</label>
          <input
            id={`${idPrefix}-proxy-pass`}
            {...secretInputAttrs}
            value={password}
            onChange={e => setPassword(e.target.value)}
            placeholder={passwordStored ? '••••••••' : ''}
            type="password"
            className={inputCls}
          />
          {passwordStored && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.proxyPasswordKeepHint')}</p>}
        </div>
      </div>
    </details>
  )
}

function EditClientForm({ client, onClose, onSaved }: { client: DownloadClient; onClose: () => void; onSaved: (c: DownloadClient) => void }) {
  const fid = useId()
  const { t } = useTranslation()
  const [name, setName] = useState(client.name)
  const [type, setType] = useState(client.type || 'sabnzbd')
  const [host, setHost] = useState(client.host)
  const [showErrors, setShowErrors] = useState(false)
  const [port, setPort] = useState(String(client.port))
  // Credentials are write-only (#2213): the API returns apiKey and password
  // blank and reports presence through apiKeyConfigured / passwordConfigured
  // instead, so there is nothing to seed here and nothing for a script reading
  // the input's value to find. Blank on save means "keep the stored one".
  const [credential, setCredential] = useState('')
  const [username, setUsername] = useState(client.username || '')
  const [proxyUsername, setProxyUsername] = useState(client.proxyUsername || '')
  const [proxyPassword, setProxyPassword] = useState('')
  const [useSSL, setUseSSL] = useState(client.useSsl || false)
  const [urlBase, setUrlBase] = useState(client.urlBase || '')
  const [category, setCategory] = useState(client.category)
  const [categoryAudiobook, setCategoryAudiobook] = useState(client.categoryAudiobook || '')
  const [enabledForBooks, setEnabledForBooks] = useState(client.enabledForBooks ?? true)
  const [enabledForAudiobooks, setEnabledForAudiobooks] = useState(client.enabledForAudiobooks ?? true)
  const [priority, setPriority] = useState(String(client.priority ?? 0))
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const [pathRemap, setPathRemap] = useState(client.pathRemap || '')
  const [removeOnImport, setRemoveOnImport] = useState(client.removeOnImport || false)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<{ ok: boolean; msg: string; warn?: string } | null>(null)
  const labelCls = 'block text-xs text-fg-muted mb-1'

  const handleTypeChange = (newType: string) => {
    setType(newType)
    setCredential('')
    setUsername('')
    setProxyUsername('')
    setProxyPassword('')
  }

  const isPasswordClient = (t: string) => t === 'qbittorrent' || t === 'transmission' || t === 'nzbget' || t === 'deluge' || t === 'rtorrent'
  // rTorrent authenticates with HTTP basic auth on the RPC endpoint, so it takes
  // both a username and a password (Deluge's Web UI has a password only).
  const hasUsername = (t: string) => t === 'qbittorrent' || t === 'transmission' || t === 'nzbget' || t === 'rtorrent'

  // Whether the row already holds a credential of the kind the currently
  // selected type uses. Drives the "leave blank to keep" wording and the masked
  // placeholder; a type switch abandons the stored credential, so after one the
  // field goes back to reading as unset.
  const credentialStored = type === client.type &&
    (isPasswordClient(type) ? client.passwordConfigured : client.apiKeyConfigured)

  // SCGI is rTorrent's own listener: no TLS, no auth. Say so where the choice
  // is made rather than dropping the fields silently on save. A stored password
  // counts even though the form can no longer show it.
  const scgiIgnored = rtorrentScgiIgnoredFields(type, urlBase, useSSL, username, credential || (credentialStored ? 'stored' : ''))

  // The stored credential of whichever kind this client no longer uses has to
  // be dropped, otherwise switching a client from a password type to an
  // API-key type (or back) leaves the old secret sitting in the row. The form
  // used to do that by sending the other field as an empty string; under the
  // write-only contract an empty string means "keep", so it now sends the
  // explicit clear flag for the abandoned field, and omits the credential the
  // user left blank rather than blanking the stored one (#2213).
  // The server answers 400 "name and host required" for either being empty
  // (#4739), so the form says so first and does not send the request.
  const nameInvalid = showErrors && !name.trim()
  const hostInvalid = showErrors && !host.trim()
  const requiredId = `${fid}-required`
  const validate = (): boolean => {
    if (name.trim() && host.trim()) return true
    setShowErrors(true)
    document.getElementById(`${fid}-${name.trim() ? 7 : '1'}`)?.focus()
    return false
  }
  const buildData = (): DownloadClientUpdate => {
    const data: DownloadClientUpdate = {
      id: client.id,
      enabled: client.enabled,
      name,
      type,
      host,
      port: parseInt(port),
      username: hasUsername(type) ? username : '',
      category: type === 'slskd' ? '' : category,
      categoryAudiobook: type === 'slskd' ? '' : categoryAudiobook.trim(),
      pathRemap: pathRemap.trim(),
      removeOnImport: supportsRemoveOnImport(type) ? removeOnImport : false,
      useSsl: useSSL,
      urlBase: urlBase.trim(),
      enabledForBooks,
      enabledForAudiobooks,
      priority: parseInt(priority) || 0,
    }
    // Only mention the proxy login when there is one, or when one was saved
    // and may be changing, so a client that never used it saves as before.
    const hadProxy = type === client.type && (!!client.proxyUsername || !!client.proxyPasswordConfigured)
    if (type === 'qbittorrent' && (proxyUsername.trim() || proxyPassword || hadProxy)) {
      data.proxyUsername = proxyUsername.trim()
      if (proxyPassword) data.proxyPassword = proxyPassword
      // No username means no basic auth, so a stored password goes with it.
      else if (!proxyUsername.trim()) data.clearProxyPassword = true
    }
    if (isPasswordClient(type)) {
      data.clearApiKey = true
      if (credential) data.password = credential
    } else {
      data.clearPassword = true
      if (credential) data.apiKey = credential
    }
    return data
  }

  const submit = async () => {
    if (!validate()) return
    const data = buildData()
    setSaving(true)
    setSaveError(null)
    try {
      const updated = await api.updateDownloadClient(client.id, data)
      onSaved(updated)
    } catch (err) {
      setSaveError(errorText(err, t('settings.clients.saveFailed', 'Failed to save')))
    } finally {
      setSaving(false)
    }
  }

  const handleTest = async () => {
    setTesting(true)
    setTestResult(null)
    try {
      const result = await api.testDownloadClientConfig(buildData())
      const warn = result.pathVisibility?.status === 'warning'
        ? (result.pathVisibility.message || t('settings.clients.pathNotVisible'))
        : undefined
      setTestResult({ ok: true, msg: t('common.connOk'), warn })
    } catch (err: unknown) {
      const error = err instanceof Error ? err.message : t('settings.clients.unknownError')
      const warn = isLoopbackConnFailure(host, error) ? t('settings.clients.loopbackHint') : undefined
      setTestResult({ ok: false, msg: t('common.connFail', { error }), warn })
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="mt-1 p-4 border border-slate-300 dark:border-zinc-700 rounded-lg bg-slate-200/50 dark:bg-zinc-800/50 space-y-3">
      <div className="flex gap-2">
        <div className="flex-1">
          <label htmlFor={`${fid}-1`} className={labelCls}>{t('settings.clients.name', 'Name')}</label>
          <input id={`${fid}-1`} value={name} onChange={e => setName(e.target.value)} required aria-required="true" aria-invalid={nameInvalid || undefined} aria-describedby={nameInvalid ? requiredId : undefined} placeholder={t('settings.clients.name', 'Name')} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
        </div>
        <div className="w-40">
          <label htmlFor={`${fid}-2`} className={labelCls}>{t('settings.clients.clientType', 'Client Type')}</label>
          <select id={`${fid}-2`} value={type} onChange={e => handleTypeChange(e.target.value)} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm pointer-coarse:min-h-11">
            <option value="sabnzbd">SABnzbd</option>
            <option value="nzbget">NZBGet</option>
            <option value="qbittorrent">qBittorrent</option>
            <option value="transmission">Transmission</option>
            <option value="deluge">Deluge</option>
            <option value="rtorrent">rTorrent / ruTorrent</option>
            <option value="slskd">slskd (Soulseek)</option>
          </select>
        </div>
      </div>
      <div>
        <label htmlFor={`${fid}-7`} className={labelCls}>{t('settings.clients.connection', 'Connection')}</label>
        <div className="flex gap-2">
          <input id={`${fid}-7`} {...urlInputAttrs} value={host} onChange={e => setHost(e.target.value)} required aria-required="true" aria-invalid={hostInvalid || undefined} aria-describedby={hostInvalid ? requiredId : undefined} placeholder={t('settings.clients.host', 'Host')} className="flex-1 min-w-0 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
          <input {...portInputAttrs} value={port} onChange={e => setPort(e.target.value)} placeholder={t('settings.clients.port', 'Port')} className="w-24 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
        </div>
        <p className="text-xs text-fg-muted mt-1"><RichText text={t('settings.clients.hostHint', 'Hostname or IP only — no <code>http://</code> prefix. In Docker, use the service/container name (e.g. <code>nzbget</code>) — not <code>localhost</code>.')} components={{ code: <code className="font-mono" /> }} /></p>
        {type === 'slskd' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.slskdHint')}</p>}
      </div>
      <div className="flex items-center gap-2">
        <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input
          type="checkbox"
          id={`edit-ssl-${client.id}`}
          checked={useSSL}
          onChange={e => setUseSSL(e.target.checked)}
          className="rounded border-slate-300 dark:border-zinc-700"
        /></label>
        <label htmlFor={`edit-ssl-${client.id}`} className={labelCls}>{t('settings.clients.useSsl', 'Use SSL')}</label>
      </div>
      <div>
        <label htmlFor={`${fid}-3`} className={labelCls}>{t('settings.clients.urlBase', 'URL Base')}</label>
        <input id={`${fid}-3`} value={urlBase} onChange={e => setUrlBase(e.target.value)} placeholder={type === 'rtorrent' ? '/RPC2' : '/sabnzbd'} className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{type === 'rtorrent'
          ? t('settings.clients.rtorrentUrlBaseHelp')
          : <RichText text={t('settings.clients.urlBaseHint', 'Optional path prefix for reverse proxy deployments (e.g. <code>/sabnzbd</code>). Leave blank for direct connections.')} components={{ code: <code className="font-mono" /> }} />}</p>
        {scgiIgnored.length > 0 && (
          <p className="text-xs text-warning mt-1">
            {t('settings.clients.rtorrentScgiIgnoredHint', { fields: scgiIgnored.map(f => scgiFieldLabel(t, f)).join(', ') })}
          </p>
        )}
      </div>
      {hasUsername(type) && (
        <div>
          <label htmlFor={`${fid}-4`} className={labelCls}>{t('settings.clients.username', 'Username')}</label>
          <input id={`${fid}-4`} {...literalInputAttrs} value={username} onChange={e => setUsername(e.target.value)} placeholder={t('settings.clients.username', 'Username')} className={inputCls} />
        </div>
      )}
      <div>
        <label className={labelCls} htmlFor={`edit-credential-${client.id}`}>{isPasswordClient(type)
          ? t('settings.clients.passwordEditLabel')
          : t('settings.clients.apiKeyEditLabel')}</label>
        <input
          {...secretInputAttrs}
          id={`edit-credential-${client.id}`}
          value={credential}
          onChange={e => setCredential(e.target.value)}
          placeholder={credentialStored ? '••••••••' : (isPasswordClient(type) ? t('settings.clients.password', 'Password') : t('settings.clients.apiKey', 'API Key'))}
          type="password"
          className={inputCls}
        />
        <p className="text-xs text-fg-muted mt-1">{credentialStored
          ? t('settings.clients.credentialKeepHint')
          : t('settings.clients.credentialUnsetHint')}</p>
      </div>
      {type === 'qbittorrent' && (
        <ProxyAuthFields
          idPrefix={`edit-${client.id}`}
          username={proxyUsername}
          setUsername={setProxyUsername}
          password={proxyPassword}
          setPassword={setProxyPassword}
          passwordStored={type === client.type && !!client.proxyPasswordConfigured}
          defaultOpen={!!client.proxyUsername}
        />
      )}
      {type !== 'slskd' && <div>
        <label htmlFor={`${fid}-5`} className={labelCls}>{type === 'transmission' ? t('settings.clients.downloadDir', 'Download Directory') : t('settings.clients.categoryLabel', 'Category / Label')}</label>
        <input id={`${fid}-5`} value={category} onChange={e => setCategory(e.target.value)} placeholder={type === 'transmission' ? t('settings.clients.downloadDirPlaceholder', '/downloads (leave blank for default)') : 'books'} className={inputCls} />
        {type === 'transmission' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.transmissionDirHint', 'Optional absolute path override. Leave blank to use Transmission\'s configured default download directory.')}</p>}
        {type === 'deluge' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.delugeLabelHint', 'Applied via the Deluge label plugin. Leave blank if the plugin is not installed.')}</p>}
        {type === 'rtorrent' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.rtorrentCategoryHelp')}</p>}
      </div>}
      {type !== 'transmission' && type !== 'slskd' && (
        <div>
          <label htmlFor={`${fid}-6`} className={labelCls}>{t('settings.clients.audiobookCategoryLabel')}</label>
          <input id={`${fid}-6`} value={categoryAudiobook} onChange={e => setCategoryAudiobook(e.target.value)} placeholder={t('settings.clients.audiobookCategoryPlaceholder')} className={inputCls} />
          <p className="text-xs text-fg-muted mt-1">{t('settings.clients.audiobookCategoryHelp')}</p>
        </div>
      )}
      <div>
        <label className={labelCls}>{t('settings.clients.eligibilityLabel')}</label>
        <div className="flex gap-4">
          <div className="flex items-center gap-2">
            <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input type="checkbox" id={`edit-eligible-books-${client.id}`} checked={enabledForBooks} onChange={e => setEnabledForBooks(e.target.checked)} className="rounded border-slate-300 dark:border-zinc-700" /></label>
            <label htmlFor={`edit-eligible-books-${client.id}`} className="text-sm">{t('settings.clients.enabledForBooks')}</label>
          </div>
          <div className="flex items-center gap-2">
            <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input type="checkbox" id={`edit-eligible-audiobooks-${client.id}`} checked={enabledForAudiobooks} onChange={e => setEnabledForAudiobooks(e.target.checked)} className="rounded border-slate-300 dark:border-zinc-700" /></label>
            <label htmlFor={`edit-eligible-audiobooks-${client.id}`} className="text-sm">{t('settings.clients.enabledForAudiobooks')}</label>
          </div>
        </div>
      </div>
      <div>
        <label className={labelCls}>{t('settings.clients.priorityLabel')}</label>
        <input type="number" value={priority} onChange={e => setPriority(e.target.value)} className={`${inputCls} max-w-[8rem]`} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.clients.priorityHelp')}</p>
      </div>
      <PathRemapField
        id={`edit-client-path-remap-${client.id}`}
        label={t('settings.clients.pathRemapLabel', 'Download client path remap')}
        value={pathRemap}
        onChange={setPathRemap}
        placeholder={type === 'qbittorrent' ? '/downloads:/media/books' : '/media:/books'}
        help={remapHelp(t, type)}
      />
      {supportsRemoveOnImport(type) && (
        <div>
          <div className="flex items-center gap-2">
            <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input
              type="checkbox"
              id={`edit-remove-on-import-${client.id}`}
              checked={removeOnImport}
              onChange={e => setRemoveOnImport(e.target.checked)}
              className="rounded border-slate-300 dark:border-zinc-700"
            /></label>
            <label htmlFor={`edit-remove-on-import-${client.id}`} className={labelCls}>{t('settings.clients.removeOnImportLabel')}</label>
          </div>
          <p className="text-xs text-fg-muted mt-1">{t('settings.clients.removeOnImportHelp')}</p>
        </div>
      )}
      {saveError && <p className="text-sm text-danger">{saveError}</p>}
      {testResult && (
        <div role="status" className={`px-3 py-1.5 rounded text-xs flex items-center gap-2 ${testResult.ok ? 'bg-success-subtle text-success-strong' : 'bg-danger-subtle text-danger-strong'}`}>
          <span className={`inline-block w-2 h-2 rounded-full flex-shrink-0 ${testResult.ok ? 'bg-success-marker' : 'bg-danger-marker'}`} />
          {testResult.msg}
        </div>
      )}
      {testResult?.warn && (
        <div role="alert" className="px-3 py-1.5 rounded text-xs flex items-start gap-2 bg-warning-subtle text-warning-strong">
          <span className="inline-block w-2 h-2 mt-1 rounded-full flex-shrink-0 bg-warning-marker" />
          {testResult.warn}
        </div>
      )}
      {(nameInvalid || hostInvalid) && (
        <p id={requiredId} role="alert" className="text-xs text-danger-strong">
          {nameInvalid && hostInvalid
            ? t('settings.clients.nameAndHostRequired', 'Name and host are required.')
            : nameInvalid
              ? t('settings.clients.nameRequired', 'Name is required.')
              : t('settings.clients.hostRequired', 'Host is required.')}
        </p>
      )}
      <div className="flex gap-2 justify-end">
        <button onClick={onClose} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
        <button onClick={handleTest} disabled={testing || !host.trim()} className="touch-target px-3 py-1.5 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white disabled:opacity-50">{testing ? t('common.testing') : t('common.test')}</button>
        <button onClick={submit} disabled={saving} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}>{t('common.save')}</button>
      </div>
    </div>
  )
}

// The clients whose import path removes the torrent when the toggle is on:
// tryImportQbittorrent and tryImportTransmission in the scanner. A usenet
// client always clears its own history entry once Bindery has imported the
// job, so there is nothing for the toggle to control there. Deluge and
// rTorrent have no removal wired up yet, so showing them the toggle would
// store a choice that does nothing.
const supportsRemoveOnImport = (t: string) => t === 'qbittorrent' || t === 'transmission'

function AddClientForm({ onClose, onAdded }: { onClose: () => void; onAdded: (c: DownloadClient) => void }) {
  const fid = useId()
  // Read once, before the draft: every save names this owner and is refused
  // when the tab has moved on to another.
  const [formOwner] = useState(draftOwner)
  const [draft0] = useState(loadClientDraft)
  const d0 = draft0 ?? DEFAULT_DRAFT
  const { t } = useTranslation()
  const [name, setName] = useState(d0.name)
  const [type, setType] = useState<ClientType>(d0.type)
  const [host, setHost] = useState(d0.host)
  const [showErrors, setShowErrors] = useState(false)
  const [port, setPort] = useState(d0.port)
  const [credential, setCredential] = useState('')
  const [username, setUsername] = useState('')
  const [proxyUsername, setProxyUsername] = useState('')
  const [proxyPassword, setProxyPassword] = useState('')
  const [useSSL, setUseSSL] = useState(d0.useSSL)
  const [urlBase, setUrlBase] = useState(d0.urlBase)
  const [category, setCategory] = useState(d0.category)
  const [categoryAudiobook, setCategoryAudiobook] = useState(d0.categoryAudiobook)
  const [enabledForBooks, setEnabledForBooks] = useState(d0.enabledForBooks)
  const [enabledForAudiobooks, setEnabledForAudiobooks] = useState(d0.enabledForAudiobooks)
  const [priority, setPriority] = useState(d0.priority)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)
  const [pathRemap, setPathRemap] = useState(d0.pathRemap)
  const [removeOnImport, setRemoveOnImport] = useState(d0.removeOnImport)
  const [testing, setTesting] = useState(false)
  const [testResult, setTestResult] = useState<{ ok: boolean; msg: string; warn?: string } | null>(null)
  // Keep the text fields as a draft (#4737). Debounced while typing; the latest
  // values are also flushed on unmount so a quick navigation loses nothing,
  // unless the form was saved or cancelled, which discards the draft.
  const current: ClientDraft = { name, type, host, port, useSSL, urlBase, category, categoryAudiobook, enabledForBooks, enabledForAudiobooks, priority, pathRemap, removeOnImport }
  const latest = useRef(current)
  latest.current = current
  const discarded = useRef(false)
  const draftKey = JSON.stringify(current)
  useEffect(() => {
    const timer = setTimeout(() => { if (!discarded.current) saveClientDraft(latest.current, formOwner) }, 300)
    return () => clearTimeout(timer)
  }, [draftKey, formOwner])
  useEffect(() => () => { if (!discarded.current) saveClientDraft(latest.current, formOwner) }, [formOwner])
  const discardDraft = () => { discarded.current = true; clearClientDraft() }
  const labelCls = 'block text-xs text-fg-muted mb-1'

  const isPasswordClient = (t: string) => t === 'qbittorrent' || t === 'transmission' || t === 'nzbget' || t === 'deluge' || t === 'rtorrent'
  // rTorrent authenticates with HTTP basic auth on the RPC endpoint, so it takes
  // both a username and a password (Deluge's Web UI has a password only).
  const hasUsername = (t: string) => t === 'qbittorrent' || t === 'transmission' || t === 'nzbget' || t === 'rtorrent'

  // SCGI is rTorrent's own listener: no TLS, no auth. Say so where the choice
  // is made rather than dropping the fields silently on save.
  const scgiIgnored = rtorrentScgiIgnoredFields(type, urlBase, useSSL, username, credential)

  const handleTypeChange = (newType: 'sabnzbd' | 'nzbget' | 'qbittorrent' | 'transmission' | 'deluge' | 'rtorrent' | 'slskd') => {
    setType(newType)
    setCredential('')
    setUsername('')
    setProxyUsername('')
    setProxyPassword('')
    if (newType === 'nzbget') {
      setName('NZBGet')
      setPort('6789')
      return
    }
    if (newType === 'qbittorrent') {
      setName('qBittorrent')
      setPort('8080')
      return
    }
    if (newType === 'transmission') {
      setName('Transmission')
      setPort('9091')
      return
    }
    if (newType === 'deluge') {
      setName('Deluge')
      setPort('8112')
      return
    }
    if (newType === 'rtorrent') {
      setName('rTorrent')
      setPort('8080')
      return
    }
    if (newType === 'slskd') {
      setName('slskd')
      setPort('5030')
      return
    }
    setName('SABnzbd')
    setPort('8080')
  }

  // removeOnImport is only sent for a torrent client: a usenet client has no
  // torrent to remove, and a new row defaults to off anyway, so sending it
  // there would be noise on the wire.
  // The server answers 400 "name and host required" for either being empty
  // (#4739), so the form says so first and does not send the request.
  const nameInvalid = showErrors && !name.trim()
  const hostInvalid = showErrors && !host.trim()
  const requiredId = `${fid}-required`
  const validate = (): boolean => {
    if (name.trim() && host.trim()) return true
    setShowErrors(true)
    document.getElementById(`${fid}-${name.trim() ? 8 : '1'}`)?.focus()
    return false
  }
  const buildData = () => ({
    ...(isPasswordClient(type)
      ? { name, host, port: parseInt(port), username: hasUsername(type) ? username : '', password: credential, apiKey: '', category, categoryAudiobook: categoryAudiobook.trim(), pathRemap: pathRemap.trim(), type, enabled: true, useSsl: useSSL, urlBase: urlBase.trim() }
      : { name, host, port: parseInt(port), apiKey: credential, username: '', password: '', category: type === 'slskd' ? '' : category, categoryAudiobook: type === 'slskd' ? '' : categoryAudiobook.trim(), pathRemap: pathRemap.trim(), type, enabled: true, useSsl: useSSL, urlBase: urlBase.trim() }),
    enabledForBooks,
    enabledForAudiobooks,
    priority: parseInt(priority) || 0,
    ...(supportsRemoveOnImport(type) ? { removeOnImport } : {}),
    ...(type === 'qbittorrent' && (proxyUsername.trim() || proxyPassword) ? { proxyUsername: proxyUsername.trim(), proxyPassword } : {}),
  })

  const submit = async () => {
    if (!validate()) return
    const data = buildData()
    setSaving(true)
    setSaveError(null)
    try {
      const c = await api.addDownloadClient(data)
      discardDraft()
      onAdded(c)
    } catch (err) {
      setSaveError(errorText(err, t('settings.clients.saveFailed', 'Failed to save')))
    } finally {
      setSaving(false)
    }
  }

  const handleTest = async () => {
    setTesting(true)
    setTestResult(null)
    try {
      const result = await api.testDownloadClientConfig(buildData())
      const warn = result.pathVisibility?.status === 'warning'
        ? (result.pathVisibility.message || t('settings.clients.pathNotVisible'))
        : undefined
      setTestResult({ ok: true, msg: t('common.connOk'), warn })
    } catch (err: unknown) {
      const error = err instanceof Error ? err.message : t('settings.clients.unknownError')
      const warn = isLoopbackConnFailure(host, error) ? t('settings.clients.loopbackHint') : undefined
      setTestResult({ ok: false, msg: t('common.connFail', { error }), warn })
    } finally {
      setTesting(false)
    }
  }

  return (
    <div className="mt-4 p-4 border border-slate-300 dark:border-zinc-700 rounded-lg bg-slate-200/50 dark:bg-zinc-800/50 space-y-3">
      <div className="flex gap-2">
        <div className="flex-1">
          <label htmlFor={`${fid}-1`} className={labelCls}>{t('settings.clients.name', 'Name')}</label>
          <input id={`${fid}-1`} value={name} onChange={e => setName(e.target.value)} required aria-required="true" aria-invalid={nameInvalid || undefined} aria-describedby={nameInvalid ? requiredId : undefined} placeholder={t('settings.clients.name', 'Name')} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
        </div>
        <div className="w-40">
          <label htmlFor={`${fid}-2`} className={labelCls}>{t('settings.clients.clientType', 'Client Type')}</label>
          <select id={`${fid}-2`} value={type} onChange={e => handleTypeChange(e.target.value as 'sabnzbd' | 'nzbget' | 'qbittorrent' | 'transmission' | 'deluge' | 'rtorrent' | 'slskd')} className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm pointer-coarse:min-h-11">
            <option value="sabnzbd">SABnzbd</option>
            <option value="nzbget">NZBGet</option>
            <option value="qbittorrent">qBittorrent</option>
            <option value="transmission">Transmission</option>
            <option value="deluge">Deluge</option>
            <option value="rtorrent">rTorrent / ruTorrent</option>
            <option value="slskd">slskd (Soulseek)</option>
          </select>
        </div>
      </div>
      <div>
        <label htmlFor={`${fid}-8`} className={labelCls}>{t('settings.clients.connection', 'Connection')}</label>
        <div className="flex gap-2">
          <input id={`${fid}-8`} {...urlInputAttrs} value={host} onChange={e => setHost(e.target.value)} required aria-required="true" aria-invalid={hostInvalid || undefined} aria-describedby={hostInvalid ? requiredId : undefined} placeholder={t('settings.clients.host', 'Host')} className="flex-1 min-w-0 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
          <input {...portInputAttrs} value={port} onChange={e => setPort(e.target.value)} placeholder={t('settings.clients.port', 'Port')} className="w-24 bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm" />
        </div>
        <p className="text-xs text-fg-muted mt-1"><RichText text={t('settings.clients.hostHint', 'Hostname or IP only — no <code>http://</code> prefix. In Docker, use the service/container name (e.g. <code>nzbget</code>) — not <code>localhost</code>.')} components={{ code: <code className="font-mono" /> }} /></p>
        {type === 'slskd' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.slskdHint')}</p>}
      </div>
      <div className="flex items-center gap-2">
        <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input
          type="checkbox"
          id="add-ssl"
          checked={useSSL}
          onChange={e => setUseSSL(e.target.checked)}
          className="rounded border-slate-300 dark:border-zinc-700"
        /></label>
        <label htmlFor="add-ssl" className={labelCls}>{t('settings.clients.useSsl', 'Use SSL')}</label>
      </div>
      <div>
        <label htmlFor={`${fid}-3`} className={labelCls}>{t('settings.clients.urlBase', 'URL Base')}</label>
        <input id={`${fid}-3`} value={urlBase} onChange={e => setUrlBase(e.target.value)} placeholder={type === 'rtorrent' ? '/RPC2' : '/sabnzbd'} className={inputCls} />
        <p className="text-xs text-fg-muted mt-1">{type === 'rtorrent'
          ? t('settings.clients.rtorrentUrlBaseHelp')
          : <RichText text={t('settings.clients.urlBaseHint', 'Optional path prefix for reverse proxy deployments (e.g. <code>/sabnzbd</code>). Leave blank for direct connections.')} components={{ code: <code className="font-mono" /> }} />}</p>
        {scgiIgnored.length > 0 && (
          <p className="text-xs text-warning mt-1">
            {t('settings.clients.rtorrentScgiIgnoredHint', { fields: scgiIgnored.map(f => scgiFieldLabel(t, f)).join(', ') })}
          </p>
        )}
      </div>
      {hasUsername(type) && (
        <div>
          <label htmlFor={`${fid}-4`} className={labelCls}>{t('settings.clients.username', 'Username')}</label>
          <input id={`${fid}-4`} {...literalInputAttrs} value={username} onChange={e => setUsername(e.target.value)} placeholder={t('settings.clients.username', 'Username')} className={inputCls} />
        </div>
      )}
      <div>
        <label htmlFor={`${fid}-5`} className={labelCls}>{isPasswordClient(type) ? t('settings.clients.password', 'Password') : t('settings.clients.apiKey', 'API Key')}</label>
        <input id={`${fid}-5`} {...secretInputAttrs} value={credential} onChange={e => setCredential(e.target.value)} placeholder={isPasswordClient(type) ? t('settings.clients.password', 'Password') : t('settings.clients.apiKey', 'API Key')} type="password" className={inputCls} />
      </div>
      {type === 'qbittorrent' && (
        <ProxyAuthFields
          idPrefix={fid}
          username={proxyUsername}
          setUsername={setProxyUsername}
          password={proxyPassword}
          setPassword={setProxyPassword}
          passwordStored={false}
          defaultOpen={false}
        />
      )}
      {type !== 'slskd' && <div>
        <label htmlFor={`${fid}-6`} className={labelCls}>{type === 'transmission' ? t('settings.clients.downloadDir', 'Download Directory') : t('settings.clients.categoryLabel', 'Category / Label')}</label>
        <input id={`${fid}-6`} value={category} onChange={e => setCategory(e.target.value)} placeholder={type === 'transmission' ? t('settings.clients.downloadDirPlaceholder', '/downloads (leave blank for default)') : 'books'} className={inputCls} />
        {type === 'transmission' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.transmissionDirHint', 'Optional absolute path override. Leave blank to use Transmission\'s configured default download directory.')}</p>}
        {type === 'deluge' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.delugeLabelHint', 'Applied via the Deluge label plugin. Leave blank if the plugin is not installed.')}</p>}
        {type === 'rtorrent' && <p className="text-xs text-fg-muted mt-1">{t('settings.clients.rtorrentCategoryHelp')}</p>}
      </div>}
      {type !== 'transmission' && type !== 'slskd' && (
        <div>
          <label htmlFor={`${fid}-7`} className={labelCls}>{t('settings.clients.audiobookCategoryLabel')}</label>
          <input id={`${fid}-7`} value={categoryAudiobook} onChange={e => setCategoryAudiobook(e.target.value)} placeholder={t('settings.clients.audiobookCategoryPlaceholder')} className={inputCls} />
          <p className="text-xs text-fg-muted mt-1">{t('settings.clients.audiobookCategoryHelp')}</p>
        </div>
      )}
      <div>
        <label className={labelCls}>{t('settings.clients.eligibilityLabel')}</label>
        <div className="flex gap-4">
          <div className="flex items-center gap-2">
            <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input type="checkbox" id="add-eligible-books" checked={enabledForBooks} onChange={e => setEnabledForBooks(e.target.checked)} className="rounded border-slate-300 dark:border-zinc-700" /></label>
            <label htmlFor="add-eligible-books" className="text-sm">{t('settings.clients.enabledForBooks')}</label>
          </div>
          <div className="flex items-center gap-2">
            <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input type="checkbox" id="add-eligible-audiobooks" checked={enabledForAudiobooks} onChange={e => setEnabledForAudiobooks(e.target.checked)} className="rounded border-slate-300 dark:border-zinc-700" /></label>
            <label htmlFor="add-eligible-audiobooks" className="text-sm">{t('settings.clients.enabledForAudiobooks')}</label>
          </div>
        </div>
      </div>
      <div>
        <label className={labelCls}>{t('settings.clients.priorityLabel')}</label>
        <input type="number" value={priority} onChange={e => setPriority(e.target.value)} className={`${inputCls} max-w-[8rem]`} />
        <p className="text-xs text-fg-muted mt-1">{t('settings.clients.priorityHelp')}</p>
      </div>
      <PathRemapField
        id="add-client-path-remap"
        label={t('settings.clients.pathRemapLabel', 'Download client path remap')}
        value={pathRemap}
        onChange={setPathRemap}
        placeholder={type === 'qbittorrent' ? '/downloads:/media/books' : '/media:/books'}
        help={remapHelp(t, type)}
      />
      {supportsRemoveOnImport(type) && (
        <div>
          <div className="flex items-center gap-2">
            <label className="inline-flex pointer-coarse:-m-3.5 pointer-coarse:p-3.5"><input
              type="checkbox"
              id="add-remove-on-import"
              checked={removeOnImport}
              onChange={e => setRemoveOnImport(e.target.checked)}
              className="rounded border-slate-300 dark:border-zinc-700"
            /></label>
            <label htmlFor="add-remove-on-import" className={labelCls}>{t('settings.clients.removeOnImportLabel')}</label>
          </div>
          <p className="text-xs text-fg-muted mt-1">{t('settings.clients.removeOnImportHelp')}</p>
        </div>
      )}
      {saveError && <p className="text-sm text-danger">{saveError}</p>}
      {testResult && (
        <div role="status" className={`px-3 py-1.5 rounded text-xs flex items-center gap-2 ${testResult.ok ? 'bg-success-subtle text-success-strong' : 'bg-danger-subtle text-danger-strong'}`}>
          <span className={`inline-block w-2 h-2 rounded-full flex-shrink-0 ${testResult.ok ? 'bg-success-marker' : 'bg-danger-marker'}`} />
          {testResult.msg}
        </div>
      )}
      {testResult?.warn && (
        <div role="alert" className="px-3 py-1.5 rounded text-xs flex items-start gap-2 bg-warning-subtle text-warning-strong">
          <span className="inline-block w-2 h-2 mt-1 rounded-full flex-shrink-0 bg-warning-marker" />
          {testResult.warn}
        </div>
      )}
      {(nameInvalid || hostInvalid) && (
        <p id={requiredId} role="alert" className="text-xs text-danger-strong">
          {nameInvalid && hostInvalid
            ? t('settings.clients.nameAndHostRequired', 'Name and host are required.')
            : nameInvalid
              ? t('settings.clients.nameRequired', 'Name is required.')
              : t('settings.clients.hostRequired', 'Host is required.')}
        </p>
      )}
      <div className="flex gap-2 justify-end">
        <button onClick={() => { discardDraft(); onClose() }} className="touch-target px-3 py-1.5 text-sm text-fg-muted">{t('common.cancel')}</button>
        <button onClick={handleTest} disabled={testing || !host.trim()} className="touch-target px-3 py-1.5 text-sm text-fg-muted hover:text-slate-900 dark:hover:text-white disabled:opacity-50">{testing ? t('common.testing') : t('common.test')}</button>
        <button onClick={submit} disabled={saving} className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}>{t('common.save')}</button>
      </div>
    </div>
  )
}
