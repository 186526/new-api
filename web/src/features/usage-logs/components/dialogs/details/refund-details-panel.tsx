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

import { translateServerText } from '@/lib/server-error-message'

import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Refund details (type=6)
export function RefundDetailsPanel(props: { other: LogOtherData | null }) {
  const { t } = useTranslation()
  const other = props.other

  if (!other || (!other.task_id && !other.reason)) return null

  return (
    <DetailSection label={t('Refund Details')}>
      {other.task_id && (
        <DetailRow label={t('Task ID')} value={other.task_id} mono />
      )}
      {other.reason && (
        <DetailRow
          label={t('Reason')}
          value={translateServerText(t, other.reason)}
        />
      )}
    </DetailSection>
  )
}
