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

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { useDecisionFormat } from './decision-format'

/**
 * The reported confidence, written as one line. Confidence says how
 * concentrated the answer's probabilities are, not how likely the answer is to
 * be right, so the explanation is attached to the line itself: hovering it or
 * focusing it with the keyboard reveals the distinction.
 */
export function DecisionConfidence(props: { confidence: number | null }) {
  const { t } = useTranslation()
  const format = useDecisionFormat()

  if (props.confidence === null) return null

  return (
    <Tooltip>
      <TooltipTrigger
        render={
          <p
            tabIndex={0}
            className='text-muted-foreground w-fit text-xs tabular-nums'
          />
        }
      >
        {t('Confidence')} {format.percent(props.confidence)}
      </TooltipTrigger>
      <TooltipContent>
        {t(
          'Confidence measures how concentrated the probabilities are, not the chance of being correct.'
        )}
      </TooltipContent>
    </Tooltip>
  )
}
