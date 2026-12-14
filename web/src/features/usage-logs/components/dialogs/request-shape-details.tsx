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

import type { LogOtherData } from '../../types'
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

// The payload is JSON written by the backend, so it is read field by field
// rather than trusted to hold the types RequestShapeInfo declares.
type ShapePayload = { plan?: unknown; reasons?: unknown }

/** Whether the payload is a JSON object whose fields can be read. */
function isShapePayload(value: unknown): value is ShapePayload {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

/** The plan as written, or null when the payload carries no non-blank string. */
function planTextOf(shape: ShapePayload): string | null {
  if (typeof shape.plan !== 'string') return null
  const plan = shape.plan.trim()
  return plan === '' ? null : plan
}

/** The reason names, with the blank entries a malformed payload may carry. */
function reasonNamesOf(shape: ShapePayload): string[] {
  if (!Array.isArray(shape.reasons)) return []
  return shape.reasons.filter(
    (reason): reason is string =>
      typeof reason === 'string' && reason.trim() !== ''
  )
}

function planFor(plan: string | null, reasons: string[]) {
  if (reasons.includes('passthrough')) return PASS_THROUGH_PLAN
  if (plan === null) return null
  return Object.hasOwn(PLAN_LABELS, plan) ? PLAN_LABELS[plan] : null
}

export function RequestShapeDetails(props: {
  other?: LogOtherData | null
  isAdmin: boolean
}) {
  const { t } = useTranslation()
  const shape: unknown = props.isAdmin
    ? props.other?.admin_info?.request_shape
    : null
  if (!isShapePayload(shape)) return null

  const planText = planTextOf(shape)
  const reasons = reasonNamesOf(shape)
  if (planText === null && reasons.length === 0) return null

  const plan = planFor(planText, reasons)
  const planValue = plan ? t(plan.label) : planText
  const reasonLabels = reasons.map((reason) =>
    Object.hasOwn(REASON_LABELS, reason) ? t(REASON_LABELS[reason]) : reason
  )

  return (
    <DetailSection
      icon={<Braces className='size-3.5' aria-hidden='true' />}
      label={t('Request shape')}
    >
      {planValue !== null && (
        <DetailRow
          label={t('Build plan')}
          value={
            plan ? (
              <StatusBadge
                label={planValue}
                variant='neutral'
                className='font-medium'
                copyable={false}
              />
            ) : (
              planValue
            )
          }
        />
      )}
      {plan && (
        <p className='text-muted-foreground text-xs wrap-break-word'>
          {t(plan.explanation)}
        </p>
      )}
      {reasonLabels.length > 0 && (
        <DetailRow label={t('Reasons')} value={reasonLabels.join(', ')} />
      )}
    </DetailSection>
  )
}
