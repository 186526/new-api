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
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'

import { DecisionResult } from '../decision-result'
import { answered, entry } from './decision-fixtures'

const BOX = { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 }
const COORDINATES = '0.100 · 0.250 → 0.600 · 0.750'

function boxAnswer() {
  return answered(entry('item', { type: 'box', box: BOX, confidence: 0.9 }))
}

describe('Box decision answer', () => {
  it('draws the box on the image the question resolved and unfolds its coordinates', async () => {
    const user = userEvent.setup()
    render(
      <DecisionResult
        answered={boxAnswer()}
        images={new Map([['item', 'blob:shot']])}
      />
    )

    expect(screen.getByRole('img', { name: 'item' })).toHaveAttribute(
      'src',
      'blob:shot'
    )
    expect(screen.getByRole('img', { name: 'Box item' })).toHaveStyle({
      top: '25%',
      left: '10%',
      height: '50%',
      width: '50%',
    })
    expect(screen.queryByText(COORDINATES)).toBeNull()

    await user.click(screen.getByRole('button', { name: 'View coordinates' }))
    expect(screen.getByText(COORDINATES)).toBeInTheDocument()
  })

  it('falls back to the single image the result carried', () => {
    render(<DecisionResult answered={boxAnswer()} image='blob:single' />)

    expect(screen.getByRole('img', { name: 'item' })).toHaveAttribute(
      'src',
      'blob:single'
    )
  })

  it('prefers the image resolved for the question over the single image', () => {
    render(
      <DecisionResult
        answered={boxAnswer()}
        image='blob:fallback'
        images={new Map([['item', 'blob:resolved']])}
      />
    )

    expect(screen.getByRole('img', { name: 'item' })).toHaveAttribute(
      'src',
      'blob:resolved'
    )
  })

  it('shows the coordinates directly when no image belongs to the question', () => {
    render(<DecisionResult answered={boxAnswer()} />)

    expect(screen.getByText(COORDINATES)).toBeInTheDocument()
    expect(screen.queryByRole('img')).toBeNull()
    expect(
      screen.queryByRole('button', { name: 'View coordinates' })
    ).toBeNull()
  })

  it('shows the coordinates when several images were sent and none is uniquely referenced', () => {
    render(
      <DecisionResult
        answered={boxAnswer()}
        images={
          new Map([
            ['kitchen', 'blob:kitchen'],
            ['room', 'blob:room'],
          ])
        }
      />
    )

    expect(screen.getByText(COORDINATES)).toBeInTheDocument()
    expect(screen.queryByRole('img')).toBeNull()
  })

  it('writes every edge with three decimals', () => {
    render(
      <DecisionResult
        answered={answered(
          entry('item', {
            type: 'box',
            box: { top: 0.5, bottom: 1, left: 0, right: 0.333333 },
            confidence: null,
          })
        )}
      />
    )

    expect(
      screen.getByText('0.000 · 0.500 → 0.333 · 1.000')
    ).toBeInTheDocument()
  })
})
