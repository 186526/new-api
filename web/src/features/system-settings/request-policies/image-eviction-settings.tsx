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
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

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
import { Textarea } from '@/components/ui/textarea'

import {
  SettingsControlGroup,
  SettingsSwitchContent,
  SettingsSwitchItem,
} from '../components/settings-form-layout'
import {
  defaultEvictPlaceholder,
  evictPlaceholderTokens,
  type ImageCompressionSettings,
} from './image-compression-settings'

export function ImageEvictionSettings() {
  const { t } = useTranslation()
  const form = useFormContext<ImageCompressionSettings>()
  const evictEnabled = useWatch({
    control: form.control,
    name: 'evict_enabled',
  })
  return (
    <SettingsControlGroup className='space-y-4'>
      <h3 className='text-sm font-medium'>
        {t('Evict old images when the image count is over the limit')}
      </h3>
      <FormField
        control={form.control}
        name='evict_enabled'
        render={({ field }) => (
          <SettingsSwitchItem>
            <SettingsSwitchContent>
              <FormLabel>{t('Enable image eviction')}</FormLabel>
              <FormDescription>
                {t(
                  'Replace the oldest images with a text placeholder before the request exceeds the limit, so the client keeps its conversation instead of starting over.'
                )}
              </FormDescription>
            </SettingsSwitchContent>
            <FormControl>
              <Switch checked={field.value} onCheckedChange={field.onChange} />
            </FormControl>
          </SettingsSwitchItem>
        )}
      />
      <div className='grid gap-4 sm:grid-cols-3'>
        {(
          [
            [
              'evict_max_images',
              t('Image limit'),
              t(
                'Applied when the channel sets no limit of its own. 0 follows the upstream: the channel limit first, then the ceiling the upstream last reported.'
              ),
            ],
            [
              'evict_keep_newest',
              t('Keep newest images'),
              t('The newest images are never evicted.'),
            ],
            [
              'evict_low_watermark_percent',
              t('Low watermark (%)'),
              t(
                'Evict down to this percentage of the limit, so the next images do not all evict again.'
              ),
            ],
          ] as const
        ).map(([name, label, description]) => (
          <FormField
            key={name}
            control={form.control}
            name={name}
            render={({ field }) => (
              <FormItem>
                <FormLabel>{label}</FormLabel>
                <FormControl>
                  <Input
                    {...field}
                    type='number'
                    value={Number.isNaN(field.value) ? '' : field.value}
                    onChange={(event) =>
                      field.onChange(event.target.valueAsNumber)
                    }
                    disabled={!evictEnabled}
                  />
                </FormControl>
                <FormDescription>{description}</FormDescription>
                <FormMessage />
              </FormItem>
            )}
          />
        ))}
      </div>
      <FormField
        control={form.control}
        name='evict_placeholder'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Placeholder text')}</FormLabel>
            <FormControl>
              <Textarea {...field} rows={2} disabled={!evictEnabled} />
            </FormControl>
            <FormDescription>
              {t('Placeholders: {{tokens}}', {
                tokens: evictPlaceholderTokens.join(', '),
              })}
            </FormDescription>
            <FormDescription>
              {t('Leave empty to use the default placeholder.')}{' '}
              <span className='text-foreground font-mono'>
                {defaultEvictPlaceholder}
              </span>
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </SettingsControlGroup>
  )
}
