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
  submittedImagePart,
} from '../systemone-schema'
import { twoAssets, documentWith } from './systemone-images-fixture'

describe('submittedImagePart', () => {
  it('returns the part when the request carried exactly one image', () => {
    expect(
      submittedImagePart({ assets: { shot: { part: 'shot-photo' } } })
    ).toBe('shot-photo')
  })

  it('returns nothing when an inline image was sent beside a local one', () => {
    expect(
      submittedImagePart({
        assets: {
          scene: { data_base64: 'AAAA', format: 'jpeg' },
          badge: { part: 'badge-photo' },
        },
      })
    ).toBeUndefined()
  })

  it('returns nothing when several local images were sent', () => {
    expect(submittedImagePart({ assets: twoAssets })).toBeUndefined()
  })

  it('returns nothing when no image was sent', () => {
    expect(submittedImagePart(documentWith({}))).toBeUndefined()
  })
})

describe('asset name boundaries across scripts', () => {
  it('does not read an asset name out of a longer Chinese word', () => {
    // A Chinese word is a run of letters with no spaces, so 猫 followed by 熊
    // is part of 熊猫照片, not a reference to a 猫 asset. Reading it as one
    // drops the box overlay on a request that sent two images.
    const parts = resolveQuestionImageParts(
      documentWith(
        { find: { type: 'box', instructions: 'Find the cat in `photo`' } },
        {
          state: { photo: '熊猫照片' },
          assets: { 猫: { part: 'cat.jpg' }, 房间: { part: 'room.jpg' } },
        }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('reads a Chinese asset name that sits between punctuation', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        { find: { type: 'box', instructions: 'Find the cat in `photo`' } },
        {
          state: { photo: '猫，please' },
          assets: { 猫: { part: 'cat.jpg' }, 房间: { part: 'room.jpg' } },
        }
      )
    )

    expect([...parts.entries()]).toEqual([['find', 'cat.jpg']])
  })

  it('does not read an asset name that ends where an accented letter begins', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        { find: { type: 'box', instructions: 'Find the sign in `photo`' } },
        {
          state: { photo: 'the café sign' },
          assets: { caf: { part: 'caf.jpg' }, sign: { part: 'sign.jpg' } },
        }
      )
    )

    expect([...parts.entries()]).toEqual([['find', 'sign.jpg']])
  })

  it('does not read an asset name that follows an astral letter', () => {
    // 𝐀 is a letter encoded as a surrogate pair. `charAt` would read the low
    // surrogate and call it a boundary; a code-point match keeps 猫 out of the
    // word it belongs to.
    const parts = resolveQuestionImageParts(
      documentWith(
        { find: { type: 'box', instructions: 'Find the cat in `photo`' } },
        {
          state: { photo: '𝐀猫' },
          assets: { 猫: { part: 'cat.jpg' }, 房间: { part: 'room.jpg' } },
        }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('keeps a match that begins inside an earlier rejected one', () => {
    // `a.a` first sits at index 1, where the preceding `x` rejects it. The next
    // candidate begins at index 3, inside the span the first attempt covered;
    // stepping by the name's length would skip it.
    const parts = resolveQuestionImageParts(
      documentWith(
        { find: { type: 'box', instructions: 'Find the dot in `photo`' } },
        {
          state: { photo: 'xa.a.a' },
          assets: { 'a.a': { part: 'dots.jpg' }, other: { part: 'o.jpg' } },
        }
      )
    )

    expect([...parts.entries()]).toEqual([['find', 'dots.jpg']])
  })

  it('keeps the one standalone Chinese name in a long state full of its fragments', () => {
    // A pasted scene description is the input this path is built for, and the
    // state has no length cap. Every occurrence of 猫 inside 熊猫 is rejected,
    // so the scan visits the name once per candidate position; the boundary
    // check must stay O(1) per candidate, or the scan becomes quadratic in the
    // state length and a page of Chinese text stalls the playground render.
    // 200,000 characters keep this correct case fast only while that holds.
    const fragments = '熊猫'.repeat(50_000)
    const parts = resolveQuestionImageParts(
      documentWith(
        { find: { type: 'box', instructions: 'Find the cat in `photo`' } },
        {
          state: { photo: `${fragments}，猫，${fragments}` },
          assets: { 猫: { part: 'cat.jpg' }, 房间: { part: 'room.jpg' } },
        }
      )
    )

    expect([...parts.entries()]).toEqual([['find', 'cat.jpg']])
  })
})
