import { Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router'
import { lazyWithReload } from '../util/lazyWithReload'
import { useTranslation } from 'react-i18next'
import { SettingsToastHost } from './settings/autoSave'
import { api, DownloadClient, Indexer, ProwlarrInstance } from '../api/client'
import SettingsSearch, { SettingsSearchPick } from './settings/SettingsSearch'
import { fieldForAnchor } from './settings/settingsFieldIndex'
import { useAuth } from '../auth/AuthContext'
import ProtocolMismatchWarning from '../components/ProtocolMismatchWarning'
import { BELOW_MD, useMediaQuery } from '../components/useMediaQuery'

// Decomposed from the former ~5100-line SettingsPage monolith (#547): each tab
// now lives in its own file under ./settings/. Tabs are React.lazy code-split
// (#773) so each tab's JS only downloads when the tab is first opened, keeping
// it out of the initial app bundle. The single <Suspense> boundary around the
// active tab shows a lightweight loading fallback while the chunk fetches.
// (The SettingsPage tests already await tab content via findBy* queries, so the
// async resolution is transparent to them.)
//
// Cross-tab state: the monolith fetched indexers, download clients, and
// Prowlarr instances eagerly on page mount (not on tab select). That fetch
// timing is preserved by owning those three lists here and passing them to the
// Indexers and Clients tabs. Everything else is genuinely tab-local and lives
// inside its own tab component.

// Each tab is a default export, so the import resolves directly. lazyWithReload
// reloads once if a tab chunk is gone after an upgrade, keyed by its path.
const GeneralTab = lazyWithReload(() => import('./settings/GeneralTab'), './settings/GeneralTab')
const NamingTab = lazyWithReload(() => import('./settings/NamingTab'), './settings/NamingTab')
const StorageTab = lazyWithReload(() => import('./settings/StorageTab'), './settings/StorageTab')
const SchedulesTab = lazyWithReload(() => import('./settings/SchedulesTab'), './settings/SchedulesTab')
const IndexersTab = lazyWithReload(() => import('./settings/IndexersTab'), './settings/IndexersTab')
const ClientsTab = lazyWithReload(() => import('./settings/ClientsTab'), './settings/ClientsTab')
const NotificationsTab = lazyWithReload(() => import('./settings/NotificationsTab'), './settings/NotificationsTab')
const QualityTab = lazyWithReload(() => import('./settings/QualityTab'), './settings/QualityTab')
const MetadataTab = lazyWithReload(() => import('./settings/MetadataTab'), './settings/MetadataTab')
const RootFoldersTab = lazyWithReload(() => import('./settings/RootFoldersTab'), './settings/RootFoldersTab')
const CalibreTab = lazyWithReload(() => import('./settings/CalibreTab'), './settings/CalibreTab')
const ABSTab = lazyWithReload(() => import('./settings/ABSTab'), './settings/ABSTab')
const MediaServersTab = lazyWithReload(() => import('./settings/MediaServersTab'), './settings/MediaServersTab')
const GrimmoryTab = lazyWithReload(() => import('./settings/GrimmoryTab'), './settings/GrimmoryTab')
const BookOrbitTab = lazyWithReload(() => import('./settings/BookOrbitTab'), './settings/BookOrbitTab')
const ApiKeysTab = lazyWithReload(() => import('./settings/ApiKeysTab'), './settings/ApiKeysTab')
const ImportTab = lazyWithReload(() => import('./settings/ImportTab'), './settings/ImportTab')
const BlocklistTab = lazyWithReload(() => import('./settings/BlocklistTab'), './settings/BlocklistTab')
const LogsTab = lazyWithReload(() => import('./settings/LogsTab'), './settings/LogsTab')
const AdvancedTab = lazyWithReload(() => import('./settings/AdvancedTab'), './settings/AdvancedTab')
const AboutTab = lazyWithReload(() => import('./settings/AboutTab'), './settings/AboutTab')

type Tab = 'naming' | 'storage' | 'schedules' | 'indexers' | 'clients' | 'notifications' | 'quality' | 'metadata' | 'general' | 'import' | 'rootfolders' | 'logs' | 'blocklist' | 'calibre' | 'abs' | 'bookorbit' | 'grimmory' | 'mediaservers' | 'api-keys' | 'advanced' | 'about'

// Classes added to a field for a moment after search or a deep link lands on it.
const HIGHLIGHT_CLASSES = ['ring-2', 'ring-accent-ring', 'ring-offset-2', 'dark:ring-offset-zinc-950', 'rounded-md']
const FIELD_CONTROL = 'input:not([type=hidden]):not(:disabled), select:not(:disabled), textarea:not(:disabled)'
const FOCUSABLE = 'input:not([type=hidden]):not(:disabled), select:not(:disabled), textarea:not(:disabled), button:not(:disabled)'

const ADMIN_TABS: Tab[] = ['naming', 'storage', 'schedules', 'indexers', 'clients', 'notifications', 'quality', 'metadata', 'import', 'rootfolders', 'logs', 'blocklist', 'calibre', 'abs', 'bookorbit', 'grimmory', 'mediaservers', 'api-keys', 'advanced']

// 'general' and 'about' are visible to every authenticated user — About is where
// the in-app update message and bug_report.yml ("check Settings → About") point
// users to read their exact version/commit.
const ALL_TABS: Tab[] = ['general', 'about', ...ADMIN_TABS]

// Allow deep-linking to a specific tab via ?tab=indexers (used by first-run
// onboarding guidance on the Authors/Books empty states). Anything missing or
// unknown is General.
function tabFromParam(param: string | null): Tab {
  return param && (ALL_TABS as string[]).includes(param) ? param as Tab : 'general'
}

// The admin tabs in their sidebar groups. The sidebar and the phone select
// both read this, so the two cannot drift apart.
type TabGroup = { key: 'sources' | 'library' | 'integrations' | 'system'; tabs: Tab[] }
const ADMIN_GROUPS: TabGroup[] = [
  { key: 'sources', tabs: ['indexers', 'clients'] },
  { key: 'library', tabs: ['quality', 'metadata', 'naming', 'rootfolders', 'storage'] },
  // Notifications used to sit under Sources next to Indexers and Download
  // Clients, which it is not: nothing comes in from it. A webhook, Discord or
  // Apprise target is an outbound connection to another service, so it
  // belongs here.
  { key: 'integrations', tabs: ['notifications', 'calibre', 'abs', 'bookorbit', 'grimmory', 'mediaservers', 'api-keys'] },
  // Advanced is last on purpose: it is the escape hatch for the rare keys,
  // not a place to start (#2311).
  { key: 'system', tabs: ['schedules', 'import', 'blocklist', 'logs', 'advanced'] },
]

// Tabs still marked as a preview carry a chip in the sidebar and a suffix in
// the phone select.
const PREVIEW_TABS: Tab[] = ['grimmory']

function SettingsNavLink({ tab, active, onSelect, label, badge }: { tab: Tab; active: Tab; onSelect: (t: Tab) => void; label: string; badge?: string }) {
  // The href keeps the other query params, as setTab does for a plain click,
  // so a link opened in a new tab lands where a click would have.
  const [searchParams] = useSearchParams()
  const params = new URLSearchParams(searchParams)
  params.set('tab', tab)
  return (
    <Link
      to={`?${params}`}
      onClick={e => {
        // A plain left click switches the tab through setTab, which decides
        // between push and replace and resets the scroll. A ctrl, cmd,
        // shift or middle click is left to the browser so the tab opens in a
        // new tab or window from the link's href.
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        onSelect(tab)
      }}
      aria-current={active === tab ? 'page' : undefined}
      className={`w-full text-left px-3 py-1.5 rounded-md text-sm transition-colors ${badge ? 'flex items-center gap-2 ' : 'block '}${
        active === tab
          ? 'bg-slate-200 dark:bg-zinc-800 text-slate-900 dark:text-white font-medium'
          : 'text-fg-muted hover:text-slate-900 dark:hover:text-white hover:bg-slate-100 dark:hover:bg-zinc-800/50'
      }`}
    >
      {badge ? (
        <>
          <span>{label}</span>
          <span className="text-[9px] px-1.5 py-0.5 rounded bg-warning-chip text-warning-strong font-medium leading-none">
            {badge}
          </span>
        </>
      ) : label}
    </Link>
  )
}

// Suspense fallback shown while a lazily-loaded tab chunk downloads. Mirrors the
// app's existing inline loading style (animated spinner + muted text in a
// dark:-aware palette).
function TabFallback({ label }: { label: string }) {
  return (
    <div className="flex items-center gap-2 py-8 text-sm text-fg-muted">
      <span
        className="h-4 w-4 animate-spin rounded-full border-2 border-slate-300 border-t-slate-600 dark:border-zinc-700 dark:border-t-zinc-400"
        aria-hidden="true"
      />
      <span>{label}</span>
    </div>
  )
}

export default function SettingsPage() {
  const { t } = useTranslation()
  const { isAdmin } = useAuth()
  const [searchParams, setSearchParams] = useSearchParams()
  const location = useLocation()
  const navigate = useNavigate()
  const tab = tabFromParam(searchParams.get('tab'))
  const narrow = useMediaQuery(BELOW_MD)

  // The active tab lives in the URL (?tab=…), so every Settings sub-tab is
  // deep-linkable and survives a refresh (e.g. /blocklist redirects to
  // /settings?tab=blocklist). Each change is a router navigation that pushes
  // a history entry: with a replace, Android back left Settings entirely
  // instead of returning to the previous tab. Going through the router (not
  // history.pushState) gives every tab its own location key, so scroll
  // restoration keeps tabs apart. Picking the tab already showing, and
  // corrections the user did not ask for, replace instead: neither should
  // be a back step.
  const setTab = useCallback((next: Tab, { replace = false }: { replace?: boolean } = {}) => {
    setSearchParams(prev => {
      const params = new URLSearchParams(prev)
      params.set('tab', next)
      return params
    }, { replace: replace || next === tab })
  }, [setSearchParams, tab])

  // Soft cross-tab navigation passed to tabs (e.g. General's "Manage in Root
  // Folders →", Import's "Configure … in General settings →") so those links
  // switch tabs in place via setTab instead of window.location.assign, which
  // would full-page-reload the SPA. Validates the incoming tab id against
  // ALL_TABS so a bad caller can't desync the UI.
  const navigateToTab = useCallback((next: string) => {
    if ((ALL_TABS as string[]).includes(next)) setTab(next as Tab)
  }, [setTab])

  // Labels for the grouped admin tabs. API Keys and Advanced use keys that do
  // not match their tab id.
  const tabLabel = (id: Tab): string => {
    switch (id) {
      case 'api-keys': return t('settings.tabs.apiKeys')
      case 'advanced': return t('settings.tabs.advanced', 'Advanced')
      default: return t(`settings.tabs.${id}`)
    }
  }

  // Eagerly fetched on page mount (cross-tab — see file header note).
  const [indexers, setIndexers] = useState<Indexer[]>([])
  const [clients, setClients] = useState<DownloadClient[]>([])
  const [prowlarrInstances, setProwlarrInstances] = useState<ProwlarrInstance[]>([])

  // All three lists are admin only on the server and only the admin tabs
  // read them, so a non admin never asks: each ask was a 403 logged to the
  // console. Keyed on isAdmin so an admin whose auth status resolves after
  // mount still loads them.
  useEffect(() => {
    if (!isAdmin) return
    api.listIndexers().then(setIndexers).catch(console.error)
    api.listDownloadClients().then(setClients).catch(console.error)
    api.listProwlarr().then(r => setProwlarrInstances(r ?? [])).catch(console.error)
  }, [isAdmin])

  useEffect(() => {
    document.title = `${t('nav.settings', 'Settings')} · Bindery`
    return () => { document.title = 'Bindery' }
  }, [t])

  // Settings search (#3059). The tab list is the same one the sidebar and the
  // phone select show, so a non admin never gets a result for a tab they
  // cannot open. Setting keys load on first use, and only for admins.
  const searchTabs = useMemo(() => {
    const ids: Tab[] = ['general', 'about', ...(isAdmin ? ADMIN_GROUPS.flatMap(g => g.tabs) : [])]
    return ids.map(id => ({ id, label: tabLabel(id) }))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAdmin, t])
  const [settingKeys, setSettingKeys] = useState<string[] | undefined>(undefined)
  const keysRequested = useRef(false)
  const loadSettingKeys = useCallback(() => {
    if (!isAdmin || keysRequested.current) return
    keysRequested.current = true
    api.listSettingDescriptors()
      .then(ds => setSettingKeys((ds ?? []).filter(d => d.state === 'active').map(d => d.key)))
      .catch(() => { keysRequested.current = false })
  }, [isAdmin])

  // After a search result is picked: switch tab, then scroll to the heading.
  // The tab chunk is lazy and some tabs render after a fetch, so wait for the
  // heading to appear instead of assuming it is there.
  const contentRef = useRef<HTMLDivElement>(null)
  const [pendingHeading, setPendingHeading] = useState<string | null>(null)
  // A tab like Logs fills in after it mounts (the log table loads), which
  // pushes a heading further down the page than the scroll that landed on it.
  // So after landing, scroll again when the content changes, for a short
  // window, until the person scrolls or presses something themselves.
  const stopSettle = useRef<(() => void) | null>(null)
  useEffect(() => () => stopSettle.current?.(), [])
  const settleOn = useCallback((root: HTMLElement, h: HTMLElement) => {
    stopSettle.current?.()
    const observer = new MutationObserver(() => h.scrollIntoView?.({ block: 'start' }))
    const events = ['wheel', 'touchmove', 'keydown', 'pointerdown'] as const
    let timer = 0
    const stop = () => {
      observer.disconnect()
      window.clearTimeout(timer)
      events.forEach(e => window.removeEventListener(e, stop))
      if (stopSettle.current === stop) stopSettle.current = null
    }
    observer.observe(root, { childList: true, subtree: true })
    events.forEach(e => window.addEventListener(e, stop, { passive: true }))
    timer = window.setTimeout(stop, 2000)
    stopSettle.current = stop
  }, [])
  useEffect(() => {
    const root = contentRef.current
    if (!pendingHeading || !root) return
    const find = () => Array.from(root.querySelectorAll<HTMLElement>('h3, h4'))
      .find(h => h.textContent?.trim() === pendingHeading)
    const land = (h: HTMLElement) => {
      h.tabIndex = -1
      h.scrollIntoView?.({ block: 'start' })
      h.focus({ preventScroll: true })
      settleOn(root, h)
      setPendingHeading(null)
    }
    const now = find()
    if (now) { land(now); return }
    const observer = new MutationObserver(() => {
      const h = find()
      if (h) { observer.disconnect(); land(h) }
    })
    observer.observe(root, { childList: true, subtree: true })
    const giveUp = window.setTimeout(() => { observer.disconnect(); setPendingHeading(null) }, 4000)
    return () => { observer.disconnect(); window.clearTimeout(giveUp) }
  }, [pendingHeading, tab, settleOn])

  // A field the page should scroll to and highlight once its tab has rendered.
  // The anchor is the setting key, which is also the element id the tab sets,
  // so /settings?tab=metadata#metadata.primary_provider is a stable link.
  const [pendingAnchor, setPendingAnchor] = useState<string | null>(null)
  const highlightTimer = useRef<number | undefined>(undefined)
  const highlighted = useRef<HTMLElement | null>(null)
  const clearHighlight = useCallback(() => {
    window.clearTimeout(highlightTimer.current)
    highlighted.current?.classList.remove(...HIGHLIGHT_CLASSES)
    highlighted.current = null
  }, [])
  useEffect(() => clearHighlight, [clearHighlight])
  useEffect(() => {
    const root = contentRef.current
    if (!pendingAnchor || !root) return
    const find = () => root.querySelector<HTMLElement>(`[id="${pendingAnchor.replace(/["\\]/g, '')}"]`)
    const land = (el: HTMLElement) => {
      el.scrollIntoView?.({ block: 'center' })
      // Take the ring off the previous field first, so two quick picks never
      // leave one behind. Not tied to this effect's cleanup: landing resets
      // pendingAnchor, which re-runs the effect, and the ring must still go.
      clearHighlight()
      el.classList.add(...HIGHLIGHT_CLASSES)
      highlighted.current = el
      highlightTimer.current = window.setTimeout(clearHighlight, 2500)
      // A field control beats a button that happens to sit before it, such as
      // the token chips above a naming template: the text field is what a deep
      // link is for now that it has no Save button to land on (#4074).
      const control = el.matches(FOCUSABLE) ? el : (el.querySelector<HTMLElement>(FIELD_CONTROL) ?? el.querySelector<HTMLElement>(FOCUSABLE))
      control?.focus({ preventScroll: true })
      setPendingAnchor(null)
    }
    const now = find()
    if (now) { land(now); return }
    const observer = new MutationObserver(() => {
      const el = find()
      if (el) { observer.disconnect(); land(el) }
    })
    observer.observe(root, { childList: true, subtree: true })
    const giveUp = window.setTimeout(() => { observer.disconnect(); setPendingAnchor(null) }, 4000)
    return () => { observer.disconnect(); window.clearTimeout(giveUp) }
  }, [pendingAnchor, tab, clearHighlight])

  // A URL hash that names a field opens its tab and lands on it. A non admin
  // gets nothing for a field their tab list hides, and an unknown hash is left
  // to the browser. The field decides the tab: a stale or wrong ?tab= is
  // corrected and the hash kept, so the link stays shareable.
  useEffect(() => {
    const anchor = decodeURIComponent(location.hash.replace(/^#/, ''))
    const field = anchor ? fieldForAnchor(anchor) : undefined
    if (!field || (!isAdmin && (field.adminOnly || ADMIN_TABS.includes(field.tab)))) return
    if (field.tab !== tab) {
      const params = new URLSearchParams(searchParams)
      params.set('tab', field.tab)
      navigate({ pathname: location.pathname, search: `?${params}`, hash: location.hash }, { replace: true })
    }
    setPendingAnchor(field.key)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [location.hash, location.key, isAdmin])

  const onSearchPick = useCallback((pick: SettingsSearchPick) => {
    if (pick.anchor) {
      // Put the anchor in the URL so the position can be copied and shared.
      const params = new URLSearchParams(searchParams)
      params.set('tab', pick.tab)
      navigate({ pathname: location.pathname, search: `?${params}`, hash: `#${pick.anchor}` })
      return
    }
    setTab(pick.tab)
    setPendingHeading(pick.heading ?? null)
  }, [setTab, navigate, location.pathname, searchParams])

  // A non admin on an admin tab link renders General straight away instead of
  // mounting the admin tab for the one render before the redirect below lands,
  // which would start that tab's admin only fetches.
  const shownTab: Tab = !isAdmin && ADMIN_TABS.includes(tab) ? 'general' : tab

  const renderTab = () => {
    switch (shownTab) {
      case 'general': return <GeneralTab onNavigate={navigateToTab} />
      case 'naming': return <NamingTab onNavigate={navigateToTab} />
      case 'storage': return <StorageTab onNavigate={navigateToTab} />
      case 'schedules': return <SchedulesTab onNavigate={navigateToTab} />
      case 'indexers': return (
        <>
          <ProtocolMismatchWarning indexers={indexers} clients={clients} onNavigate={navigateToTab} />
          <IndexersTab indexers={indexers} setIndexers={setIndexers} prowlarrInstances={prowlarrInstances} setProwlarrInstances={setProwlarrInstances} />
        </>
      )
      case 'clients': return (
        <>
          <ProtocolMismatchWarning indexers={indexers} clients={clients} onNavigate={navigateToTab} />
          <ClientsTab clients={clients} setClients={setClients} />
        </>
      )
      case 'notifications': return <NotificationsTab />
      case 'quality': return <QualityTab />
      case 'metadata': return <MetadataTab />
      case 'rootfolders': return <RootFoldersTab />
      case 'calibre': return <CalibreTab />
      case 'abs': return <ABSTab />
      case 'bookorbit': return <BookOrbitTab />
      case 'grimmory': return <GrimmoryTab />
      case 'mediaservers': return <MediaServersTab />
      case 'import': return <ImportTab onNavigate={navigateToTab} />
      case 'blocklist': return <BlocklistTab />
      case 'logs': return <LogsTab />
      case 'api-keys': return <ApiKeysTab />
      case 'advanced': return <AdvancedTab />
      case 'about': return <AboutTab />
    }
  }

  // Redirect non-admins back to the general tab if they somehow navigate to an
  // admin-only tab (e.g. via direct link or stale state).
  useEffect(() => {
    if (!isAdmin && ADMIN_TABS.includes(tab)) {
      setTab('general', { replace: true })
    }
  }, [isAdmin, tab, setTab])

  return (
    <div>
      <h2 className="text-2xl font-bold mb-6">{t('settings.title')}</h2>

      <SettingsSearch tabs={searchTabs} isAdmin={isAdmin} settingKeys={settingKeys} onPick={onSearchPick} onActivate={loadSettingKeys} />

      <div className="flex flex-col md:flex-row gap-4 md:gap-8 items-stretch md:items-start">
        {narrow ? (
          // Below md the sidebar stacked above the content, so tapping a tab
          // changed something a screen further down and the tap looked like
          // it did nothing. A select keeps the choice to one line.
          <select
            value={tab}
            onChange={e => setTab(e.target.value as Tab)}
            aria-label={t('settings.sectionLabel')}
            className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm pointer-coarse:min-h-11"
          >
            <option value="general">{t('settings.tabs.general')}</option>
            <option value="about">{t('settings.tabs.about', 'About')}</option>
            {isAdmin && ADMIN_GROUPS.map(group => (
              <optgroup key={group.key} label={t(`settings.groups.${group.key}`)}>
                {group.tabs.map(id => (
                  <option key={id} value={id}>
                    {PREVIEW_TABS.includes(id)
                      ? t('settings.tabWithPreview', { tab: tabLabel(id) })
                      : tabLabel(id)}
                  </option>
                ))}
              </optgroup>
            ))}
          </select>
        ) : (
          <nav aria-label={t('settings.title')} className="w-full md:w-44 flex-shrink-0 space-y-0.5">
            <SettingsNavLink tab="general" active={tab} onSelect={setTab} label={t('settings.tabs.general')} />
            <SettingsNavLink tab="about" active={tab} onSelect={setTab} label={t('settings.tabs.about', 'About')} />

            {isAdmin && ADMIN_GROUPS.map((group, i) => (
              <div key={group.key} className={`${i === 0 ? 'pt-4' : 'pt-3'} pb-0.5`}>
                <p className="text-[10px] font-semibold uppercase tracking-wider text-fg-muted px-3 mb-1">{t(`settings.groups.${group.key}`)}</p>
                {group.tabs.map(id => (
                  <SettingsNavLink
                    key={id}
                    tab={id}
                    active={tab}
                    onSelect={setTab}
                    label={tabLabel(id)}
                    badge={PREVIEW_TABS.includes(id) ? t('settings.previewBadge') : undefined}
                  />
                ))}
              </div>
            ))}
          </nav>
        )}

        {/* Tab content */}
        <div ref={contentRef} className="flex-1 min-w-0">
          <SettingsToastHost />
          <Suspense fallback={<TabFallback label={t('settings.loadingTab')} />}>
            {renderTab()}
          </Suspense>
        </div>
      </div>
    </div>
  )
}
