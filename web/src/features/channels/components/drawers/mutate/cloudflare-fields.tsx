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
import type { Control } from 'react-hook-form'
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

import type { ChannelFormValues } from '../../../lib'

type CloudflareFieldsProps = {
  control: Control<ChannelFormValues>
}

export function CloudflareFields(props: CloudflareFieldsProps) {
  const { t } = useTranslation()

  return (
    <FormField
      control={props.control}
      name='other'
      render={({ field }) => (
        <FormItem>
          <FormLabel required>{t('Account ID')}</FormLabel>
          <FormControl>
            <Input
              placeholder={t('e.g., d6b5da8hk1awo8nap34ube6gh')}
              {...field}
            />
          </FormControl>
          <FormDescription>{t('Your Cloudflare Account ID')}</FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
