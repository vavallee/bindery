import { useEffect, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router'
import { useTranslation } from 'react-i18next'
import { api, HistoryEvent, MediaType } from '../api/client'
import CoverPlaceholder from '../components/CoverPlaceholder'
import BookRating from '../components/BookRating'
import MarkdownDescription from '../components/MarkdownDescription'
import Section from '../components/Section'
import Switch from '../components/Switch'
import { btn, btnSize } from '../components/buttons'
import { useIsAdmin } from '../auth/AuthContext'
import CalibreDeliveryChip from '../components/CalibreDeliveryChip'
import { useNoDownloadClient } from '../components/useNoDownloadClient'
import BookStatusPill from '../components/BookStatusPill'
import ClientAwareSearchButton from '../components/ClientAwareSearchButton'
import MergeBookModal from '../components/MergeBookModal'
import RebindModal from '../components/RebindModal'
import RenameFilesModal from '../components/RenameFilesModal'
import RejectImportDialog from '../components/RejectImportDialog'
import { useConfirmDialog } from '../components/useConfirmDialog'
import { formatPublishedDate } from '../util/calendarDate'
import { metadataRetrievedDate } from '../util/metadataSource'
import FixMatchModal from '../components/FixMatchModal'
import EditBookModal from '../components/EditBookModal'
import MetadataLinksMenu from '../components/MetadataLinksMenu'
import { languageName } from '../util/language'
import CoverImage from '../components/CoverImage'
import { DeleteBookDialog, DeleteFilesDialog, DeregisterFileDialog, RemoveSeriesDialog } from './bookDetail/BookDialogs'
import BookNavRow from './bookDetail/BookNavRow'
import DetailNotFound from '../components/DetailNotFound'
import FileSection from './bookDetail/FileSection'
import { FileRow } from './bookDetail/fileRows'
import HistorySection from './bookDetail/HistorySection'
import { bookIdentityRows } from './bookDetail/identityRows'
import MetadataSourceSection from './bookDetail/MetadataSourceSection'
import SearchRegion from './bookDetail/SearchRegion'
import SeriesSection from './bookDetail/SeriesSection'
import { actionBtnCls } from './bookDetail/styles'
import { useBookEdits } from './bookDetail/useBookEdits'
import { useBookFileActions } from './bookDetail/useBookFileActions'
import { useBookRecord } from './bookDetail/useBookRecord'
import { useBookSearch } from './bookDetail/useBookSearch'
import { useBookSeries } from './bookDetail/useBookSeries'
import { useCopyField } from './bookDetail/useCopyField'

// WantedPage and the tests import these from here.
export { FilteredResultsSection, SearchResultsSection } from './bookDetail/SearchResults'

function formatDuration(seconds?: number): string {
  if (!seconds || seconds <= 0) return ''
  const h = Math.floor(seconds / 3600)
  const m = Math.floor((seconds % 3600) / 60)
  if (h > 0) return `${h}h ${m}m`
  return `${m}m`
}

export default function BookDetailPage() {
  const { id } = useParams<{ id: string }>()
  // Remounts on every id change rather than trying to individually reset the
  // many book-scoped state variables below (search results, delete/
  // deregister/fix-match targets, series membership, ASIN draft, clipboard
  // flags, ...). A Previous/Next hop only changes the :id param — react-router
  // does not remount the element for that alone — and auditing every one of
  // those ~10 async handlers for staleness one by one would be easy to get
  // wrong; a full remount resets all of it at once and can't miss one.
  return <BookDetailPageInner key={id} />
}

function BookDetailPageInner() {
  const { t } = useTranslation()
  // The page has its own ConfirmDialog states; this one only asks before a
  // forced grab of a release Bindery already imported (#2289).
  const { confirm: forceConfirm, confirmDialog: forceConfirmDialog } = useConfirmDialog()
  const { id } = useParams<{ id: string }>()
  const navigate = useNavigate()
  const bookId = Number(id)

  const [showRebind, setShowRebind] = useState(false)
  const [showRename, setShowRename] = useState(false)
  const [showMerge, setShowMerge] = useState(false)
  // A merge navigates here from the book that was folded into this one and
  // leaves the sentence to show in the navigation state.
  const location = useLocation()
  const [mergeNotice] = useState(() => {
    const notice = (location.state as { mergeNotice?: unknown } | null)?.mergeNotice
    return typeof notice === 'string' ? notice : ''
  })
  const [showEdit, setShowEdit] = useState(false)
  const [showDeleteBook, setShowDeleteBook] = useState(false)
  // The file the Fix match modal will move, chosen per row: a mislabelled
  // book's "active" file was the wrong one to offer.
  const [fixMatchRow, setFixMatchRow] = useState<FileRow | null>(null)
  // The import whose Reject import confirmation is open (#3250).
  const [rejectTarget, setRejectTarget] = useState<HistoryEvent | null>(null)

  // The hooks below are called in the order their effects have to run.
  const pathCopy = useCopyField()
  // Separate from pathCopy so copying an id does not flip a file row's
  // button to "Copied" (#1707).
  const idCopy = useCopyField()
  const { book, setBook, events, setEvents, loading, error, setError, asinDraft, setAsinDraft, refreshAfterReject, reload } =
    useBookRecord(bookId)
  const {
    series, seriesBusy, removeSeries, setRemoveSeries, keptOut, reloadSeries,
    restoreSeries, makePrimarySeries, confirmRemoveSeries,
  } = useBookSeries(book, setError)
  // Series changes are admin only (#468): other users see the book's series
  // without the controls, and nothing to restore.
  const isAdmin = useIsAdmin()
  const noDownloadClient = useNoDownloadClient()
  const restorable = isAdmin ? keptOut.filter(e => e.seriesId > 0) : []
  const { saving, enriching, togglingExclude, uploadingCover, uploadCover, saveField, enrich, toggleExclude } =
    useBookEdits({ book, setBook, setAsinDraft, setError })
  const {
    searching, autoSearching, autoSearchNotice, setAutoSearchNotice, autoSearchStatus, results, filtered,
    filteredTotal, searchDebug, sourcesPhase, searchResultsRef, hasIndexers, grabbing, grabError, runSearch, runAutoSearch, grab,
  } = useBookSearch({ book, isAdmin, setBook, setEvents, setError, forceConfirm })
  const {
    deletingFile, deregistering, deletingBook, deleteTarget, setDeleteTarget, deregisterTarget,
    setDeregisterTarget, deleteFile, deregisterFile, deleteBook,
  } = useBookFileActions({ book, setBook, events, setEvents, setError })

  // Whether the author is monitored decides if the note under the Monitored
  // switch shows. The joined author on a book carries no monitored flag, so it
  // is read from the author record. A failed read shows no note.
  // Keyed by author id, so another author's answer is never shown while the
  // next one loads.
  const [unmonitoredAuthorId, setUnmonitoredAuthorId] = useState<number | null>(null)
  const bookAuthorId = book?.authorId
  useEffect(() => {
    if (!bookAuthorId) return
    let cancelled = false
    api.getAuthor(bookAuthorId)
      .then(a => { if (!cancelled) setUnmonitoredAuthorId(a.monitored ? null : bookAuthorId) })
      .catch(() => {})
    return () => { cancelled = true }
  }, [bookAuthorId])
  const authorUnmonitored = bookAuthorId != null && unmonitoredAuthorId === bookAuthorId

  const navRow = <BookNavRow bookId={bookId} />

  if (loading) {
    return (
      <div className="max-w-7xl">
        {navRow}
        <div className="text-fg-muted">{t('common.loading')}</div>
      </div>
    )
  }
  if (!book) {
    return (
      <div className="max-w-7xl">
        {navRow}
        <DetailNotFound kind="book" error={error} onRetry={reload} />
      </div>
    )
  }

  const mt: MediaType = book.mediaType || 'ebook'

  const identityRows = bookIdentityRows(book)
  const sourceLinks = identityRows.flatMap(row => row.link ? [row.link] : [])
  const retrieved = metadataRetrievedDate(book)

  const lang = languageName(book.language)
  const publishedDate = formatPublishedDate(book.releaseDate)

  // Mirrors models.Book.NeedsEbook/NeedsAudiobook, which is what
  // scheduler.SearchAndGrabBook feeds into neededFormats(): with no needed
  // format it returns before searching anything, so an automatic search button
  // here could only ever appear to do nothing. The interactive Search stays,
  // because picking a different release for a file you already own is a real
  // thing to want.
  const needsEbook = (mt === 'ebook' || mt === 'both') && !book.ebookFilePath
  const needsAudiobook = (mt === 'audiobook' || mt === 'both') && !book.audiobookFilePath
  const canAutoSearch = needsEbook || needsAudiobook

  const searchLabel = searching
    ? t('bookDetail.searching')
    : mt === 'audiobook'
      ? t('bookDetail.searchAudiobookIndexers')
      : mt === 'both'
        ? t('bookDetail.searchBothIndexers')
        : t('bookDetail.searchEbookIndexers')

  return (
    // One width shared with AuthorDetailPage. These two pages used to disagree
    // (7xl vs 4xl), so author → book collapsed the content by 384px and
    // left-aligned it mid-navigation.
    <div className="max-w-7xl">
      {forceConfirmDialog}
      {navRow}

      {/* ===== Header: cover + metadata ===== */}
      <div className="flex flex-col sm:flex-row gap-6">
        <div className="w-32 flex-shrink-0">
          <CoverImage src={book.imageUrl} alt={book.title} className="w-full rounded-lg"
            fallback={
              <CoverPlaceholder id={book.id} title={book.title} className="aspect-[2/3] rounded-lg" />
            }
          />
          <label className={`touch-target mt-2 block text-center text-xs text-accent-text hover:underline cursor-pointer has-[:focus-visible]:underline ${uploadingCover ? 'opacity-50 pointer-events-none' : ''}`}>
            {uploadingCover
              ? t('bookDetail.cover.uploading', 'Uploading…')
              : book.imageUrl ? t('bookDetail.cover.change', 'Change cover') : t('bookDetail.cover.upload', 'Upload cover')}
            <input
              type="file"
              accept="image/jpeg,image/png,image/webp,image/gif"
              className="sr-only"
              disabled={uploadingCover}
              onChange={e => { void uploadCover(e.target.files?.[0]); e.target.value = '' }}
            />
          </label>
        </div>
        <div className="min-w-0 flex-1">
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">
              <h2 className="text-2xl font-semibold text-slate-900 dark:text-white [overflow-wrap:anywhere]">{book.title}</h2>
              {book.author?.authorName && (
                <Link
                  to={`/author/${book.authorId}`}
                  className="text-sm text-accent-text hover:underline [overflow-wrap:anywhere]"
                >
                  {book.author.authorName}
                </Link>
              )}
            </div>
            {/* Edit belongs with the metadata it edits, not in the File card,
                which is about the bytes on disk. */}
            <button
              type="button"
              onClick={() => setShowEdit(true)}
              className={`${actionBtnCls} shrink-0`}
              title={t('bookDetail.edit.hint', 'Manually edit metadata; edited fields are locked against refresh')}
            >
              {t('bookDetail.edit.button', 'Edit')}
              {(book.lockedFields?.length ?? 0) > 0 && <span aria-hidden> 🔒</span>}
            </button>
          </div>

          <div className="flex flex-wrap items-center gap-2 mt-3 text-xs">
            <BookStatusPill status={book.status} monitored={book.monitored} files={book} showMonitoringTag={false} className="inline-flex items-center px-2 py-0.5 rounded font-medium" />
            {/* The badge only reports monitoring; changing it meant going back
                to the Books list and using the bulk action (#2417). The switch
                is labelled: unlabelled, it was "Monitored" only by inference
                from the author page. */}
            <Switch
              checked={book.monitored}
              onChange={() => saveField({ monitored: !book.monitored })}
              // The accessible name is the visible text, so "click Monitored"
              // works by voice (WCAG 2.5.3); aria-checked carries on or off.
              // The tooltip keeps saying what a click does.
              label={t('bookDetail.monitoredLabel', 'Monitored')}
              title={book.monitored ? t('common.unmonitor') : t('common.monitor')}
              disabled={saving}
              className="px-1"
            >
              {t('bookDetail.monitoredLabel', 'Monitored')}
            </Switch>
            {authorUnmonitored && !book.monitored && book.status === 'wanted' && (
              <span data-testid="book-unmonitored-author-note" className="basis-full text-fg-muted">
                {t('bookDetail.unmonitoredAuthorNote', 'Turning this on can search your indexers once, even though automatic searches are off for this author.')}
              </span>
            )}
            {book.excluded && (
              <span className="inline-flex items-center px-2 py-0.5 rounded font-medium bg-warning-marker/20 text-warning-strong">
                {t('bookDetail.excludedBadge')}
              </span>
            )}
            <CalibreDeliveryChip bookId={book.id} />
            {publishedDate && (
              <>
                <span aria-hidden className="text-fg-muted">·</span>
                <span className="text-fg-muted">
                  {t('bookDetail.publishedDate', { date: publishedDate })}
                </span>
              </>
            )}
            <span aria-hidden className="text-fg-muted">·</span>
            {lang ? (
              <span className="text-fg-muted">{lang}</span>
            ) : (
              <span
                className="inline-flex items-center px-2 py-0.5 rounded font-medium bg-warning-marker/20 text-warning-strong"
                title={t('bookDetail.languageUnknownHint')}
              >
                {t('bookDetail.languageUnknown')}
              </span>
            )}
            {book.averageRating && book.averageRating > 0 ? (
              <>
                <span aria-hidden className="text-fg-muted">·</span>
                <BookRating book={book} withCount className="text-fg-muted" />
              </>
            ) : null}
            {book.narrator && (
              <>
                <span aria-hidden className="text-fg-muted">·</span>
                <span className="text-fg-muted">
                  {t('bookDetail.narratedBy', { narrator: book.narrators && book.narrators.length > 0 ? book.narrators.join(', ') : book.narrator })}
                </span>
                {book.editionType && (
                  <span className="ml-1.5 px-1.5 py-0.5 rounded text-[10px] font-medium bg-slate-200 text-slate-700 dark:bg-zinc-700 dark:text-zinc-200">
                    {t(`editionType.${book.editionType}`, { defaultValue: book.editionType })}
                  </span>
                )}
              </>
            )}
            {book.durationSeconds ? (
              <>
                <span aria-hidden className="text-fg-muted">·</span>
                <span className="text-fg-muted">{formatDuration(book.durationSeconds)}</span>
              </>
            ) : null}
            {series.map(s => (
              <span key={s.id} className="contents">
                <span aria-hidden className="text-fg-muted">·</span>
                <span className="text-fg-muted">
                  {s.position
                    ? t('bookDetail.seriesPosition', {
                        series: s.title,
                        position: s.position,
                        defaultValue: '{{series}} #{{position}}',
                      })
                    : s.title}
                </span>
              </span>
            ))}
            {sourceLinks.length > 0 && (
              <>
                <span aria-hidden className="text-fg-muted">·</span>
                <MetadataLinksMenu links={sourceLinks} />
              </>
            )}
            {/* The server only sends this to an admin, for a book a BookOrbit
                import matched or created. */}
            {isAdmin && book.bookOrbitUrl && (
              <>
                <span aria-hidden className="text-fg-muted">·</span>
                <a
                  href={book.bookOrbitUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-accent-text hover:underline"
                  aria-label={t('bookDetail.openInBookOrbitLabel')}
                >
                  {t('bookDetail.openInBookOrbit')} <span aria-hidden>↗</span>
                </a>
              </>
            )}
          </div>

          {/* Genres were saved and editable but shown nowhere on the page. */}
          {book.genres && book.genres.length > 0 && (
            <ul className="flex flex-wrap gap-1.5 mt-2" aria-label={t('bookDetail.genresLabel', 'Genres')}>
              {book.genres.map(g => (
                <li key={g} className="px-2 py-0.5 rounded bg-slate-200 dark:bg-zinc-800 text-[11px] text-slate-700 dark:text-zinc-300">{g}</li>
              ))}
            </ul>
          )}

          {/* Clamped with show more/less, matching AuthorDetailPage. max-w-prose
              keeps the line length readable now the page runs to 7xl. */}
          {book.description && (
            <MarkdownDescription
              text={book.description}
              showMoreLabel={t('bookDetail.description.showMore', 'Show more')}
              showLessLabel={t('bookDetail.description.showLess', 'Show less')}
              className="mt-3 max-w-prose"
            />
          )}

          {/* Media type scopes what the indexer search looks for, so it sits
              with the search action — not in the File card, which is about the
              file(s) actually on disk. */}
          <div className="mt-4 flex flex-wrap items-center gap-3">
            <label htmlFor="book-media-type" className="text-xs text-fg-muted">
              {t('bookDetail.mediaTypeLabel')}
            </label>
            <select
              id="book-media-type"
              value={mt}
              onChange={e => saveField({ mediaType: e.target.value as MediaType })}
              disabled={saving}
              className="w-fit bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-2 py-1.5 text-sm disabled:opacity-50 pointer-coarse:min-h-11"
              title={t('bookDetail.mediaTypeHint')}
            >
              <option value="ebook">📖 {t('common.ebook')}</option>
              <option value="audiobook">🎧 {t('common.audiobook')}</option>
              <option value="both">📖🎧 {t('common.both')}</option>
            </select>
            <button
              onClick={runSearch}
              disabled={searching}
              aria-busy={searching}
              className={`${btn.primary} ${btnSize.md}`}
            >
              {searching ? (
                <span
                  data-testid="search-spinner"
                  aria-hidden
                  className="inline-block h-3.5 w-3.5 align-[-2px] animate-spin rounded-full border-2 border-current border-t-transparent"
                />
              ) : (
                <span aria-hidden>🔍</span>
              )}{' '}
              {searchLabel}
            </button>
            {canAutoSearch && (
              <ClientAwareSearchButton
                onClick={runAutoSearch}
                disabled={autoSearching}
                title={t('bookDetail.autoSearchHint')}
                activeClassName={btn.secondary}
                size="md"
              >
                <span aria-hidden>⚡</span>{' '}
                {autoSearching ? t('bookDetail.autoSearchStarting') : t('bookDetail.autoSearch')}
              </ClientAwareSearchButton>
            )}
            {canAutoSearch && (
              <p
                role="status"
                className={`text-sm ${autoSearchStatus?.ok === false ? 'text-danger' : 'text-success'}`}
              >
                {autoSearchStatus?.text}
              </p>
            )}
          </div>
        </div>
      </div>

      {error && (
        <div className="mt-6 px-3 py-2 bg-danger-subtle border border-danger-border rounded text-sm text-danger-strong">
          {error}
        </div>
      )}

      {mergeNotice && (
        <div role="status" className="mt-6 px-3 py-2 bg-success-subtle border border-success-border rounded text-sm text-success-strong">
          {mergeNotice}
        </div>
      )}

      {autoSearchNotice && (
        <div className="mt-6 px-3 py-2 bg-success-subtle border border-success-border rounded text-sm text-success-strong">
          {autoSearchNotice}
        </div>
      )}

      {/* ===== Series membership (#2525) =====
          Only when a book is in more than one series. With a single membership
          there is nothing to choose and nothing to correct, so the meta row
          above already says everything. */}
      {(series.length > 1 || restorable.length > 0) && (
        <SeriesSection
          series={series}
          restorable={restorable}
          isAdmin={isAdmin}
          seriesBusy={seriesBusy}
          onMakePrimary={makePrimarySeries}
          onRemove={setRemoveSeries}
          onRestore={restoreSeries}
        />
      )}

      {/* ===== File section ===== */}
      <FileSection
        book={book}
        pathCopy={pathCopy}
        showRebind={identityRows.length === 0}
        deletingFile={deletingFile}
        deregistering={deregistering}
        deletingBook={deletingBook}
        togglingExclude={togglingExclude}
        onFixMatch={setFixMatchRow}
        onDeregister={setDeregisterTarget}
        onDelete={setDeleteTarget}
        onRebind={() => setShowRebind(true)}
        onRename={() => setShowRename(true)}
        onMerge={isAdmin ? () => setShowMerge(true) : undefined}
        onToggleExclude={toggleExclude}
        onDeleteBook={() => setShowDeleteBook(true)}
      />

      {identityRows.length > 0 && (
        <MetadataSourceSection
          identityRows={identityRows}
          retrieved={retrieved}
          idCopy={idCopy}
          onRebind={() => setShowRebind(true)}
        />
      )}

      {/* ===== Audiobook ASIN / enrich (audiobook + dual-format only) ===== */}
      {(mt === 'audiobook' || mt === 'both') && (
        <Section title={t('bookDetail.audiobookHeading')}>
          <div>
            <div className="flex flex-col sm:flex-row sm:items-end gap-2">
              <div className="flex-1">
                <label htmlFor="book-asin" className="block text-xs text-fg-muted mb-1">
                  {t('bookDetail.asinLabel')}
                </label>
                <input
                  id="book-asin"
                  autoCapitalize="characters"
                  autoCorrect="off"
                  spellCheck={false}
                  value={asinDraft}
                  onChange={e => setAsinDraft(e.target.value.toUpperCase())}
                  placeholder={t('bookDetail.asinPlaceholder')}
                  className="w-full bg-slate-200 dark:bg-zinc-800 border border-slate-300 dark:border-zinc-700 rounded px-3 py-2 text-sm"
                />
              </div>
              <button
                type="button"
                onClick={() => saveField({ asin: asinDraft })}
                disabled={saving || asinDraft === (book.asin || '')}
                className={actionBtnCls}
              >
                {t('bookDetail.saveAsin')}
              </button>
              <button
                type="button"
                onClick={enrich}
                disabled={!book.asin || enriching}
                className="touch-target px-3 py-1.5 bg-indigo-600 hover:bg-indigo-500 text-white rounded text-sm font-medium disabled:opacity-40"
                title={book.asin ? t('bookDetail.enrichHint') : t('bookDetail.enrichHintNoAsin')}
                aria-describedby={book.asin ? undefined : 'book-enrich-no-asin'}
              >
                {enriching ? t('bookDetail.enriching') : t('bookDetail.enrich')}
              </button>
            </div>
            {/* Why Enrich is disabled. The title tooltip says it with a mouse;
                a disabled button gets no hover or tap on a touch screen, so
                there the reason is written out under the row. */}
            {!book.asin && (
              <p id="book-enrich-no-asin" className="hidden pointer-coarse:block mt-1 text-xs text-fg-muted">
                {t('bookDetail.enrichHintNoAsin')}
              </p>
            )}
          </div>
        </Section>
      )}

      {/* ===== Search results ===== */}
      <SearchRegion
        regionRef={searchResultsRef}
        results={results}
        filtered={filtered}
        filteredTotal={filteredTotal}
        searchDebug={searchDebug}
        sourcesPhase={sourcesPhase}
        hasIndexers={hasIndexers}
        grabbing={grabbing}
        grabError={grabError}
        bookMediaType={book.mediaType}
        noDownloadClient={noDownloadClient}
        onGrab={grab}
      />

      {/* ===== History section ===== */}
      {events.length > 0 && <HistorySection events={events} onReject={setRejectTarget} />}

      {showEdit && (
        <EditBookModal
          book={book}
          onClose={() => setShowEdit(false)}
          onSaved={updated => setBook(updated)}
          onSeriesSaved={reloadSeries}
          seriesExclusions={keptOut.length}
        />
      )}
      {showRebind && (
        <RebindModal
          book={book}
          onClose={() => setShowRebind(false)}
          onSuccess={updated => {
            setBook(updated)
            setShowRebind(false)
          }}
        />
      )}

      {showMerge && isAdmin && (
        <MergeBookModal
          book={book}
          onClose={() => setShowMerge(false)}
          onMerged={(winnerId, result) => {
            setShowMerge(false)
            navigate(`/book/${winnerId}`, {
              state: {
                mergeNotice: t('mergeBook.merged', {
                  loser: result.plan.loserTitle || book.title,
                  winner: result.plan.winnerTitle || result.book?.title || '',
                }),
              },
            })
          }}
        />
      )}

      {showRename && (
        <RenameFilesModal
          scope="book"
          id={book.id}
          label={book.title}
          onClose={() => setShowRename(false)}
          onApplied={() => api.getBook(bookId).then(setBook).catch(() => {})}
        />
      )}

      {fixMatchRow && (
        <FixMatchModal
          sourceBookId={book.id}
          path={fixMatchRow.path}
          format={fixMatchRow.format}
          onClose={() => setFixMatchRow(null)}
          onReassigned={targetId => {
            setFixMatchRow(null)
            navigate(`/book/${targetId}`)
          }}
        />
      )}

      {deleteTarget && (
        <DeleteFilesDialog
          target={deleteTarget}
          confirming={deletingFile}
          onConfirm={deleteFile}
          onClose={() => setDeleteTarget(null)}
        />
      )}

      {rejectTarget && book && (
        <RejectImportDialog
          event={rejectTarget}
          onClose={() => setRejectTarget(null)}
          onRejected={async summary => {
            setRejectTarget(null)
            setAutoSearchNotice(summary)
            await refreshAfterReject(book.id)
          }}
          onAlreadyRejected={async message => {
            setRejectTarget(null)
            setAutoSearchNotice(message)
            await refreshAfterReject(book.id)
          }}
        />
      )}

      {deregisterTarget && (
        <DeregisterFileDialog
          path={deregisterTarget.path}
          confirming={deregistering}
          onConfirm={deregisterFile}
          onClose={() => setDeregisterTarget(null)}
        />
      )}

      {removeSeries && (
        <RemoveSeriesDialog
          title={removeSeries.title}
          confirming={seriesBusy}
          onConfirm={confirmRemoveSeries}
          onClose={() => setRemoveSeries(null)}
        />
      )}

      {showDeleteBook && (
        <DeleteBookDialog
          bookTitle={book.title}
          confirming={deletingBook}
          onConfirm={deleteBook}
          onClose={() => setShowDeleteBook(false)}
        />
      )}
    </div>
  )
}
