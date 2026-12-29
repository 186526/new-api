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
import { formatNumber } from '@/lib/format'

import { useQuoteFormat } from '../hooks/use-fingerprint-amount'
import type { Estimate } from '../lib/dubias'

function PriceRow(props: { label: string; price: Estimate['detection'] }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const format = useQuoteFormat()
  const price = props.price
  return (
    <div className='flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1'>
      <div>
        <span>{props.label}</span>
        {price && (
          <div className='text-muted-foreground text-xs'>
            {t('Input tokens')} {formatNumber(price.input, locale)} ·{' '}
            {t('Output tokens')} {formatNumber(price.output, locale)}
          </div>
        )}
      </div>
      {price ? (
        <span className='font-medium tabular-nums'>
          {format(price.min)}
          {price.max !== price.min && ` – ${format(price.max)}`}
        </span>
      ) : (
        <span>{t('Estimate unavailable')}</span>
      )}
    </div>
  )
}

export function FingerprintPrice(props: { quote: Estimate }) {
  const { t } = useTranslation()
  const quote = props.quote
  const varies = [quote.detection, quote.typical, quote.full].some(
    (price) => price && price.min !== price.max
  )
  return (
    <section className='bg-muted/50 space-y-2 rounded-lg p-3'>
      <h3 className='font-medium'>{t('Estimated cost')}</h3>
      <PriceRow label={t('Fingerprint · 3 requests')} price={quote.detection} />
      {quote.tokenizer && (
        <>
          <PriceRow
            label={t('Probe · usually 12 more')}
            price={quote.typical}
          />
          <PriceRow label={t('Probe · up to 22 more')} price={quote.full} />
        </>
      )}
      {varies && (
        <p className='text-muted-foreground text-xs'>
          {t('The range depends on which options reach the provider.')}
        </p>
      )}
      <p className='text-muted-foreground text-xs'>
        {t('Excludes reasoning tokens. Retries may increase costs.')}
      </p>
    </section>
  )
}
