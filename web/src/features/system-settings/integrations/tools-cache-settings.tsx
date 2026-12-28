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
import { ChevronDown } from 'lucide-react'
import { useId } from 'react'
import { useFormContext } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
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
import { cn } from '@/lib/utils'

import {
  SettingsFormGrid,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import { safeNumberFieldProps } from '../utils/numeric-field'
import type { ToolsProxyFormValues } from './tools-proxy-form'

type ToolsCacheSettingsProps = {
  advancedOpen: boolean
  setAdvancedOpen: (open: boolean) => void
  supportsFallback: boolean
  supportsFetchLimit: boolean
}
export function ToolsCacheSettings(props: ToolsCacheSettingsProps) {
  const { t } = useTranslation()
  const form = useFormContext<ToolsProxyFormValues>()
  const cacheTitleId = useId()
  return (
    <div
      role='group'
      aria-labelledby={cacheTitleId}
      className='flex min-w-0 flex-col gap-4'
    >
      <h4 id={cacheTitleId} className='font-medium'>
        {t('Cache and retries')}
      </h4>
      <SettingsFormGrid>
        <FormField
          control={form.control}
          name='websearch_setting.search_cache_ttl_seconds'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Search cache TTL (seconds)')}</FormLabel>
              <FormControl>
                <Input
                  type='number'
                  min={-1}
                  step={1}
                  {...safeNumberFieldProps(field)}
                />
              </FormControl>
              <FormDescription>
                {t(
                  '0 uses the built-in 600 seconds. -1 disables the search cache.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
        <FormField
          control={form.control}
          name='websearch_setting.fetch_cache_ttl_seconds'
          render={({ field }) => (
            <FormItem>
              <FormLabel>{t('Fetch cache TTL (seconds)')}</FormLabel>
              <FormControl>
                <Input
                  type='number'
                  min={-1}
                  step={1}
                  {...safeNumberFieldProps(field)}
                />
              </FormControl>
              <FormDescription>
                {t(
                  '0 uses the built-in 3600 seconds. -1 disables the fetch cache.'
                )}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
      </SettingsFormGrid>

      <Collapsible
        open={props.advancedOpen}
        onOpenChange={props.setAdvancedOpen}
      >
        <div className='rounded-lg border px-3.5 py-2.5'>
          <CollapsibleTrigger
            render={
              <button
                type='button'
                className='flex w-full items-center justify-between gap-2 py-1 text-left text-sm font-medium'
              />
            }
          >
            <span>{t('Advanced network & legacy settings')}</span>
            <ChevronDown
              className={cn(
                'text-muted-foreground size-4 transition-transform',
                props.advancedOpen && 'rotate-180'
              )}
              aria-hidden='true'
            />
          </CollapsibleTrigger>
          <CollapsibleContent className='pt-3'>
            <SettingsFormGrid>
              {props.supportsFallback && (
                <FormField
                  control={form.control}
                  name='websearch_setting.fallback_enabled'
                  render={({ field }) => (
                    <SettingsSwitchItem>
                      <SettingsSwitchContent>
                        <FormLabel>
                          {t('Inject default search parameters')}
                        </FormLabel>
                      </SettingsSwitchContent>
                      <FormControl>
                        <Switch
                          checked={field.value ?? false}
                          onCheckedChange={field.onChange}
                        />
                      </FormControl>
                    </SettingsSwitchItem>
                  )}
                />
              )}
              {props.supportsFetchLimit && (
                <FormField
                  control={form.control}
                  name='websearch_setting.local_fetch_max_bytes'
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>{t('Local fetch limit (bytes)')}</FormLabel>
                      <FormControl>
                        <Input
                          type='number'
                          min={1}
                          max={8 * 1024 * 1024}
                          step={1}
                          {...safeNumberFieldProps(field)}
                        />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              )}
              <FormField
                control={form.control}
                name='websearch_setting.redirect_cache_ttl_seconds'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Redirect cache TTL (seconds)')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={-1}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        '0 uses the built-in 86400 seconds. -1 disables the redirect cache.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='websearch_setting.response_header_timeout_seconds'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {t('Response header timeout (seconds)')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t('0 uses the built-in 25 seconds.')}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='websearch_setting.retry_attempts'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Retry attempts')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        min={0}
                        max={5}
                        readOnly
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Legacy setting. Tool requests are not retried after sending.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
              <FormField
                control={form.control}
                name='websearch_setting.retry_base_delay_milliseconds'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {t('Retry base delay (milliseconds)')}
                    </FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        readOnly
                        min={0}
                        step={1}
                        {...safeNumberFieldProps(field)}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(
                        'Legacy setting. Tool requests are not retried after sending.'
                      )}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </SettingsFormGrid>
          </CollapsibleContent>
        </div>
      </Collapsible>
    </div>
  )
}
