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

import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { CHANNEL_TYPE_ANTIGRAVITY } from '../constants'
import type { ChannelFormValues } from '../lib/channel-form'

const LEVELS = [
  { value: '0', label: 'Off' },
  { value: '1', label: 'Request wrapping' },
  { value: '2', label: 'System instruction' },
  { value: '3', label: 'Full client context' },
] as const

export function AntigravityImpersonationSetting(props: {
  channelType: number
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  if (props.channelType !== CHANNEL_TYPE_ANTIGRAVITY) return null

  const items = LEVELS.map((item) => ({
    value: item.value,
    label: t(item.label),
  }))

  return (
    <FormField
      control={form.control}
      name='antigravity_client_impersonation'
      render={({ field }) => (
        <FormItem>
          <FormLabel>{t('Client impersonation')}</FormLabel>
          <Select
            disabled={props.disabled}
            items={items}
            value={String(field.value ?? 0)}
            onValueChange={(value) =>
              field.onChange(Number(value) as 0 | 1 | 2 | 3)
            }
          >
            <FormControl>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
            </FormControl>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {items.map((item) => (
                  <SelectItem key={item.value} value={item.value}>
                    {item.label}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
          <FormDescription>
            {t(
              'Higher levels reproduce more of the Antigravity CLI request. Off sends the request unchanged.'
            )}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
