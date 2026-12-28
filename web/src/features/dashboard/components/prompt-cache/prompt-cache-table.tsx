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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { toIntlLocale } from '@/i18n/languages'
import { formatQuotaWithCurrency } from '@/lib/currency'
import { formatNumber } from '@/lib/format'

export interface PromptCacheHour {
  hour_start: number
  requests: number
  input_tokens: number
  read_tokens: number
  write_tokens: number
  write_5m: number
  write_1h: number
  write_12h: number
  read_quota: number | null
  write_quota: number | null
  saved_quota: number | null
  hit_rate: number | null
}

function addCosts(left: number | null, right: number | null) {
  return left === null || right === null ? null : left + right
}

function summarize(hours: PromptCacheHour[]): PromptCacheHour {
  const total: PromptCacheHour = {
    hour_start: 0,
    requests: 0,
    input_tokens: 0,
    read_tokens: 0,
    write_tokens: 0,
    write_5m: 0,
    write_1h: 0,
    write_12h: 0,
    read_quota: 0,
    write_quota: 0,
    saved_quota: 0,
    hit_rate: null,
  }
  for (const row of hours) {
    total.requests += row.requests
    total.input_tokens += row.input_tokens
    total.read_tokens += row.read_tokens
    total.write_tokens += row.write_tokens
    total.write_5m += row.write_5m
    total.write_1h += row.write_1h
    total.write_12h += row.write_12h
    total.read_quota = addCosts(total.read_quota, row.read_quota)
    total.write_quota = addCosts(total.write_quota, row.write_quota)
    total.saved_quota = addCosts(total.saved_quota, row.saved_quota)
  }
  if (
    total.input_tokens > 0 &&
    hours.every((hour) => hour.read_tokens <= hour.input_tokens)
  ) {
    total.hit_rate = total.read_tokens / total.input_tokens
  }
  return total
}

const pageSize = 24

export function PromptCacheTable(props: { hours: PromptCacheHour[] }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [page, setPage] = useState(0)
  const pages = Math.ceil(props.hours.length / pageSize)
  const current = Math.min(page, pages - 1)
  const end = props.hours.length - current * pageSize
  const hours = props.hours.slice(Math.max(0, end - pageSize), end).reverse()
  const headers = [
    t('Hour'),
    t('Hit Rate'),
    t('Net savings'),
    t('Cache read cost'),
    t('Cache write cost'),
    t('Requests'),
    t('Input Tokens'),
    t('Cache Read'),
    t('Cache Write'),
    t('Cache Write (5m)'),
    t('Cache Write (1h)'),
    t('Cache Write (12h)'),
  ]
  return (
    <>
      <StaticDataTable
        className='max-h-[50vh] max-w-full overflow-auto'
        containerProps={{
          role: 'region',
          tabIndex: 0,
          'aria-label': t('Prompt Cache'),
        }}
        tableProps={{ withContainer: false }}
      >
        <TableHeader className='bg-card sticky top-0 z-10'>
          <TableRow>
            {headers.map((header) => (
              <TableHead
                scope='col'
                className='text-right first:text-left'
                key={header}
              >
                {header}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          <CacheRow row={summarize(props.hours)} />
          {hours.map((hour) => (
            <CacheRow key={hour.hour_start} row={hour} />
          ))}
        </TableBody>
      </StaticDataTable>
      {pages > 1 && (
        <div className='flex items-center justify-end gap-2'>
          <Button
            variant='outline'
            size='sm'
            disabled={!current}
            onClick={() => setPage(current - 1)}
          >
            {t('Previous')}
          </Button>
          <span className='text-sm tabular-nums'>
            {formatNumber(current + 1, locale)} / {formatNumber(pages, locale)}
          </span>
          <Button
            variant='outline'
            size='sm'
            disabled={current === pages - 1}
            onClick={() => setPage(current + 1)}
          >
            {t('Next')}
          </Button>
        </div>
      )}
    </>
  )
}

function CacheRow(props: { row: PromptCacheHour }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const row = props.row
  const unavailable = t('Cannot calculate')
  const timestamp =
    row.hour_start === 0
      ? t('Total')
      : new Date(row.hour_start * 1000).toLocaleString(locale, {
          month: 'short',
          day: 'numeric',
          hour: '2-digit',
          minute: '2-digit',
          timeZoneName: 'short',
        })
  const percent =
    row.hit_rate === null
      ? unavailable
      : new Intl.NumberFormat(locale, {
          style: 'percent',
          maximumFractionDigits: 2,
        }).format(row.hit_rate)
  const cost = (value: number | null) =>
    value === null
      ? unavailable
      : formatQuotaWithCurrency(value, {
          locale,
          abbreviate: false,
          digitsSmall: 8,
        })
  const counts = [
    'requests',
    'input_tokens',
    'read_tokens',
    'write_tokens',
    'write_5m',
    'write_1h',
    'write_12h',
  ] as const
  return (
    <TableRow className='first:bg-muted/50 text-right'>
      <TableCell className='text-left'>{timestamp}</TableCell>
      <TableCell>{percent}</TableCell>
      <TableCell>{cost(row.saved_quota)}</TableCell>
      <TableCell>{cost(row.read_quota)}</TableCell>
      <TableCell>{cost(row.write_quota)}</TableCell>
      {counts.map((name) => (
        <TableCell key={name}>{formatNumber(row[name], locale)}</TableCell>
      ))}
    </TableRow>
  )
}
