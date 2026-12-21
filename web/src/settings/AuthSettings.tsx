import { FormEvent, useEffect, useState, useId } from 'react'
import { useTranslation } from 'react-i18next'
import { api, BINDERY_BASE, OidcProvider, OidcProviderConfig } from '../api/client'
import Alert from '../components/Alert'
import ClipboardManualFallback from '../components/ClipboardManualFallback'
import { useClipboardCopy } from '../components/useClipboardCopy'
import { useConfirmDialog } from '../components/useConfirmDialog'
import { secretInputAttrs, urlInputAttrs } from '../util/inputAttrs'
import { primaryFill } from '../components/buttons'

const inputCls = 'w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm'

// savedConfig turns a provider as the GET returned it into what the PUT takes
// back. It starts from the whole stored object, so allowed_groups and any field
// this screen does not render go back unchanged instead of being dropped. The
// secret is never returned, so it goes back blank, which the backend reads as
// "keep the stored one".
function savedConfig(p: OidcProvider): OidcProviderConfig {
  const stored: Partial<OidcProvider> = { ...p }
  delete stored.status
  return { ...stored, id: p.id, name: p.name, issuer: p.issuer ?? '', client_id: p.client_id ?? '', scopes: p.scopes ?? [], client_secret: '' }
}

export default function AuthSettings() {
  const { t } = useTranslation()
  const { confirm, confirmDialog } = useConfirmDialog()
  // GET returns every stored field but client_secret. We track display list
  // separately from the full configs we accumulate during add and edit.
  const [displayed, setDisplayed] = useState<OidcProvider[]>([])
  // Full configs built up in-session from add and edit. Used as the write
  // source for PUT. Entries not in this map (i.e. loaded from GET) are sent
  // as savedConfig makes them, with client_secret:'' so the backend keeps the
  // stored secret.
  const [fullConfigs, setFullConfigs] = useState<Map<string, OidcProviderConfig>>(new Map())
  const [showAdd, setShowAdd] = useState(false)
  const [editing, setEditing] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    api.oidcProviders().then(setDisplayed).catch(console.error)
  }, [])

  const configFor = (id: string): OidcProviderConfig => {
    const known = fullConfigs.get(id)
    if (known) return known
    const p = displayed.find(d => d.id === id)
    return p ? savedConfig(p) : { id, name: id, issuer: '', client_id: '', client_secret: '', scopes: [] }
  }

  const buildPutPayload = (ids: string[]): OidcProviderConfig[] => ids.map(configFor)

  const remove = async (id: string) => {
    if (!await confirm({
      title: t('common.confirmTitle'),
      body: t('settings.oidc.removeConfirm'),
      confirmLabel: t('common.remove'),
    })) return
    setSaving(true)
    setError('')
    try {
      const nextIds = displayed.filter(p => p.id !== id).map(p => p.id)
      await api.oidcSetProviders(buildPutPayload(nextIds))
      setDisplayed(ps => ps.filter(p => p.id !== id))
      setFullConfigs(m => { const n = new Map(m); n.delete(id); return n })
    } catch (e) {
      setError(e instanceof Error ? e.message : t('settings.oidc.saveFail'))
    } finally {
      setSaving(false)
    }
  }

  const add = async (cfg: OidcProviderConfig) => {
    setSaving(true)
    setError('')
    try {
      const nextIds = [...displayed.map(p => p.id), cfg.id]
      const nextConfigs = new Map(fullConfigs).set(cfg.id, cfg)
      await api.oidcSetProviders(buildPutPayload(nextIds).map(p => nextConfigs.get(p.id) ?? p))
      // Status will populate on next GET; the row briefly renders without a
      // badge until then, which is acceptable. Re-fetch async to refresh it.
      setDisplayed(ps => [...ps, { id: cfg.id, name: cfg.name }])
      api.oidcProviders().then(setDisplayed).catch(() => {})
      setFullConfigs(nextConfigs)
      setShowAdd(false)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('settings.oidc.saveFail'))
    } finally {
      setSaving(false)
    }
  }

  // edit replaces one saved provider in place, keeping its position and id.
  const edit = async (cfg: OidcProviderConfig) => {
    setSaving(true)
    setError('')
    try {
      const nextConfigs = new Map(fullConfigs).set(cfg.id, cfg)
      await api.oidcSetProviders(displayed.map(p => nextConfigs.get(p.id) ?? configFor(p.id)))
      setDisplayed(ps => ps.map(p => (p.id === cfg.id ? { ...p, name: cfg.name } : p)))
      api.oidcProviders().then(setDisplayed).catch(() => {})
      setFullConfigs(nextConfigs)
      setEditing(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('settings.oidc.saveFail'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <section>
      {confirmDialog}
      <h3 className="text-base font-semibold mb-3 text-slate-800 dark:text-zinc-200">
        {t('settings.oidc.heading')}
      </h3>
      <div className="p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-4">
        <p className="text-xs text-fg-muted">
          {t('settings.oidc.description')}
        </p>

        {displayed.length === 0 && !showAdd && (
          <p className="text-sm text-fg-muted">{t('settings.oidc.empty')}</p>
        )}

        {displayed.map(p => (
          <div key={p.id} className="py-2 border-b border-slate-200 dark:border-zinc-800 last:border-0">
            <div className="flex items-start justify-between gap-3">
              <div className="flex-1 min-w-0">
                <div className="flex items-center gap-2">
                  <span className="text-sm font-medium text-slate-800 dark:text-zinc-200">{p.name}</span>
                  {p.status?.state === 'failed' ? (
                    <span
                      title={p.status.last_error}
                      className="text-[10px] uppercase tracking-wide px-1.5 py-0.5 rounded bg-danger-subtle text-danger-strong"
                    >
                      {t('settings.oidc.statusFailed')}
                    </span>
                  ) : p.status?.state === 'ok' ? (
                    <span className="text-[10px] uppercase tracking-wide px-1.5 py-0.5 rounded bg-success-subtle text-success-strong">
                      {t('settings.oidc.statusOk')}
                    </span>
                  ) : null}
                </div>
                {p.status?.state === 'failed' && p.status.last_error && (
                  <p className="text-xs text-danger mt-1 break-all">
                    {p.status.last_error}
                  </p>
                )}
              </div>
              <button
                onClick={() => { setShowAdd(false); setEditing(p.id) }}
                disabled={saving}
                className="touch-target text-xs text-accent-text hover:underline disabled:opacity-50 shrink-0"
              >
                {t('common.edit')}
              </button>
              <button
                onClick={() => remove(p.id)}
                disabled={saving}
                className="touch-target text-xs text-danger hover:underline disabled:opacity-50 shrink-0"
              >
                {t('common.remove')}
              </button>
            </div>
            {editing === p.id && (
              <ProviderForm initial={configFor(p.id)} onSave={edit} onCancel={() => setEditing(null)} saving={saving} />
            )}
          </div>
        ))}

        {/* Error tier: the add or remove did not happen, the provider list on
            screen no longer matches what is saved, and nothing clears this but
            trying again. A red line of 12px text at the bottom of a card was
            easy to miss and left people believing a provider was gone. */}
        {error && <Alert tier="error">{error}</Alert>}

        {showAdd ? (
          <ProviderForm onSave={add} onCancel={() => setShowAdd(false)} saving={saving} />
        ) : (
          <button
            onClick={() => { setEditing(null); setShowAdd(true) }}
            className="text-sm text-accent-text hover:underline"
          >
            {t('settings.oidc.addButton')}
          </button>
        )}
      </div>
    </section>
  )
}

// ProviderForm adds a provider, or with initial edits a saved one. An edit
// keeps the id (the stored secret and the callback URL hang off it) and sends
// the secret only when one is typed: blank keeps the stored secret.
function ProviderForm({
  initial,
  onSave,
  onCancel,
  saving,
}: {
  initial?: OidcProviderConfig
  onSave: (cfg: OidcProviderConfig) => void
  onCancel: () => void
  saving: boolean
}) {
  const fid = useId()
  const { t } = useTranslation()
  const editing = initial !== undefined
  const [id, setId] = useState(initial?.id ?? '')
  const [name, setName] = useState(initial?.name ?? '')
  const [issuer, setIssuer] = useState(initial?.issuer ?? '')
  const [clientId, setClientId] = useState(initial?.client_id ?? '')
  const [clientSecret, setClientSecret] = useState('')
  const [scopes, setScopes] = useState(initial ? initial.scopes.join(' ') : 'openid email profile')
  const [allowedGroups, setAllowedGroups] = useState((initial?.allowed_groups ?? []).join('\n'))
  // The stored secret belongs to the stored issuer, so pointing a saved
  // provider at another one needs its secret again (the backend refuses it
  // otherwise, rather than send the old secret to a different IdP).
  const issuerChanged = editing && issuer.trim() !== (initial.issuer ?? '').trim()
  const secretFromEnv = initial?.client_secret_from_env === true
  const secretRequired = !secretFromEnv && (!editing || issuerChanged)
  // Live callback URL preview — fetched once from the backend so we get the
  // same base URL Bindery itself will resolve at /login (honors the env var
  // / forwarded-headers precedence). Older backends don't have this endpoint;
  // fall back to window.location.origin which is the right answer for any
  // deploy not using a path prefix.
  const [redirectBase, setRedirectBase] = useState(() =>
    typeof window !== 'undefined' ? window.location.origin : ''
  )
  const [callbackTemplate, setCallbackTemplate] = useState(`${BINDERY_BASE}/api/v1/auth/oidc/{id}/callback`)
  // undefined = still loading, true = env var set, false = derived from headers
  const [baseConfigured, setBaseConfigured] = useState<boolean | undefined>(undefined)
  const callbackClipboard = useClipboardCopy()

  useEffect(() => {
    api.oidcRedirectBase()
      .then(rb => {
        if (rb.base) setRedirectBase(rb.base)
        if (rb.callback_path) setCallbackTemplate(rb.callback_path)
        // Older backends omit `configured`; treat as true (no warning) to
        // avoid alarming users on deploys that predate this field.
        setBaseConfigured(rb.configured !== false)
      })
      .catch(() => {})
  }, [])

  const trimmedId = id.trim()
  const callbackPreview = trimmedId
    ? redirectBase + callbackTemplate.replace('{id}', encodeURIComponent(trimmedId))
    : ''
  const copyCallback = async () => {
    if (!callbackPreview) return
    await callbackClipboard.copy(callbackPreview)
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    // One group per line: a group name can hold spaces ("Domain Users") or
    // commas (an LDAP DN), so neither separates them.
    const groups = allowedGroups.split('\n').map(g => g.trim()).filter(Boolean)
    // Groups the form was given and the user emptied go as an explicit [],
    // the only thing that clears them. An empty list the form was never given
    // is left out, so the backend keeps whatever is stored: the provider list
    // can arrive without allowed_groups, and that must not open the login.
    const hadGroups = (initial?.allowed_groups?.length ?? 0) > 0
    onSave({
      ...initial,
      id: initial ? initial.id : id.trim(),
      name: name.trim(),
      issuer: issuer.trim(),
      client_id: clientId.trim(),
      client_secret: clientSecret.trim(),
      scopes: scopes.trim().split(/\s+/).filter(Boolean),
      allowed_groups: groups.length > 0 || hadGroups ? groups : undefined,
    })
  }

  return (
    <form onSubmit={submit} className="space-y-3 pt-2 border-t border-slate-200 dark:border-zinc-800">
      <p className="text-xs font-medium text-slate-700 dark:text-zinc-300">{t(editing ? 'settings.oidc.editHeading' : 'settings.oidc.addHeading')}</p>
      <div className="grid grid-cols-2 gap-3">
        <div>
          <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">{t('settings.oidc.fieldId')}</label>
          <input id={`${fid}-1`} value={id} onChange={e => setId(e.target.value)} required disabled={editing} placeholder="google" className={`${inputCls} disabled:opacity-60`} />
        </div>
        <div>
          <label htmlFor={`${fid}-2`} className="block text-xs text-fg-muted mb-1">{t('settings.oidc.fieldName')}</label>
          <input id={`${fid}-2`} value={name} onChange={e => setName(e.target.value)} required placeholder="Google" className={inputCls} />
        </div>
      </div>
      {/* Live preview of the redirect URI Bindery will register with the IdP.
          Eliminates the most common setup mistake: registering a URL that
          doesn't match what Bindery actually sends. */}
      <div>
        <label className="block text-xs text-fg-muted mb-1">
          {t('settings.oidc.fieldCallbackUrl')}
        </label>
        <div className="flex gap-2 items-center">
          <code className="flex-1 text-xs font-mono px-3 py-2 rounded bg-slate-50 dark:bg-zinc-950 border border-slate-300 dark:border-zinc-700 text-fg-muted truncate min-w-0">
            {callbackPreview || (
              <span className="italic text-fg-muted">
                {t('settings.oidc.callbackUrlEmpty')}
              </span>
            )}
          </code>
          <button
            type="button"
            onClick={copyCallback}
            disabled={!callbackPreview}
            className="touch-target px-2 py-1.5 text-xs rounded border border-slate-300 dark:border-zinc-700 hover:bg-slate-100 dark:hover:bg-zinc-800 disabled:opacity-40 disabled:cursor-not-allowed shrink-0"
          >
            {callbackClipboard.status === 'copied' ? t('settings.oidc.callbackUrlCopied') : t('settings.oidc.callbackUrlCopy')}
          </button>
        </div>
        {callbackClipboard.status === 'manual' && (
          <ClipboardManualFallback text={callbackClipboard.manualText} className="mt-2" />
        )}
        <p className="text-[11px] text-fg-muted mt-1">
          {t('settings.oidc.callbackUrlHint')}
        </p>
        {baseConfigured === false && (
          <p className="text-[11px] text-warning mt-1">
            {t('settings.oidc.callbackUrlNotConfiguredWarning')}
          </p>
        )}
      </div>
      <IssuerField value={issuer} onChange={setIssuer} fixedBy={initial?.client_secret_issuer_bound ? initial.client_secret_issuer_env_var : undefined} />

      <div className="grid grid-cols-2 gap-3">
        <div>
          <label htmlFor={`${fid}-3`} className="block text-xs text-fg-muted mb-1">{t('settings.oidc.fieldClientId')}</label>
          <input id={`${fid}-3`} value={clientId} onChange={e => setClientId(e.target.value)} required className={inputCls} />
        </div>
        <div>
          <label htmlFor={`${fid}-4`} className="block text-xs text-fg-muted mb-1">{t('settings.oidc.fieldClientSecret')}</label>
          {secretFromEnv ? (
            <>
              <input id={`${fid}-4`} aria-describedby={`${fid}-4-env`} {...secretInputAttrs} value="" disabled placeholder={t('settings.oidc.clientSecretFromEnv')} type="password" className={`${inputCls} opacity-60`} />
              <p id={`${fid}-4-env`} className="text-[11px] text-fg-muted mt-1">
                <span className="font-medium">{t('settings.oidc.clientSecretFromEnv')}</span>{' '}
                {t('settings.oidc.clientSecretFromEnvVar', { name: initial?.client_secret_env_var })}
              </p>
              {initial?.client_secret_issuer_bound && (
                <p className="text-[11px] text-fg-muted mt-1">
                  {t('settings.oidc.issuerFixedByEnv', { name: initial.client_secret_issuer_env_var })}
                </p>
              )}
            </>
          ) : (
            <input id={`${fid}-4`} {...secretInputAttrs} value={clientSecret} onChange={e => setClientSecret(e.target.value)} required={secretRequired} placeholder={secretRequired ? undefined : t('settings.oidc.clientSecretKeep')} type="password" className={inputCls} />
          )}
          {issuerChanged && !secretFromEnv && (
            <p className="text-[11px] text-warning mt-1">{t('settings.oidc.clientSecretIssuerChanged')}</p>
          )}
        </div>
      </div>
      <div>
        <label htmlFor={`${fid}-5`} className="block text-xs text-fg-muted mb-1">{t('settings.oidc.fieldScopes')}</label>
        <input id={`${fid}-5`} value={scopes} onChange={e => setScopes(e.target.value)} className={inputCls} />
      </div>
      <div>
        <label htmlFor={`${fid}-6`} className="block text-xs text-fg-muted mb-1">{t('settings.oidc.fieldAllowedGroups')}</label>
        <textarea id={`${fid}-6`} value={allowedGroups} onChange={e => setAllowedGroups(e.target.value)} rows={3} className={inputCls} />
        <p className="text-[11px] text-fg-muted mt-1">{t('settings.oidc.allowedGroupsHint')}</p>
      </div>
      <div className="flex gap-2 justify-end">
        <button type="button" onClick={onCancel} className="touch-target px-3 py-1.5 text-sm text-fg-muted">
          {t('common.cancel')}
        </button>
        <button
          type="submit"
          disabled={saving || !id || !name || !issuer || !clientId || (secretRequired && !clientSecret.trim())}
          className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-sm font-medium disabled:opacity-50`}
        >
          {saving ? t('common.saving') : t(editing ? 'settings.oidc.editSave' : 'settings.oidc.addSave')}
        </button>
      </div>
    </form>
  )
}

// IssuerField wraps the issuer input with a "Test" button that probes the
// IdP's /.well-known/openid-configuration server-side and renders the result
// inline. Surfaces three classes of error before the user attempts a real
// login: unreachable IdP, malformed discovery doc, and (most importantly)
// issuer mismatch — where the discovered issuer differs from what the user
// entered. The mismatch case is the silent killer for Authentik per-provider
// mode and Keycloak realm paths.
type DiscoveryResult =
  | { state: 'idle' }
  | { state: 'probing' }
  | {
      state: 'ok'
      mismatch: boolean
      discovered: NonNullable<Awaited<ReturnType<typeof api.oidcTestDiscovery>>['discovered']>
    }
  | { state: 'error'; message: string }

function IssuerField({ value, onChange, fixedBy }: { value: string; onChange: (v: string) => void; fixedBy?: string }) {
  const fid = useId()
  const { t } = useTranslation()
  const [result, setResult] = useState<DiscoveryResult>({ state: 'idle' })
  // Reset result whenever the user edits the issuer — a stale "ok" badge
  // attached to a different URL would be actively misleading.
  const handleChange = (v: string) => {
    onChange(v)
    if (result.state !== 'idle') setResult({ state: 'idle' })
  }
  const test = async () => {
    if (!value.trim()) return
    setResult({ state: 'probing' })
    try {
      const r = await api.oidcTestDiscovery(value.trim())
      if (!r.ok) {
        setResult({ state: 'error', message: r.error ?? t('settings.oidc.testDiscoveryUnknown') })
        return
      }
      setResult({
        state: 'ok',
        mismatch: r.issuer_mismatch === true,
        discovered: r.discovered!,
      })
    } catch (e) {
      setResult({ state: 'error', message: e instanceof Error ? e.message : String(e) })
    }
  }
  return (
    <div>
      <label htmlFor={`${fid}-1`} className="block text-xs text-fg-muted mb-1">
        {t('settings.oidc.fieldIssuer')}
      </label>
      <div className="flex gap-2">
        <input id={`${fid}-1`}
          {...urlInputAttrs}
          value={value}
          onChange={e => handleChange(e.target.value)}
          readOnly={fixedBy !== undefined}
          aria-describedby={fixedBy !== undefined ? `${fid}-fixed` : undefined}
          required
          placeholder="https://accounts.google.com"
          className={inputCls}
        />
        <button
          type="button"
          onClick={test}
          disabled={!value.trim() || result.state === 'probing'}
          className="touch-target px-3 py-1.5 text-xs rounded border border-slate-300 dark:border-zinc-700 hover:bg-slate-100 dark:hover:bg-zinc-800 disabled:opacity-40 disabled:cursor-not-allowed shrink-0"
        >
          {result.state === 'probing' ? t('settings.oidc.testDiscoveryProbing') : t('settings.oidc.testDiscovery')}
        </button>
      </div>
      {fixedBy !== undefined && (
        <p id={`${fid}-fixed`} className="text-[11px] text-fg-muted mt-1">{t('settings.oidc.issuerFixedByEnv', { name: fixedBy })}</p>
      )}
      <DiscoveryResultView result={result} entered={value.trim()} />
    </div>
  )
}

function DiscoveryResultView({ result, entered }: { result: DiscoveryResult; entered: string }) {
  const { t } = useTranslation()
  if (result.state === 'idle' || result.state === 'probing') return null
  if (result.state === 'error') {
    return (
      <p className="text-xs text-danger mt-1.5 break-all">
        {t('settings.oidc.testDiscoveryFail')}: {result.message}
      </p>
    )
  }
  const { discovered, mismatch } = result
  return (
    <div className="text-[11px] mt-1.5 space-y-0.5 text-fg-muted">
      {mismatch ? (
        <p className="text-warning break-all">
          {t('settings.oidc.testDiscoveryMismatch', { entered, discovered: discovered.issuer })}
        </p>
      ) : (
        <p className="text-success">{t('settings.oidc.testDiscoveryOk')}</p>
      )}
      <p className="break-all">
        <span className="text-fg-muted">authorize:</span>{' '}
        {discovered.authorization_endpoint}
      </p>
      <p className="break-all">
        <span className="text-fg-muted">token:</span> {discovered.token_endpoint}
      </p>
      {discovered.scopes_supported && discovered.scopes_supported.length > 0 && (
        <p className="break-all">
          <span className="text-fg-muted">scopes:</span>{' '}
          {discovered.scopes_supported.join(' ')}
        </p>
      )}
    </div>
  )
}
