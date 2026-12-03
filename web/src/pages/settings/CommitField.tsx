// CommitInput and CommitTextarea are the text controls of the Settings save
// model (#4074): no Save button, the value commits on blur or Enter (see
// useCommitField). Underneath the control a short line says where the value
// stands: unsaved while it differs from the saved one, then Saving, then Saved
// or Not saved. The toast carries the announcement, so the line is not a live
// region.

import { useId, type InputHTMLAttributes, type TextareaHTMLAttributes } from 'react'
import { useTranslation } from 'react-i18next'
import { useCommitField, type CommitStatus, type UseCommitFieldOptions } from './useCommitField'
import type { DraftGuard } from './draftActions'

export function CommitStatusText({ status, multiline = false, kept = false, id, unsavedText }: { status: CommitStatus; multiline?: boolean; kept?: boolean; id?: string; unsavedText?: string }) {
  const { t } = useTranslation()
  const text =
    status === 'idle'
      ? ''
      : status === 'saving'
        ? t('common.saving', 'Saving…')
        : status === 'saved'
          ? t('common.saved', 'Saved ✓')
          : status === 'error'
            ? kept
              ? t('settings.commit.notSavedKept', 'Not saved. Your text is still here, press Enter to try again.')
              : t('settings.commit.notSaved', 'Not saved. The previous value is back.')
            : status === 'invalid'
              ? t('settings.commit.invalid', 'Not saved. This value is not valid.')
              : unsavedText
                ? unsavedText
                : multiline
                ? t('settings.commit.unsavedMultiline', 'Unsaved. Click away or press Ctrl+Enter to save, Esc to undo.')
                : t('settings.commit.unsaved', 'Unsaved. Press Enter or click away to save, Esc to undo.')
  const tone = status === 'error' || status === 'invalid' ? 'text-danger' : status === 'dirty' ? 'text-warning' : 'text-fg-muted'
  // Saving, Saved and a failed save are announced by the toast. The two states
  // only the field knows about, an edit that is not saved yet and one that
  // cannot be, are announced here, once when the state starts. The region is
  // always in the page and its text does not change per keystroke.
  const announce = status === 'dirty' || status === 'invalid' ? text : ''
  return (
    <>
      {text !== '' && (
        <p id={id} data-testid="commit-status" data-status={status} className={`text-xs mt-1 ${tone}`}>
          {text}
        </p>
      )}
      {text === '' && <span id={id} />}
      <span role="status" aria-live="polite" data-testid="commit-announce" className="sr-only">{announce}</span>
    </>
  )
}

type CommitProps = Pick<
  UseCommitFieldOptions,
  'settingKey' | 'name' | 'value' | 'onChange' | 'onRevert' | 'save' | 'validate' | 'saved'
> & { wrapperClassName?: string }

export function CommitInput({
  settingKey, name, value, onChange, onRevert, save, validate, saved, draft, wrapperClassName = 'grow basis-48 min-w-0',
  disabled, className, ...rest
}: CommitProps & { draft?: DraftGuard } & Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange' | 'onBlur' | 'onKeyDown'>) {
  const statusId = useId()
  const { bind, status, kept } = useCommitField({ settingKey, name, value, onChange, onRevert, save, validate, saved, disabled, secret: rest.type === 'password', keepDraft: draft?.keepDraft, leaveRef: draft?.leaveRef })
  return (
    <div className={wrapperClassName}>
      <input
        {...rest}
        {...bind}
        {...draft?.fieldProps}
        disabled={disabled}
        className={className}
        aria-describedby={[rest['aria-describedby'], status !== 'idle' ? statusId : undefined].filter(Boolean).join(' ') || undefined}
      />
      <CommitStatusText status={status} kept={kept} id={statusId} unsavedText={draft?.hint(value)} />
    </div>
  )
}

export function CommitTextarea({
  settingKey, name, value, onChange, onRevert, save, validate, saved, wrapperClassName = 'grow basis-48 min-w-0',
  disabled, className, ...rest
}: CommitProps & Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, 'value' | 'onChange' | 'onBlur' | 'onKeyDown'>) {
  const statusId = useId()
  const { bind, status, kept } = useCommitField({ settingKey, name, value, onChange, onRevert, save, validate, saved, multiline: true, disabled })
  return (
    <div className={wrapperClassName}>
      <textarea
        {...rest}
        {...bind}
        disabled={disabled}
        className={className}
        aria-describedby={[rest['aria-describedby'], status !== 'idle' ? statusId : undefined].filter(Boolean).join(' ') || undefined}
      />
      <CommitStatusText status={status} multiline kept={kept} id={statusId} />
    </div>
  )
}
