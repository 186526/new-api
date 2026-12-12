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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { toIntlLocale } from '@/i18n/languages'

import type { SystemOneAnswerEntry } from '../../lib/systemone-schema'

/**
 * One answer with what the submitted question carried. The response parser on
 * the branch this card was written against has not read those fields yet, so
 * they are declared here until the schema itself carries them.
 */
export type DecisionAnswerEntry = SystemOneAnswerEntry & {
  instructions?: string
  levelCount?: number
}

export type DecisionFormatters = {
  /** A probability as a localized percentage: `0.82` renders as `82%`. */
  percent: (value: number) => string
  /** The box edges as the fractions the contract reports. */
  coordinates: (box: {
    top: number
    bottom: number
    left: number
    right: number
  }) => string
}

/**
 * Formatters for the fractions a decision response reports. The shared number
 * helpers cap at two decimals and the shared percent helper expects a value in
 * hundredths, so probabilities and the level scale are formatted here, with the
 * interface language still deciding the decimal separator.
 */
export function useDecisionFormat(): DecisionFormatters {
  const { i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  return useMemo(
    () => ({
      percent(value: number): string {
        return new Intl.NumberFormat(locale, {
          style: 'percent',
          maximumFractionDigits: 1,
        }).format(value)
      },
      coordinates(box: {
        top: number
        bottom: number
        left: number
        right: number
      }): string {
        return `${box.left.toFixed(3)}, ${box.top.toFixed(3)} → ${box.right.toFixed(3)}, ${box.bottom.toFixed(3)}`
      },
    }),
    [locale]
  )
}
