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

import { CopyButton } from '@/components/copy-button'
import { JsonCodeEditor } from '@/components/json-code-editor'
import {
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'

import { SettingsCard } from '../components/settings-card'
import { GatewayOperations } from './gateway-operations'
import { gatewayExample } from './gateway-policy'
import type { RoutingPolicyFormValues } from './routing-form'

const template = JSON.stringify(gatewayExample, null, 2)

export function GatewayPolicyEditor() {
  const { t } = useTranslation()
  const form = useFormContext<RoutingPolicyFormValues>()
  return (
    <SettingsCard title={t('Gateway policy')}>
      <FormField
        control={form.control}
        name='gateway_policy.rules'
        render={({ field, fieldState }) => (
          <FormItem>
            <FormLabel htmlFor='gateway-rules'>
              {t('Virtual routes, limits, intent and summaries')}
            </FormLabel>
            <JsonCodeEditor
              id='gateway-rules'
              name={field.name}
              ariaLabel={t('Gateway policy JSON')}
              value={field.value}
              onChange={field.onChange}
              textareaRef={field.ref}
              onBlur={field.onBlur}
              aria-invalid={fieldState.invalid}
              heightClassName='h-80'
            />
            <FormMessage />
            <p className='text-muted-foreground text-xs'>
              {t(
                'Add replay_capture only after every backend is upgraded. Set it to false to pause capture while keeping history and budgeted jobs available.'
              )}
            </p>
            <details className='min-w-0 text-sm'>
              <summary className='cursor-pointer'>
                {t('Example configuration')}
              </summary>
              <p className='text-muted-foreground my-2'>
                {t(
                  'Use a jev model for intent and at least one non-cheap member per route.'
                )}
              </p>
              <div className='bg-muted relative rounded-md'>
                <CopyButton
                  className='absolute top-2 right-2'
                  value={template}
                  size='icon'
                  variant='outline'
                />
                <pre className='max-h-72 overflow-auto p-3 text-xs'>
                  {template}
                </pre>
              </div>
            </details>
          </FormItem>
        )}
      />
      <GatewayOperations />
    </SettingsCard>
  )
}
