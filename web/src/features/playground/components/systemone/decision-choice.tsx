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
import { Check } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { cn } from '@/lib/utils'

import type { SystemOneAnswer } from '../../lib/systemone-schema'
import { DecisionConfidence } from './decision-confidence'
import { useDecisionFormat } from './decision-format'

type ChoiceAnswer = Extract<SystemOneAnswer, { type: 'choice' }>

function OptionRow(props: { name: string; value: number; selected: boolean }) {
  const { t } = useTranslation()
  const format = useDecisionFormat()

  return (
    <li
      aria-current={props.selected ? 'true' : undefined}
      className='flex items-baseline gap-2 py-1.5'
    >
      {props.selected && (
        <>
          <Check
            aria-hidden='true'
            className='text-foreground size-3 shrink-0'
          />
          <span className='text-foreground text-xs'>{t('Selected')}</span>
        </>
      )}
      <span
        className={cn(
          'min-w-0 flex-1 break-words',
          props.selected ? 'text-[22px]' : 'text-sm'
        )}
      >
        {props.name}
      </span>
      <span
        className={cn(
          'shrink-0 tabular-nums',
          props.selected
            ? 'text-foreground text-[22px]'
            : 'text-muted-foreground text-sm'
        )}
      >
        {format.percent(props.value)}
      </span>
    </li>
  )
}

/**
 * A choice answer lists every option the response scored, the selected one
 * marked and set larger than the rest. When the response carried no option
 * scores, or scored options that do not include the selected one, the answer
 * itself is written out so it is never lost.
 */
export function DecisionChoice(props: { answer: ChoiceAnswer }) {
  const { t } = useTranslation()
  const scored = props.answer.probabilities
  const selectedScored = scored.some(
    (entry) => entry.name === props.answer.choice
  )

  return (
    <div className='flex flex-col gap-2'>
      {!selectedScored && (
        <p className='text-[22px] break-words'>{props.answer.choice}</p>
      )}
      {scored.length > 0 && (
        <ul
          aria-label={t('Option probabilities')}
          className='divide-border flex flex-col divide-y'
        >
          {scored.map((entry) => (
            <OptionRow
              key={entry.name}
              name={entry.name}
              value={entry.value}
              selected={entry.name === props.answer.choice}
            />
          ))}
        </ul>
      )}
      <DecisionConfidence confidence={props.answer.confidence} />
    </div>
  )
}
