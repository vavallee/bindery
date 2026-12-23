import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api } from '../../api/client'
import type { BatchImportItem, BatchImportResult, Book, ImportFolderBrowseResponse, MatchProposal, ScanItem } from '../../api/client'
import { btn, btnSize } from '../../components/buttons'
import { useFolderScan } from '../../components/useFolderScan'
import FolderImportRow from './FolderImportRow'
import { groupHeading, importChunks, resolved, targetKey, trackFolders, untickSharedTargets, type RowState } from './folderImport'
import { useMatchAll } from './useMatchAll'
import { errorText } from '../../util/errorText'

// FolderImportView is the Import page's "From a folder" view, the manual
// import wizard (#1236). It scans a folder with
// the recursive bulk-import scan (#1434), groups the discovered units by match
// confidence, and lets the user resolve each one before importing:
//   - confident: a preselected catalogue match, deselectable and overridable;
//   - ambiguous: a candidate picker over the returned catalogue candidates;
//   - none: a search box to bind the unit to an EXISTING catalogue book, plus
//     a metadata search that creates the book (and its author) when the library
//     has no row to bind to (#1719).
// Resolved units are imported (per-unit or in bulk) through the batch endpoint,
// which reports per-item success/failure.

const MATCH_ORDER: ScanItem['match'][] = ['confident', 'ambiguous', 'none']

// folderLabel shows the last path segment of a child folder; the full path is
// in the button's title and in the current folder line above the list.
function folderLabel(folder: string): string {
  const trimmed = folder.replace(/[\\/]+$/, '')
  const cut = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'))
  return cut >= 0 ? trimmed.slice(cut + 1) || trimmed : trimmed
}

export default function FolderImportView() {
  const { t } = useTranslation()
  const [rows, setRows] = useState<Record<string, RowState>>({})
  const [results, setResults] = useState<Record<string, BatchImportResult>>({})
  const [importingPaths, setImportingPaths] = useState<Set<string>>(() => new Set())
  const [importError, setImportError] = useState('')
  const [folderBrowser, setFolderBrowser] = useState<ImportFolderBrowseResponse | null>(null)
  const [browsing, setBrowsing] = useState(false)
  const [browseError, setBrowseError] = useState('')
  // onScanned lets a scan that ends after a resumed run apply its proposals.
  const onScanned = useRef<(scanned: ScanItem[]) => void>(() => {})

  const folderScan = useFolderScan(scanned => {
    setResults({})
    const init: Record<string, RowState> = {}
    for (const it of scanned) {
      const chosen = it.match === 'confident' && it.book ? it.book : null
      init[it.path] = { chosen, format: it.detectedFormat || '', selected: Boolean(chosen) && !it.alreadyImported }
    }
    setRows(init)
    onScanned.current(scanned)
  })
  const { path, setPath, scanning, items, truncated, showImported, error: scanError, toggleShowImported } = folderScan

  // A proposal starts ticked only when it is confident, the library offered
  // no candidates of its own, neither the file nor its book has a file there
  // already, and no other unrelated row would import into the same book.
  const applyProposals = (proposals: MatchProposal[], list: ScanItem[] = items ?? []) => {
    const byPath = new Map(list.map(it => [it.path, it]))
    setRows(prev => {
      const n = { ...prev }
      const added = new Set<string>()
      for (const p of proposals) {
        const it = byPath.get(p.path)
        const r = n[p.path]
        if (!it || !r || r.chosen || r.proposal || r.cleared) continue
        const autoTick = p.confident && it.match !== 'ambiguous' && !it.alreadyImported && !p.libraryHasFile
        n[p.path] = { ...r, proposal: p, chosen: p.libraryBook ?? null, selected: autoTick, autoTick }
        added.add(p.path)
      }
      untickSharedTargets(n, added, trackFolders(list))
      return n
    })
  }
  const matchAll = useMatchAll(applyProposals, t('manualImport.matchAllFailed', 'Matching failed'))

  useEffect(() => {
    onScanned.current = scanned => applyProposals(matchAll.proposals.current, scanned)
  })
  const resumeMatchAll = () => {
    const folder = matchAll.offer?.folder
    matchAll.resume()
    if (folder) folderScan.scanFolder(folder)
  }

  const unmatched = (items ?? []).filter(it => !it.alreadyImported && !resolved(rows[it.path]) && !results[it.path]?.accepted)
  const handleMatchAll = () => {
    setRows(prev => {
      const n = { ...prev }
      for (const it of unmatched) n[it.path] = { ...n[it.path], cleared: false }
      return n
    })
    void matchAll.start(path.trim(), unmatched.map(it => ({ path: it.path, asin: it.asin, title: it.parsedTitle, author: it.parsedAuthor })))
  }

  const browse = async (folder?: string) => {
    setBrowsing(true)
    setBrowseError('')
    try {
      setFolderBrowser(await api.listImportFolders(folder))
    } catch (e) {
      setBrowseError(errorText(e, t('manualImport.browseFailed', 'Could not list folders')))
    } finally {
      setBrowsing(false)
    }
  }

  const openBrowser = () => { void browse(path.trim() || undefined) }
  const closeBrowser = () => { setFolderBrowser(null); setBrowseError('') }
  const useFolder = () => {
    if (!folderBrowser?.path) return
    setPath(folderBrowser.path)
    setFolderBrowser(null)
  }

  // A scan attempt (fresh or re-triggered by the toggle) supersedes whatever
  // the last import attempt reported.
  const handleScan = () => { setImportError(''); matchAll.reset(); folderScan.scan() }
  const handleToggleShowImported = (checked: boolean) => { setImportError(''); matchAll.reset(); toggleShowImported(checked) }

  const patchRow = (unitPath: string, patch: Partial<RowState>) =>
    setRows(prev => ({ ...prev, [unitPath]: { ...prev[unitPath], ...patch } }))

  const pickBook = (unitPath: string, book: Book) =>
    patchRow(unitPath, { chosen: book, proposal: null, selected: true })

  const clearRow = (unitPath: string) =>
    patchRow(unitPath, { chosen: null, proposal: null, selected: false, cleared: true })

  // The other tracks in this row's folder that do not yet point at the row's
  // book: what "use this book for the other tracks" would change (#2935).
  const tracksByPath = useMemo(() => trackFolders(items ?? []), [items])
  const pendingSiblings = (unitPath: string): string[] => {
    const target = targetKey(rows[unitPath])
    if (!target) return []
    return (tracksByPath.get(unitPath) ?? [])
      .filter(p => p !== unitPath && targetKey(rows[p]) !== target && !results[p]?.accepted)
  }

  // Bind every other track in the folder to the same book, so a folder of an
  // audiobook's tracks is resolved with one pick instead of one per track. The
  // batch import then places them together as one audiobook. Already imported
  // tracks get the book but stay unchecked, as with Select all (#2480).
  const applyToSiblings = (unitPath: string) => {
    const source = rows[unitPath]
    if (!items || !resolved(source)) return
    const imported = new Set(items.filter(it => it.alreadyImported).map(it => it.path))
    const targets = pendingSiblings(unitPath)
    setRows(prev => {
      const n = { ...prev }
      for (const p of targets) n[p] = { ...n[p], chosen: source.chosen, proposal: source.proposal, selected: !imported.has(p) }
      return n
    })
  }

  const toggleSelected = (unitPath: string) =>
    setRows(prev => {
      const r = prev[unitPath]
      if (!r || !resolved(r)) return prev
      return { ...prev, [unitPath]: { ...r, selected: !r.selected } }
    })

  // A path is submittable when it has a chosen book, is selected, and hasn't
  // already been accepted by a prior import. A `none` unit the user never
  // resolved has chosen=null, so it is never submitted.
  const submittablePaths = useMemo(() => {
    if (!items) return []
    return items
      .map(it => it.path)
      .filter(p => {
        const r = rows[p]
        return resolved(r) && r.selected && !results[p]?.accepted
      })
  }, [items, rows, results])

  const submit = async (paths: string[]) => {
    const batch: BatchImportItem[] = []
    for (const p of paths) {
      const r = rows[p]
      if (!resolved(r) || !r.selected) continue
      if (results[p]?.accepted) continue
      if (r.chosen) {
        batch.push({ path: p, bookId: r.chosen.id, format: r.format || undefined })
      } else if (r.proposal) {
        const { foreignBookId, foreignAuthorId, authorName } = r.proposal
        // The server needs the format of a book it adds.
        const format = r.format || items?.find(it => it.path === p)?.detectedFormat
        batch.push({ path: p, format, proposal: { foreignBookId, foreignAuthorId, authorName } })
      }
    }
    if (batch.length === 0) return
    setImportError('')
    setImportingPaths(prev => { const n = new Set(prev); batch.forEach(b => n.add(b.path)); return n })
    try {
      for (const chunk of importChunks(batch)) {
        const res = await api.batchImport(chunk)
        setResults(prev => {
          const n = { ...prev }
          for (const r of res.results) n[r.path] = r
          return n
        })
        setImportingPaths(prev => { const n = new Set(prev); chunk.forEach(b => n.delete(b.path)); return n })
      }
    } catch (e) {
      setImportError(errorText(e, t('manualImport.importFailed', 'Import failed')))
    } finally {
      setImportingPaths(prev => { const n = new Set(prev); batch.forEach(b => n.delete(b.path)); return n })
    }
  }

  const allSelected = submittablePaths.length > 0 &&
    submittablePaths.every(p => rows[p]?.selected)

  const toggleSelectAll = () => {
    if (!items) return
    // Resolved, not-yet-imported units only — a `none` unit with no book can't
    // be selected. Already-imported units are deliberately left out of "select
    // all" too: they start unchecked so a bulk action can't silently re-import
    // them, and a bulk toggle re-including them here would defeat that (#2480).
    // A proposal that did not start ticked is only ever ticked by hand (#4200).
    const resolvable = items
      .filter(it => !it.alreadyImported)
      .map(it => it.path)
      .filter(p => resolved(rows[p]) && (!rows[p].proposal || rows[p].autoTick) && !results[p]?.accepted)
    const turnOn = !resolvable.every(p => rows[p]?.selected)
    setRows(prev => {
      const n = { ...prev }
      for (const p of resolvable) n[p] = { ...n[p], selected: turnOn }
      if (!turnOn) {
        for (const p of Object.keys(n)) n[p] = { ...n[p], selected: false }
      }
      return n
    })
  }

  const groups = useMemo(() => {
    const g: Record<ScanItem['match'], ScanItem[]> = { confident: [], ambiguous: [], none: [] }
    for (const it of items ?? []) g[it.match].push(it)
    return g
  }, [items])

  return (
    <div>
      <div className="flex items-center gap-3 mb-4">
        <p className="text-sm text-fg-muted">
          {t('manualImport.description', 'Scan a folder of files anywhere on disk, match each book to one already in your catalogue, and import it into your library. Matching is against your catalogue, so add the author first if they are not in Bindery yet. A file with no match can be added from a metadata search.')}
        </p>
        <label className="touch-target ml-auto flex items-center gap-1.5 text-xs text-fg-muted cursor-pointer select-none">
          <input
            type="checkbox"
            checked={showImported}
            onChange={e => handleToggleShowImported(e.target.checked)}
            disabled={scanning}
            className="rounded border-slate-400 dark:border-zinc-600"
          />
          {t('manualImport.showImported', 'Show already imported')}
        </label>
      </div>

      <div className="flex flex-col sm:flex-row gap-2 mb-6">
        <input
          type="text"
          value={path}
          onChange={e => setPath(e.target.value)}
          onKeyDown={e => { if (e.key === 'Enter') handleScan() }}
          placeholder={t('manualImport.pathPlaceholder', '/downloads/books')}
          aria-label={t('manualImport.pathLabel', 'Folder to scan')}
          className="flex-1 px-3 py-2 rounded-md border border-slate-300 dark:border-zinc-700 bg-white dark:bg-zinc-950 text-sm"
        />
        <button
          type="button"
          onClick={openBrowser}
          disabled={browsing}
          className={`${btn.secondary} ${btnSize.md}`}
        >
          {t('manualImport.browse', 'Browse folders')}
        </button>
        <button
          onClick={handleScan}
          disabled={scanning || !path.trim()}
          className={`${btn.primary} ${btnSize.md}`}
        >
          {scanning ? t('manualImport.scanning', 'Scanning…') : t('manualImport.scan', 'Scan folder')}
        </button>
      </div>

      {(folderBrowser || browseError) && (
        <section className="mb-6 max-w-2xl rounded-md border border-slate-200 dark:border-zinc-800 p-3" aria-label={t('manualImport.browseTitle', 'Choose a folder')}>
          <div className="mb-2 flex items-center gap-2">
            <h3 className="text-sm font-semibold">{t('manualImport.browseTitle', 'Choose a folder')}</h3>
            <div className="ml-auto flex gap-2">
              {folderBrowser?.path && !folderBrowser.parent && (
                <button type="button" onClick={() => void browse()} disabled={browsing} className={`${btn.secondary} ${btnSize.sm}`}>
                  {t('manualImport.browseRoots', 'All folders')}
                </button>
              )}
              {folderBrowser?.parent && (
                <button type="button" onClick={() => void browse(folderBrowser.parent)} disabled={browsing} className={`${btn.secondary} ${btnSize.sm}`}>
                  {t('manualImport.browseUp', 'Up one folder')}
                </button>
              )}
              {folderBrowser?.path && (
                <button type="button" onClick={useFolder} disabled={browsing} className={`${btn.primary} ${btnSize.sm}`}>
                  {t('manualImport.browseUse', 'Use this folder')}
                </button>
              )}
              <button type="button" onClick={closeBrowser} className={`${btn.secondary} ${btnSize.sm}`}>
                {t('manualImport.browseClose', 'Close')}
              </button>
            </div>
          </div>
          {folderBrowser?.path && (
            <p className="mb-2 break-all font-mono text-xs text-fg-muted">{folderBrowser.path}</p>
          )}
          {browseError && <p className="text-sm text-danger">{browseError}</p>}
          {folderBrowser && (
            folderBrowser.directories.length === 0
              ? <p className="text-sm text-fg-muted">{t('manualImport.browseEmpty', 'No subfolders here.')}</p>
              : <ul className="space-y-1">
                {folderBrowser.directories.map(folder => (
                  <li key={folder}>
                    <button type="button" title={folder} onClick={() => void browse(folder)} disabled={browsing} className="text-left text-sm text-progress hover:underline">
                      {folderBrowser.path ? folderLabel(folder) : folder}
                    </button>
                  </li>
                ))}
              </ul>
          )}
          {folderBrowser?.truncated && (
            <p className="mt-2 text-xs text-fg-muted">
              {t('manualImport.browseTruncated', 'This folder has more subfolders than can be listed; {{count}} are shown. Type the path to reach one that is not listed.', { count: folderBrowser.directories.length })}
            </p>
          )}
        </section>
      )}

      {matchAll.offer && (
        <div role="status" className="mb-4 flex flex-wrap items-center gap-2 text-sm">
          <span className="text-fg-muted">
            {t('manualImport.matchAllFound', { folder: matchAll.offer.folder ?? '', done: matchAll.offer.done, total: matchAll.offer.total, defaultValue: 'A Match all run for {{folder}} has looked up {{done}} of {{total}} rows.' })}
          </span>
          <button type="button" onClick={resumeMatchAll} className={`${btn.secondary} ${btnSize.sm}`}>
            {t('manualImport.matchAllResume', 'Resume')}
          </button>
          <button type="button" onClick={matchAll.discard} className={`${btn.secondary} ${btnSize.sm}`}>
            {matchAll.offer.status === 'running' ? t('manualImport.matchAllStop', 'Stop') : t('manualImport.matchAllDiscard', 'Discard')}
          </button>
        </div>
      )}
      {matchAll.error && <p role="alert" className="mb-4 text-sm text-danger">{matchAll.error}</p>}

      {scanError && (
        <p className="mb-4 text-sm text-danger">{scanError}</p>
      )}

      {truncated && (
        <p className="mb-3 text-xs text-warning">
          {t('manualImport.truncated', 'Showing the first 1000 units; narrow the folder to see the rest.')}
        </p>
      )}

      {/* With the filter on, an empty result can mean "everything here is
          already imported", so say that rather than claim the folder is empty
          (#2480). */}
      {items && items.length === 0 && (
        <p className="text-sm text-fg-muted">
          {showImported
            ? t('manualImport.empty', 'No book files or folders found here.')
            : t('manualImport.emptyHidesImported', 'Nothing new to import here. Files already in your library or already handed off to your import tool are hidden; tick Show already imported to list them.')}
        </p>
      )}

      {items && items.length > 0 && (
        <>
          {/* Select-all / bulk import bar */}
          <div className="sticky top-16 z-10 mb-4 flex flex-wrap items-center gap-3 rounded-md border border-slate-200 dark:border-zinc-800 bg-slate-100 dark:bg-zinc-900 px-3 py-2">
            <label className="inline-flex items-center gap-2 text-sm pointer-coarse:py-3">
              <input
                type="checkbox"
                checked={allSelected}
                onChange={toggleSelectAll}
                aria-label={t('manualImport.selectAll', 'Select all matched')}
              />
              {t('manualImport.selectAll', 'Select all matched')}
            </label>
            {matchAll.running ? (
              <>
                <span role="status" className="text-xs text-fg-muted">
                  {t('manualImport.matchAllProgress', { done: matchAll.status?.done ?? 0, total: matchAll.status?.total ?? unmatched.length, defaultValue: 'Looking up {{done}} of {{total}}…' })}
                </span>
                <button type="button" onClick={matchAll.stop} className={`${btn.secondary} ${btnSize.sm}`}>
                  {t('manualImport.matchAllStop', 'Stop')}
                </button>
              </>
            ) : unmatched.length > 0 && (
              <button
                type="button"
                onClick={handleMatchAll}
                disabled={importingPaths.size > 0}
                title={t('manualImport.matchAllHint', 'Suggests a match for each unresolved row, for you to check. Nothing is added until you import.')}
                className={`${btn.secondary} ${btnSize.md}`}
              >
                {t('manualImport.matchAll', 'Match all')}
              </button>
            )}
            <button
              onClick={() => submit(submittablePaths)}
              disabled={submittablePaths.length === 0 || importingPaths.size > 0}
              className={`${btn.primary} ${btnSize.md} ml-auto`}
            >
              {t('manualImport.importSelected', { count: submittablePaths.length, defaultValue: `Import ${submittablePaths.length} selected` })}
            </button>
          </div>

          {matchAll.status && !matchAll.running && (
            <p role="status" className="mb-4 text-sm text-fg-muted">
              {t('manualImport.matchAllDone', { found: matchAll.status.proposals.length, total: matchAll.status.total, defaultValue: 'Proposed a match for {{found}} of {{total}} rows. Check them before importing; nothing has been added yet.' })}
              {matchAll.status.failed > 0 && ` ${t('manualImport.matchAllLookupsFailed', { failed: matchAll.status.failed, defaultValue: 'Lookups failed for {{failed}}.' })}`}
              {matchAll.status.message && ` ${t('manualImport.matchAllStopped', { reason: matchAll.status.message, defaultValue: 'Stopped early: {{reason}}' })}`}
            </p>
          )}

          {importError && (
            <p className="mb-4 text-sm text-danger">{importError}</p>
          )}

          {MATCH_ORDER.map(match => {
            const group = groups[match]
            if (group.length === 0) return null
            return (
              <section key={match} className="mb-6">
                <h3 className="mb-2 text-sm font-semibold text-slate-700 dark:text-zinc-300">
                  {t(`manualImport.group.${match}`, groupHeading(match))} ({group.length})
                </h3>
                <div className="space-y-3">
                  {group.map(it => (
                    <FolderImportRow
                      key={it.path}
                      item={it}
                      row={rows[it.path]}
                      result={results[it.path]}
                      importing={importingPaths.has(it.path)}
                      onPick={b => pickBook(it.path, b)}
                      siblingCount={pendingSiblings(it.path).length}
                      onApplyToSiblings={() => applyToSiblings(it.path)}
                      onToggle={() => toggleSelected(it.path)}
                      onClear={() => clearRow(it.path)}
                      onFormat={f => patchRow(it.path, { format: f })}
                      onImport={() => submit([it.path])}
                    />
                  ))}
                </div>
              </section>
            )
          })}
        </>
      )}
    </div>
  )
}

