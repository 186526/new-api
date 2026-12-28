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
import type { Control, ControllerRenderProps } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'

import {
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { safeNumberFieldProps } from '../utils/numeric-field'
import type {
  Backend,
  NumberFieldName,
  SafeguardFormValues,
} from './safeguard-form'

const backendModelFields = {
  systemone: {
    model: 'sysoneModel',
    group: 'sysoneGroup',
    modelLabel: 'System One judge model',
    groupDescription: 'The System One judge is selected from this group.',
  },
  llm: {
    model: 'llmModel',
    group: 'llmGroup',
    modelLabel: 'LLM judge model',
    groupDescription: 'The LLM judge is selected from this group.',
  },
} as const

export function BackendModelField(props: {
  control: Control<SafeguardFormValues>
  backend: Backend
  names: string[]
  systemOne: boolean
  catalogPending: boolean
}) {
  const { t } = useTranslation()
  const fields = backendModelFields[props.backend]
  return (
    <FormField
      control={props.control}
      name={fields.model}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t(fields.modelLabel)}</FormLabel>
          <FormControl>
            <Combobox
              id={field.name}
              name={field.name}
              options={props.names.map((name) => ({
                value: name,
                label: name,
              }))}
              value={field.value}
              allowCustomValue
              disabled={props.catalogPending}
              placeholder={t('Select a model')}
              searchPlaceholder={t('Enter a model name')}
              onValueChange={field.onChange}
              aria-label={t(fields.modelLabel)}
            />
          </FormControl>
          <FormDescription>
            {props.systemOne
              ? t('Only models with the systemone endpoint type.')
              : t('Any enabled model in the selected group.')}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

export function BackendGroupField(props: {
  control: Control<SafeguardFormValues>
  backend: Backend
  groups: string[]
}) {
  const { t } = useTranslation()
  const fields = backendModelFields[props.backend]
  return (
    <FormField
      control={props.control}
      name={fields.group}
      render={({ field }) => (
        <FormItem>
          <FormLabel>
            {props.backend === 'systemone'
              ? t('System One judge group')
              : t('LLM judge group')}
          </FormLabel>
          <FormControl>
            <Combobox
              id={field.name}
              name={field.name}
              options={props.groups.map((group) => ({
                value: group,
                label: group,
              }))}
              value={field.value}
              allowCustomValue
              placeholder={t('Select a group')}
              searchPlaceholder={t('Enter a group name')}
              onValueChange={field.onChange}
              className='w-full'
              aria-label={
                props.backend === 'systemone'
                  ? t('System One judge group')
                  : t('LLM judge group')
              }
            />
          </FormControl>
          <div className='text-muted-foreground flex flex-wrap gap-1 text-xs'>
            {props.groups.slice(0, 6).map((group) => (
              <Button
                key={group}
                type='button'
                variant='outline'
                size='sm'
                className='h-6 px-2 text-xs'
                onClick={() => field.onChange(group)}
              >
                {group}
              </Button>
            ))}
          </div>
          <FormDescription>{t(fields.groupDescription)}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

type SwitchPolicyFieldProps = {
  control: Control<SafeguardFormValues>
  name: 'enabled' | 'fallbackToLlm'
  label: string
  description: string
}

export function SwitchPolicyField(props: SwitchPolicyFieldProps) {
  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field }) => (
        <SettingsSwitchItem>
          <SettingsSwitchContent>
            <FormLabel>{props.label}</FormLabel>
            <FormDescription>{props.description}</FormDescription>
          </SettingsSwitchContent>
          <FormControl>
            <Switch
              name={field.name}
              checked={field.value}
              onCheckedChange={field.onChange}
            />
          </FormControl>
        </SettingsSwitchItem>
      )}
    />
  )
}

type NumberPolicyFieldProps = {
  control: Control<SafeguardFormValues>
  name: NumberFieldName
  label: string
  description: string
  min: number
  max: number
  disabled?: boolean
}

export function NumberPolicyField(props: NumberPolicyFieldProps) {
  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field }) => (
        <FormItem>
          <FormLabel>{props.label}</FormLabel>
          <FormControl>
            <Input
              type='number'
              min={props.min}
              max={props.max}
              step={1}
              disabled={props.disabled}
              {...safeNumberFieldProps(
                field as ControllerRenderProps<
                  SafeguardFormValues,
                  NumberFieldName
                >
              )}
            />
          </FormControl>
          <FormDescription>{props.description}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
