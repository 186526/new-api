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

import { Checkbox } from '@/components/ui/checkbox'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { protocols, type FingerprintOptions as Options } from '../lib/dubias'

type Config = {
  options: Options
  invalid: boolean
  change: (options: Options) => void
}

function protocolSettings(protocol: Options['protocol']) {
  switch (protocol) {
    case 'gemini':
      return { effort: ['minimal', 'low', 'medium', 'high'], tier: [] }
    case 'messages':
      return {
        effort: ['low', 'medium', 'high', 'max'],
        tier: ['fast', 'ultrafast'],
      }
    default:
      return {
        effort: ['none', 'minimal', 'low', 'medium', 'high', 'xhigh'],
        tier: ['flex', 'priority'],
      }
  }
}

function OptionSelect(props: {
  label: string
  value: string
  choices: readonly string[]
  change: (value: string) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  return (
    <Field className='gap-1'>
      <FieldLabel htmlFor={id}>{props.label}</FieldLabel>
      <NativeSelect
        id={id}
        className='w-full'
        value={props.value}
        onChange={(event) => props.change(event.currentTarget.value)}
      >
        {props.choices.map((value) => (
          <NativeSelectOption key={value} value={value}>
            {value || t('Default')}
          </NativeSelectOption>
        ))}
      </NativeSelect>
    </Field>
  )
}

function DetectionFlags(props: Config) {
  const { t } = useTranslation()
  const flags = {
    parallel: t('Parallel requests'),
    tokenizer: t('Tokenizer probe'),
    image: t('Image mode'),
  }
  return (
    <div className='flex flex-wrap gap-x-5 gap-y-2'>
      {(['parallel', 'tokenizer', 'image'] as const).map((key) => (
        <FieldLabel key={key} className='w-auto cursor-pointer gap-2 py-1'>
          <Checkbox
            checked={props.options[key]}
            onCheckedChange={(checked) =>
              props.change({ ...props.options, [key]: checked })
            }
          />
          {flags[key]}
        </FieldLabel>
      ))}
    </div>
  )
}

function Budget(props: Config) {
  const { t } = useTranslation()
  const id = useId()
  return (
    <Field className='gap-1'>
      <FieldLabel htmlFor={id}>{t('Thinking budget')}</FieldLabel>
      <Input
        id={id}
        type='number'
        placeholder='-1 … 24576'
        min={-1}
        max={24576}
        step={1}
        aria-invalid={props.invalid}
        value={props.options.budget ?? ''}
        onChange={(event) => {
          const value = event.currentTarget.value
          props.change({
            ...props.options,
            budget: value === '' ? undefined : Number(value),
            reasoning: undefined,
          })
        }}
      />
      {props.invalid && (
        <span role='alert' className='text-destructive text-xs'>
          {t('Enter an integer from -1 to 24576.')}
        </span>
      )}
    </Field>
  )
}

export function FingerprintOptions(props: Config) {
  const { t } = useTranslation()
  const options = props.options
  const settings = protocolSettings(options.protocol)
  return (
    <section className='space-y-3'>
      <div className='grid gap-3 sm:grid-cols-[1.4fr_1fr_1fr]'>
        <OptionSelect
          label={t('Protocol')}
          choices={Object.values(protocols)}
          value={protocols[options.protocol]}
          change={(value) => {
            const protocol = (
              ['chat', 'responses', 'messages', 'gemini'] as const
            ).find((key) => protocols[key] === value)
            if (protocol) {
              props.change({
                ...options,
                protocol,
                reasoning: undefined,
                tier: undefined,
                budget: undefined,
              })
            }
          }}
        />
        <OptionSelect
          label={t('Reasoning effort')}
          choices={['', ...settings.effort]}
          value={options.reasoning ?? ''}
          change={(value) =>
            props.change({
              ...options,
              reasoning: value || undefined,
              budget: undefined,
            })
          }
        />
        {options.protocol === 'gemini' ? (
          <Budget {...props} />
        ) : (
          <OptionSelect
            label={t('Service tier')}
            choices={['', ...settings.tier]}
            value={options.tier ?? ''}
            change={(value) =>
              props.change({ ...options, tier: value || undefined })
            }
          />
        )}
      </div>
      <DetectionFlags {...props} />
      {options.image && (
        <p className='text-muted-foreground text-xs'>
          {t('Requires image input. Text references may match less closely.')}
        </p>
      )}
    </section>
  )
}
