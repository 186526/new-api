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
import { act, render, screen } from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, describe, expect, it } from 'vitest'

import { useDecisionFormat } from '../decision-format'
import { DecisionResult } from '../decision-result'
import { answered, entry } from './decision-fixtures'

const BOX = { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 }

function Probe() {
  const format = useDecisionFormat()
  return (
    <output>
      <span data-testid='percent'>{format.percent(0.295)}</span>
      <span data-testid='score'>{format.score(0.6)}</span>
      <span data-testid='precise'>{format.score(0.6153846153846154)}</span>
      <span data-testid='integer'>{format.score(2)}</span>
      <span data-testid='coordinates'>{format.coordinates(BOX)}</span>
    </output>
  )
}

async function setInterfaceLanguage(language: string) {
  await act(() => i18next.changeLanguage(language))
}

afterEach(async () => {
  await setInterfaceLanguage('en')
})

const LOCALES = [
  {
    language: 'en',
    percent: /^29\.5%$/,
    score: '0.6',
    precise: '0.6153846153846154',
    coordinates: '0.100 · 0.250 → 0.600 · 0.750',
  },
  {
    language: 'zhCN',
    percent: /^29\.5%$/,
    score: '0.6',
    precise: '0.6153846153846154',
    coordinates: '0.100 · 0.250 → 0.600 · 0.750',
  },
  {
    language: 'zhTW',
    percent: /^29\.5%$/,
    score: '0.6',
    precise: '0.6153846153846154',
    coordinates: '0.100 · 0.250 → 0.600 · 0.750',
  },
  {
    language: 'ja',
    percent: /^29\.5%$/,
    score: '0.6',
    precise: '0.6153846153846154',
    coordinates: '0.100 · 0.250 → 0.600 · 0.750',
  },
  {
    language: 'fr',
    percent: /^29,5\s%$/,
    score: '0,6',
    precise: '0,6153846153846154',
    coordinates: '0,100 · 0,250 → 0,600 · 0,750',
  },
  {
    language: 'ru',
    percent: /^29,5\s%$/,
    score: '0,6',
    precise: '0,6153846153846154',
    coordinates: '0,100 · 0,250 → 0,600 · 0,750',
  },
  {
    language: 'vi',
    percent: /^29,5\s?%$/,
    score: '0,6',
    precise: '0,6153846153846154',
    coordinates: '0,100 · 0,250 → 0,600 · 0,750',
  },
]

// The score and its range are two nowrap units inside one value span, so a
// change of interface language is read from the value's normalized text: the
// decimal separator and the range must both follow the locale, and the units
// must still join into one value.
function scoreText(): string {
  const value = document.querySelector('[data-slot="systemone-score-value"]')
  if (value === null) throw new Error('the score value is not rendered')
  return (value.textContent ?? '').replaceAll(/\s+/g, ' ').trim()
}

describe('Decision number formatting', () => {
  it.each(LOCALES)(
    'formats percentages, scores and coordinates for $language',
    async ({ language, percent, score, precise, coordinates }) => {
      await setInterfaceLanguage(language)
      render(<Probe />)

      expect(screen.getByTestId('percent').textContent).toMatch(percent)
      expect(screen.getByTestId('score').textContent).toBe(score)
      expect(screen.getByTestId('precise').textContent).toBe(precise)
      expect(screen.getByTestId('integer').textContent).toBe('2')
      expect(screen.getByTestId('coordinates').textContent).toBe(coordinates)
    }
  )

  it('falls back to the runtime locale when the interface language is not a valid locale', async () => {
    await setInterfaceLanguage('@invalid')
    render(<Probe />)

    expect(screen.getByTestId('percent').textContent).toMatch(/^29[.,]5\s?%$/)
    expect(screen.getByTestId('score').textContent).toMatch(/^0[.,]6$/)
    expect(screen.getByTestId('precise').textContent).toMatch(
      /^0[.,]6153846153846154$/
    )
    expect(screen.getByTestId('coordinates').textContent).toMatch(
      /^0[.,]100 · 0[.,]250 → 0[.,]600 · 0[.,]750$/
    )
  })

  it('reformats the score, its range, the confidence and the coordinates when the language changes', async () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'quality',
            {
              type: 'score',
              score: 0.6,
              confidence: 0.295,
              legend: [
                { level: '0', label: 'unsure' },
                { level: '1', label: 'fairly sure' },
                { level: '2', label: 'certain' },
              ],
              probabilities: [{ name: '1', value: 0.6 }],
            },
            { levelCount: 3 }
          ),
          entry('item', {
            type: 'box',
            box: BOX,
            confidence: null,
          })
        )}
      />
    )

    expect(scoreText()).toBe('0.6 / 2')
    expect(screen.getByText(/^Confidence/)).toHaveTextContent('29.5%')
    expect(
      screen.getByText('0.100 · 0.250 → 0.600 · 0.750')
    ).toBeInTheDocument()

    await setInterfaceLanguage('fr')

    expect(scoreText()).toBe('0,6 / 2')
    expect(screen.getByText(/^Confidence/)).toHaveTextContent(/29,5\s%/)
    expect(
      screen.getByText('0,100 · 0,250 → 0,600 · 0,750')
    ).toBeInTheDocument()

    await setInterfaceLanguage('en')

    expect(scoreText()).toBe('0.6 / 2')
    expect(screen.getByText(/^Confidence/)).toHaveTextContent('29.5%')
  })
})
