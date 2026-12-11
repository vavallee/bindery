import { useTranslation } from 'react-i18next'
import { KNOWN_LANGUAGES } from '../../util/knownLanguages'
import { displayLanguageName } from '../../util/language'

// The choices of a request's language picker: none, then the known languages
// named in the interface language. current is offered too when it is outside
// that list, as a request made through the API can be.
export default function LanguageOptions({ current }: { current?: string }) {
  const { t, i18n } = useTranslation()
  const codes = KNOWN_LANGUAGES.map(l => l.code)
  if (current && !codes.includes(current)) codes.push(current)
  return (
    <>
      <option value="">{t('requests.defaultLanguage')}</option>
      {codes.map(code => <option key={code} value={code}>{displayLanguageName(code, i18n?.resolvedLanguage)}</option>)}
    </>
  )
}
