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

import { getReasoningEffortVariant } from '../../../lib/format'
import type { LogOtherData } from '../../../types'
import { DetailRow } from '../log-detail-layout'

// Reasoning effort and the system prompt override marker
export function RequestFlagsPanel(props: { other: LogOtherData | null }) {
  const { t } = useTranslation()
  const other = props.other
  const reasoningEffortVariant = getReasoningEffortVariant(
    other?.reasoning_effort
  )

  return (
    <>
      {other?.reasoning_effort && (
        <DetailRow
          label={t('Reasoning Effort')}
          value={
            <StatusBadge
              label={other.reasoning_effort}
              variant={reasoningEffortVariant}
              size='sm'
              copyable={false}
            />
          }
        />
      )}

      {other?.is_system_prompt_overwritten && (
        <DetailRow
          label={t('System Prompt')}
          value={
            <StatusBadge
              label={t('Overwritten')}
              variant='orange'
              size='sm'
              copyable={false}
            />
          }
        />
      )}
    </>
  )
}
