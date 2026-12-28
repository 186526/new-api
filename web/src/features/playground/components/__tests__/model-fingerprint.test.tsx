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
const challenges = [292, 318, 332].map((expected_count) => ({
  expected_count,
  prompt: `Generate ${expected_count}`,
}))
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
const chat = (content: string) =>
  Response.json({ choices: [{ message: { content } }] })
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
  return screen.findByRole('button', { name: 'Start' })
}

function answerRound(analysis: unknown, group = reference.group) {
  request.mockResolvedValueOnce(
    Response.json({ ...reference, group, challenges })
  )
  for (const challenge of challenges) {
    request.mockResolvedValueOnce(chat(`reply ${challenge.expected_count}`))
  }
  request.mockResolvedValueOnce(Response.json(analysis))
}

it('preserves Unicode and reserved characters in the selected group', async () => {
  const group = '测试 A+B & #1'
  answerRound({ ...result, group }, group)
  const view = show()
  view.rerender(<ModelFingerprint {...target} group={group} />)
  fireEvent.click(await open())
  expect(await screen.findByText('Candidate A')).toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(5)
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

it('stops before the next request when an answer exceeds the UTF-8 byte limit', async () => {
  request.mockResolvedValueOnce(Response.json({ ...reference, challenges }))
  request.mockResolvedValueOnce(chat('数'.repeat(5500)))
  show()
  fireEvent.click(await open())
  expect(await screen.findByText('Request failed')).toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(2)
})

it('requires confirmation and uses only the selected model, group and three isolated prompts', async () => {
  answerRound(result)
  show()
  const start = await open()
  expect(screen.getByText(/three requests at normal rates/)).toBeInTheDocument()
  expect(screen.getByText(target.model)).toBeInTheDocument()
  expect(screen.getByText(target.group)).toBeInTheDocument()
  expect(request).not.toHaveBeenCalled()
  fireEvent.click(start)
  fireEvent.click(start)
  expect(await screen.findByText('Candidate A')).toBeInTheDocument()
  expect(screen.getByText('93.2%')).toBeInTheDocument()
  expect(screen.getByText('Valid samples 3/3')).toBeInTheDocument()
  expect(request.mock.calls.map(([path]) => path)).toEqual([
    '/pg/dubias/challenges',
    ...Array(3).fill('/pg/chat/completions'),
    '/pg/dubias/analyze',
  ])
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
  expect(bodies).toEqual([
    {},
    ...challenges.map(({ prompt }) => ({
      model: target.model,
      messages: [{ role: 'user', content: prompt }],
      stream: false,
    })),
    {
      outputs: challenges.map(({ expected_count }) => ({
        expected_count,
        text: `reply ${expected_count}`,
      })),
    },
  ])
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
  request.mockResolvedValueOnce(Response.json({ ...reference, challenges }))
  request.mockResolvedValueOnce(
    Response.json({ error: { message: 'Insufficient quota' } }, { status: 403 })
  )
  show()
  fireEvent.click(await open())
  expect(await screen.findByText('Insufficient quota')).toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(2)
})

it('blocks paid requests when the resolved group differs from the selection', async () => {
  request.mockResolvedValueOnce(
    Response.json({ ...reference, group: 'trial', challenges })
  )
  show()
  fireEvent.click(await open())
  expect(await screen.findByText('Request failed')).toBeInTheDocument()
  expect(request).toHaveBeenCalledTimes(1)
})

it.each(['stop', 'escape', 'model', 'group', 'user', 'unmount'])(
  'aborts the current request on %s',
  async (change) => {
    request.mockResolvedValueOnce(Response.json({ ...reference, challenges }))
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
