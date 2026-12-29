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

import { toIntlLocale } from '@/i18n/languages'

import type { FingerprintResult, ProbeProgress } from '../lib/dubias-events'

export function Ranking(props: { result: FingerprintResult }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const result = props.result
  const percent = new Intl.NumberFormat(locale, {
    style: 'percent',
    maximumFractionDigits: 1,
  })
  const date = new Date(result.built_at).toLocaleDateString(locale)
  return (
    <section className='space-y-3'>
      <div className='text-muted-foreground flex flex-wrap justify-between gap-2 text-xs'>
        <span>
          {t('Valid samples {{used}}/3', { used: result.used_outputs })}
        </span>
        <span>{t('Reference data · {{date}}', { date })}</span>
      </div>
      {result.decision === 'unscorable' && (
        <p>{t('Not enough numbers to rank models.')}</p>
      )}
      {result.decision === 'not_model' && (
        <p>{t('The sequence does not resemble a model reply.')}</p>
      )}
      {result.decision === 'partial' && (
        <p>
          {t(
            'Partial results only. Probabilities require three valid samples.'
          )}
        </p>
      )}
      {result.results.length > 0 && (
        <ol className='divide-y rounded-lg border px-3'>
          {result.results.map((candidate, index) => (
            <li key={candidate.model} className='flex items-center gap-3 py-2'>
              <span className='text-muted-foreground text-xs tabular-nums'>
                {index + 1}
              </span>
              <div className='min-w-0 flex-1 break-all'>
                <p className='font-medium'>
                  {candidate.display_name || candidate.model}
                </p>
                <p className='text-muted-foreground text-xs'>
                  {candidate.family_name}
                </p>
              </div>
              {result.decision === 'scored' &&
                candidate.probability != null && (
                  <span className='font-medium tabular-nums'>
                    {percent.format(candidate.probability)}
                  </span>
                )}
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}

export function Probe(props: { probe: ProbeProgress; finished: boolean }) {
  const { t, i18n } = useTranslation()
  const result = props.probe.result
  const progress = props.finished ? t('Stopped') : t('Running')
  const labels = {
    match: t('Tokenizer matches'),
    mismatch: t('Different tokenizer'),
    shared: t('Shared tokenizer'),
    unknown: t('Outside the reference set'),
    drift: t('Token counts drifted'),
    insufficient: t('Not enough evidence'),
    inconsistent: t('Incomparable samples'),
  }
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const percent = new Intl.NumberFormat(locale, {
    style: 'percent',
    maximumFractionDigits: 1,
  })
  return (
    <section className='space-y-2 rounded-lg border p-3 text-xs'>
      <div className='flex flex-wrap justify-between gap-2'>
        <span>
          {t('Tokenizer probe')} · {props.probe.sent}/22
        </span>
        <span>{result ? t('Completed') : progress}</span>
      </div>
      {result && (
        <p className='font-medium break-words'>
          {labels[result.status]}
          {result.models?.length ? ` · ${result.models.join(', ')}` : ''}
          {result.confidence > 0 && ` · ${percent.format(result.confidence)}`}
        </p>
      )}
    </section>
  )
}
