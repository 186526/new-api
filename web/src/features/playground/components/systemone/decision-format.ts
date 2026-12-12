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
  /** The option names the submitted Choice question named, in that order. */
  choiceOptions?: readonly string[]
}

export type DecisionFormatters = {
  /** A probability as a localized percentage: `0.82` renders as `82%`. */
  percent: (value: number) => string
  /**
   * A score or level as a localized number at its own precision: `0.6` stays
   * `0.6`, a long fraction keeps every digit it reported, and the decimal
   * separator follows the interface language.
   */
  score: (value: number) => string
  /** The box edges as the fractions the contract reports. */
  coordinates: (box: {
    top: number
    bottom: number
    left: number
    right: number
  }) => string
}

/**
 * The fraction formatters of one locale. The shared number helpers cap at two
 * decimals and the shared percent helper expects a value in hundredths, so
 * probabilities, scores and box edges are formatted here. A middle dot
 * separates the edges so a comma decimal cannot be read as a separator.
 */
function createFormatters(locale: string | undefined): DecisionFormatters {
  const percent = new Intl.NumberFormat(locale, {
    style: 'percent',
    maximumFractionDigits: 1,
  })
  const score = new Intl.NumberFormat(locale, {
    maximumFractionDigits: 20,
    useGrouping: false,
  })
  const edge = new Intl.NumberFormat(locale, {
    minimumFractionDigits: 3,
    maximumFractionDigits: 3,
    useGrouping: false,
  })

  return {
    percent: (value) => percent.format(value),
    score: (value) => score.format(value),
    coordinates: (box) =>
      `${edge.format(box.left)} · ${edge.format(box.top)} → ${edge.format(box.right)} · ${edge.format(box.bottom)}`,
  }
}

/**
 * The last locale's formatters. A decision result renders several answers at
 * once and every row asks for the same locale, so they share one set; only a
 * language change builds a new one.
 */
let cachedLocale: string | null = null
let cachedFormatters: DecisionFormatters | null = null

function formattersFor(locale: string | undefined): DecisionFormatters {
  const key = locale ?? ''
  if (cachedFormatters !== null && cachedLocale === key) return cachedFormatters

  cachedFormatters = createFormatters(locale)
  cachedLocale = key
  return cachedFormatters
}

export function useDecisionFormat(): DecisionFormatters {
  const { i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)

  return useMemo(() => formattersFor(locale), [locale])
}
