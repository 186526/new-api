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
  getCommandCodeUsage,
  type CommandCodeUsageAccount,
  type CommandCodeUsageWindow,
} from '../../api'
import { formatAmount } from '../../lib/usage-amount'
import {
  ChannelUsageDialog,
  type ChannelUsageDialogProps,
  UsageEmptyState,
  UsageRow,
} from './channel-usage-dialog'

function remainingRatio(window: CommandCodeUsageWindow): number {
  if (!Number.isFinite(window.cap_usd) || window.cap_usd <= 0) return 0
  const ratio = 1 - window.used_usd / window.cap_usd
  return Math.min(1, Math.max(0, ratio))
}

function WindowUsage(props: {
  window: CommandCodeUsageWindow
  percent: Intl.NumberFormat
}) {
  const { t } = useTranslation()
  const remaining = remainingRatio(props.window)
  const remainingLabel = props.percent.format(remaining)

  return (
    <div>
      <div className='flex items-baseline justify-between gap-2'>
        <span className='text-sm'>
          {props.window.name} · {formatAmount(props.window.used_usd)} /{' '}
          {formatAmount(props.window.cap_usd)}
        </span>
        <span className='text-sm font-medium'>{remainingLabel}</span>
      </div>
      <Progress
        value={remaining * 100}
        aria-label={`${props.window.name}: ${remainingLabel}`}
        className='mt-1'
      />
      {props.window.reset_at ? (
        <div className='text-muted-foreground mt-1 text-right text-xs'>
          {t('Reset at:')} {formatTimestampToDate(props.window.reset_at)}
        </div>
      ) : null}
    </div>
  )
}

function AccountUsage(props: {
  account: CommandCodeUsageAccount
  index: number
  percent: Intl.NumberFormat
}) {
  const { t } = useTranslation()
  const windows = props.account.windows ?? []

  return (
    <section className='space-y-3'>
      <h3 className='text-sm font-medium'>
        {t('Account {{index}}', { index: props.index + 1 })}
      </h3>
      <div className='space-y-2'>
        <UsageRow
          label={t('Remaining amount')}
          value={formatAmount(props.account.remaining_usd)}
        />
        {props.account.monthly_credits !== undefined && (
          <UsageRow
            label={t('Monthly credits')}
            value={formatAmount(props.account.monthly_credits)}
          />
        )}
        {props.account.purchased_credits !== undefined && (
          <UsageRow
            label={t('Purchased credits')}
            value={formatAmount(props.account.purchased_credits)}
          />
        )}
        {props.account.free_credits !== undefined && (
          <UsageRow
            label={t('Free credits')}
            value={formatAmount(props.account.free_credits)}
          />
        )}
      </div>
      <div className='space-y-4'>
        {windows.map((window) => (
          <WindowUsage
            key={window.name}
            window={window}
            percent={props.percent}
          />
        ))}
      </div>
    </section>
  )
}

export function CommandCodeUsageDialog(props: ChannelUsageDialogProps) {
  const { t } = useTranslation()
  return (
    <ChannelUsageDialog
      {...props}
      title={t('Command Code usage')}
      queryKey='commandcode-usage'
      load={getCommandCodeUsage}
    >
      {(usage, percent) =>
        usage.accounts?.length ? (
          usage.accounts.map((account, index) => (
            <AccountUsage
              key={
                account.windows?.[0]?.name
                  ? `${account.windows[0].name}-${index + 1}`
                  : `account-${index + 1}`
              }
              account={account}
              index={index}
              percent={percent}
            />
          ))
        ) : (
          <UsageEmptyState />
        )
      }
    </ChannelUsageDialog>
  )
}
