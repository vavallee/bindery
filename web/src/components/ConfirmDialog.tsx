import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useModal } from './useModal'

interface Props {
  title: string
  /** Explanatory body. A string, or arbitrary nodes for emphasis/markup. */
  body: React.ReactNode
  /**
   * Label for an "I understand" checkbox the user must tick before confirming.
   * Omit it for routine confirmations: the checkbox is then not rendered and
   * the confirm button is enabled straight away. Keep it for the irreversible
   * ones (deleting files off disk, rotating a secret).
   */
  acknowledgeLabel?: string
  /** Confirm button text. */
  confirmLabel: string
  /** Confirm button text while the action is in flight. */
  confirmingLabel?: string
  confirming?: boolean
  onConfirm: () => void
  onClose: () => void
}

/**
 * A confirmation modal, used everywhere the app used to call window.confirm
 * (#2359). Pass acknowledgeLabel to make it a guarded confirmation: the confirm
 * button then stays disabled until the user ticks an "I understand" checkbox.
 * Without it the button is live immediately, which is the right weight for a
 * routine "delete this profile".
 *
 * Most callers reach this through useConfirmDialog rather than rendering it
 * directly.
 */
export default function ConfirmDialog({
  title,
  body,
  acknowledgeLabel,
  confirmLabel,
  confirmingLabel,
  confirming = false,
  onConfirm,
  onClose,
}: Props) {
  const { t } = useTranslation()
  const [acknowledged, setAcknowledged] = useState(false)
  const needsAcknowledgement = acknowledgeLabel !== undefined

  const { titleId, panelProps } = useModal({ onClose, canClose: !confirming })

  return (
    <div
      className="modal-overlay fixed inset-0 bg-black/60 flex items-center justify-center p-4 z-50"
      onClick={onClose}
    >
      <div
        {...panelProps}
        data-testid="confirm-dialog"
        className="bg-slate-100 dark:bg-zinc-900 border border-slate-300 dark:border-zinc-700 rounded-lg w-full max-w-md shadow-2xl modal-max-h flex flex-col"
        onClick={e => e.stopPropagation()}
      >
        <div className="p-4 border-b border-slate-200 dark:border-zinc-800">
          <h3 id={titleId} className="text-lg font-semibold text-slate-800 dark:text-zinc-200">{title}</h3>
        </div>
        <div className="p-4 flex-1 overflow-y-auto space-y-4">
          <div className="text-sm text-fg-muted leading-relaxed">{body}</div>
          {needsAcknowledgement && (
            <label className="flex items-start gap-2 text-sm text-slate-700 dark:text-zinc-300 cursor-pointer pointer-coarse:py-3">
              <input
                type="checkbox"
                checked={acknowledged}
                onChange={e => setAcknowledged(e.target.checked)}
                disabled={confirming}
                className="mt-0.5 rounded border-slate-300 dark:border-zinc-700"
              />
              <span>{acknowledgeLabel}</span>
            </label>
          )}
        </div>
        <div className="p-4 border-t border-slate-200 dark:border-zinc-800 flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            disabled={confirming}
            className="touch-target px-3 py-1.5 text-sm font-medium rounded bg-slate-200 dark:bg-zinc-800 text-slate-700 dark:text-zinc-300 hover:bg-slate-300 dark:hover:bg-zinc-700 disabled:opacity-50"
          >
            {t('common.cancel')}
          </button>
          <button
            type="button"
            onClick={onConfirm}
            disabled={(needsAcknowledgement && !acknowledged) || confirming}
            className="touch-target px-3 py-1.5 text-sm font-medium rounded bg-danger-fill hover:bg-danger-fill-hover text-on-fill disabled:opacity-50"
          >
            {confirming ? confirmingLabel ?? confirmLabel : confirmLabel}
          </button>
        </div>
      </div>
    </div>
  )
}
