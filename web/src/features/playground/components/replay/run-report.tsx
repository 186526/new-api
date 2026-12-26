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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { useReportNumbers } from '../../hooks/use-report-numbers'
import {
  readRun,
  stopRun,
  replayId,
  type ReplayResult,
  type ReplayRun,
} from '../../lib/replay-api'
import { replayFailure, replayTerminal } from '../../lib/replay-labels'
import {
  ChannelReport,
  ReplayComparison,
  ReportFields,
  type ReportField,
} from './report-comparison'

function RunResult({
  item,
  mode,
}: {
  item: ReplayResult
  mode: ReplayRun['mode']
}) {
  const { t } = useTranslation()
  const { number, milliseconds } = useReportNumbers()
  const toolLabel = mode === 'live' ? t('Tool calls') : t('Tool definitions')
  const rows: ReportField[] = [
    [t('Snapshot ID'), item.snapshot_id],
    [
      t('Status'),
      [item.captured_status, item.status || '—'].filter(Boolean).join(' → '),
    ],
    [t('Time to first token'), milliseconds(item.ttft_ms)],
    [
      t('TTFT change from baseline'),
      item.ttft_delta_ms == null
        ? undefined
        : milliseconds(item.ttft_delta_ms, true),
    ],
    [toolLabel, number(item.tool_count)],
    [
      t('Tool schema'),
      [item.captured_tool_schema, item.tool_schema]
        .filter(Boolean)
        .join(' → ') || '—',
    ],
    [t('Usage'), item.usage_present ? t('Yes') : t('No')],
    [
      t('Input / output / reasoning / total'),
      [
        item.input_tokens,
        item.output_tokens,
        item.reasoning_tokens,
        item.total_tokens,
      ]
        .map(number)
        .join(' / '),
    ],
    [
      t('Cache read / write'),
      item.cache_present
        ? [item.cache_read_tokens, item.cache_write_tokens]
            .map(number)
            .join(' / ')
        : '—',
    ],
    [t('Reserved quota'), number(item.reserved_quota)],
    [
      t('Projected quota'),
      [
        item.captured_projected_quota == null
          ? ''
          : number(item.captured_projected_quota),
        number(item.projected_quota),
      ]
        .filter(Boolean)
        .join(' → '),
    ],
    [t('Changed'), item.changed === undefined ? '' : changedText()],
    [t('Diagnostics'), item.diagnostics?.join(' · ')],
  ]
  function changedText() {
    if (!item.changed) return t('No')
    return item.changed_fields?.join(', ') || t('Yes')
  }
  return (
    <details className='space-y-2 rounded-lg border p-3' open>
      <summary className='cursor-pointer text-sm font-medium break-all'>
        #{item.channel_id} · {item.model} · {item.protocol}
        {item.terminal &&
          item.terminal !== 'unobserved' &&
          ` · ${replayTerminal(t, item.terminal)}`}
        {item.warmup && ` · ${t('Warmup')}`}
      </summary>
      {item.error && item.error !== 'terminal_missing' && (
        <p className='text-destructive text-sm'>
          {replayFailure(t, item.error)}
        </p>
      )}
      <ReportFields rows={rows} />
      <ReplayComparison item={item} toolLabel={toolLabel} />
    </details>
  )
}

function RunDetails({ run }: { run: ReplayRun }) {
  const { t } = useTranslation()
  const { number } = useReportNumbers()
  return (
    <>
      <div className='flex flex-wrap items-center gap-1 text-xs'>
        <code className='break-all'>{run.id}</code>
        <CopyButton size='icon' variant='ghost' value={run.id} />
        <span>
          {formatTimestamp(run.created_at)} ·{' '}
          {run.mode === 'offline' ? t('Offline comparison') : t('Live replay')}
        </span>
      </div>
      <p className='text-sm'>
        {t('Reserved quota')} {number(run.reserved_quota)} ·{' '}
        {t('Projected quota')} {number(run.projected_quota)}
      </p>
      {run.error && !run.results.some((item) => item.error === run.error) && (
        <p role='alert' className='text-destructive'>
          {replayFailure(t, run.error)}
        </p>
      )}
      <ChannelReport run={run} />
      {run.results.map((item) => (
        <RunResult key={item.key} item={item} mode={run.mode} />
      ))}
    </>
  )
}

function RunReport({ id }: { id: string }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const queryKey = ['gateway-run', id]
  const query = useQuery({
    queryKey,
    queryFn: ({ signal }) => readRun(id, signal),
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
    refetchInterval: (current) => {
      const status = current.state.data?.status
      if (current.state.error) return false
      return status === 'running' || status === 'cancelling' ? 1500 : false
    },
  })
  const stop = useMutation({
    mutationFn: stopRun,
    retry: false,
    meta: { errorToast: false },
    onSuccess: async (run) => {
      await client.cancelQueries({ queryKey })
      client.setQueryData(queryKey, run)
    },
  })
  if (query.isPending) return <LoadingState inline />
  if (query.isError) {
    return (
      <ErrorState
        title={t('Request failed')}
        onRetry={() => void query.refetch()}
      />
    )
  }
  const run = query.data
  const labels: Record<string, string> = {
    running: t('Running'),
    completed: t('Completed'),
    failed: t('Failed'),
    cancelled: t('Cancelled'),
    cancelling: t('Stopping...'),
  }
  return (
    <>
      <div className='flex items-center justify-between gap-2'>
        <span role='status' className='text-sm font-medium'>
          {labels[run.status] ?? t('Unknown')}
        </span>
        {run.status === 'running' && (
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={stop.isPending}
            onClick={() => stop.mutate(id)}
          >
            {t('Stop')}
          </Button>
        )}
      </div>
      {stop.isError && (
        <p role='alert'>
          {getServerErrorMessage(stop.error, t('Request failed'))}
        </p>
      )}
      <RunDetails run={run} />
    </>
  )
}

export function RunReports(props: {
  runs: string[]
  id: string
  open: (id: string) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const [value, setValue] = useState('')
  return (
    <>
      <Label htmlFor={id}>{t('Run ID')}</Label>
      <div className='flex gap-2'>
        <Input
          value={value}
          id={id}
          autoComplete='off'
          onChange={(event) => setValue(event.currentTarget.value)}
        />
        <Button
          type='button'
          variant='outline'
          disabled={!replayId.safeParse(value.trim()).success}
          onClick={() => props.open(value.trim())}
        >
          {t('View report')}
        </Button>
      </div>
      <div className='flex flex-wrap gap-1'>
        {props.runs.map((run) => (
          <Button
            key={run}
            title={run}
            type='button'
            size='sm'
            variant={props.id === run ? 'secondary' : 'ghost'}
            onClick={() => props.open(run)}
          >
            {run.slice(0, 8)}
          </Button>
        ))}
      </div>
      {props.id ? (
        <RunReport id={props.id} key={props.id} />
      ) : (
        <EmptyState title={t('No runs yet')} />
      )}
    </>
  )
}
