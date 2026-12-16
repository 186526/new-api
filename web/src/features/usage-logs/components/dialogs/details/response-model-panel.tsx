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

import type { UsageLog } from '../../../data/schema'
import type { LogOtherData } from '../../../types'
import { ResponseModelDetails } from '../../model-badge'
import { DetailRow, DetailSection } from '../log-detail-layout'

// The returned model, or the model mapping for logs without observations
export function ResponseModelPanel(props: {
  log: UsageLog
  other: LogOtherData | null
}) {
  const { t } = useTranslation()
  const other = props.other

  return (
    <>
      {other?.response_model && (
        <DetailSection label={t('Response Model')}>
          <ResponseModelDetails observation={other.response_model} />
        </DetailSection>
      )}
      {!other?.response_model &&
        other?.is_model_mapped &&
        other?.upstream_model_name && (
          <DetailSection label={t('Model Mapping')}>
            <DetailRow
              label={t('Request Model')}
              value={props.log.model_name}
              mono
            />
            <DetailRow
              label={t('Actual Model')}
              value={other.upstream_model_name}
              mono
            />
          </DetailSection>
        )}
    </>
  )
}
