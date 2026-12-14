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
        {
          verdict: {
            type: 'choice',
            instructions: 'Look at `photo`.',
            criteria: { a: null },
          },
        },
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

  it('resolves nothing for a question whose token names an inline image beside a local one', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          person: {
            type: 'box',
            instructions:
              'the person in `photo` who matches this badge photo: ref-local',
          },
        },
        {
          state: { photo: 'scene' },
          assets: {
            scene: { data_base64: 'AAAA', format: 'jpeg' },
            'ref-local': { part: 'badge-photo' },
          },
        }
      )
    )

    // The token names the inline scene, which has no local file to draw on.
    // The local badge is the image to compare against, not the canvas.
    expect(parts.size).toBe(0)
  })

  it('resolves nested state paths that reach an asset', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          person: {
            type: 'box',
            instructions: 'Locate the person in `frames[2].frame`.',
          },
          smile: {
            type: 'box',
            instructions: 'Locate the smile in `faces.happy`.',
          },
          winner: {
            type: 'box',
            instructions: 'Locate the winner in `lineup[2]`.',
          },
        },
        {
          state: {
            frames: [
              { frame: 'frame' },
              { frame: 'frame' },
              { frame: 'frame' },
            ],
            faces: { happy: 'face' },
            lineup: ['first', 'second', 'third'],
          },
          assets: {
            frame: { part: 'frame-photo' },
            face: { part: 'face-photo' },
            third: { part: 'third-photo' },
          },
        }
      )
    )

    expect([...parts.entries()]).toEqual([
      ['person', 'frame-photo'],
      ['smile', 'face-photo'],
      ['winner', 'third-photo'],
    ])
  })

  it('reads backticked tokens out of a structured instruction', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          mug: {
            type: 'box',
            instructions: {
              what: 'Locate the mug',
              examples: ['the mug in `photo`'],
            },
          },
          shelf: {
            type: 'box',
            instructions: ['Check the shelf in `scene`.'],
          },
        },
        { state: twoStates, assets: twoAssets }
      )
    )

    expect([...parts.entries()]).toEqual([
      ['mug', 'kitchen-photo'],
      ['shelf', 'room-photo'],
    ])
  })

  it('resolves nothing for an asset the instruction writes out without a token', () => {
    // Without a backticked path there is no way to tell the image to search
    // from the picture to compare against, so a written name is not a canvas.
    const parts = resolveQuestionImageParts(
      documentWith(
        { mug: { type: 'box', instructions: 'Find the mug in kitchen.' } },
        { state: 'anything', assets: twoAssets }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('keeps the token over an asset the same instruction writes out', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          mug: {
            type: 'box',
            instructions: 'Locate the mug in `photo`, not room.',
          },
        },
        { state: { photo: 'kitchen' }, assets: twoAssets }
      )
    )

    expect([...parts.entries()]).toEqual([['mug', 'kitchen-photo']])
  })

  it('draws nothing when the state path names the image beside the reference picture', () => {
    // The review's repro: the scene is the canvas and `sample-key` is only the
    // picture to compare against, so a mention without a path must not win.
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'scene-key' },
      assets: {
        'scene-key': { part: 'scene.jpg' },
        'sample-key': { part: 'sample.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: 'Locate the person in this scene matching sample-key',
        },
      },
    })

    expect(parts.size).toBe(0)
  })

  it('draws nothing when the scene is inline and the compare image is local', () => {
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'scene-key' },
      assets: {
        'scene-key': { data_base64: 'AAAA', format: 'jpeg' },
        'sample-key': { part: 'sample.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: 'Locate the person in this scene matching sample-key',
        },
      },
    })

    expect(parts.size).toBe(0)
  })

  it('draws nothing when a structured instruction names only the compare image', () => {
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'scene-key' },
      assets: {
        'scene-key': { part: 'scene.jpg' },
        'sample-key': { part: 'sample.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: {
            goal: 'Locate the person in scene-key',
            reference: 'sample-key',
          },
        },
      },
    })

    expect(parts.size).toBe(0)
  })

  it('draws nothing when the path reaches an inline image beside a compare image', () => {
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'Image: scene-key' },
      assets: {
        'scene-key': { data_base64: 'AAAA', format: 'jpeg' },
        'sample-key': { part: 'sample.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: 'Find the person in `photo` matching sample-key',
        },
      },
    })

    expect(parts.size).toBe(0)
  })

  it('reads a reference inside a longer state value', () => {
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'Image: scene-key' },
      assets: {
        'scene-key': { part: 'scene.jpg' },
        'sample-key': { part: 'sample.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: 'Find the person in `photo` matching sample-key',
        },
      },
    })

    expect([...parts.entries()]).toEqual([['find', 'scene.jpg']])
  })

  it('does not read an asset name out of a longer word in the state value', () => {
    // `meet` sits inside `meeting` and `room` stands alone. A bare substring
    // search reads both and concludes the path names two images, which drops
    // the overlay; a name only counts where the word ends.
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'the meeting room is booked' },
      assets: {
        meet: { part: 'meet.jpg' },
        room: { part: 'room.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: 'Find the chair in `photo`',
        },
      },
    })

    expect([...parts.entries()]).toEqual([['find', 'room.jpg']])
  })

  it('does not read an asset name out of a word it merely ends', () => {
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'press the keyhole and then the room' },
      assets: {
        key: { part: 'key.jpg' },
        room: { part: 'room.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: 'Find the lock in `photo`',
        },
      },
    })

    expect([...parts.entries()]).toEqual([['find', 'room.jpg']])
  })

  it('still reads an asset name written between punctuation', () => {
    // The boundary is a character that cannot continue the name, and a comma or
    // a period is one: the name is still a reference there.
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'scene-key, then nothing else' },
      assets: {
        'scene-key': { part: 'scene.jpg' },
        'sample-key': { part: 'sample.jpg' },
      },
      questions: {
        find: {
          type: 'box',
          instructions: 'Find the person in `photo`',
        },
      },
    })

    expect([...parts.entries()]).toEqual([['find', 'scene.jpg']])
  })

  it('draws nothing when one state path reaches two asset references', () => {
    const parts = resolveQuestionImageParts({
      model: 'jev-stable',
      state: { photo: 'kitchen and room' },
      assets: twoAssets,
      questions: {
        find: {
          type: 'box',
          instructions: 'Find the mug in `photo`',
        },
      },
    })

    expect(parts.size).toBe(0)
  })

  it('resolves nothing when a token-less question could mean either of two images', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        { mug: { type: 'box', instructions: 'Locate the mug.' } },
        {
          state: 'anything',
          assets: {
            scene: { data_base64: 'AAAA', format: 'jpeg' },
            badge: { part: 'badge-photo' },
          },
        }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('resolves nothing when the only asset is inline and carries no part', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        { mug: { type: 'box', instructions: 'Locate the mug in `photo`.' } },
        {
          state: { photo: 'scene' },
          assets: { scene: { data_base64: 'AAAA', format: 'jpeg' } },
        }
      )
    )

    expect(parts.size).toBe(0)
  })

  it('resolves nothing when one instruction writes out two different assets', () => {
    const parts = resolveQuestionImageParts(
      documentWith(
        {
          mug: {
            type: 'box',
            instructions: 'Match kitchen against room.',
          },
        },
        { state: 'anything', assets: twoAssets }
      )
    )

    expect(parts.size).toBe(0)
  })
})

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
