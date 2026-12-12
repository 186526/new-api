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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'

import { DecisionResult } from '../decision-result'
import { answered, entry, type DecisionAnswerEntry } from './decision-fixtures'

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

function scoreEntry(
  confidence: number | null,
  levelCount: number | undefined = 3
): DecisionAnswerEntry {
  return entry(
    'quality',
    {
      type: 'score',
      score: 0.6,
      confidence,
      legend: LEGEND,
      probabilities: LEVEL_PROBABILITIES,
    },
    levelCount === undefined ? {} : { levelCount }
  )
}

function scoreEntryWithoutRange(
  confidence: number | null
): DecisionAnswerEntry {
  return entry('quality', {
    type: 'score',
    score: 0.6,
    confidence,
    legend: LEGEND,
    probabilities: LEVEL_PROBABILITIES,
  })
}

function show(confidence: number | null, levelCount?: number) {
  return render(
    <DecisionResult answered={answered(scoreEntry(confidence, levelCount))} />
  )
}

describe('Score decision answer', () => {
  it('writes the score and its submitted range once and marks its place on the scale', () => {
    const { container } = show(0.9)

    expect(screen.getAllByText('0.6 / 2')).toHaveLength(1)
    const marker = container.querySelector(
      '[data-slot="systemone-score-marker"]'
    ) as HTMLElement
    expect(marker).toHaveStyle({ left: '30%' })
    const ticks = [
      ...container.querySelectorAll('[data-slot="systemone-score-tick"]'),
    ]
    expect(ticks.map((tick) => tick.textContent)).toEqual(['0', '1', '2'])
    for (const [index, tick] of ticks.entries()) {
      expect(tick).toHaveStyle({ left: `${index * 50}%` })
    }
  })

  it('names each level with the probability the response reported for it', async () => {
    const user = userEvent.setup()
    show(0.9)

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
    const row = screen.getByText('fairly sure').closest('li') as HTMLElement
    expect(within(row).getByText('60%')).toBeInTheDocument()
    expect(
      within(screen.getByText('unsure').closest('li') as HTMLElement).getByText(
        '10%'
      )
    ).toBeInTheDocument()
    expect(
      within(
        screen.getByText('certain').closest('li') as HTMLElement
      ).getByText('30%')
    ).toBeInTheDocument()
  })

  it('opens the level probabilities when confidence is strictly below 0.3', () => {
    show(0.29)

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Hide probabilities' })
    ).toHaveAttribute('aria-expanded', 'true')
  })

  it('keeps the level probabilities closed at exactly 0.3', () => {
    show(0.3)

    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Show probabilities' })
    ).toHaveAttribute('aria-expanded', 'false')
  })

  it('opens the level probabilities when confidence is zero', () => {
    show(0)

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
  })

  it('leaves the probabilities closed and the confidence line empty when confidence is missing', () => {
    show(null)

    expect(screen.queryByText(/^Confidence/)).toBeNull()
    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Show probabilities' })
    ).toHaveAttribute('aria-expanded', 'false')
  })

  it('toggles the level probabilities with Enter and Space', async () => {
    const user = userEvent.setup()
    show(0.9)

    const trigger = screen.getByRole('button', { name: 'Show probabilities' })
    trigger.focus()
    await user.keyboard('{Enter}')
    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Hide probabilities' })
    ).toHaveAttribute('aria-expanded', 'true')

    await user.keyboard(' ')
    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Show probabilities' })
    ).toHaveAttribute('aria-expanded', 'false')
  })

  it('shows only the known score when the submitted question had no range', async () => {
    const user = userEvent.setup()
    const { container } = render(
      <DecisionResult answered={answered(scoreEntryWithoutRange(0.9))} />
    )

    expect(screen.getByText('0.6')).toBeInTheDocument()
    expect(screen.queryByText('0.6 / 2')).toBeNull()
    expect(
      container.querySelector('[data-slot="systemone-score-marker"]')
    ).toBeNull()
    expect(
      container.querySelector('[data-slot="systemone-score-tick"]')
    ).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Show probabilities' }))
    expect(
      within(screen.getByText('1').closest('li') as HTMLElement).getByText(
        '60%'
      )
    ).toBeInTheDocument()
  })

  it('does not invent a range when the submitted question named one level', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'quality',
            {
              type: 'score',
              score: 0,
              confidence: null,
              legend: [],
              probabilities: [],
            },
            { levelCount: 1 }
          )
        )}
      />
    )

    expect(screen.getByText('0')).toBeInTheDocument()
    expect(screen.queryByText('0 / 0')).toBeNull()
    expect(
      document.querySelector('[data-slot="systemone-score-marker"]')
    ).toBeNull()
  })

  it('reapplies the default when a new response arrives', async () => {
    const user = userEvent.setup()
    const { rerender } = rerenderWith(scoreEntry(0.29))

    expect(screen.getByText('Level probabilities')).toBeInTheDocument()

    rerender(<DecisionResult answered={answered(scoreEntry(0.8))} />)
    expect(screen.queryByText('Level probabilities')).toBeNull()
    expect(screen.getByText(/^Confidence/)).toHaveTextContent('Confidence 80%')

    rerender(<DecisionResult answered={answered(scoreEntry(0.1))} />)
    expect(screen.getByText('Level probabilities')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Hide probabilities' }))
    expect(screen.queryByText('Level probabilities')).toBeNull()
    rerender(<DecisionResult answered={answered(scoreEntry(0.2))} />)
    expect(screen.getByText('Level probabilities')).toBeInTheDocument()
  })
})

function rerenderWith(first: DecisionAnswerEntry) {
  return render(<DecisionResult answered={answered(first)} />)
}
