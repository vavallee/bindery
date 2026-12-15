import { useTranslation } from 'react-i18next'

interface Props {
  provider: string
  date: string | null | undefined
  className?: string
}

// The credit, with the date the record was retrieved, for the providers that
// ask for both wherever their data is shown: BnF's Licence Ouverte (#3144)
// and the BNE's reuse conditions (#4479). Nothing for any other provider.
export default function SourceCredit({ provider, date, className }: Props) {
  const { t } = useTranslation()
  if (!date || (provider !== 'bnf' && provider !== 'bne')) return null
  return (
    <span className={className} data-testid={`${provider}-source-credit`}>
      {provider === 'bnf'
        ? t('common.bnfSourceCredit', { date, defaultValue: 'Data from the BnF, Licence Ouverte / Open Licence 2.0, retrieved {{date}}' })
        : t('common.bneSourceCredit', { date, defaultValue: 'Origen de los datos: Biblioteca Nacional de España (CC0 1.0), retrieved {{date}}' })}
    </span>
  )
}
