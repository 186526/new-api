/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useTranslation } from 'react-i18next'

import { HookCodeEditor } from '@/components/hook-code-editor'
import { Field, FieldLabel } from '@/components/ui/field'

import type { UserHookTestMode } from '../types'

const phaseLabels: Partial<Record<UserHookTestMode, string>> = {
  request: 'Request script',
  redact: 'Redaction script',
  response: 'Response script',
  observe: 'Observation script',
}

export function HookScriptEditor(props: {
  value: string
  phase: 'request' | 'response' | 'observe' | 'redact'
  onChange: (value: string) => void
  errorLine?: number
  invalid?: boolean
  maxBytes?: number
}) {
  const { t } = useTranslation()
  const fullLabel = t(phaseLabels[props.phase] ?? 'Script')
  return (
    <Field data-invalid={props.invalid || undefined}>
      <FieldLabel>{fullLabel}</FieldLabel>
      <HookCodeEditor
        value={props.value}

        hookScope='user'
        maxBytes={props.maxBytes}
        onChange={props.onChange}
        readOnly={false}
        errorLine={props.errorLine}
        className='font-mono text-xs'
        minHeight='18rem'
        height='22rem'
        ariaLabel={fullLabel}
      />
    </Field>
  )
}
