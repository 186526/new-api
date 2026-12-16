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
import { AlertTriangle } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { formatLogQuota } from '@/lib/format'

import type { UsageLog } from '../../../data/schema'
import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Violation fee info
export function ViolationFeePanel(props: {
  log: UsageLog
  other: LogOtherData | null
}) {
  const { t } = useTranslation()
  const other = props.other

  if (!other) return null

  return (
    <DetailSection
      icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
      label={t('Violation Fee')}
      variant='danger'
    >
      {other.violation_fee_code && (
        <DetailRow
          label={t('Violation Code')}
          value={other.violation_fee_code}
          mono
        />
      )}
      {other.violation_fee_marker && (
        <DetailRow
          label={t('Violation Marker')}
          value={other.violation_fee_marker}
        />
      )}
      <DetailRow
        label={t('Fee Amount')}
        value={formatLogQuota(other.fee_quota ?? props.log.quota)}
        mono
      />
    </DetailSection>
  )
}
