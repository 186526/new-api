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
import { Info, ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Top-up audit info (type=1, admin only)
export function TopupAuditPanel(props: {
  other: LogOtherData | null
  isTopup: boolean
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const adminInfo = props.other?.admin_info
  const topupAuditFields =
    props.isTopup && props.isAdmin && adminInfo
      ? ([
          adminInfo.payment_method && {
            label: t('Order Payment Method'),
            value: adminInfo.payment_method,
          },
          adminInfo.callback_payment_method && {
            label: t('Callback Payment Method'),
            value: adminInfo.callback_payment_method,
          },
          adminInfo.caller_ip && {
            label: t('Callback Caller IP'),
            value: adminInfo.caller_ip,
          },
          adminInfo.server_ip && {
            label: t('Server IP'),
            value: adminInfo.server_ip,
          },
          adminInfo.node_name && {
            label: t('Node Name'),
            value: adminInfo.node_name,
          },
          adminInfo.version && {
            label: t('System Version'),
            value: adminInfo.version,
          },
        ].filter(Boolean) as Array<{ label: string; value: string }>)
      : []
  const showLegacyTopupWarning = props.isTopup && props.isAdmin && !adminInfo
  const showTopupAuditSection =
    props.isTopup &&
    props.isAdmin &&
    (topupAuditFields.length > 0 || showLegacyTopupWarning)

  if (!showTopupAuditSection) return null

  return (
    <DetailSection
      icon={<ShieldCheck className='size-3.5' aria-hidden='true' />}
      iconTone='success'
      label={t('Top-up Audit Info')}
    >
      {topupAuditFields.map((field) => (
        <DetailRow
          key={field.label}
          label={field.label}
          value={field.value}
          mono
        />
      ))}
      {showLegacyTopupWarning && (
        <div className='flex items-start gap-1.5 text-xs text-amber-600 dark:text-amber-400'>
          <Info className='mt-0.5 size-3.5 shrink-0' aria-hidden='true' />
          <span>
            {t(
              'This historical record predates audit-info tracking and cannot be backfilled. The current instance already records server IP, callback IP, payment method, and system version for new top-ups going forward.'
            )}
          </span>
        </div>
      )}
    </DetailSection>
  )
}
