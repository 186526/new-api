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
import { Cloud, Monitor } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { LogOtherData } from '../../../types'
import { DetailRow } from '../log-detail-layout'
import {
  getUsageBillingPathLabel,
  isUsageBillingPathLocal,
} from './billing-path'

// Admin billing mode indicator for non-consume
export function BillingPathRow(props: {
  other: LogOtherData | null
  show: boolean
}) {
  const { t } = useTranslation()
  const adminInfo = props.other?.admin_info

  if (!props.show || !adminInfo) return null

  return (
    <DetailRow
      label={t('Billing Path')}
      value={
        <span className='flex items-center gap-1'>
          {isUsageBillingPathLocal(adminInfo) ? (
            <Monitor className='size-3 text-blue-500' />
          ) : (
            <Cloud className='size-3 text-emerald-500' />
          )}
          <span className='text-xs'>
            {getUsageBillingPathLabel(t, adminInfo)}
          </span>
        </span>
      }
    />
  )
}
