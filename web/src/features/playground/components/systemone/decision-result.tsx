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

import { Badge } from '@/components/ui/badge'
import {
  Progress,
  ProgressTrack,
  ProgressIndicator,
} from '@/components/ui/progress'
import { cn } from '@/lib/utils'

import type {
  SystemOneAnswer,
  SystemOneAnswerEntry,
  SystemOneAnswered,
} from '../../lib/systemone-schema'
import { BoxOverlay, type SystemOneBox } from './box-overlay'

function formatFraction(value: number): string {
  return `${(value * 100).toFixed(value === 1 || value === 0 ? 0 : 1)}%`
}

function ConfidenceLine(props: { confidence: number | null }) {
  const { t } = useTranslation()
  if (props.confidence === null) return null
  return (
    <p className='text-muted-foreground text-xs tabular-nums'>
      {t('Confidence')}: {formatFraction(props.confidence)}
    </p>
  )
}

function ProbabilityBar(props: { label: string; value: number }) {
  return (
    <li className='flex items-center gap-2'>
      <span className='min-w-0 flex-1 truncate text-xs'>{props.label}</span>
      <Progress
        value={props.value * 100}
        max={100}
        aria-hidden='true'
        className='w-24 shrink-0 gap-0'
      >
        <ProgressTrack className='h-1.5 w-full'>
          <ProgressIndicator />
        </ProgressTrack>
      </Progress>
      <span className='w-12 shrink-0 text-right text-xs tabular-nums'>
        {formatFraction(props.value)}
      </span>
    </li>
  )
}

function NoulAnswer(props: { answer: Extract<SystemOneAnswer, { type: 'noul' }> }) {
  const { t } = useTranslation()
  const positive = props.answer.value >= 0.5
  return (
    <div className='flex flex-wrap items-center gap-2'>
      <Badge variant={positive ? 'default' : 'secondary'}>
        {t('Noul')} {formatFraction(props.answer.value)}
      </Badge>
      <ConfidenceLine confidence={props.answer.confidence} />
    </div>
  )
}

function ChoiceAnswer(props: {
  answer: Extract<SystemOneAnswer, { type: 'choice' }>
}) {
  const { t } = useTranslation()
  return (
    <div className='flex flex-col gap-2'>
      <div className='flex flex-wrap items-center gap-2'>
        <Badge>{t('Choice')}</Badge>
        <span className='text-sm font-medium'>{props.answer.choice}</span>
        <ConfidenceLine confidence={props.answer.confidence} />
      </div>
      {props.answer.probabilities.length > 0 && (
        <ul className='flex flex-col gap-1'>
          {props.answer.probabilities.map((entry) => (
            <ProbabilityBar
              key={entry.name}
              label={entry.name}
              value={entry.value}
            />
          ))}
        </ul>
      )}
    </div>
  )
}

function ScoreAnswer(props: {
  answer: Extract<SystemOneAnswer, { type: 'score' }>
}) {
  const { t } = useTranslation()
  // A score is a position on the level list; the legend names each level and
  // the sum of levels tells where the reported position falls.
  const levelCount = Math.max(
    props.answer.legend.length,
    props.answer.probabilities.length,
    1
  )
  const label =
    props.answer.legend.find(
      (entry) => Number(entry.level) === props.answer.score
    )?.label ?? String(props.answer.score)
  return (
    <div className='flex flex-col gap-2'>
      <div className='flex flex-wrap items-center gap-2'>
        <Badge>{t('Score')}</Badge>
        <span className='text-sm font-medium'>{label}</span>
        <span className='text-muted-foreground text-xs tabular-nums'>
          {props.answer.score} / {levelCount - 1}
        </span>
        <ConfidenceLine confidence={props.answer.confidence} />
      </div>
      <Progress
        value={props.answer.score}
        max={Math.max(levelCount - 1, 1)}
        aria-label={t('Score')}
      >
        <ProgressTrack className='h-1.5 w-full'>
          <ProgressIndicator />
        </ProgressTrack>
      </Progress>
      {props.answer.legend.length > 0 && (
        <ol className='text-muted-foreground flex flex-wrap gap-x-3 gap-y-1 text-xs'>
          {props.answer.legend.map((entry) => (
            <li key={entry.level}>
              {Number(entry.level) === props.answer.score ? (
                <span className='text-foreground font-medium'>{entry.label}</span>
              ) : (
                entry.label
              )}
            </li>
          ))}
        </ol>
      )}
    </div>
  )
}

function BoxAnswer(props: {
  answer: Extract<SystemOneAnswer, { type: 'box' }>
  name: string
  image?: string
}) {
  const { t } = useTranslation()
  return (
    <div className='flex flex-col gap-2'>
      <div className='flex flex-wrap items-center gap-2'>
        <Badge>{t('Box')}</Badge>
        <span className='font-mono text-xs tabular-nums'>
          {props.answer.box.left.toFixed(3)}, {props.answer.box.top.toFixed(3)} →{' '}
          {props.answer.box.right.toFixed(3)},{' '}
          {props.answer.box.bottom.toFixed(3)}
        </span>
        <ConfidenceLine confidence={props.answer.confidence} />
      </div>
      {props.image && (
        <BoxOverlay
          src={props.image}
          alt={props.name}
          boxes={[{ label: props.name, box: props.answer.box as SystemOneBox }]}
        />
      )}
    </div>
  )
}

function AnswerCard(props: {
  entry: SystemOneAnswerEntry
  image?: string
}) {
  const { t } = useTranslation()
  return (
    <li
      data-slot='systemone-answer'
      className='bg-card flex flex-col gap-2 rounded-lg border p-3'
    >
      <div className='flex flex-wrap items-baseline justify-between gap-2'>
        <h3 className='font-mono text-sm font-medium'>{props.entry.name}</h3>
        <span className='text-muted-foreground text-xs'>
          {t('Question')}
        </span>
      </div>
      {props.entry.answer.type === 'noul' && (
        <NoulAnswer answer={props.entry.answer} />
      )}
      {props.entry.answer.type === 'choice' && (
        <ChoiceAnswer answer={props.entry.answer} />
      )}
      {props.entry.answer.type === 'score' && (
        <ScoreAnswer answer={props.entry.answer} />
      )}
      {props.entry.answer.type === 'box' && (
        <BoxAnswer
          answer={props.entry.answer}
          name={props.entry.name}
          image={props.image}
        />
      )}
    </li>
  )
}

/**
 * Renders the answers of one decision request. Each card keeps the question
 * name the caller wrote, so an answer is read back against the question that
 * produced it; a box answer is drawn on the image the caller attached.
 */
export function DecisionResult(props: {
  answered: SystemOneAnswered
  /** Object URL of the first attached image, for a box answer. */
  image?: string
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
    <div className={cn('flex flex-col gap-3', props.className)}>
      {props.answered.model && (
        <p className='text-muted-foreground font-mono text-xs'>
          {props.answered.model}
        </p>
      )}
      <h3 className='text-sm font-medium'>{t('Answers')}</h3>
      <ul className='flex flex-col gap-2'>
        {props.answered.answers.map((entry) => (
          <AnswerCard
            key={entry.name}
            entry={entry}
            image={props.image}
          />
        ))}
      </ul>
    </div>
  )
}
