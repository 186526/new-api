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
import { useMemo } from 'react'
import { useFormContext, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { formatQuotaWithCurrency } from '@/lib/currency'

import { gatewayPolicy, type GatewayPolicy } from './gateway-policy'
import { OperationResults } from './operation-results'
import type { RoutingPolicyFormValues } from './routing-form'
import { useMetricFormat } from './use-metric-format'

const sample = z.object({
  requests: z.int(),
  successes: z.int(),
  latency_ms: z.int(),
  output_tokens: z.int(),
  quota: z.int(),
  cache_read_tokens: z.int(),
  input_tokens: z.int(),
})
const experiment = z.object({
  version: z.string(),
  model: z.string(),
  mode: z.enum(['canary', 'mirror']),
  channel_id: z.int(),
  percent: z.int(),
  available: z.boolean(),
  baseline: sample,
  candidate: sample,
})
type Experiment = z.infer<typeof experiment>

function TrafficResults(props: { report: Experiment }) {
  const { t } = useTranslation()
  const { number, ratio } = useMetricFormat()
  if (!props.report.available) {
    return <p className='text-muted-foreground'>{t('Unavailable')}</p>
  }
  const data = [
    { name: t('Baseline'), ...props.report.baseline },
    { name: t('Candidate'), ...props.report.candidate },
  ]
  return (
    <StaticDataTable
      data={data}
      columns={[
        { id: 'name', header: t('Group'), cell: (row) => row.name },
        {
          id: 'requests',
          header: t('Requests'),
          cell: (row) => number(row.requests),
        },
        {
          id: 'success',
          header: t('Success rate'),
          cell: (row) => ratio(row.successes * 100, row.requests, '%'),
        },
        {
          id: 'latency',
          header: t('Average latency'),
          cell: (row) => ratio(row.latency_ms, row.requests, 'ms'),
        },
        {
          id: 'throughput',
          header: t('Throughput'),
          cell: (row) =>
            ratio(row.output_tokens * 1000, row.latency_ms, ' tok/s'),
        },
        {
          id: 'hits',
          header: t('Hit Rate'),
          cell: (row) =>
            ratio(row.cache_read_tokens * 100, row.input_tokens, '%'),
        },
        {
          id: 'cost',
          header:
            props.report.mode === 'mirror' ? t('Estimated cost') : t('Cost'),
          cell: (row) =>
            row.requests ? formatQuotaWithCurrency(row.quota) : '—',
        },
      ]}
    />
  )
}

// Read the original object. Serializing schema defaults would add policy
// fields that an older backend cannot parse during a rolling upgrade.
function validDraft(value: unknown): value is Partial<GatewayPolicy> {
  return gatewayPolicy.safeParse(value).success
}

function readDraft(raw: string) {
  try {
    const value: unknown = JSON.parse(raw)
    if (validDraft(value) && value.experiments) {
      return {
        value,
        rules: new Map(value.experiments.map((rule) => [rule.version, rule])),
      }
    }
  } catch (error) {
    if (!(error instanceof SyntaxError)) throw error
  }
}

function TrafficShare(props: {
  report: Experiment
  draft: ReturnType<typeof readDraft>
}) {
  const { t } = useTranslation()
  const form = useFormContext<RoutingPolicyFormValues>()
  const rule = props.draft?.rules.get(props.report.version)
  const config = props.draft?.value
  if (
    !rule ||
    !config ||
    rule.model !== props.report.model ||
    rule.channel_id !== props.report.channel_id ||
    rule.mode !== props.report.mode
  ) {
    return null
  }
  const update = (percent: number) => {
    if (!Number.isInteger(percent) || percent < 0 || percent > 100) return
    const experiments = config.experiments?.map((item) =>
      item.version === props.report.version ? { ...item, percent } : item
    )
    form.setValue(
      'gateway_policy.rules',
      JSON.stringify({ ...config, experiments }, null, 2),
      { shouldDirty: true, shouldValidate: true }
    )
  }
  return (
    <div className='flex flex-wrap items-center gap-2'>
      <label className='flex items-center gap-2'>
        {t('Traffic share')}
        <Input
          type='number'
          aria-label={t('Traffic share for {{version}}', {
            version: props.report.version,
          })}
          min={0}
          max={100}
          step={1}
          className='w-20'
          value={rule.percent}
          onChange={(event) => update(event.target.valueAsNumber)}
        />
        %
      </label>
      <Button
        type='button'
        size='sm'
        variant='outline'
        disabled={rule.percent === 0}
        onClick={() => update(0)}
      >
        {t('Pause')}
      </Button>
      <Button
        type='button'
        size='sm'
        variant='ghost'
        disabled={rule.percent === props.report.percent}
        onClick={() => update(props.report.percent)}
      >
        {t('Revert')}
      </Button>
    </div>
  )
}

export default function TrafficPanel() {
  const { t } = useTranslation()
  const { number } = useMetricFormat()
  const form = useFormContext<RoutingPolicyFormValues>()
  const raw = useWatch({ control: form.control, name: 'gateway_policy.rules' })
  const draft = useMemo(() => readDraft(raw), [raw])
  return (
    <OperationResults
      resource='traffic_experiments'
      schema={experiment.array()}
    >
      {(reports) =>
        reports.length === 0 ? (
          <EmptyState />
        ) : (
          reports.map((report) => (
            <section key={report.version} className='min-w-0 space-y-3'>
              <h4 className='font-medium wrap-anywhere'>
                {report.version} ·{' '}
                {report.mode === 'mirror' ? t('Mirror') : t('Canary')} ·{' '}
                {report.model} #{report.channel_id} · {t('Current')}{' '}
                {number(report.percent)}%
              </h4>
              <TrafficResults report={report} />
              <TrafficShare report={report} draft={draft} />
            </section>
          ))
        )
      }
    </OperationResults>
  )
}
