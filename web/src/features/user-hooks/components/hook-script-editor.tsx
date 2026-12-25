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

import {
  MonacoEditor,
  type MonacoEditorHandle,
  type MonacoEditorTypesLib,
} from '@/components/monaco-editor'
import { Field, FieldLabel } from '@/components/ui/field'

import type { UserHookTestMode } from '../types'

const phaseLabels: Partial<Record<UserHookTestMode, string>> = {
  request: 'Request script',
  redact: 'Redaction script',
  response: 'Response script',
  observe: 'Observation script',
}

export function HookScriptEditor(props: {
  id: string
  value: string
  phase: 'request' | 'response' | 'observe' | 'redact'
  initialLine: number
  refreshKey: number
  onChange: (value: string) => void
  typesLib?: MonacoEditorTypesLib
  typesLoading: boolean
  onMount?: (editor: MonacoEditorHandle) => void
  invalid?: boolean
}) {
  const { t } = useTranslation()
  const fullLabel = t(phaseLabels[props.phase] ?? 'Script')
  return (
    <Field data-invalid={props.invalid || undefined}>
      <FieldLabel>
        {fullLabel}
        {props.typesLoading && (
          <span className='text-muted-foreground text-xs font-normal'>
            {t('Loading types...')}
          </span>
        )}
      </FieldLabel>
      <MonacoEditor
        key={`${props.id}-${props.refreshKey}`}
        value={props.value}
        language='javascript'
        onChange={props.onChange}
        typesLib={props.typesLib}
        readOnly={false}
        onMount={(handle) => {
          props.onMount?.(handle)
          if (props.initialLine > 0) handle.revealLine(props.initialLine)
        }}
        className='border-input bg-background min-h-72 rounded-lg border font-mono text-xs focus-within:outline-hidden'
        minHeight='18rem'
        ariaLabel={fullLabel}
      />
    </Field>
  )
}
