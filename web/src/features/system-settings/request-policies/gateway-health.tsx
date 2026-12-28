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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import {
  StaticDataTable,
  type StaticDataTableColumn,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber, formatTimestamp } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { SettingsCard } from '../components/settings-card'

const counts = z.object({ samples: z.int(), failures: z.int() })
const health = counts.extend({
  channel_id: z.int(),
  channel_name: z.string(),
  model: z.string(),
  protocol: z.string(),
  failure_rate: z.number(),
  p90_ms: z.number(),
  multiplier: z.number(),
  base_weight: z.number(),
  effective_weight: z.number(),
  reasons: z.array(z.string()).nullable(),
  last_failure: z.string().optional(),
  trend: z.array(counts).transform((buckets) =>
    buckets.map((bucket, position) => ({
      ...bucket,
      minutesAgo: buckets.length - 1 - position,
    }))
  ),
  reset_at: z.number().optional(),
  remaining_ratio: z.number().optional(),
  ledger: z.string().optional(),
})
type Health = z.infer<typeof health>

async function loadHealth(signal: AbortSignal): Promise<Health[]> {
  const response = await api.get<{ success: boolean; data: unknown }>(
    '/api/option/gateway_health',
    { signal }
  )
  return health.array().parse(requireServerSuccess(response.data).data)
}

function Trend(props: { row: Health }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  return (
    <div
      className='flex h-8 items-end gap-1'
      role='img'
      aria-label={props.row.trend
        .map((item) => `${item.failures}/${item.samples}`)
        .join(', ')}
    >
      {props.row.trend.map((item) => (
        <span
          key={item.minutesAgo}
          className='bg-muted relative h-full w-2 overflow-hidden rounded-sm'
          title={t('{{failed}} failed out of {{total}}', {
            failed: formatNumber(item.failures, locale),
            total: formatNumber(item.samples, locale),
          })}
        >
          {item.samples > 0 && (
            <span className='absolute inset-0 bg-emerald-500/50'>
              <span
                className='bg-destructive absolute inset-x-0 bottom-0'
                style={{ height: `${(100 * item.failures) / item.samples}%` }}
              />
            </span>
          )}
        </span>
      ))}
    </div>
  )
}

function HealthRows(props: { rows: Health[] }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const number = (value: number) => formatNumber(value, locale)
  const reasons: Record<string, string> = {
    failure_rate: t('Failure rate'),
    ewma: t('Weighted latency and failures'),
    paused: t('Routing paused'),
    probe: t('Recovery probe'),
    slow_output: t('Slow output'),
    quota_reset: t('Quota reset'),
  }
  const failures: Record<string, string> = {
    empty: t('Empty response'),
    html: t('HTML response'),
    invalid_json: t('Invalid JSON'),
    upstream_error: t('Upstream error'),
    incomplete: t('Incomplete'),
    missing_terminal: t('Missing terminal event'),
  }
  const columns: StaticDataTableColumn<Health>[] = [
    {
      id: 'channel',
      header: t('Channel'),
      cell: (row) => (
        <>
          {row.channel_name} #{row.channel_id}
          <div className='text-muted-foreground'>
            {row.model} · {row.protocol}
          </div>
        </>
      ),
    },
    {
      id: 'failure',
      header: t('Failure rate'),
      cell: (row) => (
        <>
          {number(100 * row.failure_rate)}%{' '}
          <span className='text-muted-foreground'>
            ({number(row.failures)}/{number(row.samples)})
          </span>
          {row.last_failure && (
            <div>{failures[row.last_failure] ?? t('Unknown')}</div>
          )}
        </>
      ),
    },
    {
      id: 'trend',
      header: t('Last 10 minutes'),
      cell: (row) => <Trend row={row} />,
    },
    {
      id: 'p90',
      header: t('P90 latency'),
      cell: (row) =>
        row.p90_ms ? t('{{value}}ms', { value: number(row.p90_ms) }) : '—',
    },
    {
      id: 'weight',
      header: t('Base → effective weight'),
      cell: (row) => (
        <>
          {number(row.base_weight)} → {number(row.effective_weight)} (×
          {number(row.multiplier)})
          <div className='text-muted-foreground'>
            {row.reasons
              ?.map((item) => reasons[item] ?? t('Unknown'))
              .join(' · ')}
          </div>
        </>
      ),
    },
    {
      id: 'reset',
      header: t('Quota reset'),
      cell: (row) =>
        row.reset_at ? (
          <>
            {row.ledger} {number(100 * (row.remaining_ratio ?? 0))}%
            <div>{formatTimestamp(row.reset_at)}</div>
          </>
        ) : (
          '—'
        ),
    },
  ]
  return (
    <StaticDataTable
      data={props.rows}
      columns={columns}
      emptyContent={<EmptyState />}
    />
  )
}

export function GatewayHealth() {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['gateway-health'],
    queryFn: ({ signal }) => loadHealth(signal),
    retry: false,
    meta: { errorToast: false },
  })
  return (
    <SettingsCard title={t('Gateway health')}>
      <div className='flex min-w-0 flex-col gap-3'>
        <Button
          type='button'
          size='sm'
          variant='outline'
          className='self-end'
          disabled={query.isFetching}
          onClick={() => void query.refetch()}
        >
          {t('Refresh')}
        </Button>
        {query.isPending && <LoadingState inline />}
        {query.isError && (
          <ErrorState
            title={t('Request failed')}
            onRetry={() => void query.refetch()}
          />
        )}
        {query.data && <HealthRows rows={query.data} />}
      </div>
    </SettingsCard>
  )
}
