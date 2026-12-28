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
import { z } from 'zod'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatTimestamp } from '@/lib/format'

import { OperationResults } from './operation-results'
import { useMetricFormat } from './use-metric-format'

const budget = z.object({
  windows: z.array(
    z.object({
      rule: z.object({
        user_id: z.int().optional(),
        token_id: z.int().optional(),
        group: z.string().optional(),
        window: z.string(),
        quota: z.int(),
      }),
      spent: z.int(),
      pending: z.int(),
      remaining: z.int(),
    })
  ),
  review_count: z.int(),
  review_quota: z.int(),
  notifications: z.array(
    z.object({
      event_id: z.string(),
      threshold: z.int(),
      status: z.enum(['pending', 'failed', 'sent']),
      created_at: z.int(),
    })
  ),
})

export default function BudgetPanel() {
  const { t } = useTranslation()
  const { number } = useMetricFormat()
  const statuses = {
    pending: t('Queued'),
    failed: t('Failed'),
    sent: t('Delivered'),
  }
  return (
    <OperationResults resource='rolling_budget' schema={budget}>
      {(result) => (
        <>
          <div>
            {t('Pending review')} · {number(result.review_count)} ·{' '}
            {formatQuotaWithCurrency(result.review_quota)}
          </div>
          <StaticDataTable
            data={result.windows}
            emptyContent={<EmptyState />}
            columns={[
              {
                id: 'subject',
                header: t('Scope'),
                cell: ({ rule }) => {
                  if (rule.user_id) return `${t('User ID')} #${rule.user_id}`
                  if (rule.token_id) return `${t('Token ID')} #${rule.token_id}`
                  return rule.group
                },
              },
              {
                id: 'window',
                header: t('Window'),
                cell: (row) => row.rule.window,
              },
              {
                id: 'quota',
                header: t('Total Quota'),
                cell: (row) => formatQuotaWithCurrency(row.rule.quota),
              },
              {
                id: 'spent',
                header: t('Used Quota'),
                cell: (row) => formatQuotaWithCurrency(row.spent),
              },
              {
                id: 'pending',
                header: t('Reserved quota'),
                cell: (row) => formatQuotaWithCurrency(row.pending),
              },
              {
                id: 'remaining',
                header: t('Remaining quota'),
                cell: (row) => formatQuotaWithCurrency(row.remaining),
              },
            ]}
          />
          <h4 className='font-medium'>{t('Notifications')}</h4>
          <StaticDataTable
            data={result.notifications}
            emptyContent={<EmptyState />}
            columns={[
              {
                id: 'event',
                header: t('Event ID'),
                cell: (row) => row.event_id,
              },
              {
                id: 'threshold',
                header: t('Threshold'),
                cell: (row) => `${number(row.threshold)}%`,
              },
              {
                id: 'status',
                header: t('Status'),
                cell: (row) => statuses[row.status],
              },
              {
                id: 'time',
                header: t('Time'),
                cell: (row) => formatTimestamp(row.created_at),
              },
            ]}
          />
        </>
      )}
    </OperationResults>
  )
}
