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

import {
  resolveQuestionImageParts,
  type SystemOneJsonObject,
} from '../systemone-schema'

const twoAssets = {
  kitchen: { part: 'kitchen-photo' },
  room: { part: 'room-photo' },
}

const twoStates = { photo: 'kitchen', scene: 'room' }

function documentWith(
  questions: SystemOneJsonObject,
  overrides: Partial<SystemOneJsonObject> = {}
): SystemOneJsonObject {
  return { model: 'jev-stable', state: 'anything', questions, ...overrides }
}

describe('resolveQuestionImageParts', () => {
  it('resolves a backticked token through state to the asset part of each box question', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          mug: { type: 'box', instructions: 'Locate the mug in `photo`.' },
          shelf: { type: 'box', instructions: 'Locate the shelf in `scene`.' },
        },
        { state: twoStates, assets: twoAssets }
      )
    )

    expect([...parts.entries()]).toEqual([
      ['mug', 'kitchen-photo'],
      ['shelf', 'room-photo'],
    ])
  })

  it('resolves nothing for a non-box question that names an image', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        { verdict: { type: 'choice', instructions: 'Look at `photo`.', criteria: { a: null } } },
        { state: twoStates, assets: twoAssets }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('resolves nothing when several images were sent and a box question names none', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        { mug: { type: 'box', instructions: 'Locate the mug.' } },
        { state: twoStates, assets: twoAssets }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('draws every box question on the only image that was sent', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          mug: { type: 'box', instructions: 'Locate the mug.' },
          shelf: { type: 'box', instructions: 'Locate the shelf.' },
        },
        { assets: { kitchen: { part: 'kitchen-photo' } } }
      )
    )

    expect([...parts.entries()]).toEqual([
      ['mug', 'kitchen-photo'],
      ['shelf', 'kitchen-photo'],
    ])
  })

  it('falls back to the only image when the named token does not resolve', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        { mug: { type: 'box', instructions: 'Locate the mug in `missing`.' } },
        {
          state: { photo: 'kitchen' },
          assets: { kitchen: { part: 'kitchen-photo' } },
        }
      )
    )

    expect([...parts.entries()]).toEqual([['mug', 'kitchen-photo']])
  })

  it('resolves nothing when the named state value is not an asset', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          mug: { type: 'box', instructions: 'Locate the mug in `photo`.' },
          shelf: { type: 'box', instructions: 'Locate the shelf in `scene`.' },
        },
        {
          state: { photo: 'not-an-asset', scene: 'room' },
          assets: twoAssets,
        }
      )
    )

    // `photo` names no asset, and with two images sent there is no single
    // image the mug could fall back to. `scene` still resolves on its own.
    expect([...parts.entries()]).toEqual([['shelf', 'room-photo']])
  })

  it('resolves nothing when one instruction names two different images', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          mug: {
            type: 'box',
            instructions: 'Locate the mug in `photo` or `scene`.',
          },
        },
        { state: twoStates, assets: twoAssets }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('resolves nothing when the submitted document names no asset', () => {
    const parts = resolveQuestionImageParts(
      documentWith({ mug: { type: 'box', instructions: 'Locate the mug.' } })
    )

    expect(parts.size).toBe(0)
  })
})
