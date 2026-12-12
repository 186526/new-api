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

type OptionRow = { name: string; value: number | null }

function OptionRowView(props: {
  name: string
  value: number | null
  selected: boolean
}) {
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
      {props.value !== null && (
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
      )}
    </li>
  )
}

/**
 * The submitted options and the scored ones merged by name: the options the
 * response scored keep their probability, an option it never scored keeps an
 * empty cell so a missing value is never shown as a real zero, and an option
 * only the response named is appended rather than dropped. When the submitted
 * options are unknown the scored ones are listed as they came, and when there
 * are none of those the selected answer is written out on its own line.
 */
function optionRows(
  answer: ChoiceAnswer,
  submitted: readonly string[] | undefined
): OptionRow[] {
  const scored = new Map<string, number>()
  for (const entry of answer.probabilities) {
    if (!scored.has(entry.name)) scored.set(entry.name, entry.value)
  }
  const names: string[] = []
  for (const name of submitted ?? []) {
    if (!names.includes(name)) names.push(name)
  }
  for (const entry of answer.probabilities) {
    if (!names.includes(entry.name)) names.push(entry.name)
  }

  return names.map((name) => ({
    name,
    value: scored.get(name) ?? null,
  }))
}

export function DecisionChoice(props: {
  answer: ChoiceAnswer
  choiceOptions?: readonly string[]
}) {
  const { t } = useTranslation()
  const rows = optionRows(props.answer, props.choiceOptions)
  const selectedScored = rows.some((row) => row.name === props.answer.choice)

  return (
    <div className='flex flex-col gap-2'>
      {!selectedScored && (
        <p className='text-[22px] break-words'>{props.answer.choice}</p>
      )}
      {rows.length > 0 && (
        <ul
          aria-label={t('Option probabilities')}
          className='divide-border flex flex-col divide-y'
        >
          {rows.map((row) => (
            <OptionRowView
              key={row.name}
              name={row.name}
              value={row.value}
              selected={row.name === props.answer.choice}
            />
          ))}
        </ul>
      )}
      <DecisionConfidence confidence={props.answer.confidence} />
    </div>
  )
}
