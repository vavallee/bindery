import { FormEvent, useEffect, useState } from 'react'
import { Navigate, useLocation, useNavigate, useSearchParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, BINDERY_BASE, OidcProvider } from '../api/client'
import { useAuth } from '../auth/AuthContext'
import Alert from '../components/Alert'
import Logo from '../components/Logo'
import SkipLink, { MAIN_CONTENT_ID } from '../components/SkipLink'
import { literalInputAttrs } from '../util/inputAttrs'
import { clearSessionEnded, sessionEndedPending } from '../util/sessionEnded'
import { rememberForSso, returnPathFor } from '../util/returnPath'

export default function LoginPage() {
  const { t } = useTranslation()
  const [error, setError] = useState('')
  const [submitting, setSubmitting] = useState(false)
  // null until the list has loaded, so nothing claims there is no way to sign
  // in before we know.
  const [oidcProviders, setOidcProviders] = useState<OidcProvider[] | null>(null)
  const [providersFailed, setProvidersFailed] = useState(false)
  const [loadAttempt, setLoadAttempt] = useState(0)
  // Set by the server when a sign in button led to a provider it still cannot
  // reach.
  const [searchParams] = useSearchParams()
  const ssoUnreachable = searchParams.get('sso') === 'unavailable'
  // request() marks this when a 401 ends a session mid use. Read once, then
  // cleared, so it is not repeated on the next visit.
  const [sessionEnded] = useState(sessionEndedPending)
  useEffect(() => { clearSessionEnded() }, [])
  const { status, refresh } = useAuth()
  const navigate = useNavigate()
  const returnTo = returnPathFor(useLocation().state)

  useEffect(() => {
    // Skip the state update once the page has unmounted, so a request that
    // settles late does not call setState on a torn down component.
    let cancelled = false
    api.oidcProviders()
      .then(ps => {
        if (cancelled) return
        setOidcProviders(ps)
        setProvidersFailed(false)
      })
      .catch(() => { if (!cancelled) setProvidersFailed(true) })
    return () => { cancelled = true }
  }, [loadAttempt])

  // Read values from the form at submit time instead of React state.
  // Browser autofill sets input.value directly without firing onChange, which
  // would leave a controlled-component state empty and silently block submit.
  const submit = async (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault()
    const data = new FormData(e.currentTarget)
    const username = String(data.get('username') || '').trim()
    const password = String(data.get('password') || '')
    const rememberMe = data.get('rememberMe') === 'on'
    if (!username || !password) {
      setError(t('login.errorRequired'))
      return
    }
    setError('')
    setSubmitting(true)
    try {
      await api.authLogin(username, password, rememberMe)
      await refresh()
      navigate(returnTo, { replace: true })
    } catch (e: unknown) {
      const msg = e instanceof Error ? e.message : t('login.errorFailed')
      setError(msg)
    } finally {
      setSubmitting(false)
    }
  }

  if (status?.setupRequired) {
    return <Navigate to="/setup" replace />
  }
  if (status?.authenticated) {
    return <Navigate to={returnTo} replace />
  }

  const localAuthEnabled = status?.localAuthEnabled !== false
  const providers = oidcProviders ?? []
  // Older backends omit `status` entirely; treat those as ready.
  const ready = providers.filter(p => p.status?.state !== 'failed')
  // A failed provider keeps a button: following it retries discovery on the
  // server, which sends the browser back here if the provider is still down.
  const unavailable = providers.filter(p => p.status?.state === 'failed')
  const loginHref = (id: string) => `${BINDERY_BASE}/api/v1/auth/oidc/${encodeURIComponent(id)}/login`

  if (status?.mode === 'proxy') {
    return (
      <CardShell title={t('login.title')} subtitle="">
        <p className="text-sm text-fg-muted text-center py-2">
          {t('login.proxyHint')}
        </p>
      </CardShell>
    )
  }

  return (
    <CardShell title={t('login.title')} subtitle="">
      {status?.hostNotAllowed && <HostNotAllowedNotice mode={status.mode} host={status.refusedHost || window.location.host} />}
      {sessionEnded && <Alert tier="info" className="mb-4">{t('login.sessionEnded', 'Your session ended, so you were signed out. Sign in again to continue.')}</Alert>}
      {ssoUnreachable && <div className="mb-4"><SsoNotice>{t('login.ssoStillUnavailable')}</SsoNotice></div>}
      {providersFailed && (
        <div className="mb-4 space-y-2">
          <SsoNotice>{t('login.providersLoadFailed')}</SsoNotice>
          <button type="button" onClick={() => setLoadAttempt(n => n + 1)} className={providerButtonClass}>
            {t('common.retry')}
          </button>
        </div>
      )}
      {providers.length > 0 && (
        <div className="space-y-2 mb-4">
          {ready.map(p => (
            <a key={p.id} href={loginHref(p.id)} onClick={() => rememberForSso(returnTo)} className={providerButtonClass}>
              {t('login.signInWith', { name: p.name })}
            </a>
          ))}
          {unavailable.length > 0 && !ssoUnreachable && <SsoNotice>{t('login.ssoUnavailable')}</SsoNotice>}
          {unavailable.map(p => (
            <a key={p.id} href={loginHref(p.id)} onClick={() => rememberForSso(returnTo)} className={providerButtonClass}>
              {t('login.ssoTryAgain', { name: p.name })}
            </a>
          ))}
          {localAuthEnabled && (
            <div className="relative flex items-center gap-3 py-1">
              <div className="flex-1 border-t border-slate-200 dark:border-zinc-800" />
              <span className="text-xs text-fg-muted">{t('login.orLocal')}</span>
              <div className="flex-1 border-t border-slate-200 dark:border-zinc-800" />
            </div>
          )}
        </div>
      )}
      {localAuthEnabled ? (
      <form onSubmit={submit} method="post" className="space-y-4">
        <Field label={t('login.username')}>
          <input
            {...literalInputAttrs}
            type="text"
            name="username"
            id="username"
            aria-invalid={error ? true : undefined}
            aria-describedby={error ? errorId : undefined}
            autoComplete="username"
            autoFocus
            required
            className="w-full bg-white dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm"
          />
        </Field>
        <Field label={t('login.password')}>
          <input
            type="password"
            name="password"
            id="password"
            aria-invalid={error ? true : undefined}
            aria-describedby={error ? errorId : undefined}
            autoComplete="current-password"
            required
            className="w-full bg-white dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded-md px-3 py-2 text-sm"
          />
        </Field>
        <label className="touch-target flex items-center gap-2 text-sm text-fg-muted">
          <input
            type="checkbox"
            name="rememberMe"
            defaultChecked
            className="rounded"
          />
          {t('login.rememberMe')}
        </label>
        {/* Always mounted so a screen reader announces the text when it
            arrives. Out of the flow (sr-only) while empty, so it leaves no
            gap above the button; it takes a line only once there is an error. */}
        <div id={errorId} role="alert" className={error ? 'py-1 text-sm text-danger' : 'sr-only'}>{error}</div>
        <button
          type="submit"
          disabled={submitting}
          className="w-full bg-link-fill hover:bg-link-fill-hover disabled:opacity-50 disabled:cursor-not-allowed text-on-fill font-medium rounded-md py-2.5 text-sm transition-colors touch-target"
        >
          {submitting ? t('login.submitting') : t('login.submit')}
        </button>
      </form>
      ) : oidcProviders?.length === 0 ? (
        <p className="text-sm text-fg-muted text-center py-2">
          {t('login.contactAdmin')}
        </p>
      ) : null}
    </CardShell>
  )
}

const errorId = 'login-error'

const providerButtonClass =
  'flex items-center justify-center w-full border border-slate-300 dark:border-zinc-700 bg-white dark:bg-zinc-800 hover:bg-slate-50 dark:hover:bg-zinc-700 rounded-md py-2 text-sm font-medium transition-colors'

function SsoNotice({ children }: { children: React.ReactNode }) {
  return (
    <p role="status" className="rounded-md border border-warning-border bg-warning-subtle px-3 py-2 text-sm text-warning-strong">
      {children}
    </p>
  )
}

export function CardShell({ title, subtitle, children }: { title: string; subtitle: string; children: React.ReactNode }) {
  return (
    <div className="min-h-screen flex items-center justify-center px-4 bg-slate-50 dark:bg-zinc-950 text-slate-900 dark:text-zinc-100">
      <SkipLink />
      <main id={MAIN_CONTENT_ID} tabIndex={-1} className="w-full max-w-sm focus:outline-hidden">
        <div className="mb-6 text-center">
          <div className="flex items-center justify-center gap-2">
            <Logo alt="" className="w-12 h-12 rounded-full" />
            <h1 className="text-2xl font-bold tracking-tight">Bindery</h1>
          </div>
          {subtitle && <div className="text-xs text-fg-muted mt-2">{subtitle}</div>}
        </div>
        <div className="border border-slate-200 dark:border-zinc-800 bg-white dark:bg-zinc-900 rounded-lg p-6 shadow-sm">
          <h2 className="text-lg font-semibold mb-4">{title}</h2>
          {children}
        </div>
      </main>
    </div>
  )
}

// Shown when local-only or disabled mode refused to skip sign in because of
// the host name the browser used. Without it the operator just sees a login
// page and no reason why the mode stopped applying.
function HostNotAllowedNotice({ mode, host }: { mode: string; host: string }) {
  const { t } = useTranslation()
  return (
    <div role="alert" className="mb-4 rounded-md border border-warning-border bg-warning-subtle px-3 py-2 text-sm text-warning-strong">
      <p className="font-medium">{t('login.hostNotAllowedTitle')}</p>
      <p className="mt-1">{t('login.hostNotAllowed', { mode, host })}</p>
      <a
        href="https://github.com/vavallee/bindery/blob/main/docs/DEPLOYMENT.md#host-names-in-local-only-and-disabled-mode"
        target="_blank"
        rel="noopener noreferrer"
        className="mt-1 inline-block underline touch-target"
      >
        {t('login.hostNotAllowedDocs')}
      </a>
    </div>
  )
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <label className="block">
      <span className="block text-xs font-medium text-fg-muted mb-1">{label}</span>
      {children}
    </label>
  )
}
