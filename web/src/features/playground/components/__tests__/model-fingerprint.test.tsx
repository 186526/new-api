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
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { getFreshAuthHeaders } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { ModelFingerprint } from '../model-fingerprint'

vi.mock('@/lib/api', () => ({ getFreshAuthHeaders: vi.fn() }))
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    i18n: { language: 'en' },
    t: (key: string, values?: Record<string, unknown>) =>
      key.replaceAll(/\{\{(\w+)\}\}/g, (_, field: string) =>
        String(values?.[field] ?? '')
      ),
  }),
}))

const request = vi.fn<typeof fetch>()
const target = {
  userId: 17,
  model: 'chosen-model',
  group: 'premium',
  disabled: false,
}
const reference = { group: 'premium', built_at: '2026-12-27T08:59:18.383Z' }
const options = {
  model: target.model,
  protocol: 'chat',
  parallel: true,
  tokenizer: false,
  image: false,
}
const estimate = {
  ...reference,
  ...options,
  expires_at: Math.floor(Date.now() / 1000) + 300,
  ticket: 'single-use',
  detection: { min: 1, max: 3, input: 12, output: 23 },
  typical: null,
  full: null,
}
const result = {
  ...reference,
  decision: 'scored',
  used_outputs: 3,
  results: [
    {
      model: 'match',
      display_name: 'Candidate A',
      family_name: 'Series',
      probability: 0.932,
    },
  ],
}
const originalUser = useAuthStore.getState().auth.user

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 17, role: 1, username: 'test' })
  vi.mocked(getFreshAuthHeaders).mockResolvedValue({
    Authorization: 'Bearer test-session',
    'X-Playground-Channel': '1',
  })
  vi.stubGlobal('fetch', request)
})
afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.setUser(originalUser)
  vi.unstubAllGlobals()
  vi.resetAllMocks()
})

function show() {
  const client = new QueryClient()
  const view = render(<ModelFingerprint {...target} />, {
    wrapper: ({ children }) => (
      <QueryClientProvider client={client}>{children}</QueryClientProvider>
    ),
  })
  return view
}

async function open() {
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Model fingerprint' }))

  const start = await screen.findByRole('button', { name: 'Start' })
  await waitFor(() => expect(start).toBeEnabled())
  return start
}
function stream(events: [string, object][]) {
  return new Response(
    events
      .map(
        ([event, data], idx) =>
          `event: ${event}\ndata: ${JSON.stringify({ seq: idx + 1, ...data })}\n\n`
      )
      .join(''),
    { headers: { 'Content-Type': 'text/event-stream' } }
  )
}

const started = { model: target.model, group: target.group }
const sample = {
  index: 2,
  status: 'success',
  numbers: 310,
  duration_ms: 200,
  state: 'settled',
  quota: 42,
  extra: 0,
  attempts: [
    { protocol: 'openai', status: 429 },
    {
      protocol: 'claude',
      status: 200,
      reasoning: 'low',
      confirmed_tier: 'standard',
    },
  ],
}
const done = { quota: 42, extra: 0, incomplete: false, samples: [sample] }

function answerRound(analysis: unknown, group = reference.group) {
  request.mockResolvedValueOnce(Response.json({ ...estimate, group }))
  request.mockResolvedValueOnce(
    stream([
      ['started', { ...started, group }],
      ['sample', { sample }],
      ['ranking', { ranking: analysis }],
      ['done', done],
    ])
  )
}
it('preserves Unicode and reserved characters in the selected group', async () => {
  const group = '测试 A+B & #1'
  answerRound({ ...result, group }, group)
  const view = show()
  view.rerender(<ModelFingerprint {...target} group={group} />)
  fireEvent.click(await open())
  expect(await screen.findByText('Candidate A')).toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(2)
  for (const [path, init] of request.mock.calls) {
    const url = new URL(String(path), 'https://gateway.invalid')
    expect(url.search).toBe('')
    const header = new Headers(init?.headers).get('X-Playground-Group')
    const bytes = Uint8Array.from(header ?? '', (char) => char.charCodeAt(0))
    expect(new TextDecoder().decode(bytes)).toBe(group)
    expect(JSON.parse(String(init?.body))).not.toHaveProperty('group')
  }
})

it('disables the trigger when there is no model', () => {
  const view = show()
  view.rerender(<ModelFingerprint {...target} model='' />)
  expect(
    screen.getByRole('button', { name: 'Model fingerprint' })
  ).toBeDisabled()
})

it('keeps a partial result if the stream ends before the terminal event and never retries', async () => {
  request.mockResolvedValueOnce(Response.json(estimate))
  request.mockResolvedValueOnce(
    stream([
      ['started', started],
      ['ranking', { ranking: result }],
    ])
  )
  show()
  fireEvent.click(await open())
  expect(await screen.findByText('Request failed')).toBeInTheDocument()
  expect(screen.getByText('Candidate A')).toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(2)
})

it('previews for free, then sends only the ticket once after confirmation', async () => {
  answerRound(result)
  show()
  const start = await open()
  expect(request).toHaveBeenCalledTimes(1)
  expect(screen.getByText(target.model)).toBeInTheDocument()
  expect(screen.getByText(target.group)).toBeInTheDocument()
  const link = screen.getByRole('link', { name: /Dubias/ })
  expect(link).toHaveAttribute('href', 'https://lm.ikale.io/#/?mode=api')
  expect(link).toHaveAttribute('rel', 'noopener noreferrer')
  expect(link).toHaveAttribute('target', '_blank')
  expect(screen.getByRole('dialog')).toHaveClass('overflow-hidden')
  fireEvent.click(start)
  fireEvent.click(start)
  expect(await screen.findByText('Candidate A')).toBeInTheDocument()
  expect(screen.getByText('93.2%')).toBeInTheDocument()
  expect(screen.getByText('Valid samples 3/3')).toBeInTheDocument()
  expect(screen.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '1')
  expect(screen.getByText(/310/)).toBeInTheDocument()
  expect(
    screen.getByText(/Chat Completions → Chat Completions · 429/)
  ).toBeInTheDocument()
  expect(
    screen.getByText(/Chat Completions → Anthropic Messages · 200/)
  ).toBeInTheDocument()
  expect(screen.getByText(/Confirmed tier · standard/)).toBeInTheDocument()
  expect(request.mock.calls.map(([path]) => path)).toEqual([
    '/pg/dubias/estimate',
    '/pg/dubias/run',
  ])
  expect(getFreshAuthHeaders).toHaveBeenCalledTimes(2)
  for (const [, init] of request.mock.calls) {
    expect(init).toMatchObject({
      method: 'POST',
      redirect: 'error',
      mode: 'same-origin',
    })
    expect(init?.headers).toEqual({
      Authorization: 'Bearer test-session',
      'Content-Type': 'application/json',
      'X-Playground-Group': 'premium',
    })
  }
  const bodies = request.mock.calls.map(([, init]) =>
    JSON.parse(String(init?.body))
  )
  expect(bodies).toEqual([options, { ticket: estimate.ticket }])
})

it('discards stale previews and refreshes options via the keyboard', async () => {
  let finish: (response: Response) => void = () => {}
  request.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finish = resolve
      })
  )
  request.mockResolvedValueOnce(
    Response.json({ ...estimate, image: true, ticket: 'updated' })
  )
  request.mockResolvedValueOnce(
    stream([
      ['started', started],
      ['done', done],
    ])
  )
  show()
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Model fingerprint' }))
  await waitFor(() => expect(request).toHaveBeenCalledTimes(1))
  const image = screen.getByRole('checkbox', { name: 'Image mode' })
  image.focus()
  await user.keyboard(' ')
  expect(image).toBeChecked()
  const start = screen.getByRole('button', { name: 'Start' })
  expect(start).toBeDisabled()
  await waitFor(() => expect(start).toBeEnabled())
  expect(request.mock.calls[0][1]?.signal?.aborted).toBe(true)
  finish(Response.json(estimate))
  await user.click(start)
  await waitFor(() => expect(request).toHaveBeenCalledTimes(3))
  expect(JSON.parse(String(request.mock.calls[2][1]?.body))).toEqual({
    ticket: 'updated',
  })
})

it('keeps the ranking after a probe without usage evidence', async () => {
  request.mockResolvedValueOnce(Response.json(estimate))
  request.mockResolvedValueOnce(Response.json({ ...estimate, tokenizer: true }))
  request.mockResolvedValueOnce(
    stream([
      ['started', started],
      ['ranking', { ranking: result }],
      [
        'tokenizer',
        { sent: 1, result: { status: 'insufficient', confidence: 0 } },
      ],
      ['done', done],
    ])
  )
  show()
  const start = await open()
  fireEvent.click(screen.getByRole('checkbox', { name: 'Tokenizer probe' }))
  await waitFor(() => expect(start).toBeEnabled())
  expect(screen.getByText(/up to 22/)).toBeInTheDocument()
  fireEvent.click(start)
  expect(await screen.findByText('Not enough evidence')).toBeInTheDocument()
  expect(screen.getByText('Candidate A')).toBeInTheDocument()
})

it('shows a partial ranking without probability even if supplied', async () => {
  answerRound({ ...result, decision: 'partial', used_outputs: 2 })
  show()
  fireEvent.click(await open())
  expect(await screen.findByText('Candidate A')).toBeInTheDocument()
  expect(screen.getByText(/Partial results only/)).toBeInTheDocument()
  expect(screen.queryByText('93.2%')).toBeNull()
})

it.each([
  ['not_model', /does not resemble/],
  ['unscorable', /Not enough numbers/],
] as const)(
  'explains %s without suggesting a model',
  async (decision, message) => {
    answerRound({ ...reference, decision, used_outputs: 0, results: [] })
    show()
    fireEvent.click(await open())
    expect(await screen.findByText(message)).toBeInTheDocument()
    expect(screen.queryByRole('list')).toBeNull()
  }
)

it('stops on the first rejection with no further paid request', async () => {
  request.mockResolvedValueOnce(Response.json(estimate))
  request.mockResolvedValueOnce(
    Response.json({ error: { message: 'Insufficient quota' } }, { status: 403 })
  )
  show()
  fireEvent.click(await open())
  expect(await screen.findByText('Insufficient quota')).toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(2)
})

it('blocks paid requests when the resolved group differs from the selection', async () => {
  request.mockResolvedValueOnce(Response.json({ ...estimate, group: 'trial' }))
  show()
  fireEvent.click(screen.getByRole('button', { name: 'Model fingerprint' }))
  expect(await screen.findByText('Request failed')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Start' })).toBeDisabled()
  expect(request).toHaveBeenCalledTimes(1)
})

it.each(['stop', 'escape', 'model', 'group', 'user', 'unmount'])(
  'aborts the current request on %s',
  async (change) => {
    request.mockResolvedValueOnce(Response.json(estimate))
    request.mockImplementationOnce(
      (_, init) =>
        new Promise((_, reject) => {
          init?.signal?.addEventListener('abort', () =>
            reject(init.signal?.reason)
          )
        })
    )
    const view = show()
    fireEvent.click(await open())
    await waitFor(() => expect(request).toHaveBeenCalledTimes(2))
    const signal = request.mock.calls[1][1]?.signal
    if (change === 'stop') {
      fireEvent.click(await screen.findByRole('button', { name: 'Stop' }))
    }
    if (change === 'escape') await userEvent.setup().keyboard('{Escape}')
    if (change === 'model') {
      view.rerender(<ModelFingerprint {...target} model='another' />)
    }
    if (change === 'group') {
      view.rerender(<ModelFingerprint {...target} group='trial' />)
    }
    if (change === 'user') {
      view.rerender(<ModelFingerprint {...target} userId={42} />)
    }
    if (change === 'unmount') view.unmount()
    await waitFor(() => expect(signal?.aborted).toBe(true))
    expect(request).toHaveBeenCalledTimes(2)
  }
)

it('resets incompatible fields, bounds Gemini budgets and hides stale prices', async () => {
  request.mockResolvedValueOnce(Response.json(estimate))
  request.mockResolvedValueOnce(
    Response.json({
      ...estimate,
      protocol: 'gemini',
      budget: 0,
      detection: null,
    })
  )
  show()
  const start = await open()
  const protocol = screen.getByRole('combobox', { name: 'Protocol' })
  fireEvent.change(screen.getByRole('combobox', { name: 'Service tier' }), {
    target: { value: 'flex' },
  })
  fireEvent.change(screen.getByRole('combobox', { name: 'Reasoning effort' }), {
    target: { value: 'high' },
  })
  fireEvent.change(protocol, { target: { value: 'Gemini generateContent' } })
  expect(
    screen.getByRole('combobox', { name: 'Reasoning effort' })
  ).toHaveValue('')
  expect(screen.queryByRole('combobox', { name: 'Service tier' })).toBeNull()
  const budget = screen.getByRole('spinbutton', { name: 'Thinking budget' })
  fireEvent.change(budget, { target: { value: '24577' } })
  expect(start).toBeDisabled()
  expect(screen.getByRole('alert')).toHaveTextContent('24576')
  expect(screen.queryByText(/Input tokens/)).toBeNull()
  fireEvent.change(budget, { target: { value: '0' } })
  expect(await screen.findByText('Estimate unavailable')).toBeInTheDocument()
  expect(request.mock.calls).toHaveLength(2)
  expect(JSON.parse(String(request.mock.calls[1][1]?.body))).toEqual({
    ...options,
    protocol: 'gemini',
    budget: 0,
  })
})

it('stops while the probe runs and preserves the visible ranking until a new preview', async () => {
  let streamController: ReadableStreamDefaultController<Uint8Array> | undefined
  const input = new ReadableStream<Uint8Array>({
    start(controller) {
      streamController = controller
    },
  })
  request.mockResolvedValueOnce(Response.json(estimate))
  request.mockResolvedValueOnce(Response.json({ ...estimate, tokenizer: true }))
  request.mockResolvedValueOnce(
    new Response(input, { headers: { 'Content-Type': 'text/event-stream' } })
  )
  request.mockResolvedValueOnce(
    Response.json({ ...estimate, tokenizer: true, ticket: 'new' })
  )
  show()
  const start = await open()
  fireEvent.click(screen.getByRole('checkbox', { name: 'Tokenizer probe' }))
  await waitFor(() => expect(start).toBeEnabled())
  fireEvent.click(start)
  const first = stream([
    ['started', started],
    ['sample', { sample }],
    ['ranking', { ranking: result }],
    ['tokenizer', { sent: 1 }],
  ])
  streamController?.enqueue(new Uint8Array(await first.arrayBuffer()))
  expect(await screen.findByText('Candidate A')).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  expect(screen.getByText('Candidate A')).toBeInTheDocument()
  expect(request.mock.calls[2][1]?.signal?.aborted).toBe(true)
  await waitFor(() => expect(input.locked).toBe(false))
  fireEvent.click(screen.getByRole('button', { name: 'New estimate' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Start' })).toBeEnabled()
  )
  expect(screen.queryByText('Candidate A')).toBeNull()
  expect(request.mock.calls.map(([path]) => path)).toEqual([
    '/pg/dubias/estimate',
    '/pg/dubias/estimate',
    '/pg/dubias/run',
    '/pg/dubias/estimate',
  ])
})
