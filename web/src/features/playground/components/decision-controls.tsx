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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { formatQuotaWithCurrency } from '@/lib/currency'
import {
  type DecisionProtocol,
  decisionProtocols,
} from '@/lib/decision-protocols'

export function ProtocolPicker(props: {
  value: DecisionProtocol
  onChange: (value: DecisionProtocol) => void
  disabled: boolean
  target?: boolean
}) {
  const id = useId()
  const { t } = useTranslation()
  return (
    <Field className='w-44'>
      <FieldLabel htmlFor={id}>
        {props.target ? t('Target protocol') : t('Protocol')}
      </FieldLabel>
      <NativeSelect
        id={id}
        value={props.value}
        disabled={props.disabled}
        onChange={(event) => {
          const selected = event.currentTarget.value
          if (
            selected === 'systemone' ||
            selected === 'openai_decisions' ||
            selected === 'gemini_decisions'
          ) {
            props.onChange(selected)
          }
        }}
      >
        {Object.entries(decisionProtocols).map(([value, label]) => (
          <NativeSelectOption key={value} value={value}>
            {label}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </Field>
  )
}

export function ConversionPreview(props: {
  onPreview: (target: DecisionProtocol) => void
  disabled: boolean
  defaultTarget: DecisionProtocol
}) {
  const { t } = useTranslation()
  const [target, setTarget] = useState(props.defaultTarget)
  return (
    <div className='flex flex-wrap items-end gap-2'>
      <ProtocolPicker
        target
        value={target}
        onChange={setTarget}
        disabled={props.disabled}
      />
      <Button
        variant='outline'
        type='button'
        disabled={props.disabled}
        onClick={() => props.onPreview(target)}
      >
        {t('Conversion preview')}
      </Button>
    </div>
  )
}

export function DecisionCost({ quota }: { quota?: number }) {
  const { t } = useTranslation()
  if (quota === undefined) return null
  return (
    <p className='text-sm'>
      {t('Cost')} {formatQuotaWithCurrency(quota)}
    </p>
  )
}

export function PreviewResult({ body }: { body: unknown }) {
  const { t } = useTranslation()
  return (
    <section>
      <h3 className='mb-2 text-sm font-medium'>{t('Conversion preview')}</h3>
      <pre className='bg-muted max-h-96 overflow-auto rounded-lg p-3 text-xs break-all whitespace-pre-wrap'>
        {JSON.stringify(body, null, 2)}
      </pre>
    </section>
  )
}
