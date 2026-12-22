import { Fragment } from 'react'
import { useTranslation } from 'react-i18next'
import { BINDERY_BASE, Book, MediaType } from '../../api/client'
import ClipboardManualFallback from '../../components/ClipboardManualFallback'
import MediaBadge from '../../components/MediaBadge'
import MoreMenu from '../../components/MoreMenu'
import Section from '../../components/Section'
import { formatBytes } from '../../util/format'
import FileNames from './FileNames'
import { baseName, FileRow, fileRows, groupRowsByFormat } from './fileRows'
import { actionBtnCls } from './styles'
import { useCopyField } from './useCopyField'

interface Props {
  book: Book
  pathCopy: ReturnType<typeof useCopyField>
  /** Offer Re-bind here, when there is no Metadata source section to hold it. */
  showRebind: boolean
  deletingFile: boolean
  deregistering: boolean
  deletingBook: boolean
  togglingExclude: boolean
  onFixMatch: (row: FileRow) => void
  onDeregister: (row: FileRow) => void
  onDelete: (target: { format?: 'ebook' | 'audiobook'; paths: string[]; singlePath?: string }) => void
  onRebind: () => void
  onRename: () => void
  /** Merge into another book (#1358). Absent for anyone but an admin, which hides the item. */
  onMerge?: () => void
  onToggleExclude: () => void
  onDeleteBook: () => void
}

export default function FileSection({
  book,
  pathCopy,
  showRebind,
  deletingFile,
  deregistering,
  deletingBook,
  togglingExclude,
  onFixMatch,
  onDeregister,
  onDelete,
  onRebind,
  onRename,
  onMerge,
  onToggleExclude,
  onDeleteBook,
}: Props) {
  const { t } = useTranslation()
  const mt: MediaType = book.mediaType || 'ebook'

  // Display truth is the file inventory, never the declared media type.
  const rows = fileRows(book)
  const groups = groupRowsByFormat(rows, mt)
  const hasAnyFile = rows.length > 0

  const groupIsUntyped = (g: { rows: FileRow[] }) => g.rows.some(r => r.legacyUntyped)
  // Format groups that hold at least one file, for the per-format deletes.
  const filledGroups = groups.filter(g => g.rows.length > 0)
  const mediaTypeName = (format: MediaType) =>
    format === 'audiobook' ? t('common.audiobook') : format === 'both' ? t('common.both') : t('common.ebook')

  // Download is per ROW, not per format group (#2408).
  //
  // It used to be per group, and that was the honest unit while ?format= was
  // all the endpoint could answer: the server resolved one path out of
  // ebook_file_path / audiobook_file_path, which are single columns, so a book
  // holding three epubs had exactly one reachable file and the other two could
  // not be named at all. A reporter with several ebooks on one book pressed
  // Download and always got the same one.
  //
  // The endpoint now takes ?path= and resolves it against book_files, so each
  // row can name itself. Three cases, and the fallbacks are not decoration:
  //
  //   tracked        ?path=, the exact row. The only case that can disambiguate
  //                  siblings, and the reason this exists.
  //   legacyUntyped  format-less. Its displayed format is a proxy the server
  //                  may contradict (it stats the path's shape), and it has no
  //                  book_files row for ?path= to resolve. Exact anyway,
  //                  because this row only exists when it is the book's ONLY
  //                  file.
  //   untracked      ?format=. A row read off the legacy per-format columns
  //                  with no book_files entry, so ?path= would 404. Exact
  //                  because that fallback yields at most one row per format.
  const downloadHref = (row: FileRow) => {
    const base = `${BINDERY_BASE}/api/v1/book/${book.id}/file`
    if (row.legacyUntyped) return base
    if (row.tracked) return `${base}?path=${encodeURIComponent(row.path)}`
    return `${base}?format=${row.format}`
  }

  return (
    <Section title={t('bookDetail.fileHeading')}>
      <div>
        <div className="grid grid-cols-[92px_1fr] gap-x-4 gap-y-3 text-sm items-center">
          {/* The declared media type is what search and monitoring hunt for.
              It is labelled as intent because the files below may disagree
              with it, and when they do the files are the truth. */}
          <span className="text-xs text-fg-muted">{t('bookDetail.wantedFormatLabel')}</span>
          <span className="w-fit">
            <MediaBadge type={mt} />
          </span>
        </div>

        {hasAnyFile ? (
          <div className="mt-4 space-y-4">
            {groups.map(group => (
              <div
                key={group.format}
                className="border border-slate-200 dark:border-zinc-800 rounded"
                data-testid={`file-group-${group.format}`}
              >
                {group.rows.length === 0 ? (
                  // A format the book wants but has no file for. The old
                  // format switcher carried this ("Not downloaded"); the
                  // list has to say it too or the missing half of a
                  // dual-format book simply vanishes.
                  <div className="px-3 py-2 flex flex-wrap items-center gap-2">
                    <MediaBadge type={group.format} />
                    <span className="text-xs text-fg-muted">
                      {t('bookDetail.formatNotOnDisk')}
                    </span>
                  </div>
                ) : (
                  <>
                    <div className="px-3 py-2 flex flex-wrap items-center gap-2 border-b border-slate-200 dark:border-zinc-800">
                      <MediaBadge type={group.format} />
                      <span className="text-xs text-fg-muted">
                        {t('bookDetail.fileCount', { count: group.rows.length })}
                      </span>
                      {/* No Download here: a group of three epubs has no
                          single file to hand back, which is exactly how
                          #2408 shipped. Each row carries its own. No Delete
                          either: deleting a format lives in the section's
                          More menu with every other delete, so one screen
                          has one place to delete from instead of four. */}
                    </div>

                    <ul>
                      {group.rows.map(row => (
                        <Fragment key={row.path}>
                        <li
                          className="px-3 py-2 flex items-center gap-2 min-w-0 border-t first:border-t-0 border-slate-100 dark:border-zinc-900"
                        >
                          <code
                            className="min-w-0 font-mono text-xs text-fg-muted break-all sm:truncate"
                            title={row.path}
                          >
                            {row.path}
                          </code>
                          {!!row.sizeBytes && (
                            <span className="shrink-0 text-xs text-fg-muted">
                              {formatBytes(row.sizeBytes)}
                            </span>
                          )}
                          <a
                            href={downloadHref(row)}
                            data-testid={`download-${row.path}`}
                            className={`ml-auto shrink-0 ${actionBtnCls}`}
                            title={t('bookDetail.downloadFileHint')}
                            // N links all reading "Download" are
                            // indistinguishable to a screen reader, same
                            // reasoning as the row MoreMenu below.
                            aria-label={t('bookDetail.downloadNamed', { name: baseName(row.path) })}
                          >
                            {t('bookDetail.download')}
                          </a>
                          <button
                            type="button"
                            onClick={() => pathCopy.copy(row.path)}
                            className="touch-target shrink-0 text-fg-muted hover:text-slate-700 dark:hover:text-zinc-200 text-xs border border-slate-300 dark:border-zinc-700 rounded px-1.5 py-0.5"
                            aria-label={t('bookDetail.copyPath')}
                          >
                            <span aria-hidden>⧉</span>{' '}
                            {pathCopy.status === 'copied' && pathCopy.copied === row.path
                              ? t('bookDetail.copied')
                              : t('bookDetail.copy')}
                          </button>
                          <MoreMenu
                            label={t('common.more', 'More')}
                            // Distinct name per row: N menus all announced
                            // as "More" are indistinguishable to a screen
                            // reader.
                            ariaLabel={t('bookDetail.rowMore', { name: baseName(row.path) })}
                            buttonClassName="shrink-0 text-xs border border-slate-300 dark:border-zinc-700 rounded px-1.5 py-0.5 text-fg-muted"
                            items={[
                              // Fix match is about one file (which book it
                              // belongs to), so it lives on the file's row
                              // only. Re-bind, about the book's metadata
                              // record, is in the Metadata source section.
                              {
                                label: t('bookDetail.fixMatch.button', 'Fix match'),
                                title: t('bookDetail.fixMatch.hint', 'Say which book this file really belongs to'),
                                disabled: deletingFile || deregistering || deletingBook,
                                onSelect: () => onFixMatch(row),
                              },
                              // With one file, deleting it is "Delete all
                              // files" in the section menu; listing it here
                              // too was a second place for the same action.
                              {
                                label: t('bookDetail.deregister.button'),
                                title: row.tracked
                                  ? t('bookDetail.deregister.hint')
                                  : t('bookDetail.deregister.untracked'),
                                disabled: !row.tracked || deletingFile || deregistering || deletingBook,
                                onSelect: () => onDeregister(row),
                              },
                              ...(rows.length > 1 ? [{
                                label: t('bookDetail.deleteThisFile', 'Delete this file'),
                                title: t('bookDetail.deleteThisFileHint', 'Permanently delete only this file from disk'),
                                danger: true,
                                disabled: !row.tracked || deletingFile || deregistering || deletingBook,
                                onSelect: () => onDelete({
                                  singlePath: row.path,
                                  paths: [row.path],
                                }),
                              }] : []),
                            ]}
                          />
                        </li>
                        {row.tracked && row.format === 'audiobook' && (
                          <FileNames bookId={book.id} row={row} />
                        )}
                        </Fragment>
                      ))}
                    </ul>
                  </>
                )}
              </div>
            ))}
          </div>
        ) : (
          <p className="mt-4 text-xs text-fg-muted">{t('bookDetail.noFile')}</p>
        )}

        {pathCopy.status === 'manual' && (
          <div className="mt-2">
            <ClipboardManualFallback text={pathCopy.manualText} />
          </div>
        )}

        <div
          className="mt-4 pt-4 border-t border-slate-200 dark:border-zinc-800 flex flex-wrap items-center gap-2"
          data-testid="file-section-actions"
        >
          {/* Re-bind changes which metadata record the book is, not which
              book a file belongs to, so it sits with the Metadata source
              below, whose sentence explains it. Here only when that section
              has nothing to show. */}
          {showRebind && (
            <button type="button" onClick={onRebind} className={actionBtnCls}>
              {t('bookDetail.rebind')}
            </button>
          )}
          {/* Exclude and Rename files are the rarely-reached ones; keeping
              them visible pushed the destructive action out to the row's far
              edge and made the whole row read as equally weighted. */}
          <MoreMenu
            label={t('common.more', 'More')}
            buttonClassName={actionBtnCls}
            items={[
              {
                label: togglingExclude
                  ? '…'
                  : book.excluded
                    ? t('bookDetail.unexclude')
                    : t('bookDetail.exclude'),
                title: book.excluded ? t('bookDetail.unexcludeHint') : t('bookDetail.excludeHint'),
                disabled: togglingExclude,
                onSelect: onToggleExclude,
              },
              {
                label: t('bookDetail.renameFiles.button', 'Rename files'),
                title: t('bookDetail.renameFiles.hint', 'Move this book’s files to match the current naming template'),
                disabled: !hasAnyFile || deletingFile || deregistering || deletingBook,
                onSelect: onRename,
              },
              // Folding this book into another is admin only and cannot be
              // undone, so it lives in the menu next to the other rare actions.
              ...(onMerge ? [{
                label: t('mergeBook.menuItem'),
                title: t('mergeBook.menuHint'),
                disabled: deletingFile || deregistering || deletingBook,
                onSelect: onMerge,
              }] : []),
              // Delete one format's files, where the book has files in more
              // than one format. ?format=-scoped so the sibling format
              // survives (the bare legacy row goes format-less, exact
              // because it is then the only file; see FileRow.legacyUntyped).
              ...(filledGroups.length > 1 ? filledGroups.map(group => ({
                label: t('bookDetail.deleteFormatFiles', { format: mediaTypeName(group.format), defaultValue: 'Delete {{format}} files' }),
                danger: true,
                disabled: deletingFile || deregistering || deletingBook,
                onSelect: () => onDelete({
                  format: groupIsUntyped(group) ? undefined : group.format,
                  paths: group.rows.map(r => r.path),
                }),
              })) : []),
              {
                // The only caller allowed to send a format-less DELETE.
                // Kept out of the per-group controls so the wide delete is
                // always a deliberate, separately-labelled choice.
                label: t('bookDetail.deleteAllFiles.button'),
                title: t('bookDetail.deleteAllFiles.hint'),
                disabled: !hasAnyFile || deletingFile || deregistering || deletingBook,
                onSelect: () => onDelete({ paths: rows.map(r => r.path) }),
              },
              {
                // Was a "Danger zone" section of its own: a heading, a
                // rose-tinted full-width card and the page's only solid red
                // button, for one action. AuthorDetailPage has always put the
                // equivalent Delete in this menu with danger styling, so the
                // two pages disagreed about what deleting a thing looks like
                // and the book page shouted.
                //
                // Nothing is hidden: the item is one click from where it
                // always was, it keeps its own confirm dialog, and unlike
                // every other item here it is NOT gated on hasAnyFile,
                // because a wanted book with no file is still a book you may
                // want to delete.
                label: t('bookDetail.deleteBook'),
                title: t('bookDetail.dangerBody'),
                danger: true,
                disabled: deletingBook || deletingFile,
                onSelect: onDeleteBook,
              },
            ]}
          />
        </div>

        {book.excluded && (
          <p className="mt-2 text-xs text-warning font-medium">
            {t('bookDetail.excludedFromSearches')}
          </p>
        )}
      </div>
    </Section>
  )
}
