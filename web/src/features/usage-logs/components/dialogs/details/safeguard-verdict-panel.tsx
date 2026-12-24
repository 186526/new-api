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

function describe(labels: Record<string, string>, value?: string): string {
  if (!value) {
    return '-'
  }
  return labels[value] ?? value
}

// The automatic safety judgement and the note a stream Hook wrote, both
// stored as gateway members on the consume log.
export function SafeguardVerdictPanel(props: { other: LogOtherData | null }) {
  const { t } = useTranslation()
  const verdict = props.other?.newapi_safeguard_classifier
  const observation = props.other?.newapi_hook_observation
  if (!verdict && !observation) {
    return null
  }
  const statusLabels: Record<string, string> = {
    ok: t('Judged'),
    unavailable: t('Judge unavailable'),
  }
  const actionLabels: Record<string, string> = {
    annotate: t('Annotated'),
    block: t('Blocked'),
  }
  return (
    <DetailSection label={t('Safety judgement')}>
      {verdict ? (
        <>
          <DetailRow
            label={t('Verdict')}
            value={
              <StatusBadge
                label={verdict.flagged ? t('Flagged') : t('Clean')}
                variant={verdict.flagged ? 'orange' : 'green'}
                size='sm'
                copyable={false}
              />
            }
          />
          <DetailRow
            label={t('Judge')}
            value={`${verdict.backend || '-'} / ${verdict.model || '-'}`}
          />
          <DetailRow
            label={t('Status')}
            value={describe(statusLabels, verdict.status)}
          />
          <DetailRow
            label={t('Action')}
            value={describe(actionLabels, verdict.action)}
          />
          {verdict.error ? (
            <DetailRow label={t('Judge error')} value={verdict.error} />
          ) : null}
          {(verdict.results ?? []).map((result) => (
            <DetailRow
              key={result.id}
              label={result.id}
              value={
                result.flagged ? result.explanation || t('Flagged') : t('Clean')
              }
            />
          ))}
        </>
      ) : null}
      {observation ? (
        <DetailRow label={t('Hook observation')} value={observation} />
      ) : null}
    </DetailSection>
  )
}
