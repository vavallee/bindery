import { useId, type ReactNode } from 'react'
import { Link } from 'react-router'
import { useTranslation } from 'react-i18next'
import { btn, btnSize } from './buttons'
import { useNoDownloadClient } from './useNoDownloadClient'

interface Props {
  onClick: () => void
  /** Native disabled, for busy and nothing-to-search states. */
  disabled?: boolean
  /** Button size; the colour comes from this component. */
  size: 'sm' | 'md'
  /** Layout classes only, for example ml-auto in a flex header. */
  className?: string
  /** Colour classes while a client exists. Defaults to the primary button. */
  activeClassName?: string
  /** Tooltip while a client exists. */
  title?: string
  children: ReactNode
}

// A search button that stops looking like the main action when nothing it finds
// could be downloaded (#4760). With no download client enabled it turns
// secondary, takes aria-disabled and ignores clicks, and says why in visible
// text with a link to the fix, so keyboard and touch users get the reason too
// (a title attribute reaches neither). It stays focusable so the reason can be
// reached. With the answer loading or unknown it is the ordinary button.
export default function ClientAwareSearchButton({
  onClick, disabled, size, className = '', activeClassName = btn.primary, title, children,
}: Props) {
  const { t } = useTranslation()
  const noClient = useNoDownloadClient()
  const reasonId = useId()
  const reason = t('search.addClientToDownload', 'Add a download client to download results')
  return (
    <>
      <button
        type="button"
        onClick={noClient ? undefined : onClick}
        disabled={disabled}
        aria-disabled={noClient || undefined}
        aria-describedby={noClient ? reasonId : undefined}
        title={noClient ? reason : title}
        className={`${noClient ? `${btn.secondary} opacity-60 cursor-not-allowed` : activeClassName} ${size === 'sm' ? btnSize.sm : btnSize.md} ${className}`}
      >
        {children}
      </button>
      {noClient && (
        <Link id={reasonId} to="/settings?tab=clients" className="touch-target text-xs text-accent-text underline self-center">
          {reason}
        </Link>
      )}
    </>
  )
}
