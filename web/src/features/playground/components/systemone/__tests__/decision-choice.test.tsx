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
import { describe, expect, it } from 'vitest'

import { DecisionResult } from '../decision-result'
import { answered, entry } from './decision-fixtures'

describe('Choice decision answer', () => {
  it('lists every option on its own row and marks the selected one', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('verdict', {
            type: 'choice',
            choice: 'lossy',
            confidence: 0.72,
            probabilities: [
              { name: 'lossy', value: 0.7 },
              { name: 'reliable', value: 0.25 },
              { name: 'unknown', value: 0.05 },
            ],
          })
        )}
      />
    )

    const list = screen.getByRole('list', { name: 'Option probabilities' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(3)
    expect(screen.getByText('70%')).toBeInTheDocument()
    expect(screen.getByText('25%')).toBeInTheDocument()
    expect(screen.getByText('5%')).toBeInTheDocument()

    const selected = screen.getByText('lossy').closest('li') as HTMLElement
    expect(within(selected).getByText('Selected')).toBeInTheDocument()
    expect(screen.getByText('lossy')).toHaveClass('text-[22px]')
    expect(screen.getByText('reliable')).toHaveClass('text-sm')
  })

  it('keeps the answer readable when the response carried no probabilities', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('verdict', {
            type: 'choice',
            choice: 'needs_review',
            confidence: null,
            probabilities: [],
          })
        )}
      />
    )

    expect(screen.getByText('needs_review')).toHaveClass('text-[22px]')
    expect(
      screen.queryByRole('list', { name: 'Option probabilities' })
    ).toBeNull()
    expect(screen.queryByText('Selected')).toBeNull()
  })

  it('keeps a selected option the probabilities did not name visible', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('verdict', {
            type: 'choice',
            choice: 'escalate',
            confidence: 0.4,
            probabilities: [{ name: 'accept', value: 0.9 }],
          })
        )}
      />
    )

    expect(screen.getByText('escalate')).toHaveClass('text-[22px]')
    expect(screen.getByText('accept')).toBeInTheDocument()
    expect(screen.queryByText('Selected')).toBeNull()
  })
})
