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

import { Progress } from '@/components/ui/progress'
import { formatTimestampToDate } from '@/lib/format'

import {
  getMistralUsage,
  type MistralUsageBudget,
  type MistralUsageData,
} from '../../api'
import { formatAmount } from '../../lib/usage-amount'
import {
  ChannelUsageDialog,
  type ChannelUsageDialogProps,
  UsageEmptyState,
  UsageRow,
} from './channel-usage-dialog'

function clampRatio(value: number | undefined): number {
  if (value === undefined || Number.isNaN(value)) return 0
  return Math.min(1, Math.max(0, value))
}

function hasAmount(value: number | undefined): value is number {
  return value !== undefined && Number.isFinite(value) && value > 0
}

function budgetLabelKey(scope: MistralUsageBudget['scope']): string {
  return scope === 'api' ? 'API allowance' : 'Vibe allowance'
}

function BudgetSection(props: {
  budget: MistralUsageBudget
  percent: Intl.NumberFormat
}) {
  const { t } = useTranslation()
  const remaining = clampRatio(props.budget.remaining_ratio)
  const remainingLabel = props.percent.format(remaining)
  const label = t(budgetLabelKey(props.budget.scope))
  const remainingAmount = hasAmount(props.budget.remaining_usd)
    ? formatAmount(props.budget.remaining_usd)
    : null
  const limitAmount = hasAmount(props.budget.limit_usd)
    ? formatAmount(props.budget.limit_usd)
    : null
  const amountLabel =
    remainingAmount && limitAmount
      ? `${remainingAmount} / ${limitAmount}`
      : remainingAmount

  return (
    <div className='space-y-2'>
      <div className='flex items-baseline justify-between gap-2'>
        <span className='text-sm font-medium'>{label}</span>
        <span className='text-sm font-medium'>{remainingLabel}</span>
      </div>
      <Progress
        value={remaining * 100}
        aria-label={`${label}: ${remainingLabel}`}
        className='mt-1'
      />
      {amountLabel && (
        <UsageRow label={t('Remaining amount')} value={amountLabel} />
      )}
      {props.budget.reset_at ? (
        <UsageRow
          label={t('Reset at:')}
          value={formatTimestampToDate(props.budget.reset_at)}
        />
      ) : null}
    </div>
  )
}

function MistralUsageDetails(props: {
  usage: MistralUsageData
  percent: Intl.NumberFormat
}) {
  const { t } = useTranslation()

  return (
    <div className='space-y-5'>
      {props.usage.budgets.length === 0 ? (
        <UsageEmptyState />
      ) : (
        props.usage.budgets.map((budget) => (
          <BudgetSection
            key={budget.scope}
            budget={budget}
            percent={props.percent}
          />
        ))
      )}
      <div className='space-y-2'>
        <UsageRow
          label={t('Pay-as-you-go')}
          value={props.usage.payg_enabled ? t('Enabled') : t('Disabled')}
        />
        {props.usage.fetched_at ? (
          <UsageRow
            label={t('Last updated')}
            value={formatTimestampToDate(props.usage.fetched_at)}
          />
        ) : null}
      </div>
    </div>
  )
}

export function MistralUsageDialog(props: ChannelUsageDialogProps) {
  const { t } = useTranslation()
  return (
    <ChannelUsageDialog
      {...props}
      title={t('Mistral usage')}
      queryKey='mistral-usage'
      load={getMistralUsage}
    >
      {(usage, percent) => (
        <MistralUsageDetails usage={usage} percent={percent} />
      )}
    </ChannelUsageDialog>
  )
}
