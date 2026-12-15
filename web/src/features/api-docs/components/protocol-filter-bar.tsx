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

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  API_PROTOCOL_FILTERS,
  protocolCountForFilter,
  type ApiProtocolFilter,
} from '../constants'
import { filterLabel } from '../lib/copy'

type ProtocolFilterBarProps = {
  value: ApiProtocolFilter
  onChange: (value: ApiProtocolFilter) => void
}

/**
 * The four filter chips above the protocol list. Each chip carries the number
 * of protocols it shows, so a reader picks a chip knowing how much is left.
 */
export function ProtocolFilterBar(props: ProtocolFilterBarProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  return (
    <div
      role='group'
      aria-label={t('apiDocs.filter.label', {
        defaultValue: 'Filter protocols',
      })}
      className='flex flex-wrap items-center gap-2'
    >
      {API_PROTOCOL_FILTERS.map((filter) => {
        const active = filter === props.value
        return (
          <Button
            key={filter}
            type='button'
            variant={active ? 'secondary' : 'outline'}
            size='sm'
            aria-pressed={active}
            onClick={() => props.onChange(filter)}
            className='h-auto gap-1.5 px-2.5 py-1 text-xs'
          >
            {filterLabel(t, filter)}
            <span
              className={cn(
                'rounded-md px-1.5 text-[12px] tabular-nums',
                active
                  ? 'bg-background text-foreground'
                  : 'bg-muted text-muted-foreground'
              )}
            >
              {formatNumber(protocolCountForFilter(filter), locale)}
            </span>
          </Button>
        )
      })}
    </div>
  )
}
