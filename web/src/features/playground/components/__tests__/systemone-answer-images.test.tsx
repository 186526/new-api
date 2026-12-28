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
// @vitest-environment jsdom
import { cleanup, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import {
  fetchRequest,
  submissions,
  show,
  ready,
  runButton,
} from './playground-systemone-fixture'

describe('System One workbench', () => {
  it('keeps the submitted questions on the answers after the draft is edited', async () => {
    const user = show()
    await ready()

    // Send the first preset, then rewrite the question names in the draft.
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          confidence: { type: 'noul', noul: 0.6 },
          verdict: { type: 'noul', noul: 0.8 },
        },
      })
    )
    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))

    const cards = document.querySelectorAll('[data-slot="systemone-question"]')
    const names = [...cards].map(
      (card) => within(card as HTMLElement).getAllByLabelText('Name')[0]
    )
    await user.clear(names[0])
    await user.type(names[0], 'edited')
    await user.clear(names[1])
    await user.type(names[1], 'also_edited')

    // The answer cards keep the names the request was sent with.
    const answers = document.querySelectorAll('[data-slot="systemone-answer"]')
    expect(
      [...answers].map((card) => card.querySelector('h3')?.textContent)
    ).toEqual(['verdict', 'confidence'])
  })

  it('keeps drawing the submitted image after the draft image is replaced', async () => {
    let created = 0
    vi.mocked(URL.createObjectURL).mockImplementation(
      () => `blob:image-${++created}`
    )
    const user = show()
    await ready()
    await user.click(screen.getByLabelText('Images'))

    const first = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'first.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      first
    )
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          item: {
            type: 'box',
            box: { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 },
          },
        },
      })
    )
    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))

    const card = await waitFor(() => {
      const found = document.querySelector('[data-slot="systemone-answer"]')
      if (!found) throw new Error('the answer card has not rendered yet')
      return found as HTMLElement
    })
    const submittedSrc = within(card)
      .getByRole('img', { name: 'item' })
      .getAttribute('src')

    // Swap the draft image while the answer stays on screen.
    const asset = document.querySelector(
      '[data-slot="systemone-asset"]'
    ) as HTMLElement
    await user.click(within(asset).getByRole('button', { name: 'Remove' }))
    const second = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'second.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      second
    )

    const overlay = within(card).getByRole('img', { name: 'item' })
    expect(overlay).toHaveAttribute('src', submittedSrc)
    expect(
      within(card).getByRole('img', { name: 'Box item' })
    ).toBeInTheDocument()
  })

  it('does not draw a box answer when two images were sent and the question names none', async () => {
    const user = show()
    await ready()
    await user.click(screen.getByLabelText('Images'))

    const kitchen = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'kitchen.png',
      {
        type: 'image/png',
      }
    )
    const room = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'room.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      [kitchen, room]
    )

    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByLabelText('Request JSON')
    await user.clear(json)
    await user.click(json)
    await user.paste(
      JSON.stringify({
        model: 'jev-stable',
        state: 'anything',
        questions: {
          item: { type: 'box', instructions: 'Locate the mug.' },
        },
        assets: { kitchen: { part: 'kitchen' }, room: { part: 'room' } },
      })
    )

    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          item: {
            type: 'box',
            box: { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 },
          },
        },
      })
    )
    await user.click(runButton())

    const card = (await screen.findByRole('heading', { name: 'item' })).closest(
      '[data-slot="systemone-answer"]'
    ) as HTMLElement
    expect(within(card).queryByRole('img')).toBeNull()
    expect(screen.queryByRole('img', { name: 'Box item' })).toBeNull()
  })

  it('releases the submitted image URL and the preview URL when it unmounts', async () => {
    let created = 0
    vi.mocked(URL.createObjectURL).mockImplementation(
      () => `blob:image-${++created}`
    )
    const user = show()
    await ready()
    await user.click(screen.getByLabelText('Images'))

    const png = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'shot.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      png
    )
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          item: {
            type: 'box',
            box: { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 },
          },
        },
      })
    )
    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))
    await screen.findByRole('img', { name: 'Box item' })

    cleanup()

    const revoked = new Set(
      vi.mocked(URL.revokeObjectURL).mock.calls.map(([url]) => url)
    )
    for (let index = 1; index <= created; index += 1) {
      expect(revoked.has(`blob:image-${index}`)).toBe(true)
    }
  })

  it('creates no image URL for a run that failed and releases the previous one', async () => {
    let created = 0
    vi.mocked(URL.createObjectURL).mockImplementation(
      () => `blob:failed-${++created}`
    )
    const user = show()
    await ready()
    await user.click(screen.getByLabelText('Images'))

    const png = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'shot.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      png
    )

    // A run that succeeds first, then one the relay rejects: the rejected
    // run's files are never drawn, so they must not get a URL at all.
    const createdBeforeRun = created
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          item: {
            type: 'box',
            box: { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 },
          },
        },
      })
    )
    await user.click(runButton())
    await screen.findByRole('img', { name: 'Box item' })
    const createdBySuccess = created

    fetchRequest.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          detail: [
            {
              loc: ['state'],
              msg: 'The state is too long.',
              type: 'value_error',
            },
          ],
        }),
        { status: 422, headers: { 'Content-Type': 'application/json' } }
      )
    )
    await user.click(runButton())

    expect(await screen.findByText('422')).toBeInTheDocument()
    expect(created).toBe(createdBySuccess)

    // A run that succeeds again draws again, so a rejected run in the middle
    // neither keeps a stale URL nor blocks the next answer.
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          item: {
            type: 'box',
            box: { top: 0.3, bottom: 0.6, left: 0.2, right: 0.5 },
          },
        },
      })
    )
    await user.click(runButton())
    await screen.findByRole('img', { name: 'Box item' })

    const revoked = new Set(
      vi.mocked(URL.revokeObjectURL).mock.calls.map(([url]) => url)
    )
    for (
      let index = createdBeforeRun + 1;
      index <= createdBySuccess;
      index += 1
    ) {
      expect(revoked.has(`blob:failed-${index}`)).toBe(true)
    }
  })

  it('draws no box answer when the token names an inline image beside a local one', async () => {
    const user = show()
    await ready()
    await user.click(screen.getByLabelText('Images'))

    const badge = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'badge.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      badge
    )

    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByLabelText('Request JSON')
    await user.clear(json)
    await user.click(json)
    await user.paste(
      JSON.stringify({
        model: 'jev-stable',
        state: { photo: 'scene' },
        questions: {
          person: {
            type: 'box',
            instructions:
              'the person in `photo` who matches this badge photo: badge',
          },
        },
        assets: {
          scene: { data_base64: 'AAAA', format: 'jpeg' },
          badge: { part: 'badge' },
        },
      })
    )

    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          person: {
            type: 'box',
            box: { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 },
          },
        },
      })
    )
    await user.click(runButton())

    const card = (
      await screen.findByRole('heading', { name: 'person' })
    ).closest('[data-slot="systemone-answer"]') as HTMLElement
    expect(within(card).queryByRole('img')).toBeNull()
    expect(screen.queryByRole('img', { name: 'Box person' })).toBeNull()
  })

  it('releases every submitted image URL a strict-mode mount made after the run', async () => {
    let created = 0
    vi.mocked(URL.createObjectURL).mockImplementation(
      () => `blob:strict-${++created}`
    )
    const user = show({ strict: true })
    await ready()
    await user.click(screen.getByLabelText('Images'))

    const png = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'shot.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      png
    )
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          item: {
            type: 'box',
            box: { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 },
          },
        },
      })
    )
    // The asset preview is created on upload; the submitted image URL is
    // created from this point on, which is the batch the run owns.
    const createdBeforeRun = created
    await user.click(runButton())
    await screen.findByRole('img', { name: 'Box item' })
    const createdByRun = created

    cleanup()

    const revoked = new Set(
      vi.mocked(URL.revokeObjectURL).mock.calls.map(([url]) => url)
    )
    expect(createdByRun).toBeGreaterThan(createdBeforeRun)
    for (let index = createdBeforeRun + 1; index <= createdByRun; index += 1) {
      expect(revoked.has(`blob:strict-${index}`)).toBe(true)
    }
  })

  it('leaves no box answer on screen when the image cannot be read', async () => {
    let readable = true
    let created = 0
    vi.mocked(URL.createObjectURL).mockImplementation(() => {
      if (!readable) throw new Error('the file cannot be read')
      created += 1
      return `blob:image-${created}`
    })
    const user = show()
    await ready()
    await user.click(screen.getByLabelText('Images'))

    const png = new File(
      [new Uint8Array([0x89, 0x50, 0x4e, 0x47])],
      'shot.png',
      {
        type: 'image/png',
      }
    )
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      png
    )
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          item: {
            type: 'box',
            box: { top: 0.25, bottom: 0.75, left: 0.1, right: 0.6 },
          },
        },
      })
    )
    readable = false
    await user.click(runButton())

    const card = (await screen.findByRole('heading', { name: 'item' })).closest(
      '[data-slot="systemone-answer"]'
    ) as HTMLElement
    expect(within(card).queryByRole('img')).toBeNull()
    expect(screen.queryByRole('img', { name: 'Box item' })).toBeNull()
  })
})
