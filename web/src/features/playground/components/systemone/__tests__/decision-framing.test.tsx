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
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { DecisionResult } from '../decision-result'
import { answered, entry } from './decision-fixtures'

describe('Decision result framing', () => {
  it('shows the submitted instruction above the question id it belongs to', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'verdict',
            { type: 'noul', value: 0.8, confidence: 0.7 },
            { instructions: 'Is the queue lossy?' }
          )
        )}
      />
    )

    expect(screen.getByText('Is the queue lossy?')).toHaveClass('text-sm')
    const heading = screen.getByRole('heading', { name: 'verdict' })
    expect(heading).toHaveClass('font-mono', 'text-xs')
  })

  it('falls back to the question id when the submitted question had no instruction', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('wants_refund', { type: 'noul', value: 0.2, confidence: null })
        )}
      />
    )

    const heading = screen.getByRole('heading', { name: 'wants_refund' })
    expect(heading).toHaveClass('text-sm')
    expect(heading).not.toHaveClass('font-mono')
  })

  it('keeps the type label and drops the answers title, the question label and the model name', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('verdict', {
            type: 'choice',
            choice: 'lossy',
            confidence: 0.9,
            probabilities: [{ name: 'lossy', value: 0.7 }],
          })
        )}
      />
    )

    expect(screen.getByText('Choice')).toHaveClass('text-muted-foreground')
    expect(screen.queryByText('Answers')).toBeNull()
    expect(screen.queryByText('Question')).toBeNull()
    expect(screen.queryByText('jev-stable')).toBeNull()
  })

  it('shows the empty state when the response carries no answer', () => {
    render(<DecisionResult answered={answered()} />)

    expect(
      screen.getByText('No structured view for this response.')
    ).toBeInTheDocument()
  })

  it('keeps every answer of a long multi-question response', () => {
    const longInstruction =
      'Read the attached receipt and say whether the total, the tax line and the printed timestamp all describe the same purchase. '
        .repeat(3)
        .trim()
    const { container } = render(
      <DecisionResult
        answered={answered(
          entry(
            'receipt_matches',
            { type: 'noul', value: 0.91, confidence: 0.8 },
            { instructions: longInstruction }
          ),
          entry(
            'total',
            {
              type: 'score',
              score: 2,
              confidence: 0.6,
              legend: [
                { level: '0', label: 'mismatch' },
                { level: '1', label: 'partial' },
                { level: '2', label: 'match' },
              ],
              probabilities: [],
            },
            { levelCount: 3 }
          ),
          entry('stamp', {
            type: 'box',
            box: { top: 0.1, bottom: 0.2, left: 0.3, right: 0.4 },
            confidence: null,
          })
        )}
      />
    )

    expect(
      container.querySelectorAll('[data-slot="systemone-answer"]')
    ).toHaveLength(3)
    expect(screen.getByText(longInstruction)).toBeInTheDocument()
    for (const name of ['receipt_matches', 'total', 'stamp']) {
      expect(screen.getByRole('heading', { name })).toBeInTheDocument()
    }
  })
})
