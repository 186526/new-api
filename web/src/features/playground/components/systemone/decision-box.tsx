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
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { cn } from '@/lib/utils'

import type { SystemOneAnswer } from '../../lib/systemone-schema'
import { BoxOverlay } from './box-overlay'
import { DecisionConfidence } from './decision-confidence'
import { useDecisionFormat } from './decision-format'

type BoxAnswer = Extract<SystemOneAnswer, { type: 'box' }>

/**
 * A box answer is read against one image. The image the submitted question
 * resolved is drawn on and its coordinates stay folded behind a disclosure;
 * without an image for this question there is nothing to draw, so the
 * coordinates are shown outright.
 */
export function DecisionBox(props: {
  answer: BoxAnswer
  name: string
  /** Object URL of the single submitted image, when there was exactly one. */
  image?: string
  /** Object URLs keyed by the question whose state named the image. */
  images?: ReadonlyMap<string, string>
  className?: string
}) {
  const { t } = useTranslation()
  const format = useDecisionFormat()
  const coordinates = format.coordinates(props.answer.box)
  const src = props.images?.get(props.name) ?? props.image

  if (!src) {
    return (
      <div className={cn('flex flex-col gap-2', props.className)}>
        <span className='font-mono text-xs break-words tabular-nums'>
          {coordinates}
        </span>
        <DecisionConfidence confidence={props.answer.confidence} />
      </div>
    )
  }

  return (
    <div className={cn('flex flex-col gap-2', props.className)}>
      <BoxOverlay
        src={src}
        alt={props.name}
        boxes={[{ label: props.name, box: props.answer.box }]}
      />
      <Collapsible>
        <CollapsibleTrigger
          render={<Button variant='ghost' size='xs' />}
          className='text-muted-foreground group w-fit'
        >
          <ChevronRight
            aria-hidden='true'
            className='transition-transform group-data-[panel-open]:rotate-90'
          />
          {t('View coordinates')}
        </CollapsibleTrigger>
        <CollapsibleContent>
          <p className='text-muted-foreground font-mono text-xs break-words tabular-nums'>
            {coordinates}
          </p>
        </CollapsibleContent>
      </Collapsible>
      <DecisionConfidence confidence={props.answer.confidence} />
    </div>
  )
}
