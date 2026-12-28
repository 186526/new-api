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

import type { CustomOAuthFormValues } from '../types'
import { DiscoveryButton } from './discovery-button'

export function ProviderEndpoints() {
  const { t } = useTranslation()
  const form = useFormContext<CustomOAuthFormValues>()

  return (
    <div className='space-y-4'>
      <div className='flex items-center justify-between'>
        <h4 className='text-sm font-medium'>{t('Endpoints')}</h4>
        <DiscoveryButton form={form} />
      </div>

      <FormField
        control={form.control}
        name='well_known'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Well-Known URL')}</FormLabel>
            <FormControl>
              <Input
                placeholder={t(
                  'https://provider.com/.well-known/openid-configuration'
                )}
                {...field}
              />
            </FormControl>
            <FormDescription>
              {t(
                'OIDC discovery URL. Click "Auto-discover" to fetch endpoints automatically.'
              )}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='authorization_endpoint'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Authorization Endpoint')}</FormLabel>
            <FormControl>
              <Input
                placeholder='https://provider.com/oauth/authorize'
                {...field}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='token_endpoint'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Token Endpoint')}</FormLabel>
            <FormControl>
              <Input
                placeholder='https://provider.com/oauth/token'
                {...field}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='user_info_endpoint'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('User Info Endpoint')}</FormLabel>
            <FormControl>
              <Input placeholder='https://provider.com/api/user' {...field} />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='scopes'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Scopes')}</FormLabel>
            <FormControl>
              <Input placeholder={t('e.g. openid profile email')} {...field} />
            </FormControl>
            <FormDescription>
              {t('Space-separated OAuth scopes')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />
    </div>
  )
}
