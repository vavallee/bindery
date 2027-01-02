import { useTranslation } from 'react-i18next'
import Alert from './Alert'
import { useOnline } from '../util/useOnline'

// A strip shown while the browser reports no network, so a failed save or a
// page that will not open has a visible reason. It disappears by itself when
// the connection is back.
export default function OfflineNotice() {
  const { t } = useTranslation()
  const online = useOnline()
  if (online) return null
  return (
    <div className="max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 pt-4">
      <Alert tier="warning" testId="offline-notice">{t('errors.offlineBanner', 'You appear to be offline. Bindery will keep what is on screen, but changes cannot be saved until the connection is back.')}</Alert>
    </div>
  )
}
