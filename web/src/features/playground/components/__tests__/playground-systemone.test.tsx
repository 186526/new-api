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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { StrictMode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { PlaygroundSystemOne } from '../playground-systemone'

const fetchRequest = vi.fn<typeof fetch>()
const initialAuth = useAuthStore.getState().auth

function signedIn() {
  useAuthStore.setState({
    auth: {
      ...initialAuth,
      accessToken: 'session-token',
      accessExpiresAt: Math.floor(Date.now() / 1000) + 3600,
    },
  })
}

function groupsResponse(groups: string[]) {
  return {
    data: {
      success: true,
      data: Object.fromEntries(
        groups.map((group) => [group, { desc: group, ratio: 1 }])
      ),
    },
  }
}

function modelList(...names: string[]): Response {
  return Response.json({
    models: names.map((name) => ({ name, description: '', release_date: '' })),
  })
}

function submissions() {
  return fetchRequest.mock.calls.filter(
    ([url]) => url === '/pg/systemone/v1/systemone'
  )
}

function lastBody(): FormData | string {
  const call = submissions().at(-1)
  const body = call?.[1]?.body
  if (typeof body === 'string' || body instanceof FormData) return body
  throw new Error('The request carried no body')
}

function show(options: { strict?: boolean } = {}) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  const tree = (
    <QueryClientProvider client={client}>
      <PlaygroundSystemOne userId={7} group='trial' />
    </QueryClientProvider>
  )
  render(options.strict ? <StrictMode>{tree}</StrictMode> : tree)
  return userEvent.setup()
}

async function ready() {
  return screen.findByRole('option', { name: 'jev-stable' })
}

function runButton(): HTMLElement {
  return screen.getByRole('button', { name: 'Run' })
}

beforeEach(() => {
  signedIn()
  vi.spyOn(api, 'get').mockResolvedValue(groupsResponse(['trial', 'standard']))
  fetchRequest.mockResolvedValue(modelList('jev-stable', 'jev-preview'))
  vi.stubGlobal('fetch', fetchRequest)
  vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:preview')
  vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined)
})

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: initialAuth })
  fetchRequest.mockReset()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('System One workbench', () => {
  it('regenerates the JSON document from a visual edit', async () => {
    const user = show()
    await ready()

    await user.clear(screen.getByLabelText('State (text or JSON)'))
    await user.type(
      screen.getByLabelText('State (text or JSON)'),
      'A queue drops messages.'
    )
    await user.click(screen.getByRole('tab', { name: 'JSON' }))

    const json = screen.getByLabelText('Request JSON')
    expect(json).toHaveValue(
      JSON.stringify(
        {
          model: 'jev-stable',
          state: 'A queue drops messages.',
          questions: {
            verdict: {
              type: 'choice',
              instructions: 'Is the queue lossy?',
              criteria: {
                lossy: 'Messages can be lost.',
                reliable: 'No message is lost.',
              },
            },
            confidence: {
              type: 'score',
              instructions: 'How sure are you about the verdict?',
              criteria: ['unsure', 'fairly sure', 'certain'],
            },
          },
        },
        null,
        2
      )
    )
  })

  it('repopulates the visual builder from edited JSON', async () => {
    const user = show()
    await ready()

    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByLabelText('Request JSON')
    await user.clear(json)
    await user.click(json)
    await user.paste(
      JSON.stringify({
        model: 'jev-preview',
        state: 'A user asks for a refund.',
        questions: {
          wants_refund: {
            type: 'noul',
            instructions: 'Is the user requesting a refund?',
          },
        },
      })
    )
    await user.click(screen.getByRole('tab', { name: 'Visual' }))

    expect(await screen.findByDisplayValue('wants_refund')).toBeInTheDocument()
    expect(screen.getByLabelText('State (text or JSON)')).toHaveValue(
      'A user asks for a refund.'
    )
    expect(screen.queryByDisplayValue('verdict')).toBeNull()
    expect(screen.getByRole('combobox', { name: 'Model' })).toHaveValue(
      'jev-preview'
    )
  })

  it('refuses to switch to Visual while the JSON is invalid and keeps the text', async () => {
    const user = show()
    await ready()

    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByLabelText('Request JSON')
    await user.clear(json)
    await user.click(json)
    await user.paste('{ "model": "jev-stable", ')
    await user.click(screen.getByRole('tab', { name: 'Visual' }))

    expect(
      screen.getByText(
        'Fix the JSON before switching to Visual: it is not a JSON object.'
      )
    ).toBeInTheDocument()
    expect(json).toHaveValue('{ "model": "jev-stable", ')
    expect(screen.getByRole('tab', { name: 'Visual' })).toHaveAttribute(
      'aria-selected',
      'false'
    )
  })

  it('sends the document as JSON and the group only as a header', async () => {
    const user = show()
    await ready()
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: { verdict: { type: 'noul', noul: 0.82 } },
      })
    )

    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))

    const headers = new Headers(submissions()[0][1]?.headers)
    expect(headers.get('Authorization')).toBe('Bearer session-token')
    expect(headers.get('X-Playground-Group')).toBe('trial')
    expect(headers.get('Content-Type')).toBe('application/json')
    expect(headers.has('TypeSafe-Danger-Zone-Images')).toBe(false)

    const body = lastBody()
    expect(typeof body).toBe('string')
    expect(JSON.parse(String(body))).toMatchObject({
      model: 'jev-stable',
      state: expect.any(String),
    })
    expect(String(body)).not.toContain('"group"')
  })

  it('switches to multipart with one request part and one part per asset', async () => {
    const user = show()
    await ready()

    await user.click(screen.getByLabelText('Images'))
    const fileInput = screen.getByRole('button', { name: 'Upload' })
    expect(fileInput).toBeInTheDocument()

    const jpeg = new File([new Uint8Array([0xff, 0xd8, 0xff])], 'page.jpeg', {
      type: 'image/jpeg',
    })
    await user.upload(
      document.querySelector('input[type="file"]') as HTMLInputElement,
      jpeg
    )
    await user.clear(screen.getByLabelText('Asset'))
    await user.type(screen.getByLabelText('Asset'), 'page')

    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          box: {
            type: 'box',
            box: { top: 0.1, bottom: 0.4, left: 0.2, right: 0.5 },
          },
        },
      })
    )
    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))

    const headers = new Headers(submissions()[0][1]?.headers)
    expect(headers.has('Content-Type')).toBe(false)
    expect(headers.get('X-Playground-Group')).toBe('trial')

    const body = lastBody()
    expect(body).toBeInstanceOf(FormData)
    const form = body as FormData
    expect(form.getAll('request')).toHaveLength(1)
    expect(form.get('page')).toBeInstanceOf(File)

    const documentPart = form.get('request') as Blob
    const parsed = JSON.parse(await documentPart.text()) as {
      assets: Record<string, { part: string }>
    }
    expect(parsed.assets).toEqual({ page: { part: 'page' } })
  })

  it('draws a box answer over the uploaded image', async () => {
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
            confidence: 0.9,
          },
        },
        usage: { input_tokens: 12, output_tokens: 3 },
      })
    )
    await user.click(runButton())

    const overlay = await screen.findByRole('img', { name: /shot/ })
    expect(overlay).toBeInTheDocument()
    const box = screen.getByRole('img', { name: 'Box item' })
    expect(box).toHaveStyle({
      top: '25%',
      left: '10%',
      height: '50%',
      width: '50%',
    })
    expect(screen.getByText('Token usage: 15')).toBeInTheDocument()
  })

  it('maps a 422 detail onto the question it names', async () => {
    const user = show()
    await ready()
    fetchRequest.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          detail: [
            {
              loc: ['body', 'questions', 'verdict', 'criteria'],
              msg: 'At most 255 choices are allowed',
              type: 'too_long',
            },
          ],
        }),
        { status: 422, headers: { 'Content-Type': 'application/json' } }
      )
    )

    await user.click(runButton())

    expect(
      await screen.findByText('At most 255 choices are allowed')
    ).toBeInTheDocument()
    expect(screen.getByText('Request failed')).toBeInTheDocument()
    expect(screen.getByText('422')).toBeInTheDocument()
  })

  it('sends the hand-written JSON document when Run is pressed from the JSON tab', async () => {
    const user = show()
    await ready()

    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByLabelText('Request JSON')
    await user.clear(json)
    await user.click(json)
    await user.paste(
      JSON.stringify({
        model: 'jev-preview',
        state: 'A user asks for a refund.',
        questions: {
          wants_refund: {
            type: 'noul',
            instructions: 'Is the user requesting a refund?',
          },
        },
      })
    )

    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-preview',
        answers: { wants_refund: { type: 'noul', noul: 0.71 } },
      })
    )
    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))

    const sent = JSON.parse(String(lastBody()))
    expect(sent).toMatchObject({
      model: 'jev-preview',
      state: 'A user asks for a refund.',
      questions: { wants_refund: { type: 'noul' } },
    })
    expect(sent.questions.verdict).toBeUndefined()
  })

  it('shows a 422 on the question card it names', async () => {
    const user = show()
    await ready()
    fetchRequest.mockResolvedValueOnce(
      new Response(
        JSON.stringify({
          detail: [
            {
              loc: ['body', 'questions', 'verdict', 'criteria'],
              msg: 'At most 255 choices are allowed',
              type: 'too_long',
            },
          ],
        }),
        { status: 422, headers: { 'Content-Type': 'application/json' } }
      )
    )

    await user.click(runButton())

    const card = await screen.findByText('At most 255 choices are allowed')
    expect(card).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Visual' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
  })

  it('reports what is wrong instead of discarding hand-written JSON', async () => {
    const user = show()
    await ready()

    await user.click(screen.getByRole('tab', { name: 'JSON' }))
    const json = screen.getByLabelText('Request JSON')
    await user.clear(json)
    await user.click(json)
    await user.paste(
      JSON.stringify({
        model: 'jev-stable',
        state: 'Anything.',
        questions: { verdict: { type: 'choice', criteria: {} } },
      })
    )
    await user.click(screen.getByRole('button', { name: 'Validate JSON' }))

    expect(
      await screen.findByText('At least one choice is required.')
    ).toBeInTheDocument()
    expect((json as HTMLTextAreaElement).value).toContain('"state":"Anything."')
  })

  it('keeps a blank question name visible and blocks the send', async () => {
    const user = show()
    await ready()

    // The first question card's name field; clearing it removes the only key
    // the answer could come back under.
    const name = screen.getAllByLabelText('Name')[0]
    await user.clear(name)
    await user.click(runButton())

    expect(
      await screen.findByText('Every question needs a name.')
    ).toBeVisible()
    expect(submissions()).toHaveLength(0)
    expect(name).toHaveValue('')
  })

  it('shows a duplicate name on every card the trimmed name reaches', async () => {
    const user = show()
    await ready()

    // Two names that differ only in padding collapse to one key once trimmed,
    // which is the key `visualModelProblems` reports the duplicate under.
    const cards = document.querySelectorAll('[data-slot="systemone-question"]')
    // The card's own name field comes before its options' name fields.
    const names = [...cards].map(
      (card) => within(card as HTMLElement).getAllByLabelText('Name')[0]
    )
    await user.clear(names[0])
    await user.type(names[0], 'x ')
    await user.clear(names[1])
    await user.type(names[1], ' x')
    await user.click(runButton())

    expect(
      await screen.findAllByText('Two questions share one name.')
    ).toHaveLength(2)
    expect(submissions()).toHaveLength(0)
  })

  it('rejects the reserved request part name and blocks the send', async () => {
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
    await user.clear(screen.getByLabelText('Part'))
    await user.type(screen.getByLabelText('Part'), 'request')
    await user.click(runButton())

    expect(
      await screen.findByText(
        '"request" is reserved for the document. Use another part name.'
      )
    ).toBeVisible()
    expect(submissions()).toHaveLength(0)
  })

  it('offers the retry only after discovery fails and keeps Run disabled', async () => {
    fetchRequest.mockRejectedValueOnce(new TypeError('Network error'))
    show()

    expect(
      await screen.findByText('Failed to load System One models.')
    ).toBeInTheDocument()
    expect(runButton()).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Retry' })).toBeInTheDocument()
    expect(submissions()).toHaveLength(0)
  })

  it('exports the public path in the cURL preview', async () => {
    const user = show()
    await ready()

    await user.click(screen.getByRole('tab', { name: 'cURL' }))
    const pre = screen.getByText(/curl /)
    expect(pre).toHaveTextContent('/systemone/v1/systemone')
    expect(within(pre).getByText(/NEW_API_KEY/)).toBeInTheDocument()
  })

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

  it('keeps the answers of the run that was sent after another preset is applied', async () => {
    const user = show()
    await ready()
    fetchRequest.mockResolvedValueOnce(
      Response.json({
        model: 'jev-stable',
        answers: {
          verdict: { type: 'noul', noul: 0.8 },
          confidence: { type: 'noul', noul: 0.6 },
        },
      })
    )
    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))

    await user.click(screen.getByRole('button', { name: 'Boolean (noul)' }))

    const answers = document.querySelectorAll('[data-slot="systemone-answer"]')
    expect(
      [...answers].map((card) => card.querySelector('h3')?.textContent)
    ).toEqual(['verdict', 'confidence'])
  })

  it('stops the request when the workbench is closed mid-run', async () => {
    const user = show()
    await ready()
    let requestSignal: AbortSignal | undefined
    fetchRequest.mockImplementationOnce((_url, init) => {
      requestSignal = init?.signal ?? undefined
      return new Promise<Response>((_resolve, reject) => {
        requestSignal?.addEventListener('abort', () =>
          reject(new DOMException('The run was stopped', 'AbortError'))
        )
      })
    })

    await user.click(runButton())
    await waitFor(() => expect(submissions()).toHaveLength(1))
    cleanup()

    expect(requestSignal?.aborted).toBe(true)
  })
})
