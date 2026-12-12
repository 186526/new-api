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

describe('Noul decision answer', () => {
  it('reads both sides of the probability and emphasizes the leading one', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('wants_cancellation', {
            type: 'noul',
            value: 0.82,
            confidence: 0.4,
          })
        )}
      />
    )

    expect(screen.getByText('Yes')).toBeInTheDocument()
    expect(screen.getByText('No')).toBeInTheDocument()
    expect(screen.getByText('82%')).toHaveClass('text-foreground')
    expect(screen.getByText('18%')).toHaveClass('text-muted-foreground')
    expect(screen.getByText(/^Confidence/)).toHaveTextContent('Confidence 40%')
  })

  it('reads a tie as two equal sides and picks neither', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('wants_refund', { type: 'noul', value: 0.5, confidence: 0.1 })
        )}
      />
    )

    expect(screen.getAllByText('50%')).toHaveLength(2)
    for (const value of screen.getAllByText('50%')) {
      expect(value).toHaveClass('text-muted-foreground')
    }
  })

  it('does not invent a confidence the response did not report', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('is_urgent', { type: 'noul', value: 0.7, confidence: null })
        )}
      />
    )

    expect(screen.getByText('70%')).toBeInTheDocument()
    expect(screen.queryByText(/^Confidence/)).toBeNull()
  })
})
