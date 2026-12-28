// NamingTemplateField renders a file-naming template input with a token picker,
// a live rendered preview, and inline validation. Used in the File Naming
// section of GeneralTab for both the ebook and audiobook templates.
//
// The preview + validation are computed client-side via namingTemplate.ts,
// which mirrors the Go renamer (internal/importer/renamer.go) so the preview
// matches what the importer actually writes.

import { useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { inputCls, labelCls } from './formStyles'
import { CommitStatusText } from './CommitField'
import { useCommitField } from './useCommitField'
import {
  NAMING_TOKENS,
  TemplateKind,
  renderTemplate,
  validateTemplate,
} from './namingTemplate'

export interface NamingTemplateFieldProps {
  label: string
  hint?: string
  kind: TemplateKind
  placeholder: string
  value: string
  onChange: (value: string) => void
  /** Setting key: names the toast and keys the revert bookkeeping. */
  settingKey: string
  /** The request. Called on blur or Enter with the committed template; must throw on failure. */
  save: (value: string) => Promise<unknown>
  /** Anchor id for the Settings search (#3059); the setting key. */
  anchorId?: string
}

export default function NamingTemplateField({
  label,
  hint,
  kind,
  placeholder,
  value,
  onChange,
  settingKey,
  save,
  anchorId,
}: NamingTemplateFieldProps) {
  const { t } = useTranslation()
  const inputRef = useRef<HTMLInputElement>(null)
  // The token last tapped, so its meaning can be shown inline: the title
  // tooltip that carries it needs a hover, which a touch screen never sends.
  const [tappedToken, setTappedToken] = useState<string | null>(null)

  const tokenMeaning = (token: string, descKey: string, greyed: boolean) =>
    greyed
      ? t('settings.general.naming.tokenIgnoredAudiobook', { token })
      : t(`settings.general.naming.${descKey}`)
  const tapped = NAMING_TOKENS.find(tok => tok.token === tappedToken)
  const tappedTokenMeaning = tapped
    ? tokenMeaning(tapped.token, tapped.descKey, !!tapped.ebookOnly && kind === 'audiobook')
    : null

  const validation = validateTemplate(value, kind)
  const preview = renderTemplate(value, kind)
  // An unset template is valid: the backend falls back to the built in default
  // (NewRenamerWithAudiobook, #4740), so only whitespace is a mistake.
  const usesDefault = value === ''
  const blank = validation.empty && !usesDefault
  const hasErrors =
    blank || validation.traversal || validation.extInAudiobook || validation.unknownTokens.length > 0

  // Saves on blur or Enter, never mid typing, and never while the template is
  // invalid (the same rule the Save button used to enforce) (#4074).
  const statusId = useId()
  const { bind, status, kept, setValue } = useCommitField({
    settingKey,
    name: label,
    value,
    onChange,
    save,
    validate: v => {
      const r = validateTemplate(v, kind)
      return !((r.empty && v !== '') || r.traversal || r.extInAudiobook || r.unknownTokens.length > 0)
    },
  })

  // Insert a token at the caret (or replace the current selection). Falls back
  // to appending when the input is not focused.
  function insertToken(token: string) {
    const el = inputRef.current
    if (!el) {
      setValue(value + token)
      return
    }
    const start = el.selectionStart ?? value.length
    const end = el.selectionEnd ?? value.length
    const next = value.slice(0, start) + token + value.slice(end)
    setValue(next)
    // Restore focus and place the caret after the inserted token.
    requestAnimationFrame(() => {
      el.focus()
      const caret = start + token.length
      el.setSelectionRange(caret, caret)
    })
  }

  return (
    <div id={anchorId}>
      <label className={labelCls}>{label}</label>
      {hint && <p className="text-xs text-fg-muted mb-2">{hint}</p>}

      {/* Token picker */}
      <div className="flex flex-wrap gap-1.5 mb-2" role="group" aria-label={t('settings.general.naming.tokenPickerLabel')}>
        {NAMING_TOKENS.map(tok => {
          const greyed = tok.ebookOnly && kind === 'audiobook'
          return (
            <button
              key={tok.token}
              type="button"
              // Keeps focus in the template, so picking a token is not a blur
              // and does not commit the half built template.
              onMouseDown={e => e.preventDefault()}
              onClick={() => {
                setTappedToken(tok.token)
                if (!greyed) insertToken(tok.token)
              }}
              // aria-disabled rather than disabled so a tap still reaches the
              // button and shows why the token does nothing here.
              aria-disabled={greyed || undefined}
              title={tokenMeaning(tok.token, tok.descKey, !!greyed)}
              className={
                greyed
                  ? 'px-2 py-0.5 rounded text-[11px] font-mono border border-slate-200 dark:border-zinc-800 text-slate-400 dark:text-zinc-600 cursor-not-allowed line-through'
                  : 'px-2 py-0.5 rounded text-[11px] font-mono border border-slate-300 dark:border-zinc-700 text-slate-700 dark:text-zinc-300 hover:bg-accent-fill hover:border-accent-ring hover:text-white dark:hover:text-white transition-colors'
              }
            >
              {tok.token}
            </button>
          )
        })}
      </div>
      {tappedTokenMeaning && (
        // Touch screens only: on a desktop the tooltip already says this.
        <p data-testid={`naming-token-meaning-${kind}`} aria-live="polite" className="hidden pointer-coarse:block text-xs text-fg-muted -mt-1 mb-2">
          {tappedTokenMeaning}
        </p>
      )}

      <div className="flex flex-wrap gap-2">
        <input
          ref={inputRef}
          {...bind}
          placeholder={placeholder}
          aria-invalid={hasErrors}
          aria-describedby={status !== 'idle' ? statusId : undefined}
          data-testid={`naming-input-${kind}`}
          className={inputCls + ' grow basis-48 min-w-0 font-mono'}
        />
      </div>
      <CommitStatusText status={status} kept={kept} id={statusId} />

      {/* Live preview */}
      {usesDefault && (
        <p data-testid={`naming-default-${kind}`} className="text-xs text-fg-muted mt-1.5">
          {t('settings.general.naming.usingDefault')}{' '}
          <code className="font-mono text-[11px] bg-slate-200 dark:bg-zinc-800 text-slate-800 dark:text-zinc-200 px-1.5 py-0.5 rounded break-all">
            {renderTemplate(placeholder, kind)}
          </code>
        </p>
      )}
      {!validation.empty && (
        <p className="text-xs text-fg-muted mt-1.5">
          <span className="text-fg-muted">
            {t('settings.general.naming.previewLabel')}
          </span>{' '}
          <code
            data-testid={`naming-preview-${kind}`}
            className="font-mono text-[11px] bg-slate-200 dark:bg-zinc-800 text-slate-800 dark:text-zinc-200 px-1.5 py-0.5 rounded break-all"
          >
            {preview}
          </code>
        </p>
      )}

      {/* Validation feedback. A fully empty template is not an error (the
          default applies, shown above); only a whitespace only one blocks the save. */}
      {blank && (
        <p className="text-xs text-fg-muted mt-1.5" role="alert">
          {t('settings.general.naming.hintEmpty')}
        </p>
      )}
      {validation.traversal && (
        <p className="text-xs text-danger mt-1.5" role="alert">
          {t('settings.general.naming.errorTraversal')}
        </p>
      )}
      {validation.extInAudiobook && (
        <p className="text-xs text-danger mt-1.5" role="alert">
          {t('settings.general.naming.errorExtInAudiobook')}
        </p>
      )}
      {validation.extNeedsDot && (
        <p className="text-xs text-warning mt-1.5" role="alert">
          {t('settings.general.naming.warnExtNeedsDot')}
        </p>
      )}
      {validation.unknownTokens.length > 0 && (
        <p className="text-xs text-warning mt-1.5" role="alert">
          {t('settings.general.naming.errorUnknownTokens', {
            tokens: validation.unknownTokens.join(', '),
          })}
        </p>
      )}
    </div>
  )
}
