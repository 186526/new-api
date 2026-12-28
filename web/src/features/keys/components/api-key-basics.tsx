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
import { KeyRound } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import {
  SideDrawerSection,
  SideDrawerSectionHeader,
  sideDrawerSwitchItemClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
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
import { RelatedPolicyLink } from '@/features/system-settings/request-policies/related-policy-link'

import { ApiKeyGroupCombobox } from './api-key-group-combobox'
import { AutoGroupOrderEditor } from './auto-group-order-editor'
import type { useApiKeyEditor } from './use-api-key-editor'

export function ApiKeyBasics({
  editor,
}: {
  editor: ReturnType<typeof useApiKeyEditor>
}) {
  const { t } = useTranslation()
  const {
    form,
    groups,
    selectedGroup,
    autoGroupsMode,
    globalAutoGroupOptions,
    maxAutoGroups,
    handleSetExpiry,
    isUpdate,
  } = editor
  return (
    <SideDrawerSection>
      <SideDrawerSectionHeader
        title={t('Basic Information')}
        description={t('Set API key basic information')}
        icon={<KeyRound className='size-4' />}
        iconTone='info'
      />
      <FormField
        control={form.control}
        name='name'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Name')}</FormLabel>
            <FormControl>
              <Input {...field} placeholder={t('Enter a name')} />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='group'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Group')}</FormLabel>
            <FormControl>
              <ApiKeyGroupCombobox
                options={groups}
                value={field.value}
                onValueChange={(group) => {
                  field.onChange(group)
                  if (group === 'auto') {
                    form.setValue('cross_group_retry', true, {
                      shouldDirty: true,
                    })
                    return
                  }
                  form.setValue('cross_group_retry', false, {
                    shouldDirty: true,
                  })
                }}
                placeholder={t('Select a group')}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      {selectedGroup === 'auto' && (
        <FormField
          control={form.control}
          name='auto_groups'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Auto group order')}</FormLabel>
              <FormDescription>
                {t('Choose and order the groups this API key will try.')}
              </FormDescription>
              <FormControl>
                <AutoGroupOrderEditor
                  value={field.value}
                  mode={autoGroupsMode}
                  options={groups}
                  globalOptions={globalAutoGroupOptions}
                  maxCount={maxAutoGroups}
                  onChange={(value) => {
                    form.setValue('auto_groups_mode', value.mode, {
                      shouldDirty: true,
                      shouldValidate: false,
                    })
                    form.setValue(
                      'auto_groups',
                      value.groups.slice(0, maxAutoGroups),
                      {
                        shouldDirty: true,
                        shouldValidate: true,
                      }
                    )
                  }}
                />
              </FormControl>
              <FormMessage />
            </FormItem>
          )}
        />
      )}

      {selectedGroup === 'auto' && (
        <FormField
          control={form.control}
          name='cross_group_retry'
          render={({ field }) => (
            <FormItem className={sideDrawerSwitchItemClassName()}>
              <div className='flex flex-col gap-0.5'>
                <FormLabel className='text-sm'>
                  {t('Cross-group retry')}
                </FormLabel>
                <FormDescription className='line-clamp-2 text-xs sm:line-clamp-none'>
                  {t(
                    'When enabled, if channels in the current group fail, it will try channels in the next group in order.'
                  )}
                  <RelatedPolicyLink section='routing' />
                </FormDescription>
              </div>
              <FormControl>
                <Switch
                  checked={!!field.value}
                  onCheckedChange={field.onChange}
                />
              </FormControl>
            </FormItem>
          )}
        />
      )}

      <FormField
        control={form.control}
        name='expired_time'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Expiration Time')}</FormLabel>
            <div className='grid gap-2 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-center'>
              <FormControl>
                <DateTimePicker
                  value={field.value ?? undefined}
                  onChange={(date) => field.onChange(date ?? null)}
                  placeholder={t('Never expires')}
                  className='min-w-0 [&_input[type=time]]:w-24 sm:[&_input[type=time]]:w-32'
                />
              </FormControl>
              <div className='grid grid-cols-4 gap-2 sm:flex'>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(0, 0, 0)}
                >
                  {t('Never')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(1, 0, 0)}
                >
                  {t('1 Month')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(0, 1, 0)}
                >
                  {t('1 Day')}
                </Button>
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  className='px-2 text-xs sm:px-3 sm:text-sm'
                  onClick={() => handleSetExpiry(0, 0, 1)}
                >
                  {t('1 Hour')}
                </Button>
              </div>
            </div>
            <FormMessage />
          </FormItem>
        )}
      />

      {!isUpdate && (
        <FormField
          control={form.control}
          name='tokenCount'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Quantity')}</FormLabel>
              <FormControl>
                <Input
                  {...field}
                  type='number'
                  min={1}
                  max={100}
                  step={1}
                  value={Number.isNaN(field.value) ? '' : (field.value ?? '')}
                  placeholder={t('Number of keys to create')}
                  onChange={(event) =>
                    field.onChange(event.target.valueAsNumber)
                  }
                />
              </FormControl>
              <FormDescription>
                {t('All keys in the batch share the same name and settings.')}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      )}
    </SideDrawerSection>
  )
}
