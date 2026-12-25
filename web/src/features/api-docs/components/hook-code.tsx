import { useTranslation } from 'react-i18next'

import { DocsCode } from './docs-code'

/** A copy-ready script block in the docs idiom. */
export function HookCode(props: { title: string; code: string }) {
  const { t } = useTranslation()
  return (
    <DocsCode code={props.code} title={props.title} copyLabel={t('Copy')} />
  )
}
