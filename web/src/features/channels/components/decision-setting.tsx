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
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { JsonCodeEditor } from '@/components/json-code-editor'
import { Checkbox } from '@/components/ui/checkbox'
import {
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { decisionProtocols } from '@/lib/decision-protocols'

import type { ChannelFormValues } from '../lib/channel-form'
import {
  decisionChannelTypes,
  decisionPresets,
  type DecisionSettings,
} from '../lib/decision-settings'

function Restrictions<Value extends string>(props: {
  label: string
  values?: Value[]
  choices: [Value, string][]
  onChange: (values: Value[]) => void
  inherit?: boolean
}) {
  const { t } = useTranslation()
  const selected = props.values ?? []
  return (
    <fieldset className='flex flex-wrap gap-3'>
      <legend className='text-muted-foreground mb-2 text-xs'>
        {props.label} {props.inherit && !selected.length && t('Default')}
      </legend>
      {props.choices.map(([key, label]) => (
        <Label key={key} className='text-xs'>
          <Checkbox
            checked={selected.includes(key)}
            onCheckedChange={(on) =>
              props.onChange(
                on
                  ? [...selected, key]
                  : selected.filter((value) => value !== key)
              )
            }
          />
          {label}
        </Label>
      ))}
    </fieldset>
  )
}

function DecisionFields(props: {
  channelType: number
  value: DecisionSettings
  onChange: (next: DecisionSettings) => void
}) {
  const { t } = useTranslation()
  const { value } = props
  const update = (patch: Partial<DecisionSettings>) =>
    props.onChange({ ...value, ...patch })
  const automatic = t('Default')
  const selects = [
    {
      key: 'provider',
      label: t('Provider preset'),
      options: Object.fromEntries(decisionPresets.map((id) => [id, id])),
    },
    { key: 'protocol', label: t('Protocol'), options: decisionProtocols },
    {
      key: 'auth',
      label: t('Authentication'),
      options: {
        bearer: 'Bearer',
        'api-key': 'api-key',
        'x-goog-api-key': 'x-goog-api-key',
      },
    },
  ] as const
  const toggles = [
    ['allow_images', t('Images')],
    ['allow_long_context', t('Long context')],
    ['allow_web', t('Web grounding')],
    ['store', t('Allow storage')],
  ] as const
  return (
    <>
      <div className='grid gap-3 sm:grid-cols-2'>
        {selects
          .filter((item) => item.key !== 'provider' || props.channelType === 66)
          .map((item) => (
            <Label key={item.key} className='grid gap-1'>
              {item.label}
              <NativeSelect
                className='w-full'
                value={value[item.key] ?? ''}
                onChange={(event) => update({ [item.key]: event.target.value })}
              >
                <NativeSelectOption value=''>{automatic}</NativeSelectOption>
                {Object.entries(item.options).map(([id, label]) => (
                  <NativeSelectOption key={id} value={id}>
                    {label}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </Label>
          ))}
        <Label className='grid gap-1'>
          {t('Request path')}
          <Input
            placeholder={automatic}
            value={value.path ?? ''}
            onChange={(e) => update({ path: e.target.value })}
          />
        </Label>
        <Label className='grid gap-1'>
          {t('Region')}
          <Input
            value={value.region ?? ''}
            onChange={(e) => update({ region: e.target.value })}
          />
        </Label>
        {(
          [
            ['max_questions', t('Max questions')],
            ['max_images', t('Max images')],
            ['context', t('Context length')],
          ] as const
        ).map(([key, label]) => (
          <Label key={key} className='grid gap-1'>
            {label}
            <Input
              type='number'
              min={0}
              placeholder={automatic}
              value={value[key] ?? ''}
              onChange={(e) =>
                update({
                  [key]: e.target.value ? Number(e.target.value) : undefined,
                })
              }
            />
          </Label>
        ))}
      </div>
      <div className='flex flex-wrap gap-3'>
        {toggles.map(([key, label]) => (
          <Label key={key}>
            <Switch
              checked={value[key] ?? false}
              onCheckedChange={(on) => update({ [key]: on })}
            />
            {label}
          </Label>
        ))}
      </div>
      <Restrictions
        inherit
        label={t('Limit question types')}
        values={value.question_types}
        choices={[
          ['noul', 'noul'],
          ['choice', 'choice'],
          ['score', 'score'],
          ['box', 'box'],
        ]}
        onChange={(question_types) => update({ question_types })}
      />
      <Restrictions
        inherit
        label={t('Limit media')}
        values={value.media}
        choices={[
          ['image', t('Images')],
          ['remote', t('Remote images')],
          ['multipart', 'Multipart'],
          ['audio', t('Audio')],
          ['video', t('Video')],
          ['pdf', 'PDF'],
        ]}
        onChange={(media) => update({ media })}
      />
      <Restrictions
        label={t('Allowed conversions')}
        values={value.loss}
        choices={[
          ['flatten_messages', t('Flatten messages')],
          ['stringify_structured_input', t('Convert input to text')],
          ['stringify_descriptions', t('Convert descriptions to text')],
          ['allow_image_reordering', t('Reorder images')],
          ['omit_optional_metadata', t('Omit optional metadata')],
        ]}
        onChange={(loss) => update({ loss })}
      />
    </>
  )
}

export function DecisionSetting(props: {
  channelType: number
  disabled: boolean
}) {
  const { t } = useTranslation()
  const { control } = useFormContext<ChannelFormValues>()
  if (!decisionChannelTypes.has(props.channelType)) return null
  return (
    <details className='space-y-4 rounded-lg border p-3'>
      <summary className='cursor-pointer text-sm font-medium'>
        {t('Decision models')}
      </summary>
      <fieldset disabled={props.disabled} className='space-y-4'>
        <FormField
          control={control}
          name='decision'
          render={({ field }) => (
            <FormItem className='space-y-3'>
              <FormLabel>
                {t('Decision API')}
                <NativeSelect
                  value={String(field.value?.enabled ?? '')}
                  onChange={(e) =>
                    field.onChange({
                      ...field.value,
                      enabled: e.target.value
                        ? e.target.value === 'true'
                        : undefined,
                    })
                  }
                >
                  <NativeSelectOption value=''>
                    {t('Default')}
                  </NativeSelectOption>
                  <NativeSelectOption value='true'>
                    {t('Enabled')}
                  </NativeSelectOption>
                  <NativeSelectOption value='false'>
                    {t('Disabled')}
                  </NativeSelectOption>
                </NativeSelect>
              </FormLabel>
              {field.value?.enabled !== false && (
                <DecisionFields
                  channelType={props.channelType}
                  value={field.value ?? {}}
                  onChange={field.onChange}
                />
              )}
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={control}
          name='decisionModels'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Model limits (JSON)')}</FormLabel>
              <JsonCodeEditor
                ariaLabel={t('Model limits (JSON)')}
                value={field.value ?? '{}'}
                onChange={field.onChange}
                disabled={props.disabled}
                heightClassName='h-32'
              />
              <FormMessage />
            </FormItem>
          )}
        />
      </fieldset>
    </details>
  )
}
