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

import { formatLogQuota } from '@/lib/format'

import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Subscription billing details
export function SubscriptionPanel(props: {
  other: LogOtherData | null
  show: boolean
}) {
  const { t } = useTranslation()
  const other = props.other

  if (!props.show || !other) return null

  return (
    <DetailSection label={t('Subscription Billing')}>
      {other.subscription_plan_id && (
        <DetailRow
          label={t('Plan')}
          value={`#${other.subscription_plan_id} ${other.subscription_plan_title || ''}`.trim()}
        />
      )}
      {other.subscription_id && (
        <DetailRow
          label={t('Instance')}
          value={`#${other.subscription_id}`}
          mono
        />
      )}
      {other.subscription_pre_consumed != null && (
        <DetailRow
          label={t('Pre-consumed')}
          value={formatLogQuota(other.subscription_pre_consumed)}
          mono
        />
      )}
      {other.subscription_post_delta != null &&
        other.subscription_post_delta !== 0 && (
          <DetailRow
            label={t('Post Delta')}
            value={formatLogQuota(other.subscription_post_delta)}
            mono
          />
        )}
      {other.subscription_consumed != null && (
        <DetailRow
          label={t('Final Consumed')}
          value={formatLogQuota(other.subscription_consumed)}
          mono
        />
      )}
      {other.subscription_remain != null && (
        <DetailRow
          label={t('Remaining')}
          value={`${formatLogQuota(other.subscription_remain)}${other.subscription_total != null ? ` / ${formatLogQuota(other.subscription_total)}` : ''}`}
          mono
        />
      )}
    </DetailSection>
  )
}
