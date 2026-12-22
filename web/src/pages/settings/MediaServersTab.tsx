import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, MediaServer, MediaServerType } from '../../api/client'
import { inputCls } from './formStyles'
import { literalInputAttrs, secretInputAttrs, urlInputAttrs } from '../../util/inputAttrs'
import { primaryFill } from '../../components/buttons'
import { errorText } from '../../util/errorText'

interface Row {
  key: string
  id?: string
  name: string
  type: MediaServerType
  baseUrl: string
  token: string
  sectionId: string
  enabled: boolean
  tokenConfigured: boolean
}

let rowSeq = 0
const newKey = () => `row-${++rowSeq}`

const fromServer = (s: MediaServer): Row => ({
  key: newKey(), id: s.id, name: s.name, type: s.type, baseUrl: s.baseUrl,
  token: '', sectionId: s.sectionId ?? '', enabled: s.enabled, tokenConfigured: s.tokenConfigured,
})

const blankRow = (): Row => ({
  key: newKey(), name: '', type: 'jellyfin', baseUrl: '', token: '', sectionId: '', enabled: true, tokenConfigured: false,
})

export default function MediaServersTab() {
  const { t } = useTranslation()
  const fid = useId()
  const [rows, setRows] = useState<Row[]>([])
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<{ ok: boolean; text: string } | null>(null)
  const [testing, setTesting] = useState<string | null>(null)
  const [testResults, setTestResults] = useState<Record<string, { ok: boolean; text: string }>>({})

  useEffect(() => {
    api.mediaServers()
      .then(list => setRows(list.map(fromServer)))
      .catch(err => setMessage({ ok: false, text: errorText(err, t('settings.mediaservers.errors.load', 'Could not load media servers')) }))
      .finally(() => setLoading(false))
  }, [t])

  const update = (key: string, patch: Partial<Row>) =>
    setRows(prev => prev.map(r => (r.key === key ? { ...r, ...patch } : r)))

  const save = async () => {
    setSaving(true)
    setMessage(null)
    try {
      const saved = await api.saveMediaServers(rows.map(r => ({
        id: r.id,
        name: r.name,
        type: r.type,
        baseUrl: r.baseUrl,
        enabled: r.enabled,
        sectionId: r.type === 'plex' ? r.sectionId : '',
        ...(r.token ? { token: r.token } : {}),
      })))
      setRows(saved.map(fromServer))
      setTestResults({})
      setMessage({ ok: true, text: t('settings.mediaservers.saved', 'Saved') })
    } catch (err) {
      setMessage({ ok: false, text: errorText(err, t('settings.mediaservers.errors.save', 'Save failed')) })
    } finally {
      setSaving(false)
    }
  }

  const test = async (r: Row) => {
    setTesting(r.key)
    try {
      const res = await api.testMediaServer({
        id: r.id, name: r.name, type: r.type, baseUrl: r.baseUrl,
        sectionId: r.type === 'plex' ? r.sectionId : '',
        ...(r.token ? { token: r.token } : {}),
      })
      setTestResults(prev => ({ ...prev, [r.key]: { ok: res.ok, text: res.message } }))
    } catch (err) {
      setTestResults(prev => ({ ...prev, [r.key]: { ok: false, text: errorText(err, t('settings.mediaservers.errors.test', 'Test failed')) } }))
    } finally {
      setTesting(null)
    }
  }

  if (loading) return <div className="text-fg-muted">{t('common.loading', 'Loading…')}</div>

  return (
    <div className="space-y-6 max-w-lg">
      <div>
        <h3 className="text-lg font-semibold mb-1">{t('settings.mediaservers.heading', 'Media servers')}</h3>
        <p className="text-xs text-fg-muted">{t('settings.mediaservers.intro')}</p>
      </div>

      {rows.length === 0 && <p className="text-sm text-fg-muted">{t('settings.mediaservers.empty', 'No media servers configured.')}</p>}

      {rows.map(r => {
        const id = `${fid}-${r.key}`
        const result = testResults[r.key]
        return (
          <div key={r.key} className="space-y-3 p-3 border border-slate-200 dark:border-zinc-800 rounded">
            <label className="flex items-center gap-3 cursor-pointer pointer-coarse:py-3">
              <input type="checkbox" checked={r.enabled} onChange={e => update(r.key, { enabled: e.target.checked })} className="w-4 h-4" />
              <span className="text-sm font-medium">{t('settings.mediaservers.enabled', 'Enabled')}</span>
            </label>
            <div>
              <label htmlFor={`${id}-name`} className="block text-xs font-medium mb-1">{t('settings.mediaservers.name', 'Name')}</label>
              <input id={`${id}-name`} {...literalInputAttrs} type="text" value={r.name} onChange={e => update(r.key, { name: e.target.value })} className={inputCls} />
            </div>
            <div>
              <label htmlFor={`${id}-type`} className="block text-xs font-medium mb-1">{t('settings.mediaservers.type', 'Type')}</label>
              <select id={`${id}-type`} value={r.type} onChange={e => update(r.key, { type: e.target.value as MediaServerType })} className={`${inputCls} pointer-coarse:min-h-11`}>
                <option value="jellyfin">Jellyfin</option>
                <option value="emby">Emby</option>
                <option value="plex">Plex</option>
              </select>
            </div>
            <div>
              <label htmlFor={`${id}-url`} className="block text-xs font-medium mb-1">{t('settings.mediaservers.url', 'Server URL')}</label>
              <input id={`${id}-url`} {...urlInputAttrs} type="text" value={r.baseUrl} onChange={e => update(r.key, { baseUrl: e.target.value })}
                placeholder={r.type === 'plex' ? 'http://192.168.1.10:32400' : 'http://192.168.1.10:8096'} className={inputCls} />
            </div>
            <div>
              <label htmlFor={`${id}-token`} className="block text-xs font-medium mb-1">
                {t('settings.mediaservers.token', 'API key or token')}
                <span className="ml-1 text-fg-muted font-normal">
                  {r.tokenConfigured && !r.token ? t('settings.mediaservers.tokenConfigured', '(configured, leave blank to keep)') : ''}
                </span>
              </label>
              <input id={`${id}-token`} {...secretInputAttrs} type="password" value={r.token} onChange={e => update(r.key, { token: e.target.value })}
                placeholder={r.tokenConfigured ? '••••••••' : ''} className={inputCls} />
              <p className="mt-1 text-[11px] text-fg-muted">{t('settings.mediaservers.tokenHint')}</p>
            </div>
            {r.type === 'plex' && (
              <div>
                <label htmlFor={`${id}-section`} className="block text-xs font-medium mb-1">{t('settings.mediaservers.section', 'Library section (optional)')}</label>
                <input id={`${id}-section`} {...literalInputAttrs} type="text" inputMode="numeric" value={r.sectionId} onChange={e => update(r.key, { sectionId: e.target.value })} className={inputCls} />
                <p className="mt-1 text-[11px] text-fg-muted">{t('settings.mediaservers.sectionHint')}</p>
              </div>
            )}
            <div className="flex gap-2 flex-wrap">
              <button
                onClick={() => test(r)}
                disabled={testing === r.key || !r.baseUrl || (!r.token && !r.tokenConfigured)}
                className="touch-target px-3 py-1.5 bg-slate-200 dark:bg-zinc-700 hover:bg-slate-300 dark:hover:bg-zinc-600 disabled:opacity-50 rounded text-sm font-medium"
              >
                {testing === r.key ? t('common.testing', 'Testing…') : t('settings.mediaservers.test', 'Test')}
              </button>
              <button
                onClick={() => setRows(prev => prev.filter(x => x.key !== r.key))}
                className="touch-target px-3 py-1.5 bg-slate-200 dark:bg-zinc-700 hover:bg-slate-300 dark:hover:bg-zinc-600 rounded text-sm font-medium"
              >
                {t('settings.mediaservers.remove', 'Remove')}
              </button>
            </div>
            {result && <p className={`text-xs ${result.ok ? 'text-success' : 'text-danger'}`}>{result.text}</p>}
          </div>
        )
      })}

      <div className="flex gap-2 flex-wrap">
        <button
          onClick={() => setRows(prev => [...prev, blankRow()])}
          className="px-4 py-2 bg-slate-200 dark:bg-zinc-700 hover:bg-slate-300 dark:hover:bg-zinc-600 rounded text-sm font-medium"
        >
          {t('settings.mediaservers.add', 'Add server')}
        </button>
        <button onClick={save} disabled={saving} className={`px-4 py-2 ${primaryFill} disabled:opacity-50 rounded text-sm font-medium`}>
          {saving ? t('common.saving', 'Saving…') : t('settings.mediaservers.save', 'Save')}
        </button>
      </div>
      {message && <p className={`text-xs ${message.ok ? 'text-success' : 'text-danger'}`}>{message.text}</p>}
    </div>
  )
}
