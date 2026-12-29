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

import { Progress, ProgressLabel } from '@/components/ui/progress'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { ProgressState } from '../hooks/use-fingerprint'
import { useQuoteFormat } from '../hooks/use-fingerprint-amount'
import { protocols, type FingerprintOptions } from '../lib/dubias'
import type { FingerprintEnd, FingerprintSample } from '../lib/dubias-events'
import { Probe, Ranking } from './fingerprint-results'

function Receipt(props: { sample: FingerprintSample }) {
  const { t } = useTranslation()
  const amount = useQuoteFormat()
  const sample = props.sample
  const labels = {
    '': t('Unknown'),
    unknown: t('Unconfirmed'),
    settled: t('Charged'),
    canceled: t('Charged after cancellation'),
    pending: t('Refund requested'),
    refunded: t('Refund completed'),
    partial: t('Partial refund'),
    not_needed: t('Refund not needed'),
  }
  return (
    <span className='tabular-nums'>
      {labels[sample.state]} {sample.quota != null && amount(sample.quota)}
      {sample.extra > 0 && ` + ${t('Extra fees')} ${amount(sample.extra)}`}
    </span>
  )
}

const names = new Map([
  ['openai', protocols.chat],
  ['openai_responses', protocols.responses],
  ['claude', protocols.messages],
  ['gemini', protocols.gemini],
])

function Attempts(props: {
  sample: FingerprintSample
  protocol: FingerprintOptions['protocol']
}) {
  const { t } = useTranslation()
  const sample = props.sample
  const attempts = sample.attempts
  const entry = protocols[props.protocol]
  if (!attempts?.length) {
    return (
      <span className='text-muted-foreground'>
        {entry} → {t('Unknown')}
      </span>
    )
  }
  return (
    <div className='text-muted-foreground space-y-1'>
      {attempts.map((attempt, index) => (
        <div
          key={`${sample.index}:${index + 1}`}
          className='flex flex-wrap gap-x-3 break-words'
        >
          <span>
            #{index + 1} · {entry} →{' '}
            {names.get(attempt.protocol) || attempt.protocol || t('Unknown')} ·{' '}
            {attempt.status || t('Unknown')}
          </span>
          <span>
            {t('Forwarded')} · {t('Reasoning effort')}{' '}
            {attempt.reasoning || '—'} · {t('Service tier')}{' '}
            {attempt.tier || '—'}
          </span>
          <span>
            {t('Confirmed tier')} · {attempt.confirmed_tier || t('Unknown')}
          </span>
        </div>
      ))}
    </div>
  )
}

function SampleRow(props: {
  index: number
  sample?: FingerprintSample
  options: FingerprintOptions
  finished: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const sample = props.sample
  const options = props.options
  const labels = {
    running: t('Running'),
    success: t('Success'),
    failed: t('Failed'),
    timeout: t('Task timed out'),
    unsent: t('Not sent'),
  }
  const settled = sample && sample.status !== 'running'
  let state = props.finished ? t('Unknown') : t('Pending')
  if (sample && (!props.finished || settled)) state = labels[sample.status]
  return (
    <div className='space-y-1 py-2 text-xs'>
      <div className='flex flex-wrap items-baseline justify-between gap-x-3'>
        <span className='font-medium'>
          {props.index} · {state}
        </span>
        {settled && (
          <span className='text-muted-foreground'>
            {t('{{value}} valid numbers', {
              value: formatNumber(sample.numbers, locale),
            })}{' '}
            · {formatNumber(sample.duration_ms, locale)} ms
          </span>
        )}
        {settled && <Receipt sample={sample} />}
      </div>
      {settled && <Attempts sample={sample} protocol={options.protocol} />}
    </div>
  )
}

function Total(props: { end: FingerprintEnd }) {
  const { t } = useTranslation()
  const amount = useQuoteFormat()
  const end = props.end
  const reasons = new Map([
    ['draining', t('Server shutting down')],
    ['timeout', t('Task timed out')],
    ['authorization', t('Access or quota unavailable')],
    ['pricing', t('Pricing changed. Refresh the estimate.')],
    ['canceled', t('Stopped')],
    ['lease', t('Run interrupted')],
    ['unavailable', t('Request failed')],
  ])
  return (
    <div className='space-y-1 text-xs'>
      <p className='font-medium'>
        {t('Confirmed charges')} ·{' '}
        {end.incomplete && end.quota === 0
          ? t('Unconfirmed')
          : amount(end.quota)}
      </p>
      {end.extra > 0 && (
        <p>
          {t('Includes extra fees of {{amount}}', {
            amount: amount(end.extra),
          })}
        </p>
      )}
      {end.incomplete && <p>{t('Some charges are unconfirmed.')}</p>}
      {(end.reason || end.event === 'error') && (
        <p role='alert'>
          {reasons.get(end.reason ?? '') ?? t('Request failed')}
        </p>
      )}
    </div>
  )
}

export function FingerprintProgress(props: {
  progress: ProgressState
  options: FingerprintOptions
  finished: boolean
}) {
  const { t } = useTranslation()
  const data = props.progress
  const opts = props.options
  const count = data.samples.filter((row) => row.status !== 'running').length
  return (
    <>
      <Progress max={3} value={count}>
        <ProgressLabel>
          {t('Samples collected {{completed}}/3', { completed: count })}
        </ProgressLabel>
      </Progress>
      <p className='text-muted-foreground text-xs'>
        {opts.budget === undefined
          ? t('Reasoning effort')
          : t('Thinking budget')}{' '}
        · {opts.reasoning ?? opts.budget ?? t('Default')} · {t('Service tier')}{' '}
        · {opts.tier ?? t('Default')}
      </p>
      <div className='divide-y'>
        {[1, 2, 3].map((index) => (
          <SampleRow
            key={index}
            index={index}
            sample={data.samples.find((row) => row.index === index)}
            options={opts}
            finished={props.finished}
          />
        ))}
      </div>
      {data.ranking && <Ranking result={data.ranking} />}
      {data.probe && <Probe probe={data.probe} finished={props.finished} />}
      {data.end && <Total end={data.end} />}
    </>
  )
}
