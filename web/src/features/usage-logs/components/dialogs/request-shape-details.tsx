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
import { Braces } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'

import type { LogOtherData, RequestShapeInfo } from '../../types'
import { DetailRow, DetailSection } from './log-detail-layout'

// The two plan names RequestShapePlan.String emits, each with the one-line
// explanation the reader needs to place it.
const PLAN_LABELS: Record<string, { label: string; explanation: string }> = {
  'full-conversion': {
    label: 'Full conversion',
    explanation: 'Rebuilt and re-serialized before sending.',
  },
  'local-rewrite': {
    label: 'Local rewrite',
    explanation: 'Sent as written, with small field edits.',
  },
}

// ClassifyRequestShape records a pass-through attempt as full-conversion, the
// zero plan, and lets ShapeReasonPassThrough name it, so the plan alone does
// not say a converter ran. Show the pass-through fact instead of the
// full-conversion explanation the plan would otherwise imply.
const PASS_THROUGH_PLAN = {
  label: 'Pass-through',
  explanation: 'The client body was forwarded to the channel unchanged.',
}

// Every reason name RequestShapeReason.String emits. The Go set is closed, so a
// name outside this map means the backend grew a reason this build predates.
const REASON_LABELS: Record<string, string> = {
  passthrough: 'Original body forwarded',
  'protocol-bridge': 'Converted to the channel protocol',
  'cross-protocol': 'A protocol hop rewrote the body',
  'model-rewritten': 'Model name changed',
  'reasoning-intent': 'Reasoning intent written',
  'param-override': 'Parameter override applied',
  'disabled-fields': 'Disabled fields removed',
  'adaptor-finalizer': 'Adaptor rewrote the body',
  preprocessed: 'Body preprocessed',
  'server-search': 'Server search rebuilt the body',
  'stream-options': 'Stream options rewritten',
  'system-prompt': 'System prompt inserted',
  'adaptor-bytes': 'Converter produced the body',
  serialized: 'Request serialized',
}

function planFor(shape: RequestShapeInfo) {
  const reasons = Array.isArray(shape.reasons) ? shape.reasons : []
  if (reasons.includes('passthrough')) return PASS_THROUGH_PLAN
  return Object.hasOwn(PLAN_LABELS, shape.plan) ? PLAN_LABELS[shape.plan] : null
}

export function RequestShapeDetails(props: {
  other?: LogOtherData | null
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const shape = props.isAdmin ? props.other?.admin_info?.request_shape : null
  if (!shape) return null

  const plan = planFor(shape)
  const reasons = (Array.isArray(shape.reasons) ? shape.reasons : [])
    .filter((reason) => typeof reason === 'string')
    .map((reason) =>
      Object.hasOwn(REASON_LABELS, reason) ? t(REASON_LABELS[reason]) : reason
    )

  return (
    <DetailSection
      icon={<Braces className='size-3.5' aria-hidden='true' />}
      label={t('Request shape')}
    >
      <DetailRow
        label={t('Build plan')}
        value={
          plan ? (
            <StatusBadge
              label={t(plan.label)}
              variant='neutral'
              className='font-medium'
              copyable={false}
            />
          ) : (
            shape.plan
          )
        }
      />
      {plan && (
        <p className='text-muted-foreground text-xs wrap-break-word'>
          {t(plan.explanation)}
        </p>
      )}
      {reasons.length > 0 && (
        <DetailRow label={t('Reasons')} value={reasons.join(', ')} />
      )}
    </DetailSection>
  )
}
