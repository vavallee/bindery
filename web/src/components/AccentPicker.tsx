import { useTranslation } from 'react-i18next'
import { ACCENTS, useAccent, type Accent } from '../theme'

// The label keys are spelled out so the i18n guards can see each one.
const LABEL_KEY: Record<Accent, string> = {
  emerald: 'settings.general.accentEmerald',
  blue: 'settings.general.accentBlue',
  violet: 'settings.general.accentViolet',
  amber: 'settings.general.accentAmber',
  rose: 'settings.general.accentRose',
}

// Each swatch reads its preset's fill from a CSS variable in index.css, so no
// colour is written here and the palette guard has nothing to allow.
const SWATCH_VAR: Record<Accent, string> = {
  emerald: 'var(--accent-swatch-emerald)',
  blue: 'var(--accent-swatch-blue)',
  violet: 'var(--accent-swatch-violet)',
  amber: 'var(--accent-swatch-amber)',
  rose: 'var(--accent-swatch-rose)',
}

/**
 * AccentPicker is a radio group of the accent presets. Native radio inputs
 * give arrow key movement within the group for free, and every option names
 * its colour in text, so the swatch is never the only cue.
 */
export default function AccentPicker({ labelledBy }: { labelledBy?: string }) {
  const { t } = useTranslation()
  const { accent, setAccent } = useAccent()

  return (
    <div role="radiogroup" aria-labelledby={labelledBy} className="flex flex-wrap gap-2">
      {ACCENTS.map(option => (
        <label
          key={option}
          className={`inline-flex items-center gap-2 rounded-md border px-2.5 py-1.5 text-sm cursor-pointer text-slate-800 dark:text-zinc-200 ${
            accent === option ? 'border-accent-ring' : 'border-slate-300 dark:border-zinc-700'
          }`}
        >
          <input
            type="radio"
            name="bindery-accent"
            value={option}
            checked={accent === option}
            onChange={() => setAccent(option)}
          />
          <span
            aria-hidden="true"
            data-testid={`accent-swatch-${option}`}
            className="h-4 w-4 shrink-0 rounded-full border border-slate-300 dark:border-zinc-600"
            style={{ backgroundColor: SWATCH_VAR[option] }}
          />
          <span>{t(LABEL_KEY[option])}</span>
        </label>
      ))}
    </div>
  )
}
