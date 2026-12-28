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

import { PasswordInput } from '@/components/password-input'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'

import type { EmailFormValues } from './email-settings-schema'

export function ResendSettings(props: { isSaving: boolean }) {
  const { t } = useTranslation()
  const form = useFormContext<EmailFormValues>()

  return (
    <>
      <FormField
        control={form.control}
        name='ResendFrom'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Sender email address')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                autoComplete='off'
                disabled={props.isSaving}
                type='email'
                placeholder='noreply@example.com'
              />
            </FormControl>
            <FormDescription>
              {t('The domain must be verified in Resend')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='ResendSenderName'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Sender name')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                autoComplete='off'
                disabled={props.isSaving}
                placeholder='New API'
              />
            </FormControl>
            <FormDescription>
              {t('The name recipients see. Leave blank to use the site name.')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
      <FormField
        control={form.control}
        name='ResendApiKey'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Resend API key')}</FormLabel>
            <FormControl>
              <PasswordInput
                {...field}
                autoComplete='new-password'
                disabled={props.isSaving}
                placeholder={t('Enter new token to update')}
              />
            </FormControl>
            <FormDescription>
              {t('Leave blank to keep the existing key')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </>
  )
}
