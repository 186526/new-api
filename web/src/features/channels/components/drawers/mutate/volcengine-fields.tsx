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
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import type { ChannelFormValues } from '../../../lib'

type VolcEngineFieldsProps = {
  control: Control<ChannelFormValues>
  sensitiveLocked: boolean
  onSecretClick: () => void
}

export function VolcEngineFields(props: VolcEngineFieldsProps) {
  const { t } = useTranslation()

  return (
    <FormField
      control={props.control}
      name='base_url'
      render={({ field }) => (
        <FormItem>
          <FormLabel
            required
            className='cursor-pointer select-none'
            onClick={props.onSecretClick}
          >
            {t('API Base URL')}
          </FormLabel>
          <Select
            disabled={props.sensitiveLocked}
            items={[
              {
                value: 'https://ark.cn-beijing.volces.com',
                label: t('https://ark.cn-beijing.volces.com'),
              },
              {
                value: 'https://ark.ap-southeast.bytepluses.com',
                label: t('https://ark.ap-southeast.bytepluses.com'),
              },
            ]}
            onValueChange={field.onChange}
            value={
              field.value === 'doubao-coding-plan'
                ? 'https://ark.cn-beijing.volces.com'
                : field.value || 'https://ark.cn-beijing.volces.com'
            }
          >
            <FormControl>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
            </FormControl>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                <SelectItem value='https://ark.cn-beijing.volces.com'>
                  {t('https://ark.cn-beijing.volces.com')}
                </SelectItem>
                <SelectItem value='https://ark.ap-southeast.bytepluses.com'>
                  {t('https://ark.ap-southeast.bytepluses.com')}
                </SelectItem>
              </SelectGroup>
            </SelectContent>
          </Select>
          <FormDescription>
            {t('Select the API endpoint region')}
          </FormDescription>
          <FormMessage />
        </FormItem>
      )}
    />
  )
}
