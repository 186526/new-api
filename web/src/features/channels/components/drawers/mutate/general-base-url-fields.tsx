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
import { AlertCircle } from 'lucide-react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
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

import type { TaskPluginOption } from '../../../api'
import {
  CHANNEL_TYPE_SGLANG,
  CHANNEL_TYPE_TASK_PLUGIN,
  CHANNEL_TYPE_VLLM,
} from '../../../constants'
import type { ChannelFormValues } from '../../../lib'
import type { BaseUrlTrust } from '../../../lib/task-plugin-base-url'

type GeneralBaseUrlFieldsProps = {
  form: UseFormReturn<ChannelFormValues>
  currentType: number
  baseUrlPlaceholder: string
  boundTaskPlugin: Pick<TaskPluginOption, 'baseUrl'> | undefined
  taskPluginBaseUrlTrust: BaseUrlTrust | null
}

export function GeneralBaseUrlFields(props: GeneralBaseUrlFieldsProps) {
  const { t } = useTranslation()

  return (
    <FormField
      control={props.form.control}
      name='base_url'
      render={({ field }) => (
        <FormItem>
          <FormLabel
            required={
              props.currentType === CHANNEL_TYPE_TASK_PLUGIN ||
              props.currentType === CHANNEL_TYPE_VLLM ||
              props.currentType === CHANNEL_TYPE_SGLANG
            }
          >
            {t('Base URL')}
          </FormLabel>
          <FormControl>
            <Input placeholder={props.baseUrlPlaceholder} {...field} />
          </FormControl>
          {props.currentType !== CHANNEL_TYPE_TASK_PLUGIN && (
            <FormDescription>
              {t(
                'Custom API base URL. For official channels, New API has built-in addresses. Only fill this for third-party proxy sites or special endpoints. Do not add /v1 or trailing slash.'
              )}
            </FormDescription>
          )}
          {props.currentType === CHANNEL_TYPE_TASK_PLUGIN &&
            !props.boundTaskPlugin?.baseUrl && (
              <FormDescription>
                {t(
                  'The upstream address this plugin sends requests to. The plugin declares no default, so it must be filled in.'
                )}
              </FormDescription>
            )}
          {props.currentType === CHANNEL_TYPE_TASK_PLUGIN &&
            props.boundTaskPlugin?.baseUrl && (
              <FormDescription className='flex flex-wrap items-center gap-x-1'>
                <span>{t('Plugin default')}:</span>
                <span className='font-mono break-all'>
                  {props.boundTaskPlugin.baseUrl}
                </span>
                {(field.value ?? '').trim().replace(/\/+$/, '') !==
                  props.boundTaskPlugin.baseUrl && (
                  <Button
                    type='button'
                    variant='link'
                    size='xs'
                    className='h-auto p-0'
                    onClick={() =>
                      props.form.setValue(
                        'base_url',
                        props.boundTaskPlugin?.baseUrl ?? '',
                        {
                          shouldDirty: true,
                          shouldValidate: true,
                        }
                      )
                    }
                  >
                    {t('Use default')}
                  </Button>
                )}
              </FormDescription>
            )}
          <FormMessage />
          {(props.taskPluginBaseUrlTrust?.plainHttp ||
            props.taskPluginBaseUrlTrust?.privateHost) && (
            <Alert>
              <AlertCircle />
              <AlertDescription>
                {props.taskPluginBaseUrlTrust?.plainHttp &&
                  t(
                    'This base URL uses plain HTTP, so the channel key is sent unencrypted.'
                  )}
                {props.taskPluginBaseUrlTrust?.plainHttp &&
                  props.taskPluginBaseUrlTrust?.privateHost &&
                  ' '}
                {props.taskPluginBaseUrlTrust?.privateHost &&
                  t(
                    'This base URL points at a private or local network host. Make sure it is an upstream you control.'
                  )}
              </AlertDescription>
            </Alert>
          )}
        </FormItem>
      )}
    />
  )
}
