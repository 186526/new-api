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
import { entry, type DecisionAnswerEntry } from './decision-fixtures'

const LEGEND = [
  { level: '0', label: 'unsure' },
  { level: '1', label: 'fairly sure' },
  { level: '2', label: 'certain' },
]

const LEVEL_PROBABILITIES = [
  { name: '0', value: 0.1 },
  { name: '1', value: 0.6 },
  { name: '2', value: 0.3 },
]

export function scoreEntry(
  confidence: number | null,
  levelCount: number | undefined = 3,
  options: {
    score?: number
    legend?: { level: string; label: string }[]
    probabilities?: { name: string; value: number }[]
  } = {}
): DecisionAnswerEntry {
  return entry(
    'quality',
    {
      type: 'score',
      score: options.score ?? 0.6,
      confidence,
      legend: options.legend ?? LEGEND,
      probabilities: options.probabilities ?? LEVEL_PROBABILITIES,
    },
    levelCount === undefined ? {} : { levelCount }
  )
}

export function scoreEntryWithoutRange(
  confidence: number | null,
  score = 0.6
): DecisionAnswerEntry {
  return entry('quality', {
    type: 'score',
    score,
    confidence,
    legend: LEGEND,
    probabilities: LEVEL_PROBABILITIES,
  })
}
