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
import { AlertTriangle, Route } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { PolicyDecisionRecord } from '@/features/system-settings/request-policies/decision-record'

import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

function quotaSaturationKindLabel(
  kind: 'overflow' | 'underflow' | 'nan',
  t: (key: string) => string
): string {
  if (kind === 'overflow') return t('Overflow')
  if (kind === 'underflow') return t('Underflow')
  return t('Invalid (NaN)')
}

// Request policy decisions and the quota saturation marker (admin only)
export function PolicyPanel(props: {
  other: LogOtherData | null
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const adminInfo = props.other?.admin_info

  return (
    <>
      {props.isAdmin && adminInfo?.request_policy?.length ? (
        <DetailSection
          label={t('Request policy decisions')}
          icon={<Route className='size-4' />}
        >
          <PolicyDecisionRecord events={adminInfo.request_policy} />
        </DetailSection>
      ) : null}
      {props.isAdmin && props.other?.admin_info?.quota_saturation && (
        <DetailSection
          icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
          label={t('Quota clamped')}
          variant='danger'
        >
          <p className='mb-1 text-xs wrap-break-word'>
            {t('Quota saturation protection triggered')}
          </p>
          <DetailRow
            label={t('Kind')}
            value={quotaSaturationKindLabel(
              props.other.admin_info.quota_saturation.kind,
              t
            )}
          />
          <DetailRow
            label={t('Original value')}
            value={String(props.other.admin_info.quota_saturation.original)}
            mono
          />
          <DetailRow
            label={t('Clamped to')}
            value={String(props.other.admin_info.quota_saturation.clamped)}
            mono
          />
          <DetailRow
            label={t('Operation')}
            value={props.other.admin_info.quota_saturation.op}
            mono
          />
        </DetailSection>
      )}
    </>
  )
}
