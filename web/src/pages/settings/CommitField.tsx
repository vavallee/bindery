// CommitInput and CommitTextarea are the text controls of the Settings save
// model (#4074): no Save button, the value commits on blur or Enter (see
// useCommitField). Underneath the control a short line says where the value
// stands: unsaved while it differs from the saved one, then Saving, then Saved
// or Not saved. The toast carries the announcement, so the line is not a live
// region.

import { useId, type InputHTMLAttributes, type TextareaHTMLAttributes } from 'react'
import { useTranslation } from 'react-i18next'
import { useCommitField, type CommitStatus, type UseCommitFieldOptions } from './useCommitField'

export function CommitStatusText({ status, multiline = false, id }: { status: CommitStatus; multiline?: boolean; id?: string }) {
  const { t } = useTranslation()
  if (status === 'idle') return <span id={id} />
  const text =
    status === 'saving'
      ? t('common.saving', 'Saving…')
      : status === 'saved'
        ? t('common.saved', 'Saved ✓')
        : status === 'error'
          ? t('settings.commit.notSaved', 'Not saved. The previous value is back.')
          : multiline
            ? t('settings.commit.unsavedMultiline', 'Unsaved. Click away or press Ctrl+Enter to save, Esc to undo.')
            : t('settings.commit.unsaved', 'Unsaved. Press Enter or click away to save, Esc to undo.')
  const tone = status === 'error' ? 'text-danger' : status === 'dirty' ? 'text-warning' : 'text-fg-muted'
  return (
    <p id={id} data-testid="commit-status" data-status={status} className={`text-xs mt-1 ${tone}`}>
      {text}
    </p>
  )
}

type CommitProps = Pick<
  UseCommitFieldOptions,
  'settingKey' | 'name' | 'value' | 'onChange' | 'onRevert' | 'save' | 'validate' | 'saved'
> & { wrapperClassName?: string }

export function CommitInput({
  settingKey, name, value, onChange, onRevert, save, validate, saved, wrapperClassName = 'grow basis-48 min-w-0',
  disabled, className, ...rest
}: CommitProps & Omit<InputHTMLAttributes<HTMLInputElement>, 'value' | 'onChange' | 'onBlur' | 'onKeyDown'>) {
  const statusId = useId()
  const { bind, status } = useCommitField({ settingKey, name, value, onChange, onRevert, save, validate, saved, disabled })
  return (
    <div className={wrapperClassName}>
      <input
        {...rest}
        {...bind}
        disabled={disabled}
        className={className}
        aria-describedby={[rest['aria-describedby'], status !== 'idle' ? statusId : undefined].filter(Boolean).join(' ') || undefined}
      />
      <CommitStatusText status={status} id={statusId} />
    </div>
  )
}

export function CommitTextarea({
  settingKey, name, value, onChange, onRevert, save, validate, saved, wrapperClassName = 'grow basis-48 min-w-0',
  disabled, className, ...rest
}: CommitProps & Omit<TextareaHTMLAttributes<HTMLTextAreaElement>, 'value' | 'onChange' | 'onBlur' | 'onKeyDown'>) {
  const statusId = useId()
  const { bind, status } = useCommitField({ settingKey, name, value, onChange, onRevert, save, validate, saved, multiline: true, disabled })
  return (
    <div className={wrapperClassName}>
      <textarea
        {...rest}
        {...bind}
        disabled={disabled}
        className={className}
        aria-describedby={[rest['aria-describedby'], status !== 'idle' ? statusId : undefined].filter(Boolean).join(' ') || undefined}
      />
      <CommitStatusText status={status} multiline id={statusId} />
    </div>
  )
}
