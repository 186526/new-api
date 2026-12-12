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

import { cn } from '@/lib/utils'

import type { SystemOneAnswer } from '../../lib/systemone-schema'
import { DecisionConfidence } from './decision-confidence'
import { useDecisionFormat } from './decision-format'

type NoulAnswer = Extract<SystemOneAnswer, { type: 'noul' }>

function readingClass(leading: boolean): string {
  return leading ? 'text-foreground' : 'text-muted-foreground'
}

/**
 * A noul answer is a probability over two readings, so both are written out.
 * The larger one carries the emphasis; an exact half keeps both muted because
 * the response did not pick a side.
 */
export function DecisionNoul(props: { answer: NoulAnswer }) {
  const { t } = useTranslation()
  const format = useDecisionFormat()
  const value = props.answer.value

  return (
    <div className='flex flex-col gap-2'>
      <div className='flex flex-wrap items-baseline gap-x-6 gap-y-1'>
        <span className='inline-flex items-baseline gap-2'>
          <span className='text-muted-foreground text-xs'>{t('Yes')}</span>
          <span
            className={cn(
              'text-[22px] tabular-nums',
              readingClass(value > 0.5)
            )}
          >
            {format.percent(value)}
          </span>
        </span>
        <span className='inline-flex items-baseline gap-2'>
          <span className='text-muted-foreground text-xs'>{t('No')}</span>
          <span
            className={cn(
              'text-[22px] tabular-nums',
              readingClass(value < 0.5)
            )}
          >
            {format.percent(1 - value)}
          </span>
        </span>
      </div>
      <DecisionConfidence confidence={props.answer.confidence} />
    </div>
  )
}
