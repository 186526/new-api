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
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { cn } from '@/lib/utils'

import { levelFromName, type SystemOneAnswer } from '../../lib/systemone-schema'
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

/**
 * The level a probability or legend key names. A key that is not written as a
 * non-negative integer names no level, so an empty or blank key cannot stand
 * in for level 0 and shadow the real `"0"` entry.
 */
function levelOf(name: string): number | null {
  const level = levelFromName(name)
  return level !== null && level >= 0 ? level : null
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
 * The score itself: a long fraction keeps every digit the contract reported,
 * and the type shrinks to fit the card instead of breaking the number.
 *
 * A fixed factor cannot do that. The payload parser accepts any finite double
 * and `decision-format.ts` prints it with `maximumFractionDigits: 20` and no
 * grouping, so the strings do not share one width per character. Measured in
 * headless Chromium under Public Sans, the widest body face the font axis
 * offers, the 22-, 26- and 27-character forms span 13.737em, 16.537em and
 * 16.915em — 0.6244, 0.6360 and 0.6265 em per character — while `1e24` with
 * its ` / 2` range is 29 characters at 19.037em, 0.656 em per character,
 * because zero is wider than the digits those shorter forms are built from.
 * A per-character bound taken from the first three therefore lets the fourth
 * fit on paper while it still overflows the card.
 *
 * So the size comes from the string's own width. `fitScoreFont` measures the
 * rendered text at the 22px cap through a Range, divides the container width
 * by that measurement and keeps 3% of the result as slack. Width is linear in
 * font size — the 27-character form measures 16.915em at 22px and 11px and
 * 16.917em at 9px — so scaling by the measured ratio holds.
 *
 * The result is floored at 3px so a degenerate value degrades to small text
 * instead of vanishing. The floor is set from the narrowest card the workbench
 * reaches: at the 155px card the score container is 89px, where the
 * 35-character form of the widest face needs 3.72px, so a higher floor would
 * push that form past the card edge. `Number.MAX_VALUE` prints 309 digits and
 * would need 0.40px there, so at the 3px floor it is several times wider than
 * the card and cannot be shown whole. The value clips that overflow at its own
 * edge (`overflow-x-clip`): the string is cut at the card edge and never widens
 * the response pane, its ancestors' scroll width or the document. A container
 * query on its own establishes an inline-size containing block and does not
 * clip, which is why the clipping is written as an overflow rule. The clip sits
 * on the value and not on the card, because the card also holds the
 * probabilities trigger and the confidence line, whose focus rings paint a few
 * pixels outside their own box.
 *
 * The size is refitted when the card width changes, when a face finishes
 * loading, and when the body's font axis changes. The last signal matters
 * because both fontsource faces are usually already cached, so swapping
 * `data-theme-font` changes every glyph width without raising `loadingdone`
 * and without touching the container width.
 *
 * `whitespace-nowrap` on each unit keeps a break from landing inside the
 * amount or between the amount and its `/ max` range, which would leave a
 * second line that reads as its own number.
 */
const SCORE_VALUE_CLASSES = 'overflow-x-clip tabular-nums whitespace-nowrap'

/** Where the score type stops growing, in pixels. */
const SCORE_FONT_CAP = 22

/** The smallest size the score is scaled to, in pixels. */
const SCORE_FONT_MIN = 3

/** Share of the container width the amount may take, leaving the rest as slack. */
const SCORE_FONT_FIT = 0.97

/**
 * The size, in pixels, that fits `value` inside `container`, or null when the
 * page offers no layout to measure (jsdom, a hidden card). The string is
 * always measured at the cap, so a face that swaps in after the first paint or
 * a card that resizes later is sized from its full width and not from the size
 * already applied.
 */
function fitScoreFont(
  container: HTMLElement,
  value: HTMLElement
): number | null {
  const applied = value.style.fontSize
  value.style.fontSize = `${SCORE_FONT_CAP}px`
  const range = document.createRange()
  range.selectNodeContents(value)
  const natural = range.getBoundingClientRect().width
  value.style.fontSize = applied
  const available = container.clientWidth
  if (natural <= 0 || available <= 0) return null

  const scaled = (SCORE_FONT_CAP * available * SCORE_FONT_FIT) / natural
  const fitted = Math.floor(scaled * 100) / 100
  return Math.min(SCORE_FONT_CAP, Math.max(SCORE_FONT_MIN, fitted))
}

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
  const scoreText = format.score(props.answer.score)
  const range = max === null ? null : { max, text: format.score(max) }
  const valueText = range === null ? scoreText : `${scoreText} / ${range.text}`
  const [fontSize, setFontSize] = useState(SCORE_FONT_CAP)
  const containerRef = useRef<HTMLDivElement>(null)
  const valueRef = useRef<HTMLSpanElement>(null)
  const style = { fontSize: `${fontSize}px` }

  useLayoutEffect(() => {
    const container = containerRef.current
    const value = valueRef.current
    if (container === null || value === null) return

    let stopped = false
    let measured = -1
    const fit = () => {
      if (stopped) return
      const fitted = fitScoreFont(container, value)
      if (fitted !== null) setFontSize(fitted)
    }
    const apply = () => {
      if (stopped) return
      // The observer reports the height too, and the size itself changes the
      // height, so only a width change can change the fitted size. Skipping the
      // rest keeps a size change from feeding back into another measurement.
      if (container.clientWidth === measured) return
      measured = container.clientWidth
      fit()
    }
    apply()

    const observer = new ResizeObserver(apply)
    observer.observe(container)
    // A face that arrives after the first paint changes the width of the same
    // string without changing the container. That happens on a cold cache and
    // whenever the card was hidden while the page loaded the fonts, because a
    // `display: none` subtree requests no faces.
    document.fonts?.addEventListener('loadingdone', fit)
    document.fonts?.ready.then(fit, () => undefined)
    // Switching the body font rewrites the axis attributes on <body> and never
    // resizes the card. Both fontsource faces are normally already cached by
    // then, so the swap raises no `loadingdone` and nothing else here refits;
    // without this observer the number keeps the size of the face it was
    // measured in and paints past the card.
    const axis = new MutationObserver(fit)
    axis.observe(document.body, {
      attributes: true,
      attributeFilter: ['data-theme-font', 'data-theme-preset'],
    })

    return () => {
      stopped = true
      observer.disconnect()
      axis.disconnect()
      document.fonts?.removeEventListener('loadingdone', fit)
    }
  }, [valueText])

  return (
    <div
      ref={containerRef}
      className='@container/systemone-score flex flex-col gap-2'
    >
      {range === null ? (
        <span
          data-slot='systemone-score-value'
          ref={valueRef}
          className={SCORE_VALUE_CLASSES}
          style={style}
        >
          <span className='whitespace-nowrap'>{scoreText}</span>
        </span>
      ) : (
        <div className='flex flex-col gap-1'>
          <span
            data-slot='systemone-score-value'
            ref={valueRef}
            className={SCORE_VALUE_CLASSES}
            style={style}
          >
            <span className='whitespace-nowrap'>{scoreText}</span>
            <span className='whitespace-nowrap'> / {range.text}</span>
          </span>
          <ScoreScale
            score={props.answer.score}
            max={range.max}
            format={format}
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
