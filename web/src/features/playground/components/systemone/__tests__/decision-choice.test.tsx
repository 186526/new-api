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

  it('fills in a submitted option the response did not score, leaving its probability empty', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'verdict',
            {
              type: 'choice',
              choice: 'returns',
              confidence: 0.9,
              probabilities: [
                { name: 'returns', value: 1 },
                { name: 'shipping', value: 0 },
              ],
            },
            { choiceOptions: ['returns', 'shipping', 'billing'] }
          )
        )}
      />
    )

    const rows = within(
      screen.getByRole('list', { name: 'Option probabilities' })
    ).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual([
      'Selectedreturns100%',
      'shipping0%',
      'billing',
    ])
    expect(screen.getByText('returns')).toHaveClass('text-[22px]')
    expect(screen.getByText('shipping')).toHaveClass('text-sm')
    expect(screen.getByText('billing')).toHaveClass('text-sm')
  })

  it('marks the selected row once even when it is both submitted and scored', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'verdict',
            {
              type: 'choice',
              choice: 'returns',
              confidence: 0.9,
              probabilities: [
                { name: 'returns', value: 1 },
                { name: 'shipping', value: 0 },
              ],
            },
            { choiceOptions: ['returns', 'shipping', 'billing'] }
          )
        )}
      />
    )

    expect(screen.getAllByText('Selected')).toHaveLength(1)
    expect(screen.getAllByText('returns')).toHaveLength(1)
  })

  it('appends a scored option the submitted question did not name', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'verdict',
            {
              type: 'choice',
              choice: 'hold',
              confidence: null,
              probabilities: [{ name: 'hold', value: 0.6 }],
            },
            { choiceOptions: ['ship', 'hold'] }
          )
        )}
      />
    )

    const rows = within(
      screen.getByRole('list', { name: 'Option probabilities' })
    ).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual([
      'ship',
      'Selectedhold60%',
    ])
  })

  it('keeps the submitted order when the response orders the options differently', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'verdict',
            {
              type: 'choice',
              choice: 'billing',
              confidence: 0.5,
              probabilities: [
                { name: 'billing', value: 0.7 },
                { name: 'returns', value: 0.2 },
                { name: 'shipping', value: 0.1 },
              ],
            },
            { choiceOptions: ['returns', 'shipping', 'billing'] }
          )
        )}
      />
    )

    const rows = within(
      screen.getByRole('list', { name: 'Option probabilities' })
    ).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual([
      'returns20%',
      'shipping10%',
      'Selectedbilling70%',
    ])
  })

  it('lists a submitted selected option once with no probability when the response scored none', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'verdict',
            {
              type: 'choice',
              choice: 'returns',
              confidence: null,
              probabilities: [],
            },
            { choiceOptions: ['returns', 'shipping'] }
          )
        )}
      />
    )

    const rows = within(
      screen.getByRole('list', { name: 'Option probabilities' })
    ).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual([
      'Selectedreturns',
      'shipping',
    ])
    expect(screen.getAllByText('returns')).toHaveLength(1)
  })

  it('keeps the selected option on its own row when the probabilities name a duplicate', () => {
    render(
      <DecisionResult
        answered={answered(
          entry(
            'verdict',
            {
              type: 'choice',
              choice: 'hold',
              confidence: null,
              probabilities: [
                { name: 'hold', value: 0.6 },
                { name: 'hold', value: 0.4 },
              ],
            },
            { choiceOptions: ['hold'] }
          )
        )}
      />
    )

    const rows = within(
      screen.getByRole('list', { name: 'Option probabilities' })
    ).getAllByRole('listitem')
    expect(rows).toHaveLength(1)
    expect(rows[0]).toHaveTextContent('60%')
  })
})
