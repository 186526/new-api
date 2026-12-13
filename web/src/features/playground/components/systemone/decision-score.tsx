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
import { useDecisionFormat, type DecisionFormatters } from './decision-format'

type ScoreAnswer = Extract<SystemOneAnswer, { type: 'score' }>

type LegendEntry = { level: string; label: string }

type Tick = {
  position: number
  /** Where the position sits on the track, as a percentage of its width. */
  left: number
  /** How the level number below the track is anchored so it cannot overflow. */
  align: 'start' | 'center' | 'end'
}

function levelOf(name: string): number | null {
  const level = Number(name)
  return Number.isInteger(level) && level >= 0 ? level : null
}

function legendByLevel(legend: LegendEntry[]): Map<number, string> {
  const labels = new Map<number, string>()
  for (const entry of legend) {
    const level = levelOf(entry.level)
    if (level === null || labels.has(level)) continue
    labels.set(level, entry.label)
  }
  return labels
}

function alignOf(position: number, max: number): Tick['align'] {
  if (position === 0) return 'start'
  if (position === max) return 'end'
  return 'center'
}

/**
 * Every level of the submitted range, whether or not the response wrote a
 * legend for it: the scale always runs 0..max, and a legend only supplies the
 * label the probabilities list shows beside a level.
 */
function ticksFor(max: number): Tick[] {
  return Array.from({ length: max + 1 }, (_, position) => ({
    position,
    left: (position / max) * 100,
    align: alignOf(position, max),
  }))
}

function levelAnchor(tick: Tick): { left: string; transform?: string } {
  if (tick.align === 'start') return { left: '0%' }
  const left = `${tick.left}%`
  if (tick.align === 'end') return { left, transform: 'translateX(-100%)' }
  return { left, transform: 'translateX(-50%)' }
}

/**
 * The marker's diameter, in pixels. The track and the level-number row are
 * inset by half of it on both sides, so a mark centred on either end of the
 * scale stays inside the card instead of overhanging it.
 */
const MARKER_SIZE = 10
const MARKER_INSET = MARKER_SIZE / 2

/**
 * The scale is drawn on its own track, and the level numbers sit in a row
 * below it. Keeping the marker and the numbers apart means the marker never
 * covers the number of the level it points at. Both rows are inset by half the
 * marker, so the dot centred on the first or last level fits between the card
 * edges and cannot widen the response pane.
 */
function ScoreScale(props: {
  score: number
  max: number
  format: DecisionFormatters
}) {
  const ticks = ticksFor(props.max)
  const position = Math.min(props.max, Math.max(0, props.score))
  const markerLeft = `${(position / props.max) * 100}%`
  const rowInset = {
    marginInlineStart: MARKER_INSET,
    marginInlineEnd: MARKER_INSET,
  }

  return (
    <div className='flex flex-col gap-1' aria-hidden='true'>
      <div className='relative h-3' style={rowInset}>
        <span className='bg-border absolute inset-x-0 top-1/2 h-px' />
        {ticks.map((tick) => (
          <span
            key={tick.position}
            data-slot='systemone-score-tick'
            className='bg-border absolute top-1/2 h-1.5 w-px -translate-x-1/2 -translate-y-1/2'
            style={{ left: `${tick.left}%` }}
          />
        ))}
        <span
          data-slot='systemone-score-marker'
          className='bg-foreground ring-background absolute top-1/2 -translate-x-1/2 -translate-y-1/2 rounded-full ring-2'
          style={{
            left: markerLeft,
            width: MARKER_SIZE,
            height: MARKER_SIZE,
          }}
        />
      </div>
      <div className='relative h-3.5' style={rowInset}>
        {ticks.map((tick) => (
          <span
            key={tick.position}
            data-slot='systemone-score-level'
            data-align={tick.align}
            className='text-muted-foreground absolute top-0 text-[10px] tabular-nums'
            style={levelAnchor(tick)}
          >
            {props.format.score(tick.position)}
          </span>
        ))}
      </div>
    </div>
  )
}

type LevelRow = { name: string; label?: string; value: number }

/**
 * The reported probabilities, one row per level in numeric order. A level's
 * label is looked up by its number, never by its place in the legend array, so
 * a sparse or reordered legend still labels the right row; without a label the
 * row writes the level number once.
 */
function levelRows(answer: ScoreAnswer): LevelRow[] {
  const labels = legendByLevel(answer.legend)
  return answer.probabilities
    .map((entry) => {
      const level = levelOf(entry.name)
      return {
        name: entry.name,
        label: level === null ? undefined : labels.get(level),
        value: entry.value,
        order: level === null ? Number.MAX_SAFE_INTEGER : level,
      }
    })
    .sort((left, right) => left.order - right.order)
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
          <li key={row.name} className='flex items-baseline gap-2 py-1.5'>
            <span className='text-muted-foreground w-6 shrink-0 font-mono text-xs tabular-nums'>
              {row.name}
            </span>
            {row.label !== undefined && (
              <span className='min-w-0 flex-1 text-sm break-words'>
                {row.label}
              </span>
            )}
            <span className='ml-auto shrink-0 text-sm tabular-nums'>
              {format.percent(row.value)}
            </span>
          </li>
        ))}
      </ul>
    </div>
  )
}

/**
 * The score itself: a long fraction keeps every digit the contract reported.
 * The type is capped at 22px and follows the named container below that, so a
 * narrow card shrinks the number instead of breaking it. The payload parser
 * accepts any finite double and the formatter prints up to 20 fraction digits
 * without grouping, so the widest reachable form is 27 characters: a negative
 * 19-digit amount plus its ` / max` range. Measured against this card in
 * headless Chromium, that form spans 16.5em at 22px under Public Sans, the
 * widest body face the font axis offers. Chrome rounds each glyph's advance to
 * a whole pixel, and the rounding is a larger share of the em the smaller the
 * type gets, so the same form grows to 18.0em around the 8-9px a narrow card
 * reaches. 100/18.0 = 5.56cqw would fit with no slack, so the factor is
 * 5.4cqw: a 1px sweep of the real card from 160 to 420px, in the default
 * fallback, Public Sans and Lora, with 22- to 27-character forms, with and
 * without a range, keeps one line and at least 5px of free space on the right
 * (Public Sans; 7px under Lora, 41px under the fallback). `whitespace-nowrap`
 * on each unit keeps a break from ever landing inside the amount or between
 * the amount and its `/ max` range, which would leave a second line that reads
 * as its own number.
 */
const SCORE_VALUE_CLASSES =
  'tabular-nums whitespace-nowrap text-[min(22px,5.4cqw)]'

function ScoreScaleBody(props: {
  answer: ScoreAnswer
  levelCount: number | undefined
}) {
  const { t } = useTranslation()
  const format = useDecisionFormat()
  const levelCount = props.levelCount
  const max =
    levelCount !== undefined && levelCount >= 2 ? levelCount - 1 : null
  const defaultOpen =
    props.answer.confidence !== null && props.answer.confidence < 0.3
  const [open, setOpen] = useState(defaultOpen)
  const hasProbabilities = props.answer.probabilities.length > 0

  return (
    <div className='@container/systemone-score flex flex-col gap-2'>
      {max === null ? (
        <span data-slot='systemone-score-value' className={SCORE_VALUE_CLASSES}>
          <span className='whitespace-nowrap'>
            {format.score(props.answer.score)}
          </span>
        </span>
      ) : (
        <div className='flex flex-col gap-1'>
          <span
            data-slot='systemone-score-value'
            className={SCORE_VALUE_CLASSES}
          >
            <span className='whitespace-nowrap'>
              {format.score(props.answer.score)}
            </span>
            <span className='whitespace-nowrap'> / {format.score(max)}</span>
          </span>
          <ScoreScale score={props.answer.score} max={max} format={format} />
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
