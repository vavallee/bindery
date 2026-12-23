// AdvancedTab edits the settings key/value store directly, driven entirely by
// GET /api/v1/settings/descriptors (#2311).
//
// The point of the tab is that it contains no per setting code. A descriptor's
// type and values choose the control, min and max constrain it, the server's
// description is the help text, restartRequired is a badge, state decides
// whether the key is editable at all, and secret/writable decide whether a
// value may be shown or sent. So the next niche knob needs a registry entry and
// nothing here: no label, no hint, no control, no locale entry.
//
// Two deliberate refusals, both of them the reason the tab is worth having:
//
//   - A secret's value never reaches the DOM. The server already omits secrets
//     from GET /setting and 404s the single key read, so there is normally
//     nothing to leak; this component also never reads a stored value for a
//     descriptor marked secret, so a future handler that regressed would still
//     not surface one here.
//   - restartRequired is a badge next to the control, not a sentence in the
//     description. A setting that silently does nothing until a restart is a
//     support thread, so the marker sits where the operator is typing.
//
// Nothing has moved off the curated tabs. This tab is additive: the settings
// most people touch stay where they are, and whether any of them should move is
// a separate change (#2311 says so itself).

import { ReactNode, useCallback, useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { api, SettingDescriptor } from '../../api/client'
import { useAuth } from '../../auth/AuthContext'
import { inputCls } from './formStyles'
import { CommitInput } from './CommitField'
import { isIntInRange } from './fieldRules'
import { useAutoSave } from './useAutoSave'
import Toggle from './Toggle'
import FieldValue from './FieldValue'
import { fieldValueId } from './fieldValueId'

// A row is either a descriptor (known key) or a stored key with no descriptor.
// The second case is kept rather than hidden: a row written by an older or
// newer build is still real, and the operator is the only one who can decide to
// remove it.
interface UnknownRow {
  key: string
  value: string
}

const badgeCls = 'text-[10px] px-1.5 py-0.5 rounded font-medium leading-none whitespace-nowrap'

function controlId(key: string): string {
  return `setting-${key}`
}

// Empty reads as the default, so it is always allowed.
function isAllowedInt(d: SettingDescriptor, value: string): boolean {
  return value === '' || isIntInRange(value, d.min, d.max)
}

// Namespace is the key prefix before the first dot, used as a group heading so
// the grouping needs no hand maintained table. "telemetry.install_id" groups
// under "telemetry"; a key with no dot groups under itself.
function namespaceOf(key: string): string {
  const dot = key.indexOf('.')
  return dot === -1 ? key : key.slice(0, dot)
}

export default function AdvancedTab() {
  const { t } = useTranslation()
  const { isAdmin } = useAuth()
  const autoSave = useAutoSave()

  const [descriptors, setDescriptors] = useState<SettingDescriptor[]>([])
  const [stored, setStored] = useState<Record<string, string>>({})
  const [loading, setLoading] = useState(true)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [filter, setFilter] = useState('')

  // Per row transient state, keyed by setting key.
  const [edits, setEdits] = useState<Record<string, string>>({})
  const [saving, setSaving] = useState<string | null>(null)
  const [errors, setErrors] = useState<Record<string, string>>({})

  const load = useCallback(async () => {
    setLoading(true)
    setLoadError(null)
    try {
      const [descs, settings] = await Promise.all([api.listSettingDescriptors(), api.listSettings()])
      setDescriptors(descs ?? [])
      const map: Record<string, string> = {}
      for (const s of settings ?? []) map[s.key] = s.value
      setStored(map)
    } catch (e) {
      setLoadError(e instanceof Error ? e.message : String(e))
    } finally {
      setLoading(false)
    }
  }, [])

  useEffect(() => {
    // The registry endpoint is admin only, so a non admin must not even ask:
    // the request would 403 and the only thing to show is the notice below.
    if (!isAdmin) {
      setLoading(false)
      return
    }
    void load()
  }, [isAdmin, load])

  // A secret's stored value is never read, whatever the API returned.
  const storedValue = useCallback(
    (d: SettingDescriptor): string => (d.secret ? '' : (stored[d.key] ?? '')),
    [stored],
  )

  const currentValue = useCallback(
    (d: SettingDescriptor): string => edits[d.key] ?? storedValue(d),
    [edits, storedValue],
  )

  // Throws on failure, after putting the server's message under the row: the
  // text controls (CommitInput) and the toast both need the rejection (#4074).
  const save = useCallback(async (key: string, value: string) => {
    setSaving(key)
    setErrors(e => ({ ...e, [key]: '' }))
    try {
      await api.setSetting(key, value)
      setStored(s => ({ ...s, [key]: value }))
      setEdits(e => {
        const next = { ...e }
        delete next[key]
        return next
      })
    } catch (e) {
      setErrors(err => ({ ...err, [key]: e instanceof Error ? e.message : String(e) }))
      throw e
    } finally {
      setSaving(null)
    }
  }, [])

  const dropEdit = useCallback((key: string) => {
    setEdits(e => {
      const next = { ...e }
      delete next[key]
      return next
    })
  }, [])

  // Escape in a text control: the edit goes, and so does its error.
  const undoEdit = useCallback((key: string) => {
    dropEdit(key)
    setErrors(e => ({ ...e, [key]: '' }))
  }, [dropEdit])

  // Toggles and selects save the moment they change, with the toast and a
  // revert when the request fails. The inline message comes from save().
  const saveNow = useCallback(async (key: string, value: string, previous: string | undefined) => {
    await autoSave(key, () => save(key, value), {
      name: key,
      previous,
      next: value,
      revert: () => dropEdit(key),
    })
  }, [autoSave, save, dropEdit])

  // Reset to default and Remove row confirm like every other change.
  const reset = useCallback(async (key: string, success: (name: string) => string) => {
    setSaving(key)
    setErrors(e => ({ ...e, [key]: '' }))
    try {
      await autoSave(key, () => api.deleteSetting(key), { name: key, rethrow: true, success })
      setStored(s => {
        const next = { ...s }
        delete next[key]
        return next
      })
      setEdits(e => {
        const next = { ...e }
        delete next[key]
        return next
      })
    } catch (e) {
      setErrors(err => ({ ...err, [key]: e instanceof Error ? e.message : String(e) }))
    } finally {
      setSaving(null)
    }
  }, [autoSave])

  const resetToDefault = (key: string) => reset(key, name => t('settings.toast.reset', '{{name}} reset to default', { name }))

  const needle = filter.trim().toLowerCase()
  const matches = useCallback(
    (key: string, description: string) =>
      needle === '' || key.toLowerCase().includes(needle) || description.toLowerCase().includes(needle),
    [needle],
  )

  const visible = useMemo(
    () => descriptors.filter(d => matches(d.key, d.description)),
    [descriptors, matches],
  )

  const active = visible.filter(d => d.state === 'active')
  const internal = visible.filter(d => d.state === 'internal')
  const inert = visible.filter(d => d.state === 'inert')

  const unknown = useMemo<UnknownRow[]>(() => {
    const known = new Set(descriptors.map(d => d.key))
    return Object.entries(stored)
      .filter(([key]) => !known.has(key))
      .filter(([key, value]) => matches(key, value))
      .map(([key, value]) => ({ key, value }))
      .sort((a, b) => a.key.localeCompare(b.key))
  }, [descriptors, stored, matches])

  const namespaces = useMemo(() => {
    const groups = new Map<string, SettingDescriptor[]>()
    for (const d of active) {
      const ns = namespaceOf(d.key)
      const list = groups.get(ns)
      if (list) list.push(d)
      else groups.set(ns, [d])
    }
    return [...groups.entries()].sort((a, b) => a[0].localeCompare(b[0]))
  }, [active])

  if (!isAdmin) {
    return (
      <div className="rounded-lg border border-warning-border bg-warning-subtle p-4 text-sm text-warning-strong">
        {t('settings.advanced.adminOnly', 'Advanced settings are available to administrators only.')}
      </div>
    )
  }

  function renderBadges(d: SettingDescriptor) {
    return (
      <>
        {d.restartRequired && (
          <span className={`${badgeCls} bg-warning-chip text-warning-strong`}>
            {t('settings.advanced.restartRequired', 'Restart required')}
          </span>
        )}
        {d.secret && (
          <span className={`${badgeCls} bg-slate-200 text-slate-700 dark:bg-zinc-800 dark:text-zinc-300`}>
            {t('settings.advanced.secret', 'Value hidden')}
          </span>
        )}
        {d.state === 'internal' && (
          <span className={`${badgeCls} bg-info-chip text-info-strong`}>
            {t('settings.advanced.internal', 'Bindery writes this')}
          </span>
        )}
        {d.state === 'inert' && (
          <span className={`${badgeCls} bg-slate-200 text-slate-600 dark:bg-zinc-800 dark:text-zinc-400`}>
            {t('settings.advanced.inert', 'Nothing reads this')}
          </span>
        )}
      </>
    )
  }

  // Editable is the whole gate, in one place: only an active key, only one the
  // generic PUT accepts. An internal key is Bindery's own bookkeeping and hand
  // editing it corrupts whatever wrote it; an inert key changes nothing; a non
  // writable secret is refused by the server with a 403.
  function isEditable(d: SettingDescriptor): boolean {
    return d.state === 'active' && d.writable
  }

  function renderControl(d: SettingDescriptor) {
    const id = controlId(d.key)
    const value = currentValue(d)
    const busy = saving === d.key

    if (d.secret) {
      // Write only: blank on every render, and a save replaces the stored value.
      return (
        <CommitInput
          id={id}
          type="password"
          autoComplete="new-password"
          className={inputCls}
          wrapperClassName="w-full"
          settingKey={d.key}
          name={d.key}
          value={edits[d.key] ?? ''}
          saved=""
          validate={v => v !== ''}
          save={v => save(d.key, v)}
          onChange={v => setEdits(prev => ({ ...prev, [d.key]: v }))}
          onRevert={() => undoEdit(d.key)}
          placeholder={t('settings.advanced.secretPlaceholder', 'Hidden. Type a new value to replace it')}
        />
      )
    }

    switch (d.type) {
      case 'bool': {
        const checked = (value || d.default).toLowerCase() === 'true'
        return (
          <Toggle
            id={controlId(d.key)}
            describedBy={fieldValueId(controlId(d.key))}
            checked={checked}
            title={d.key}
            disabled={busy}
            onChange={() => {
              const next = checked ? 'false' : 'true'
              setEdits(prev => ({ ...prev, [d.key]: next }))
              void saveNow(d.key, next, stored[d.key])
            }}
          />
        )
      }
      case 'enum':
        return (
          <select
            id={id}
            aria-describedby={fieldValueId(id)}
            className={`${inputCls} pointer-coarse:min-h-11`}
            value={value}
            onChange={e => {
              const next = e.target.value
              setEdits(prev => ({ ...prev, [d.key]: next }))
              void saveNow(d.key, next, stored[d.key])
            }}
            disabled={busy}
          >
            <option value="">
              {d.default
                ? t('settings.advanced.defaultOption', 'Default ({{value}})', { value: d.default })
                : t('settings.advanced.notSet', 'Not set')}
            </option>
            {(d.values ?? []).map(v => (
              <option key={v} value={v}>{v}</option>
            ))}
          </select>
        )
      case 'int':
        return (
          <CommitInput
            validate={v => isAllowedInt(d, v)}
            invalidMessage={
              d.min && d.max
                ? t('settings.commit.invalidRange', { min: d.min, max: d.max })
                : d.min
                  ? t('settings.commit.invalidMin', { min: d.min })
                  : t('settings.commit.invalidInt')
            }
            id={id}
            aria-describedby={fieldValueId(id)}
            type="number"
            className={inputCls}
            wrapperClassName="w-full"
            min={d.min || undefined}
            max={d.max || undefined}
            settingKey={d.key}
            name={d.key}
            value={value}
            saved={storedValue(d)}
            save={v => save(d.key, v)}
            onChange={v => setEdits(prev => ({ ...prev, [d.key]: v }))}
            onRevert={() => undoEdit(d.key)}
            placeholder={d.default}
          />
        )
      default:
        // string and duration. Duration is text rather than a stepper because
        // the stored form is a Go duration, and a bounded key can still accept
        // a sentinel outside the bounds (author.discovery_interval defaults to
        // "off" with a 24h minimum), so the range is stated, not enforced.
        return (
          <CommitInput
            id={id}
            aria-describedby={fieldValueId(id)}
            type="text"
            className={inputCls}
            wrapperClassName="w-full"
            settingKey={d.key}
            name={d.key}
            value={value}
            saved={storedValue(d)}
            save={v => save(d.key, v)}
            onChange={v => setEdits(prev => ({ ...prev, [d.key]: v }))}
            onRevert={() => undoEdit(d.key)}
            placeholder={d.default}
          />
        )
    }
  }

  const onOff = (on: boolean) => on ? t('settings.currentValue.enabled', 'On') : t('settings.currentValue.disabled', 'Off')

  function renderRow(d: SettingDescriptor) {
    const editable = isEditable(d)
    // A secret cannot be deleted through the generic endpoint (403), and a key
    // with no stored row has nothing to reset.
    const resettable = !d.secret && stored[d.key] !== undefined
    const bounds = [d.min, d.max].filter(Boolean)

    return (
      <div
        key={d.key}
        data-testid={`setting-row-${d.key}`}
        className="py-3 border-t border-slate-200 dark:border-zinc-800 first:border-t-0"
      >
        <div className="flex flex-wrap items-center gap-2 mb-1">
          {editable ? (
            <label htmlFor={controlId(d.key)} className="font-mono text-xs text-slate-900 dark:text-zinc-100">
              {d.key}
            </label>
          ) : (
            <span className="font-mono text-xs text-slate-900 dark:text-zinc-100">{d.key}</span>
          )}
          <span className="text-[10px] uppercase tracking-wide text-fg-muted">{d.type}</span>
          {renderBadges(d)}
        </div>

        <p className="text-xs text-fg-muted mb-2">{d.description}</p>

        {editable && !d.secret && (
          <FieldValue
            for={controlId(d.key)}
            value={d.type === 'bool' && storedValue(d) ? onOff(storedValue(d).toLowerCase() === 'true') : storedValue(d)}
            defaultValue={d.type === 'bool' && d.default ? onOff(d.default.toLowerCase() === 'true') : d.default}
          />
        )}

        {editable ? (
          // Top aligned beside a text box, whose status line appearing must not
          // move Reset out from under the pointer.
          <div className={`flex flex-wrap gap-2 ${d.type === 'bool' ? 'items-center' : 'items-start'}`}>
            <div className={d.type === 'bool' ? '' : 'w-full sm:w-80'}>{renderControl(d)}</div>
            {resettable && (
              <button
                type="button"
                onClick={() => void resetToDefault(d.key)}
                disabled={saving === d.key}
                className="touch-target px-3 py-2 text-xs rounded font-medium border border-slate-300 dark:border-zinc-700 text-slate-700 dark:text-zinc-300 hover:bg-slate-100 dark:hover:bg-zinc-800 disabled:opacity-50"
              >
                {t('settings.advanced.reset', 'Reset to default')}
              </button>
            )}
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <p className="text-xs text-fg-muted">
              {d.secret
                ? t('settings.advanced.secretElsewhere', 'Set on its own settings screen, never through this tab.')
                : d.state === 'internal'
                  ? t('settings.advanced.internalNote', 'Bindery writes this value itself. Editing it by hand corrupts whatever wrote it.')
                  : t('settings.advanced.inertNote', 'Nothing reads this key any more. The row is kept so an upgrade does not turn it into an unrecognised key.')}
            </p>
            {resettable && (
              <button
                type="button"
                onClick={() => void resetToDefault(d.key)}
                disabled={saving === d.key}
                className="touch-target px-3 py-2 text-xs rounded font-medium border border-slate-300 dark:border-zinc-700 text-slate-700 dark:text-zinc-300 hover:bg-slate-100 dark:hover:bg-zinc-800 disabled:opacity-50"
              >
                {t('settings.advanced.reset', 'Reset to default')}
              </button>
            )}
          </div>
        )}

        {!d.secret && !editable && stored[d.key] !== undefined && (
          <pre className="mt-2 max-h-24 overflow-auto text-[11px] font-mono text-fg-muted bg-slate-100 dark:bg-zinc-900 rounded p-2 whitespace-pre-wrap break-all">
            {stored[d.key]}
          </pre>
        )}

        {bounds.length > 0 && editable && (
          <p className="mt-1 text-[11px] text-fg-muted">
            {d.min && (
              <span>
                {t('settings.advanced.min', 'Minimum')} <span className="font-mono">{d.min}</span>
              </span>
            )}
            {d.min && d.max && <span aria-hidden="true"> · </span>}
            {d.max && (
              <span>
                {t('settings.advanced.max', 'Maximum')} <span className="font-mono">{d.max}</span>
              </span>
            )}
          </p>
        )}

        {editable && !d.secret && d.type === 'int' && !isAllowedInt(d, storedValue(d)) && (
          <p className="mt-1 text-xs text-warning">
            {t('settings.advanced.storedNotAllowed', { value: storedValue(d) })}
          </p>
        )}

        {errors[d.key] && (
          <p className="mt-1 text-xs text-danger">{errors[d.key]}</p>
        )}
      </div>
    )
  }

  function renderUnknownRow(r: UnknownRow) {
    return (
      <div
        key={r.key}
        data-testid={`setting-row-${r.key}`}
        className="py-3 border-t border-slate-200 dark:border-zinc-800 first:border-t-0"
      >
        <div className="flex flex-wrap items-center gap-2 mb-1">
          <span className="font-mono text-xs text-slate-900 dark:text-zinc-100">{r.key}</span>
          <span className={`${badgeCls} bg-danger-chip text-danger-strong`}>
            {t('settings.advanced.unknown', 'Unrecognised')}
          </span>
        </div>
        <p className="text-xs text-fg-muted mb-2">
          {t(
            'settings.advanced.unknownNote',
            'Bindery does not recognise this key, so nothing reads it. It was probably written by another version. Saving it is refused; removing it is safe.',
          )}
        </p>
        <pre className="text-[11px] font-mono text-fg-muted bg-slate-100 dark:bg-zinc-900 rounded p-2 max-h-24 overflow-auto whitespace-pre-wrap break-all">
          {r.value}
        </pre>
        <button
          type="button"
          onClick={() => void reset(r.key, name => t('settings.toast.removed', '{{name}} removed', { name }))}
          disabled={saving === r.key}
          className="touch-target mt-2 px-3 py-2 text-xs rounded font-medium border border-slate-300 dark:border-zinc-700 text-slate-700 dark:text-zinc-300 hover:bg-slate-100 dark:hover:bg-zinc-800 disabled:opacity-50"
        >
          {t('settings.advanced.remove', 'Remove row')}
        </button>
        {errors[r.key] && <p className="mt-1 text-xs text-danger">{errors[r.key]}</p>}
      </div>
    )
  }

  function section(title: string, body: ReactNode) {
    return (
      <div className="bg-slate-100 dark:bg-zinc-900 rounded-lg p-4">
        <h4 className="text-sm font-semibold mb-2">{title}</h4>
        {body}
      </div>
    )
  }

  const nothingVisible =
    !loading && !loadError && active.length === 0 && internal.length === 0 && inert.length === 0 && unknown.length === 0

  return (
    <div className="space-y-4">
      <div className="bg-slate-100 dark:bg-zinc-900 rounded-lg p-4">
        <h3 className="font-semibold mb-1">{t('settings.advanced.title', 'Advanced')}</h3>
        <p className="text-xs text-fg-muted">
          {t(
            'settings.advanced.intro',
            'Every setting Bindery stores, straight from its key/value store. The settings most people need have their own tab; this screen is for the rare ones, and for seeing what a key holds. Descriptions come from the server and are not translated.',
          )}
        </p>
        <div className="mt-3">
          <input
            type="text"
            aria-label={t('settings.advanced.filterLabel', 'Filter settings')}
            placeholder={t('settings.advanced.filterPlaceholder', 'Filter by key or description')}
            className={`${inputCls} sm:w-80`}
            value={filter}
            onChange={e => setFilter(e.target.value)}
          />
        </div>
      </div>

      {loading && <p className="text-sm text-fg-muted">{t('common.loading')}</p>}
      {loadError && (
        <p className="text-sm text-danger">
          {t('settings.advanced.loadError', 'Could not load the settings registry: {{error}}', { error: loadError })}
        </p>
      )}
      {nothingVisible && (
        <p className="text-sm text-fg-muted">{t('common.noResults')}</p>
      )}

      {namespaces.map(([ns, rows]) => section(ns, <div>{rows.map(renderRow)}</div>))}

      {internal.length > 0 &&
        section(
          t('settings.advanced.sectionInternal', "Bindery's own bookkeeping"),
          <div>{internal.map(renderRow)}</div>,
        )}

      {inert.length > 0 &&
        section(t('settings.advanced.sectionInert', 'No longer used'), <div>{inert.map(renderRow)}</div>)}

      {unknown.length > 0 &&
        section(
          t('settings.advanced.sectionUnknown', 'Unrecognised keys'),
          <div>{unknown.map(renderUnknownRow)}</div>,
        )}
    </div>
  )
}
