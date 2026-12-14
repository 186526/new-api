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
import { describe, expect, it } from 'vitest'

import { levelFromName, parseAnswered } from '../systemone-schema'

const FOUR_HUNDRED_DIGITS = `1${'0'.repeat(399)}`

function scoreResponse(probabilities: Record<string, number>) {
  return {
    model: 'jev-stable',
    answers: {
      confidence: {
        type: 'score',
        score: 0,
        probabilities,
      },
    },
  }
}

describe('levelFromName', () => {
  it('reads a zero key, padded or bare, as level 0', () => {
    expect(levelFromName('0')).toBe(0)
    expect(levelFromName(' 0 ')).toBe(0)
  })

  it('returns null for an integer too long to represent safely', () => {
    expect(levelFromName(FOUR_HUNDRED_DIGITS)).toBeNull()
  })

  it('returns null for an integer just past the safe range', () => {
    expect(levelFromName('9007199254740993')).toBeNull()
  })

  it('returns null for a key that is not written as an integer', () => {
    expect(levelFromName('')).toBeNull()
    expect(levelFromName(' ')).toBeNull()
    expect(levelFromName('1.5')).toBeNull()
    expect(levelFromName('level 1')).toBeNull()
  })
})

describe('score probability ordering with unsafe keys', () => {
  it('sorts a key past the safe integer range after every numbered level', () => {
    const answered = parseAnswered(
      scoreResponse({ [FOUR_HUNDRED_DIGITS]: 0.5, '1': 0.3, '0': 0.2 })
    )

    expect(answered?.answers[0].answer).toMatchObject({
      probabilities: [
        { name: '0', value: 0.2 },
        { name: '1', value: 0.3 },
        { name: FOUR_HUNDRED_DIGITS, value: 0.5 },
      ],
    })
  })
})
