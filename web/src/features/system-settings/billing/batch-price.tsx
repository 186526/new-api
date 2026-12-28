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
import { useTranslation } from 'react-i18next'

import { Input } from '@/components/ui/input'
import { Switch } from '@/components/ui/switch'

import type { useBatchPrice } from './use-batch-price'

export function BatchPriceField(props: {
  price: ReturnType<typeof useBatchPrice>
  disabled: boolean
}) {
  const { t } = useTranslation()
  const price = props.price
  if (!price.available) return null
  return (
    <>
      {price.canSwitch && (
        <label className='flex items-center justify-between gap-4 text-sm'>
          {t('Switch to USD pricing')}
          <Switch
            disabled={props.disabled}
            checked={!price.inQuota}
            onCheckedChange={price.toggle}
          />
        </label>
      )}
      <label className='flex items-center justify-between gap-4 text-sm'>
        {price.inQuota
          ? t('Legacy precharge (quota units)')
          : t('Fallback USD per request')}
        <Input
          type='number'
          min={0}
          step='any'
          className='w-32'
          disabled={props.disabled}
          value={price.value}
          aria-invalid={!price.valid}
          onChange={(event) => price.setDraft(event.target.value)}
        />
      </label>
      {!price.valid && (
        <p className='text-destructive' role='alert'>
          {t('Please enter a valid number')}
        </p>
      )}
    </>
  )
}
