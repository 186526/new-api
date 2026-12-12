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
import { ChevronRight } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { cn } from '@/lib/utils'

import type { SystemOneAnswer } from '../../lib/systemone-schema'
import { DecisionConfidence } from './decision-confidence'
import { useDecisionFormat } from './decision-format'

type ScoreAnswer = Extract<SystemOneAnswer, { type: 'score' }>

type LegendEntry = { level: string; label: string }

function percentAt(value: number, max: number): string {
  const percent = Math.round((value / max) * 10_000) / 100
  return `${percent}%`
}

function ticksFor(max: number, legend: LegendEntry[]) {
  return Array.from({ length: max + 1 }, (_, position) => {
    const level = legend[position]?.level
    return {
      key: level ?? String(position),
      label: level ?? String(position),
      left: percentAt(position, max),
    }
  })
}

function ScoreScale(props: {
  score: number
  max: number
  legend: LegendEntry[]
}) {
  return (
    <div className='relative mt-1 h-5' aria-hidden='true'>
      <span className='bg-border absolute inset-x-0 top-1/2 h-px' />
      {ticksFor(props.max, props.legend).map((tick) => (
        <span
          key={tick.key}
          data-slot='systemone-score-tick'
          className='text-muted-foreground absolute top-1/2 -translate-x-1/2 -translate-y-1/2 text-[10px] tabular-nums'
          style={{ left: tick.left }}
        >
          {tick.label}
        </span>
      ))}
      <span
        data-slot='systemone-score-marker'
        className='bg-foreground ring-background absolute top-1/2 size-2.5 -translate-x-1/2 -translate-y-1/2 rounded-full ring-2'
        style={{ left: percentAt(props.score, props.max) }}
      />
    </div>
  )
}

function levelRows(answer: ScoreAnswer) {
  return [...answer.probabilities]
    .sort((left, right) => Number(left.name) - Number(right.name))
    .map((entry) => ({
      key: entry.name,
      name: entry.name,
      label: answer.legend.find((legend) => legend.level === entry.name)?.label,
      value: entry.value,
    }))
}

function LevelProbabilities(props: { answer: ScoreAnswer }) {
  const { t } = useTranslation()
  const format = useDecisionFormat()

  return (
    <div className='flex flex-col gap-1 pt-1'>
      <p className='text-muted-foreground text-xs'>
        {t('Level probabilities')}
      </p>
      <ul
        aria-label={t('Level probabilities')}
        className='divide-border flex flex-col divide-y'
      >
        {levelRows(props.answer).map((row) => (
          <li key={row.key} className='flex items-baseline gap-2 py-1.5'>
            <span className='text-muted-foreground w-4 shrink-0 font-mono text-xs tabular-nums'>
              {row.name}
            </span>
            <span className='min-w-0 flex-1 text-sm break-words'>
              {row.label ?? row.name}
            </span>
            <span className='shrink-0 text-sm tabular-nums'>
              {format.percent(row.value)}
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}

function ScoreScaleBody(props: {
  answer: ScoreAnswer
  levelCount: number | undefined
}) {
  const { t } = useTranslation()
  const levelCount = props.levelCount
  const max =
    levelCount !== undefined && levelCount >= 2 ? levelCount - 1 : null
  const defaultOpen =
    props.answer.confidence !== null && props.answer.confidence < 0.3
  const [open, setOpen] = useState(defaultOpen)
  const hasProbabilities = props.answer.probabilities.length > 0

  return (
    <div className='flex flex-col gap-2'>
      {max === null ? (
        <span className='text-[22px] tabular-nums'>
          {String(props.answer.score)}
        </span>
      ) : (
        <div className='flex flex-col gap-1'>
          <span className='text-[22px] tabular-nums'>
            {`${props.answer.score} / ${max}`}
          </span>
          <ScoreScale
            score={props.answer.score}
            max={max}
            legend={props.answer.legend}
          />
        </div>
      )}
      {hasProbabilities && (
        <Collapsible open={open} onOpenChange={setOpen}>
          <CollapsibleTrigger
            render={<Button variant='ghost' size='xs' />}
            className={cn('text-muted-foreground w-fit')}
          >
            <ChevronRight
              aria-hidden='true'
              className={cn('transition-transform', open && 'rotate-90')}
            />
            {open ? t('Hide probabilities') : t('Show probabilities')}
          </CollapsibleTrigger>
          <CollapsibleContent>
            <LevelProbabilities answer={props.answer} />
          </CollapsibleContent>
        </Collapsible>
      )}
      <DecisionConfidence confidence={props.answer.confidence} />
    </div>
  )
}

/**
 * A score answer is one position on the level range the submitted question
 * named, so the score and its range are written once above a static scale. The
 * level probabilities are the detail behind that position; they start open
 * when the response reported a confidence below 0.3, where the position alone
 * says little. The body is keyed so a new response starts from its own default
 * instead of keeping the previous response's toggle state.
 */
export function DecisionScore(props: {
  answer: ScoreAnswer
  levelCount: number | undefined
}) {
  const key = `${props.answer.score}:${props.answer.confidence ?? 'none'}:${props.levelCount ?? 'none'}`

  return (
    <ScoreScaleBody
      key={key}
      answer={props.answer}
      levelCount={props.levelCount}
    />
  )
}
