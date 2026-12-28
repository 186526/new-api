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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Field,
  FieldDescription,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldSet,
} from '@/components/ui/field'
import {
  FormControl,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'

type ApiKeyAccessLimitsProps = {
  models: string[]
  value: string[]
  safeguardEnabled: boolean
  onChange: (value: string[]) => void
}

export function ApiKeyAccessLimits(props: ApiKeyAccessLimitsProps) {
  const { t } = useTranslation()
  const id = useId()
  const tools = [
    { value: 'tools-search', label: t('Web search') },
    {
      value: 'tools-fetch',
      label: t('keys.toolPermissions.fetch', {
        defaultValue: 'Fetch web pages',
      }),
    },
    ...(props.safeguardEnabled
      ? [{ value: 'tools-safeguard', label: t('Safety classifier') }]
      : []),
  ]
  const toolValues = new Set(tools.map((tool) => tool.value))
  const selected = new Set(props.value)

  function changeModels(models: string[]): void {
    const nextModels = new Set(models)
    props.onChange([
      ...props.value.filter(
        (value) => toolValues.has(value) || nextModels.has(value)
      ),
      ...models.filter((model) => !selected.has(model)),
    ])
  }

  return (
    <>
      <FormItem>
        <FormLabel>{t('Model Limits')}</FormLabel>
        <FormControl>
          <MultiSelect
            options={props.models
              .filter((model) => !toolValues.has(model))
              .map((model) => ({ label: model, value: model }))}
            selected={props.value.filter((value) => !toolValues.has(value))}
            onChange={changeModels}
            placeholder={t('Select models')}
          />
        </FormControl>
        <FormMessage />
      </FormItem>
      <FieldSet aria-describedby={`${id}-status`} className='gap-2'>
        <FieldLegend variant='label'>
          {t('keys.toolPermissions.title', {
            defaultValue: 'Tool permissions',
          })}
        </FieldLegend>
        <FieldGroup className='gap-2'>
          {tools.map((tool) => {
            const checkboxId = `${id}-${tool.value}`
            return (
              <Field key={tool.value} orientation='horizontal'>
                <Checkbox
                  id={checkboxId}
                  name='model_limits'
                  value={tool.value}
                  nativeButton
                  render={<button type='button' />}
                  checked={selected.has(tool.value)}
                  onCheckedChange={(checked) => {
                    if (checked === selected.has(tool.value)) return
                    props.onChange(
                      checked
                        ? [...props.value, tool.value]
                        : props.value.filter((value) => value !== tool.value)
                    )
                  }}
                />
                <FieldLabel htmlFor={checkboxId}>{tool.label}</FieldLabel>
              </Field>
            )
          })}
        </FieldGroup>
        <FieldDescription id={`${id}-status`} role='status'>
          {props.value.length === 0
            ? t('keys.accessLimits.unrestricted', {
                defaultValue:
                  'No limits: this key can use any available models and tools.',
              })
            : t('keys.accessLimits.restricted', {
                defaultValue:
                  'This key can use only the selected models and tools.',
              })}
        </FieldDescription>
      </FieldSet>
    </>
  )
}
