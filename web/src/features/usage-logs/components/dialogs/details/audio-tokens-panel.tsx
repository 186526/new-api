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
import { Headphones } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { formatTokens } from '@/lib/format'

import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

// Audio/WebSocket token breakdown
export function AudioTokensPanel(props: { other: LogOtherData | null }) {
  const { t } = useTranslation()
  const other = props.other

  if (!other?.ws && !other?.audio) return null

  return (
    <DetailSection
      icon={<Headphones className='size-3.5' aria-hidden='true' />}
      iconTone='chart-4'
      label={t('Audio Tokens')}
    >
      {other.audio_input != null && other.audio_input > 0 && (
        <DetailRow
          label={t('Audio Input')}
          value={formatTokens(other.audio_input)}
          mono
        />
      )}
      {other.audio_output != null && other.audio_output > 0 && (
        <DetailRow
          label={t('Audio Output')}
          value={formatTokens(other.audio_output)}
          mono
        />
      )}
      {other.text_input != null && other.text_input > 0 && (
        <DetailRow
          label={t('Text Input')}
          value={formatTokens(other.text_input)}
          mono
        />
      )}
      {other.text_output != null && other.text_output > 0 && (
        <DetailRow
          label={t('Text Output')}
          value={formatTokens(other.text_output)}
          mono
        />
      )}
    </DetailSection>
  )
}
