import { Component, type ErrorInfo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { primaryFill } from './buttons'
import { isChunkLoadError } from '../util/lazyWithReload'

type Props = {
  children: ReactNode
  // When provided, the boundary clears its error state whenever this value
  // changes. Wiring it to the current route path means navigating away from a
  // crashed page recovers without a full reload.
  resetKey?: string | number
  // Inline boundaries render within the existing layout (keeping the nav/header)
  // instead of taking over the whole viewport. The default (false) preserves the
  // original full-screen fallback used by the root boundary.
  inline?: boolean
}
type State = { hasError: boolean; error: Error | null; errorInfo: ErrorInfo | null; showDetails: boolean }

// The fallback is a function component so it can use the translation hook,
// which a class component cannot.
function Fallback({ error, errorInfo, showDetails, inline, onReload, onHome, onToggleDetails }: {
  error: Error | null
  errorInfo: ErrorInfo | null
  showDetails: boolean
  inline?: boolean
  onReload: () => void
  onHome: () => void
  onToggleDetails: () => void
}) {
  const { t } = useTranslation()
  // A page whose code failed to download is a connection problem, not a bug.
  const chunk = isChunkLoadError(error)
  // The friendly text replaces the message below, so keep the detail in the console.
  if (chunk && error) console.error('page chunk failed to load', error)
  const offline = typeof navigator !== 'undefined' && navigator.onLine === false
  const outerClass = inline
    ? 'flex justify-center py-6'
    : 'min-h-screen bg-slate-50 dark:bg-zinc-950 text-slate-900 dark:text-zinc-100 flex items-center justify-center p-4'
  return (
    <div className={outerClass}>
      <div role="alert" className="max-w-xl w-full p-6 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900 space-y-4">
        <h1 className="text-lg font-bold tracking-tight">
          {chunk ? t('errorBoundary.chunkTitle', 'This page could not be loaded') : t('errorBoundary.title', 'Something went wrong')}
        </h1>
        <p className="text-sm text-fg-muted">
          {chunk
            ? (offline
              ? t('errorBoundary.chunkOfflineBody', 'You appear to be offline, so this page could not be downloaded. Reconnect and reload.')
              : t('errorBoundary.chunkBody', 'Part of the app failed to download. Check your connection and reload.'))
            : t('errorBoundary.body', 'The page hit an unexpected error and couldn\'t render. You can try reloading or returning to the home page.')}
        </p>
        {!chunk && error?.message && (
          <pre className="text-xs font-mono p-3 rounded bg-slate-50 dark:bg-black border border-slate-200 dark:border-zinc-900 overflow-auto whitespace-pre-wrap break-words">
            {error.message}
          </pre>
        )}
        <div className="flex flex-wrap gap-2">
          <button
            onClick={onReload}
            className={`touch-target px-3 py-1.5 ${primaryFill} rounded text-xs font-medium`}
          >
            {t('errorBoundary.reload', 'Reload')}
          </button>
          <button
            onClick={onHome}
            className="touch-target px-3 py-1.5 bg-slate-300 dark:bg-zinc-700 hover:bg-slate-400 dark:hover:bg-zinc-600 rounded text-xs font-medium"
          >
            {t('errorBoundary.home', 'Go home')}
          </button>
          {(error?.stack || errorInfo?.componentStack) && (
            <button
              onClick={onToggleDetails}
              className="touch-target px-3 py-1.5 bg-slate-300 dark:bg-zinc-700 hover:bg-slate-400 dark:hover:bg-zinc-600 rounded text-xs font-medium"
              aria-expanded={showDetails}
            >
              {showDetails ? t('errorBoundary.hideDetails', 'Hide details') : t('errorBoundary.showDetails', 'Show details')}
            </button>
          )}
        </div>
        {showDetails && (
          <pre className="text-xs font-mono p-3 rounded bg-slate-50 dark:bg-black border border-slate-200 dark:border-zinc-900 overflow-auto max-h-[40vh] whitespace-pre-wrap break-words">
            {error?.stack}
            {errorInfo?.componentStack}
          </pre>
        )}
      </div>
    </div>
  )
}

export default class ErrorBoundary extends Component<Props, State> {
  state: State = { hasError: false, error: null, errorInfo: null, showDetails: false }

  static getDerivedStateFromError(error: Error): Partial<State> {
    return { hasError: true, error }
  }

  componentDidCatch(error: Error, errorInfo: ErrorInfo) {
    console.error('ui crash', error, errorInfo.componentStack)
    this.setState({ errorInfo })
  }

  componentDidUpdate(prevProps: Props) {
    // Reset on navigation so a crashed page doesn't stay crashed after the user
    // clicks elsewhere in the nav.
    if (this.state.hasError && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ hasError: false, error: null, errorInfo: null, showDetails: false })
    }
  }

  private handleReload = () => {
    window.location.reload()
  }

  private handleHome = () => {
    window.location.assign('/')
  }

  private toggleDetails = () => {
    this.setState(s => ({ showDetails: !s.showDetails }))
  }

  render() {
    if (!this.state.hasError) return this.props.children
    const { error, errorInfo, showDetails } = this.state
    return (
      <Fallback
        error={error}
        errorInfo={errorInfo}
        showDetails={showDetails}
        inline={this.props.inline}
        onReload={this.handleReload}
        onHome={this.handleHome}
        onToggleDetails={this.toggleDetails}
      />
    )
  }
}
