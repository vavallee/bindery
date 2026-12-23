import { useTranslation } from 'react-i18next'
import { HIDABLE_NAV_KEYS, setNavKeyHidden, useHiddenNavKeys } from '../../components/navVisibility'

// The Navigation group under Settings > General > Appearance: one checkbox per
// optional nav entry. The choice is this browser's (navVisibility.ts) and the
// nav updates as soon as a box changes. A hidden page still opens by URL.
export default function NavVisibilitySettings() {
  const { t } = useTranslation()
  const hidden = useHiddenNavKeys()
  return (
    <fieldset className="border-t border-slate-200 dark:border-zinc-800 pt-3 mt-3">
      <legend className="float-left w-full text-sm font-medium text-slate-800 dark:text-zinc-200">{t('settings.general.navTitle')}</legend>
      <p className="clear-left text-xs text-fg-muted pt-1">{t('settings.general.navHint')}</p>
      <p className="text-xs font-medium text-fg-muted mt-3 mb-1">{t('settings.general.navShow')}</p>
      <div className="flex flex-wrap gap-x-6 gap-y-2">
        {HIDABLE_NAV_KEYS.map(key => (
          <label key={key} className="inline-flex items-center gap-2 text-sm cursor-pointer pointer-coarse:py-3">
            <input
              type="checkbox"
              checked={!hidden.has(key)}
              onChange={e => setNavKeyHidden(key, !e.target.checked)}
            />
            {t(`nav.${key}`)}
          </label>
        ))}
      </div>
    </fieldset>
  )
}
