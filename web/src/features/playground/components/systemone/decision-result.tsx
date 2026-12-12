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

import { TooltipProvider } from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

import type { SystemOneAnswered } from '../../lib/systemone-schema'
import { DecisionBox } from './decision-box'
import { DecisionChoice } from './decision-choice'
import type { DecisionAnswerEntry } from './decision-format'
import { DecisionNoul } from './decision-noul'
import { DecisionScore } from './decision-score'

const TYPE_LABELS = {
  noul: 'Noul',
  choice: 'Choice',
  score: 'Score',
  box: 'Box',
} as const

function AnswerCard(props: {
  entry: DecisionAnswerEntry
  image?: string
  images?: ReadonlyMap<string, string>
}) {
  const { t } = useTranslation()
  const instructions = props.entry.instructions

  return (
    <li data-slot='systemone-answer' className='flex flex-col gap-2 py-3'>
      <div className='flex flex-col gap-1'>
        {instructions !== undefined && (
          <p className='text-sm break-words'>{instructions}</p>
        )}
        <div className='flex items-baseline justify-between gap-2'>
          <h3
            className={cn(
              'min-w-0 break-words',
              instructions === undefined
                ? 'text-sm'
                : 'text-muted-foreground font-mono text-xs'
            )}
          >
            {props.entry.name}
          </h3>
          <span className='text-muted-foreground shrink-0 text-xs'>
            {t(TYPE_LABELS[props.entry.answer.type])}
          </span>
        </div>
      </div>
      {props.entry.answer.type === 'noul' && (
        <DecisionNoul answer={props.entry.answer} />
      )}
      {props.entry.answer.type === 'choice' && (
        <DecisionChoice
          answer={props.entry.answer}
          choiceOptions={props.entry.choiceOptions}
        />
      )}
      {props.entry.answer.type === 'score' && (
        <DecisionScore
          answer={props.entry.answer}
          levelCount={props.entry.levelCount}
        />
      )}
      {props.entry.answer.type === 'box' && (
        <DecisionBox
          answer={props.entry.answer}
          name={props.entry.name}
          image={props.image}
          images={props.images}
        />
      )}
    </li>
  )
}

/**
 * Renders the answers of one decision request as a compact list. Each answer
 * keeps the question name the caller wrote, so an answer is read back against
 * the question that produced it; a box answer is drawn on the image its
 * question resolved.
 */
export function DecisionResult(props: {
  answered: SystemOneAnswered
  /** Object URL of the only submitted image, for a box answer. */
  image?: string
  /** Object URLs keyed by the question whose state named the image. */
  images?: ReadonlyMap<string, string>
  className?: string
}) {
  const { t } = useTranslation()

  if (props.answered.answers.length === 0) {
    return (
      <p className={cn('text-muted-foreground text-sm', props.className)}>
        {t('No structured view for this response.')}
      </p>
    )
  }

  return (
    <TooltipProvider delay={200}>
      <ul
        className={cn('divide-border flex flex-col divide-y', props.className)}
      >
        {props.answered.answers.map((entry) => (
          <AnswerCard
            key={entry.name}
            entry={entry}
            image={props.image}
            images={props.images}
          />
        ))}
      </ul>
    </TooltipProvider>
  )
}
