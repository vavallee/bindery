import { BrowserRouter, Routes, Route, NavLink, Link, Navigate, useLocation, useParams } from 'react-router'
import { Fragment, Suspense, useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from './api/client'
import { AuthProvider, useAuth } from './auth/AuthContext'
import AuthGuard from './auth/AuthGuard'
import PublicOnlyRoute from './auth/PublicOnlyRoute'
import AccountMenu from './components/AccountMenu'
import ErrorBoundary from './components/ErrorBoundary'
import OfflineNotice from './components/OfflineNotice'
import LibrarySearch from './components/LibrarySearch'
import SkipLink, { MAIN_CONTENT_ID } from './components/SkipLink'
import Logo from './components/Logo'
import NavTabs from './components/NavTabs'
import { ModalHistoryProvider } from './components/useModal'
import { activeGroup, isEntryActive, matchesPath, navGroupsFor, type NavItem } from './components/navGroups'
import { useHiddenNavKeys } from './components/navVisibility'
import SetupBanner from './components/SetupBanner'
import VersionBadge from './components/VersionBadge'
import WhatsNewToast from './components/WhatsNewToast'
import { useUnmatchedCount } from './components/useUnmatchedCount'
import { useFailedQueueCount } from './components/useFailedQueueCount'
import { REQUESTS_CHANGED_EVENT } from './pages/requests/requestLabels'
import { useTheme, useAccent } from './theme'
import ScrollRestoration from './components/ScrollRestoration'
import { lazyWithReload } from './util/lazyWithReload'
import { primaryFill } from './components/buttons'

// Route-scoped error boundary: a render crash in one page shows an inline error
// inside the content area (the nav/header stay usable) instead of bubbling to
// the root boundary, which would blank the whole app. Keyed on the path so
// navigating to another page clears the error without a reload.
function RoutedErrorBoundary({ children }: { children: ReactNode }) {
  const location = useLocation()
  return (
    <ErrorBoundary inline resetKey={location.pathname}>
      {children}
    </ErrorBoundary>
  )
}

const LoginPage = lazyWithReload(() => import('./pages/LoginPage'), './pages/LoginPage')
const SetupPage = lazyWithReload(() => import('./pages/SetupPage'), './pages/SetupPage')
const DashboardPage = lazyWithReload(() => import('./pages/DashboardPage'), './pages/DashboardPage')
const AuthorsPage = lazyWithReload(() => import('./pages/AuthorsPage'), './pages/AuthorsPage')
import RequireRecordId from './components/RequireRecordId'
const AuthorDetailPage = lazyWithReload(() => import('./pages/AuthorDetailPage'), './pages/AuthorDetailPage')
const BooksPage = lazyWithReload(() => import('./pages/BooksPage'), './pages/BooksPage')
const BookDetailPage = lazyWithReload(() => import('./pages/BookDetailPage'), './pages/BookDetailPage')
const DuplicatesPage = lazyWithReload(() => import('./pages/DuplicatesPage'), './pages/DuplicatesPage')
const WantedPage = lazyWithReload(() => import('./pages/WantedPage'), './pages/WantedPage')
const QueuePage = lazyWithReload(() => import('./pages/QueuePage'), './pages/QueuePage')
const ImportPage = lazyWithReload(() => import('./pages/import/ImportPage'), './pages/import/ImportPage')
const SettingsPage = lazyWithReload(() => import('./pages/SettingsPage'), './pages/SettingsPage')
const UsersPage = lazyWithReload(() => import('./pages/UsersPage'), './pages/UsersPage')
const HistoryPage = lazyWithReload(() => import('./pages/HistoryPage'), './pages/HistoryPage')
const SeriesPage = lazyWithReload(() => import('./pages/SeriesPage'), './pages/SeriesPage')
const CalendarPage = lazyWithReload(() => import('./pages/CalendarPage'), './pages/CalendarPage')
const DiscoverPage = lazyWithReload(() => import('./pages/DiscoverPage'), './pages/DiscoverPage')
const SearchPage = lazyWithReload(() => import('./pages/SearchPage'), './pages/SearchPage')
const RequesterLibraryPage = lazyWithReload(() => import('./pages/requests/RequesterLibraryPage'), './pages/requests/RequesterLibraryPage')
const RequestSearchPage = lazyWithReload(() => import('./pages/requests/RequestSearchPage'), './pages/requests/RequestSearchPage')
const MyRequestsPage = lazyWithReload(() => import('./pages/requests/MyRequestsPage'), './pages/requests/MyRequestsPage')
const RequestsPage = lazyWithReload(() => import('./pages/requests/RequestsPage'), './pages/requests/RequestsPage')

// The admin nav badge: pending requests, read once on load and again after
// each approve or decline. No polling.
function usePendingRequestCount(enabled: boolean): number {
  const [count, setCount] = useState(0)
  useEffect(() => {
    if (!enabled) return
    let cancelled = false
    const load = () => {
      api.pendingRequestCount()
        .then(r => { if (!cancelled) setCount(r.count) })
        .catch(() => { /* the badge is a hint; leave it as it was */ })
    }
    load()
    window.addEventListener(REQUESTS_CHANGED_EVENT, load)
    return () => {
      cancelled = true
      window.removeEventListener(REQUESTS_CHANGED_EVENT, load)
    }
  }, [enabled])
  return enabled ? count : 0
}

function PageLoadingFallback() {
  const { t } = useTranslation()

  return (
    <div className="py-10 text-center text-sm text-fg-muted">
      {t('common.loading')}
    </div>
  )
}

// Settings addresses its tabs with ?tab=, but /settings/indexers is the shape
// people type and paste. It matched no route, and with the catch-all below it
// would now render "not found" for a URL that plainly means something. Redirect
// it to the canonical query form instead. SettingsPage validates the value
// against ALL_TABS, so an unknown tab lands on General rather than breaking.
function SettingsTabRedirect() {
  const { tab } = useParams<{ tab: string }>()
  return <Navigate to={`/settings?tab=${encodeURIComponent(tab ?? '')}`} replace />
}

// /authors is an alias for "/" (see the route). The query string goes along,
// so a link like /authors?sort=books-desc keeps its sort, search and page.
function AuthorsAliasRedirect() {
  const { search } = useLocation()
  return <Navigate to={{ pathname: '/', search }} replace />
}

// Catch-all. Without it an unrouted path rendered the header and nav around an
// empty <main>, which reads as a broken app rather than a wrong address. That is
// the failure /authors used to have (see the comment on its alias below).
function NotFoundPage() {
  const { t } = useTranslation()
  const location = useLocation()

  return (
    <div className="py-16 text-center">
      <p className="text-lg font-semibold text-slate-800 dark:text-zinc-200">
        {t('notFound.title', 'Page not found')}
      </p>
      <p className="mt-2 text-sm text-fg-muted">
        {t('notFound.body', 'There is nothing at {{path}}.', { path: location.pathname })}
      </p>
      <Link
        to="/"
        className={`inline-block mt-6 px-4 py-2 rounded ${primaryFill} text-sm font-medium`}
      >
        {t('notFound.home', 'Go to Authors')}
      </Link>
    </div>
  )
}

function Shell() {
  useTheme() // ensures dark class is applied on every mount, not only when Settings is visited
  useAccent() // likewise for the accent preset's data-accent attribute
  const { t } = useTranslation()
  const [version, setVersion] = useState('')
  const [latestVersion, setLatestVersion] = useState<string | undefined>(undefined)
  const [menuOpen, setMenuOpen] = useState(false)
  const menuButtonRef = useRef<HTMLButtonElement>(null)
  // Escape closes the menu and puts focus back on its button, like MoreMenu
  // and the other popovers (#4661). A control inside that used Escape itself
  // (the search box clearing its text) calls preventDefault, and that press
  // leaves the menu open. While a dialog is open, Escape is the dialog's: this
  // listener was added before useModal's, so it would otherwise run first,
  // close the menu too and pull focus out of the dialog.
  useEffect(() => {
    if (!menuOpen) return
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented) return
      if (document.querySelector('[aria-modal="true"], dialog[open]')) return
      setMenuOpen(false)
      menuButtonRef.current?.focus()
    }
    document.addEventListener('keydown', onKeyDown)
    return () => document.removeEventListener('keydown', onKeyDown)
  }, [menuOpen])
  const { status, logout, isAdmin, isRequester } = useAuth()
  const signedIn = !!status?.authenticated && status.mode !== 'disabled'
  // Books the library scan could not match, on the Import nav entry (admins
  // only; the count comes from an admin only route).
  const unmatched = useUnmatchedCount(isAdmin)
  // The optional entries this browser hides (Settings > General). Their pages
  // stay reachable by URL.
  const hiddenNav = useHiddenNavKeys()
  const navEntries = navGroupsFor(isAdmin, isRequester, hiddenNav)
  const pendingRequests = usePendingRequestCount(isAdmin)
  // Every role but requester has the queue; under tenancy the server counts
  // a user's own downloads only.
  const failedDownloads = useFailedQueueCount(isAdmin || (signedIn && !isRequester))
  const { pathname } = useLocation()
  // The group whose tab strip belongs above the current page, if any.
  const tabGroup = activeGroup(pathname, navEntries)

  useEffect(() => {
    // /system/status is closed to requesters, and only admins see the version.
    if (isRequester) return
    api.status().then(s => {
      setVersion(s.version)
      setLatestVersion(s.latestVersion)
    }).catch(() => {})
  }, [isRequester])

  // Both count badges survive the regrouping: Import is still a top level link
  // and keeps its own, and the admin pending count rides the Activity entry as
  // well as the Requests tab inside it.
  const navLabel = (item: NavItem) => (
    <>
      {t(`nav.${item.key}`)}
      {item.key === 'import' && unmatched > 0 && (
        <span
          className="ml-1.5 inline-flex min-w-[1.25rem] items-center justify-center rounded-full bg-warning-chip px-1.5 text-[11px] font-semibold text-warning-strong"
        >
          <span aria-hidden="true">{unmatched > 999 ? '999+' : unmatched}</span>
          <span className="sr-only">{t('nav.importUnmatched', { count: unmatched, defaultValue: '{{count}} books need a decision' })}</span>
        </span>
      )}
      {/* Failed downloads ride Activity and the Queue tab, in the danger
          vocabulary: they need a retry or a removal, and they are the most
          urgent thing the nav can report. */}
      {(item.key === 'queue' || item.key === 'activity') && failedDownloads > 0 && (
        <span
          className="ml-1.5 inline-flex min-w-[1.25rem] items-center justify-center rounded-full bg-danger-chip px-1.5 text-[11px] font-semibold text-danger-strong"
        >
          <span aria-hidden="true">{failedDownloads > 999 ? '999+' : failedDownloads}</span>
          <span className="sr-only">{t('nav.queueFailed', { count: failedDownloads, defaultValue: '{{count}} failed downloads' })}</span>
        </span>
      )}
      {(item.key === 'requests' || item.key === 'activity') && pendingRequests > 0 && (
        <span className="ml-1.5 px-1.5 py-0.5 rounded-full bg-warning-fill text-on-fill text-[10px] font-semibold">
          <span aria-hidden="true">{pendingRequests}</span>
          <span className="sr-only">{t('nav.requestsPending', { count: pendingRequests })}</span>
        </span>
      )}
    </>
  )

  const linkClass = ({ isActive }: { isActive: boolean }) =>
    `px-2.5 py-2 rounded-md text-sm font-medium whitespace-nowrap transition-colors ${
      isActive ? 'bg-slate-200 dark:bg-zinc-800 text-slate-900 dark:text-white' : 'text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-200/50 dark:hover:bg-zinc-800/50'
    }`

  const mobileLinkClass = ({ isActive }: { isActive: boolean }) =>
    `block px-4 py-3 text-sm font-medium transition-colors focus-visible:-outline-offset-2 border-b border-slate-200/50 dark:border-zinc-800/50 ${
      isActive ? 'bg-slate-200 dark:bg-zinc-800 text-slate-900 dark:text-white' : 'text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-200/50 dark:hover:bg-zinc-800/50'
    }`

  return (
    <div className="min-h-screen bg-slate-50 dark:bg-zinc-950 text-slate-900 dark:text-zinc-100">
      <SkipLink />
      <header className="border-b border-slate-200 dark:border-zinc-800 sticky top-0 z-40 pt-safe bg-slate-50 dark:bg-zinc-950">
        <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8">
          <div className="flex items-center justify-between gap-4 h-16">
            <Link to="/" className="flex items-center gap-2 flex-shrink-0 group" onClick={() => setMenuOpen(false)}>
              <Logo alt="" className="w-14 h-14 rounded-full transition-transform group-hover:scale-105" />
              <h1 className="text-lg font-bold tracking-tight">Bindery</h1>
            </Link>

            {/* A group link goes to its first member and stays lit on every
                member, so the bar shows where you are without listing ten
                pages. Plain Link plus a computed class: NavLink only knows
                about its own path. */}
            <nav className="hidden xl:flex gap-1">
              {navEntries.map(item => (
                <Link key={item.to} to={item.to} className={linkClass({ isActive: isEntryActive(pathname, item) })}>
                  {navLabel(item)}
                </Link>
              ))}
            </nav>

            <div className="flex items-center gap-2 flex-shrink-0">
              {!isRequester && <LibrarySearch className="hidden lg:block w-40" />}
              {/* One search box. Indexer search is a row in its results
                  ("Search indexers for …"); the magnifier icon that sat
                  beside it had the same glyph and a different scope. */}
              {isAdmin && (
                <NavLink
                  to="/users"
                  className={({ isActive }) =>
                    `hidden lg:block p-2 rounded-md transition-colors ${
                      isActive ? 'bg-slate-200 dark:bg-zinc-800 text-slate-900 dark:text-white' : 'text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-200/50 dark:hover:bg-zinc-800/50'
                    }`
                  }
                  title={t('nav.users')}
                >
                  <svg className="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24" strokeWidth={2}>
                    <path strokeLinecap="round" strokeLinejoin="round" d="M15 19.128a9.38 9.38 0 0 0 2.625.372 9.337 9.337 0 0 0 4.121-.952 4.125 4.125 0 0 0-7.533-2.493M15 19.128v-.003c0-1.113-.285-2.16-.786-3.07M15 19.128v.106A12.318 12.318 0 0 1 8.624 21c-2.331 0-4.512-.645-6.374-1.766l-.001-.109a6.375 6.375 0 0 1 11.964-3.07M12 6.375a3.375 3.375 0 1 1-6.75 0 3.375 3.375 0 0 1 6.75 0Zm8.25 2.25a2.625 2.625 0 1 1-5.25 0 2.625 2.625 0 0 1 5.25 0Z" />
                  </svg>
                </NavLink>
              )}
              {!isRequester && <NavLink
                to="/settings"
                className={({ isActive }) =>
                  `hidden lg:block p-2 rounded-md transition-colors ${
                    isActive ? 'bg-slate-200 dark:bg-zinc-800 text-slate-900 dark:text-white' : 'text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-200/50 dark:hover:bg-zinc-800/50'
                  }`
                }
                title={t('nav.settings')}
              >
                <svg className="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24" strokeWidth={2}>
                  <path strokeLinecap="round" strokeLinejoin="round" d="M9.594 3.94c.09-.542.56-.94 1.11-.94h2.593c.55 0 1.02.398 1.11.94l.213 1.281c.063.374.313.686.645.87.074.04.147.083.22.127.325.196.72.257 1.075.124l1.217-.456a1.125 1.125 0 0 1 1.37.49l1.296 2.247a1.125 1.125 0 0 1-.26 1.431l-1.003.827c-.293.241-.438.613-.43.992a7.723 7.723 0 0 1 0 .255c-.008.378.137.75.43.991l1.004.827c.424.35.534.955.26 1.43l-1.298 2.248a1.125 1.125 0 0 1-1.369.491l-1.217-.456c-.355-.133-.75-.072-1.076.124a6.47 6.47 0 0 1-.22.128c-.331.183-.581.495-.644.869l-.213 1.281c-.09.543-.56.941-1.11.941h-2.594c-.55 0-1.019-.398-1.11-.94l-.213-1.281c-.062-.374-.312-.686-.644-.87a6.52 6.52 0 0 1-.22-.127c-.325-.196-.72-.257-1.076-.124l-1.217.456a1.125 1.125 0 0 1-1.369-.49l-1.297-2.247a1.125 1.125 0 0 1 .26-1.431l1.004-.827c.292-.24.437-.613.43-.991a6.932 6.932 0 0 1 0-.255c.007-.38-.138-.751-.43-.992l-1.004-.827a1.125 1.125 0 0 1-.26-1.43l1.297-2.247a1.125 1.125 0 0 1 1.37-.491l1.216.456c.356.133.751.072 1.076-.124.072-.044.146-.086.22-.128.332-.183.582-.495.644-.869l.214-1.28Z" />
                  <path strokeLinecap="round" strokeLinejoin="round" d="M15 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z" />
                </svg>
              </NavLink>}
              {(signedIn || (isAdmin && version)) && (
                <AccountMenu
                  className="hidden lg:block"
                  username={signedIn ? status?.username : undefined}
                  version={isAdmin && version ? version : undefined}
                  latestVersion={latestVersion}
                  onSignOut={signedIn ? logout : undefined}
                />
              )}
              <button
                ref={menuButtonRef}
                onClick={() => setMenuOpen(open => !open)}
                className="xl:hidden p-2 rounded-md text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-200 dark:hover:bg-zinc-800 transition-colors"
                aria-label={t('nav.toggleMenu', 'Toggle menu')}
                aria-expanded={menuOpen}
                aria-controls={menuOpen ? 'mobile-menu' : undefined}
              >
                {menuOpen ? (
                  <svg className="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                    <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M6 18L18 6M6 6l12 12" />
                  </svg>
                ) : (
                  <svg className="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24">
                    <path strokeLinecap="round" strokeLinejoin="round" strokeWidth={2} d="M4 6h16M4 12h16M4 18h16" />
                  </svg>
                )}
              </button>
            </div>
          </div>
        </div>

        {menuOpen && (
          // The header is sticky, so a menu taller than the screen (the admin
          // one runs to about 840px) could never scroll into view with the
          // page. Cap it at the viewport below the 4rem header row, its 1px
          // border and the header's top safe area inset, and scroll it on its
          // own.
          <div
            id="mobile-menu"
            className="xl:hidden border-t border-slate-200 dark:border-zinc-800 max-h-[calc(100dvh-4rem-1px-env(safe-area-inset-top))] overflow-y-auto overscroll-contain"
          >
            {/* From lg up the search, the icons and the account menu stay in
                the header row, so the menu only carries the nav links. */}
            {!isRequester && <div className="lg:hidden px-4 py-3 border-b border-slate-200/50 dark:border-zinc-800/50">
              <LibrarySearch className="w-full" onNavigate={() => setMenuOpen(false)} />
            </div>}
            {/* The menu keeps every page reachable: a group heads its own
                block and its members are listed indented beneath it. */}
            <nav>
              {navEntries.map(item => (
                <Fragment key={item.to}>
                  <Link
                    to={item.to}
                    className={mobileLinkClass({ isActive: isEntryActive(pathname, item) })}
                    onClick={() => setMenuOpen(false)}
                  >
                    {navLabel(item)}
                  </Link>
                  {item.children?.map(child => (
                    <Link
                      key={child.to}
                      to={child.to}
                      className={`pl-8 ${mobileLinkClass({ isActive: matchesPath(pathname, child) })}`}
                      onClick={() => setMenuOpen(false)}
                    >
                      {navLabel(child)}
                    </Link>
                  ))}
                </Fragment>
              ))}
              {!isRequester && <NavLink
                to="/search"
                className={args => `lg:hidden ${mobileLinkClass(args)}`}
                onClick={() => setMenuOpen(false)}
              >
                {t('nav.search')}
              </NavLink>}
              {isAdmin && (
                <NavLink
                  to="/users"
                  className={args => `lg:hidden ${mobileLinkClass(args)}`}
                  onClick={() => setMenuOpen(false)}
                >
                  {t('nav.users')}
                </NavLink>
              )}
              {!isRequester && <NavLink
                to="/settings"
                className={args => `lg:hidden ${mobileLinkClass(args)}`}
                onClick={() => setMenuOpen(false)}
              >
                {t('nav.settings')}
              </NavLink>}
            </nav>
            <div className="lg:hidden flex items-center justify-between gap-3 px-4 py-2 border-t border-slate-200 dark:border-zinc-800">
              {signedIn && status?.username && (
                <span className="text-xs text-fg-muted truncate">{t('login.signedInAs')} {status.username}</span>
              )}
              {isAdmin && version && (
                <VersionBadge version={version} latestVersion={latestVersion} />
              )}
              {signedIn && (
                <button
                  onClick={logout}
                  className="touch-target text-xs text-fg-muted hover:text-slate-900 dark:hover:text-white transition-colors"
                >
                  {t('login.signOut')}
                </button>
              )}
            </div>
          </div>
        )}
      </header>

      {isAdmin && <SetupBanner />}
      <WhatsNewToast version={version} />
      <OfflineNotice />

      <main id={MAIN_CONTENT_ID} tabIndex={-1} className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 py-6 focus:outline-hidden">
        {tabGroup && <NavTabs group={tabGroup} renderLabel={navLabel} />}
        <Suspense fallback={<PageLoadingFallback />}>
          <RoutedErrorBoundary>
          {isRequester ? (
          <Routes>
            <Route path="/" element={<RequesterLibraryPage />} />
            <Route path="/request" element={<RequestSearchPage />} />
            <Route path="/my-requests" element={<MyRequestsPage />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
          ) : (
          <Routes>
            <Route path="/" element={<AuthorsPage />} />
            {/* Authors has always been served from "/" because it was the first
                page that existed; every nav entry added since (/books, /import,
                /settings, ...) got a real path. "/authors" therefore matched
                nothing, and with no catch-all route it rendered the chrome
                around an empty <main> — a blank page rather than a 404. Alias it
                to the canonical "/" the same way /blocklist aliases into
                settings, so a guessed or bookmarked URL lands somewhere. */}
            <Route path="/authors" element={<AuthorsAliasRedirect />} />
            {/* The Activity nav group's own address, so the group label and
                the URL agree when someone types it. */}
            <Route path="/activity" element={<Navigate to="/wanted" replace />} />
            <Route path="/author/:id" element={<RequireRecordId kind="author"><AuthorDetailPage /></RequireRecordId>} />
            <Route path="/dashboard" element={<DashboardPage />} />
            <Route path="/books" element={<BooksPage />} />
            <Route path="/books/duplicates" element={<DuplicatesPage />} />
            <Route path="/book/:id" element={<RequireRecordId kind="book"><BookDetailPage /></RequireRecordId>} />
            <Route path="/wanted" element={<WantedPage />} />
            <Route path="/queue" element={<QueuePage />} />
            <Route path="/import" element={<ImportPage />} />
            <Route path="/history" element={<HistoryPage />} />
            <Route path="/series" element={<SeriesPage />} />
            <Route path="/calendar" element={<CalendarPage />} />
            <Route path="/discover" element={<DiscoverPage />} />
            <Route path="/search" element={<SearchPage />} />
            <Route path="/blocklist" element={<Navigate to="/settings?tab=blocklist" replace />} />
            <Route path="/settings" element={<SettingsPage />} />
            <Route path="/settings/:tab" element={<SettingsTabRedirect />} />
            {isAdmin && <Route path="/users" element={<UsersPage />} />}
            {isAdmin && <Route path="/requests" element={<RequestsPage />} />}
            <Route path="*" element={<NotFoundPage />} />
          </Routes>
          )}
          </RoutedErrorBoundary>
        </Suspense>
      </main>

      <footer className="border-t border-slate-200 dark:border-zinc-800 mt-8">
        <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 py-4 flex items-center justify-center gap-2">
          {isAdmin && (
            <a
              href="https://github.com/vavallee/bindery"
              target="_blank"
              rel="noopener noreferrer"
              className="flex items-center gap-2 text-fg-muted hover:text-slate-700 dark:hover:text-zinc-300 transition-colors text-xs"
            >
              <svg className="w-4 h-4" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
                <path d="M12 2C6.477 2 2 6.484 2 12.017c0 4.425 2.865 8.18 6.839 9.504.5.092.682-.217.682-.483 0-.237-.008-.868-.013-1.703-2.782.605-3.369-1.343-3.369-1.343-.454-1.158-1.11-1.466-1.11-1.466-.908-.62.069-.608.069-.608 1.003.07 1.531 1.032 1.531 1.032.892 1.53 2.341 1.088 2.91.832.092-.647.35-1.088.636-1.338-2.22-.253-4.555-1.113-4.555-4.951 0-1.093.39-1.988 1.029-2.688-.103-.253-.446-1.272.098-2.65 0 0 .84-.27 2.75 1.026A9.564 9.564 0 0112 6.844c.85.004 1.705.115 2.504.337 1.909-1.296 2.747-1.027 2.747-1.027.546 1.379.202 2.398.1 2.651.64.7 1.028 1.595 1.028 2.688 0 3.848-2.339 4.695-4.566 4.943.359.309.678.92.678 1.855 0 1.338-.012 2.419-.012 2.747 0 .268.18.58.688.482A10.019 10.019 0 0022 12.017C22 6.484 17.522 2 12 2z" />
              </svg>
              vavallee/bindery
            </a>
          )}
        </div>
      </footer>
    </div>
  )
}

// Read the path prefix injected by the backend at serve time. Empty string
// means the app is mounted at the root (default / existing behaviour).
const binderyBase: string =
  (window as unknown as { __BINDERY_BASE__?: string }).__BINDERY_BASE__ ?? ''

function App() {
  return (
    <BrowserRouter basename={binderyBase}>
      <ScrollRestoration />
      {/* Modals get their back button behaviour from this (#3052). */}
      <ModalHistoryProvider>
        <AuthProvider>
          <Suspense fallback={<PageLoadingFallback />}>
            <Routes>
              <Route
                path="/login"
                element={
                  <PublicOnlyRoute mode="login">
                    <LoginPage />
                  </PublicOnlyRoute>
                }
              />
              <Route
                path="/setup"
                element={
                  <PublicOnlyRoute mode="setup">
                    <SetupPage />
                  </PublicOnlyRoute>
                }
              />
              <Route
                path="/*"
                element={
                  <AuthGuard>
                    <Shell />
                  </AuthGuard>
                }
              />
            </Routes>
          </Suspense>
        </AuthProvider>
      </ModalHistoryProvider>
    </BrowserRouter>
  )
}

export default App
