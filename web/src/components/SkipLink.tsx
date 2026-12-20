import type { MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'

export const MAIN_CONTENT_ID = 'main-content'

// First focusable element of a page. It is hidden until it takes focus, then
// moves focus to the <main> region. The click is handled here instead of left
// to the browser so the address bar and the history stay as they are: with
// BrowserRouter a bare "#main-content" would add a history entry and, behind a
// <base> tag, could resolve against another path.
export default function SkipLink() {
  const { t } = useTranslation()
  const go = (e: MouseEvent<HTMLAnchorElement>) => {
    const main = document.getElementById(MAIN_CONTENT_ID)
    if (!main) return
    e.preventDefault()
    main.focus()
    main.scrollIntoView?.({ block: 'start' })
  }
  return (
    <a
      href={`#${MAIN_CONTENT_ID}`}
      onClick={go}
      className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-link-fill focus:px-4 focus:py-2 focus:text-sm focus:font-medium focus:text-on-fill"
    >
      {t('nav.skipToContent')}
    </a>
  )
}
