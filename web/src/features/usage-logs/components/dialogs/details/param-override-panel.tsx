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
import { Settings2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'

import {
  getParamOverrideActionLabel,
  parseAuditLine,
} from '../../../lib/format'
import type { LogOtherData } from '../../../types'
import { DetailSection } from '../log-detail-layout'

// Param override lines recorded on the log
export function ParamOverridePanel(props: { other: LogOtherData | null }) {
  const { t } = useTranslation()
  const lines = props.other?.po

  if (!Array.isArray(lines) || lines.length === 0) return null

  return (
    <DetailSection
      icon={<Settings2 className='size-3.5' aria-hidden='true' />}
      iconTone='chart-3'
      label={`${t('Param Override')} (${lines.length})`}
    >
      {lines.filter(Boolean).map((line) => {
        const parsed = parseAuditLine(line)
        if (!parsed) return null
        return (
          <div
            key={`${parsed.action}-${parsed.content}`}
            className='bg-background/60 flex min-w-0 flex-col gap-1.5 rounded border p-2 sm:flex-row sm:items-start sm:gap-2'
          >
            <StatusBadge
              variant='neutral'
              label={getParamOverrideActionLabel(parsed.action, t)}
              className='shrink-0 font-medium'
              copyable={false}
            />
            <span className='min-w-0 font-mono text-[11px] leading-relaxed break-all sm:wrap-break-word'>
              {parsed.content}
            </span>
          </div>
        )
      })}
    </DetailSection>
  )
}
