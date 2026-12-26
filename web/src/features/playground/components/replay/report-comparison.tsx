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
import { useId } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'

import { useReportNumbers } from '../../hooks/use-report-numbers'
import type { ReplayResult, ReplayRun } from '../../lib/replay-api'
import { replayFailure } from '../../lib/replay-labels'

export function ChannelReport({ run }: { run: ReplayRun }) {
  const { t } = useTranslation()
  const heading = useId()
  const { number, milliseconds } = useReportNumbers()
  function percentile(value?: number | null, delta?: number | null) {
    return (
      <>
        {milliseconds(value)}
        {delta != null && (
          <div
            className='text-muted-foreground'
            title={t('TTFT change from baseline')}
          >
            Δ {milliseconds(delta, true)}
          </div>
        )}
      </>
    )
  }
  if (!run.channels?.length && run.baseline_channel_id == null) return null
  return (
    <section className='min-w-0 space-y-2 text-xs'>
      <div className='flex flex-wrap justify-between gap-2 font-medium'>
        {!!run.channels?.length && (
          <h3 id={heading}>{t('TTFT by channel (excluding warmup)')}</h3>
        )}
        {run.baseline_channel_id != null && (
          <span>
            {t('Baseline channel')} #{run.baseline_channel_id}
          </span>
        )}
      </div>
      {!!run.channels?.length && (
        <StaticDataTable
          data={run.channels}
          getRowKey={(row) => row.channel_id}
          tableProps={{ 'aria-labelledby': heading }}
          columns={[
            {
              id: 'channel',
              header: t('Channel ID'),
              cell: (row) => `#${row.channel_id}`,
            },
            {
              id: 'samples',
              header: t('TTFT samples / total'),
              cell: (row) =>
                `${number(row.ttft_count)} / ${number(row.samples)}`,
            },
            {
              id: 'range',
              header: t('Min / max'),
              cell: (row) =>
                `${milliseconds(row.ttft_min_ms)} / ${milliseconds(row.ttft_max_ms)}`,
            },
            {
              id: 'p50',
              header: t('TTFT P50'),
              cell: (row) => percentile(row.ttft_p50_ms, row.ttft_p50_delta_ms),
            },
            {
              id: 'p95',
              header: t('TTFT P95'),
              cell: (row) => percentile(row.ttft_p95_ms, row.ttft_p95_delta_ms),
            },
            {
              id: 'changed',
              header: t('Changed fields'),
              cell: (row) => (
                <span className='block max-w-48 break-words whitespace-normal'>
                  {row.changed_fields?.join(', ') || '—'}
                </span>
              ),
            },
          ]}
        />
      )}
    </section>
  )
}

export type ReportField = [label: string, value: string | undefined]

export function ReportFields({ rows }: { rows: ReportField[] }) {
  return (
    <dl className='grid grid-cols-2 gap-2 text-xs'>
      {rows.map(
        ([label, value]) =>
          value && (
            <div key={label} className='min-w-0'>
              <dt className='text-muted-foreground'>{label}</dt>
              <dd className='break-all tabular-nums'>{value}</dd>
            </div>
          )
      )}
    </dl>
  )
}

function SyntheticStream({
  stream,
  current,
}: {
  stream: NonNullable<ReplayResult['stream']>
  current?: boolean
}) {
  const { t } = useTranslation()
  const { number } = useReportNumbers()
  const usage = stream.usage
  return (
    <details className='space-y-2 text-xs'>
      <summary className='cursor-pointer font-medium'>
        {current && `${t('Current version')} · `}
        {t('Synthetic stream')}
      </summary>
      <ReportFields
        rows={[
          [t('Stream events'), stream.events?.join(' → ') || '—'],
          [
            t('Terminal event'),
            stream.terminal === 'missing'
              ? t('Missing terminal event')
              : stream.terminal,
          ],
          [t('Tool calls'), stream.tool_call ? t('Yes') : t('No')],
          [t('Diagnostics'), stream.diagnostics?.join(' · ')],
          [
            t('Input / output / cache / reasoning'),
            usage &&
              [
                usage.input_tokens,
                usage.output_tokens,
                usage.cache_read_tokens,
                usage.reasoning_tokens,
              ]
                .map(number)
                .join(' / '),
          ],
        ]}
      />
    </details>
  )
}

export function ReplayComparison({
  item,
  toolLabel,
}: {
  item: ReplayResult
  toolLabel: string
}) {
  const { t } = useTranslation()
  const { number, signed } = useReportNumbers()
  const version = item.version
  if (!item.stream && !version) return null
  return (
    <>
      {item.stream && (
        <SyntheticStream stream={item.stream} current={!!version} />
      )}
      {version && (
        <div className='space-y-2 border-t pt-2 text-xs'>
          <h4 className='font-medium'>{t('Previous version')}</h4>
          {version.error && version.error !== item.error && (
            <p className='text-destructive'>
              {replayFailure(t, version.error)}
            </p>
          )}
          <ReportFields
            rows={[
              [
                t('Version differences'),
                version.changed === false
                  ? t('No changes')
                  : version.differences?.join(', '),
              ],
              [t('Changed fields'), version.changed_fields?.join(', ')],
              [t('Status'), version.status ? String(version.status) : '—'],
              [t('Diagnostics'), version.diagnostics?.join(' · ')],
              [
                toolLabel,
                version.status ? number(version.tool_count) : undefined,
              ],
              [t('Tool schema'), version.tool_schema],
              [t('Projected quota'), number(version.projected_quota)],
              [
                t('Quota change'),
                version.quota_delta == null
                  ? undefined
                  : signed(version.quota_delta),
              ],
            ]}
          />
          {version.stream && <SyntheticStream stream={version.stream} />}
        </div>
      )}
    </>
  )
}
