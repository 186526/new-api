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

import type { LogOtherData } from '../../../types'
import { DetailSection } from '../log-detail-layout'

// Reject reason (admin only)
export function RejectReasonPanel(props: {
  other: LogOtherData | null
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const rejectReason = props.other?.admin_info?.reject_reason

  if (!props.isAdmin || !rejectReason) return null

  return (
    <DetailSection
      icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
      label={t('Reject Reason')}
      variant='danger'
    >
      <p className='text-xs wrap-break-word'>{rejectReason}</p>
    </DetailSection>
  )
}
