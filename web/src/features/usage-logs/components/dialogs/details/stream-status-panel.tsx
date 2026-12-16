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

import { StatusBadge } from '@/components/status-badge'

import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Stream status details
export function StreamStatusPanel(props: { other: LogOtherData | null }) {
  const { t } = useTranslation()
  const streamStatus = props.other?.stream_status

  if (!streamStatus || streamStatus.status === 'ok') return null

  return (
    <DetailSection label={t('Stream Status')}>
      <DetailRow
        label={t('Status')}
        value={
          <StatusBadge
            label={streamStatus.status || t('Error')}
            variant='red'
            size='sm'
            copyable={false}
          />
        }
      />
      {streamStatus.end_reason && (
        <DetailRow label={t('End Reason')} value={streamStatus.end_reason} />
      )}
      {(streamStatus.error_count ?? 0) > 0 && (
        <DetailRow
          label={t('Soft Errors')}
          value={String(streamStatus.error_count)}
        />
      )}
      {streamStatus.end_error && (
        <DetailRow label={t('End Error')} value={streamStatus.end_error} />
      )}
      {Array.isArray(streamStatus.errors) && streamStatus.errors.length > 0 && (
        <pre className='bg-background/60 mt-1 max-h-32 overflow-y-auto rounded border p-2 font-mono text-[11px] leading-relaxed wrap-break-word whitespace-pre-wrap'>
          {streamStatus.errors.join('\n')}
        </pre>
      )}
    </DetailSection>
  )
}
