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
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import { CHANNEL_TYPE_MISTRAL } from '../constants'
import type { ChannelFormValues } from '../lib/channel-form'

export function MistralBillingLedgerSetting(props: {
  channelType: number
  disabled?: boolean
}) {
  const { t } = useTranslation()
  const form = useFormContext<ChannelFormValues>()
  if (props.channelType !== CHANNEL_TYPE_MISTRAL) return null

  const items = [
    { value: 'auto', label: t('Auto') },
    { value: 'vibe', label: t('Vibe allowance') },
    { value: 'api', label: t('API allowance') },
  ]

  return (
    <>
      <FormField
        control={form.control}
        name='mistral_billing_ledger'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Billing allowance')}</FormLabel>
            <Select
              disabled={props.disabled}
              items={items}
              value={field.value ?? 'auto'}
              onValueChange={field.onChange}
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
                'Auto draws from the Vibe allowance and moves to the API allowance when it runs out. A fixed choice never uses the other allowance.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='mistral_monthly_limit_usd'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Monthly plan amount (USD)')}</FormLabel>
            <FormControl>
              <Input
                type='number'
                min={0}
                step='0.01'
                placeholder={t('Read from the plan')}
                disabled={props.disabled}
                value={field.value ?? ''}
                onChange={(event) => {
                  const raw = event.target.value
                  field.onChange(raw === '' ? undefined : Number(raw))
                }}
              />
            </FormControl>
            <FormDescription>
              {t(
                'Used only when the upstream reports no plan amount. Leave empty to keep the reported one.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </>
  )
}
