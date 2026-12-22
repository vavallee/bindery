import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useAutoSave } from './useAutoSave'
import FieldValue from './FieldValue'
import { fieldValueId } from './fieldValueId'
import { api, RootFolder } from '../../api/client'
import { inputCls } from './formStyles'
import { isAbsolutePathOrEmpty } from './fieldRules'
import { formatBytesZero } from '../../util/format'
import { primaryFill } from '../../components/buttons'
import { errorText } from '../../util/errorText'

const DEFAULT_ROOT_FOLDER_KEY = 'library.defaultRootFolderId'
const DEFAULT_AUDIOBOOK_ROOT_FOLDER_KEY = 'library.defaultAudiobookRootFolderId'

export default function RootFoldersTab() {
  const { t } = useTranslation()
  const autoSave = useAutoSave()
  const [rootFolders, setRootFolders] = useState<RootFolder[]>([])
  const [newFolderPath, setNewFolderPath] = useState('')
  const [folderError, setFolderError] = useState('')
  // The default root folder ids are stored as settings (empty = fall back to
  // the BINDERY_LIBRARY_DIR / BINDERY_AUDIOBOOK_DIR env defaults). The importer
  // reads them at import time (internal/importer/scanner.go) to decide where
  // authors without an explicit root folder land, so this tab owns the only UI
  // for choosing them. Ebooks and audiobooks have separate defaults (#2166) for
  // the same reason they have separate per-author columns (#421).
  const [defaultRootFolderId, setDefaultRootFolderId] = useState('')
  const [defaultAudiobookRootFolderId, setDefaultAudiobookRootFolderId] = useState('')

  useEffect(() => {
    api.listRootFolders().then(setRootFolders).catch(console.error)
    api.listSettings()
      .then(list => {
        const found = list.find(s => s.key === DEFAULT_ROOT_FOLDER_KEY)
        if (found) setDefaultRootFolderId(found.value)
        const foundAudiobook = list.find(s => s.key === DEFAULT_AUDIOBOOK_ROOT_FOLDER_KEY)
        if (foundAudiobook) setDefaultAudiobookRootFolderId(foundAudiobook.value)
      })
      .catch(console.error)
  }, [])

  const setDefault = async (value: string) => {
    const previous = defaultRootFolderId
    setDefaultRootFolderId(value)
    try {
      await autoSave('library.defaultRootFolderId', () => api.setSetting(DEFAULT_ROOT_FOLDER_KEY, value), { rethrow: true, previous, next: value, revert: to => setDefaultRootFolderId(to ?? '') })
    } catch (err) {
      console.error(err)
    }
  }

  const setAudiobookDefault = async (value: string) => {
    const previous = defaultAudiobookRootFolderId
    setDefaultAudiobookRootFolderId(value)
    try {
      await autoSave('library.defaultAudiobookRootFolderId', () => api.setSetting(DEFAULT_AUDIOBOOK_ROOT_FOLDER_KEY, value), { rethrow: true, previous, next: value, revert: to => setDefaultAudiobookRootFolderId(to ?? '') })
    } catch (err) {
      console.error(err)
    }
  }

  const badgeCls = 'ml-2 align-middle text-[10px] px-1.5 py-0.5 rounded bg-success-chip text-success font-medium'

  return (
    <div>
      <div className="flex justify-between items-center mb-4">
        <h3 className="text-lg font-semibold">{t('settings.rootfolders.heading')}</h3>
      </div>
      <p className="text-sm text-fg-muted mb-4">
        {t('settings.rootfolders.description')} (<code className="font-mono bg-slate-200 dark:bg-zinc-800 px-1 rounded text-xs">BINDERY_LIBRARY_DIR</code>).
      </p>

      {rootFolders.length > 0 && (
        <div className="space-y-2 mb-6">
          {rootFolders.map(rf => {
            const isDefault = defaultRootFolderId === String(rf.id)
            const isAudiobookDefault = defaultAudiobookRootFolderId === String(rf.id)
            return (
              <div key={rf.id} className="flex items-center justify-between p-4 border border-slate-200 dark:border-zinc-800 rounded-lg bg-slate-100 dark:bg-zinc-900">
                <div className="min-w-0">
                  <p className="font-mono text-sm truncate">
                    {rf.path}
                    {isDefault && (
                      <span className={badgeCls}>
                        {t('settings.rootfolders.defaultBadge')}
                      </span>
                    )}
                    {isAudiobookDefault && (
                      <span className={badgeCls}>
                        {t('settings.rootfolders.audiobookDefaultBadge')}
                      </span>
                    )}
                  </p>
                  <p className="text-xs text-fg-muted mt-0.5">{t('settings.rootfolders.free', { size: formatBytesZero(rf.freeSpace) })}</p>
                </div>
                <button
                  onClick={async () => {
                    await api.deleteRootFolder(rf.id)
                    setRootFolders(rootFolders.filter(f => f.id !== rf.id))
                    // Don't leave a default pointing at a now-deleted folder; the
                    // importer would otherwise silently fall back to the env default
                    // with no indication the setting is stale.
                    if (defaultRootFolderId === String(rf.id)) {
                      await setDefault('')
                    }
                    if (defaultAudiobookRootFolderId === String(rf.id)) {
                      await setAudiobookDefault('')
                    }
                  }}
                  className="touch-target ml-4 px-3 py-1 text-xs text-danger hover:bg-danger-subtle rounded border border-danger-border flex-shrink-0"
                >
                  {t('common.remove')}
                </button>
              </div>
            )
          })}
        </div>
      )}

      {rootFolders.length > 0 && (
        <div id="library.defaultRootFolderId" className="mb-6">
          <label htmlFor="default-root-folder" className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
            {t('settings.rootfolders.defaultLabel')}
          </label>
          <FieldValue for="default-root-folder" value={rootFolders.find(rf => String(rf.id) === defaultRootFolderId)?.path ?? t('settings.rootfolders.defaultUnset')} />
          <p className="text-xs text-fg-muted mb-2">{t('settings.rootfolders.defaultHint')}</p>
          <select
            id="default-root-folder"
            aria-describedby={fieldValueId('default-root-folder')}
            value={defaultRootFolderId}
            onChange={e => setDefault(e.target.value)}
            className={inputCls + ' max-w-md pointer-coarse:min-h-11'}
          >
            <option value="">{t('settings.rootfolders.defaultUnset')}</option>
            {rootFolders.map(rf => (
              <option key={rf.id} value={String(rf.id)}>{rf.path}</option>
            ))}
          </select>
        </div>
      )}

      {rootFolders.length > 0 && (
        <div id="library.defaultAudiobookRootFolderId" className="mb-6">
          <label htmlFor="default-audiobook-root-folder" className="block text-sm font-medium text-slate-800 dark:text-zinc-200 mb-1">
            {t('settings.rootfolders.audiobookDefaultLabel')}
          </label>
          <FieldValue for="default-audiobook-root-folder" value={rootFolders.find(rf => String(rf.id) === defaultAudiobookRootFolderId)?.path ?? t('settings.rootfolders.audiobookDefaultUnset')} />
          <p className="text-xs text-fg-muted mb-2">{t('settings.rootfolders.audiobookDefaultHint')}</p>
          <select
            id="default-audiobook-root-folder"
            aria-describedby={fieldValueId('default-audiobook-root-folder')}
            value={defaultAudiobookRootFolderId}
            onChange={e => setAudiobookDefault(e.target.value)}
            className={inputCls + ' max-w-md pointer-coarse:min-h-11'}
          >
            <option value="">{t('settings.rootfolders.audiobookDefaultUnset')}</option>
            {rootFolders.map(rf => (
              <option key={rf.id} value={String(rf.id)}>{rf.path}</option>
            ))}
          </select>
        </div>
      )}

      <form
        onSubmit={async e => {
          e.preventDefault()
          setFolderError('')
          if (!isAbsolutePathOrEmpty(newFolderPath.trim())) {
            setFolderError(t('settings.rootfolders.notAbsolute'))
            return
          }
          try {
            const created = await api.addRootFolder(newFolderPath.trim())
            setRootFolders([...rootFolders, created])
            setNewFolderPath('')
          } catch (err: unknown) {
            setFolderError(errorText(err, t('settings.rootFolders.addFailed', 'Failed to add folder')))
          }
        }}
        className="flex gap-2 items-start"
      >
        <div className="flex-1">
          <input
            value={newFolderPath}
            onChange={e => { setNewFolderPath(e.target.value); setFolderError('') }}
            placeholder={t('settings.rootfolders.addPlaceholder')}
            className={inputCls}
          />
          {folderError && <p className="text-xs text-danger mt-1">{folderError}</p>}
        </div>
        <button
          type="submit"
          disabled={!newFolderPath.trim()}
          className={`px-3 py-2 ${primaryFill} rounded text-sm font-medium disabled:opacity-50 flex-shrink-0`}
        >
          {t('settings.rootfolders.addButton')}
        </button>
      </form>
    </div>
  )
}
