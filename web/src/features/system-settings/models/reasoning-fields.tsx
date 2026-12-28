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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import {
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { getGroups } from '@/features/users/api'
import { requireServerSuccess } from '@/lib/server-error-message'

import { SettingsControlGroup } from '../components/settings-form-layout'
import { efforts } from './auto-reasoning-policy'
import type { usePolicyForm } from './use-policy-form'

type PolicyControl = ReturnType<typeof usePolicyForm>['control']

export function EffortField(props: {
  control: PolicyControl
  name: 'overflow_effort' | `tiers.${number}.effort`
  disabled?: boolean
  hideLabel?: boolean
}) {
  const { t } = useTranslation()
  const label =
    props.name === 'overflow_effort'
      ? t('Overflow effort')
      : t('Reasoning effort')
  return (
    <FormField
      control={props.control}
      name={props.name}
      render={({ field }) => (
        <FormItem className={props.hideLabel ? 'space-y-0' : undefined}>
          {!props.hideLabel && <FormLabel>{label}</FormLabel>}
          <FormControl>
            <NativeSelect
              {...field}
              aria-label={props.hideLabel ? label : undefined}
              disabled={props.disabled}
              className={props.hideLabel ? 'h-8' : undefined}
            >
              {efforts.map((effort) => (
                <NativeSelectOption key={effort} value={effort}>
                  {effort}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </FormControl>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}

export function ScopeFields(props: {
  control: PolicyControl
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const groupQuery = useQuery({
    queryKey: ['groups'],
    queryFn: async () => requireServerSuccess(await getGroups()),
    staleTime: 60_000,
    meta: { errorToast: false },
  })
  const availableGroups = [...new Set(groupQuery.data?.data ?? [])].sort()

  return (
    <SettingsControlGroup className='space-y-4'>
      <div>
        <h3 className='text-sm font-medium'>{t('Scope')}</h3>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Enter one value per line. Model patterns accept prefixes, wildcards, or re: expressions.'
          )}
        </p>
      </div>
      <FormField
        control={props.control}
        name='groups'
        render={({ field }) => {
          const selected = String(field.value ?? '')
            .split('\n')
            .map((line) => line.trim())
            .filter(Boolean)
          const options = [...new Set([...availableGroups, ...selected])].map(
            (group) => ({ label: group, value: group })
          )
          return (
            <FormItem>
              <FormLabel>{t('Allowed groups')}</FormLabel>
              <FormControl>
                {options.length > 0 ? (
                  <MultiSelect
                    options={options}
                    selected={selected}
                    onChange={(next) => field.onChange(next.join('\n'))}
                    placeholder={t('All groups when empty')}
                    disabled={props.disabled}
                  />
                ) : (
                  <Textarea
                    {...field}
                    rows={2}
                    disabled={props.disabled}
                    placeholder={t('All groups when empty')}
                  />
                )}
              </FormControl>
              <FormMessage />
            </FormItem>
          )
        }}
      />
      <div className='grid gap-4 sm:grid-cols-2'>
        {(
          [
            { name: 'model_patterns', label: t('Included model patterns') },
            {
              name: 'exclude_model_patterns',
              label: t('Excluded model patterns'),
            },
          ] as const
        ).map((item) => (
          <FormField
            key={item.name}
            control={props.control}
            name={item.name}
            render={({ field }) => (
              <FormItem>
                <FormLabel>{item.label}</FormLabel>
                <FormControl>
                  <Textarea {...field} rows={3} disabled={props.disabled} />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        ))}
      </div>
    </SettingsControlGroup>
  )
}
