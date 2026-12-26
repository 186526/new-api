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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { api, getFreshAuthHeaders } from '@/lib/api'

import { ReplayWorkbench } from '../replay/replay-workbench'

vi.mock('@/lib/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api')>()),
  getFreshAuthHeaders: vi.fn(),
}))

const snapshot = {
  id: 'snap1',
  model: 'chosen-model',
  created_at: 1234,
  path: '/v1/messages',
  metadata_only: false,
  input: { model: 'xxxx', messages: [{ role: 'user', content: 'masked' }] },
  attempts: [
    {
      channel_id: 4,
      model: 'target',
      protocol: 'claude',
      status: 200,
      converted: { model: 'target' },
      outbound: { model: 'actual' },
    },
  ],
}
const run = {
  id: 'run1',
  mode: 'live',
  snapshot_ids: ['snap1'],
  status: 'running',
  created_at: 1234,
  reserved_quota: 15,
  projected_quota: 10,
  results: [
    {
      snapshot_id: 'snap1',
      channel_id: 2,
      model: 'chosen-model',
      protocol: 'claude',
      status: 200,
      captured_status: 503,
      terminal: 'complete',
      warmup: false,
      ttft_ms: 123,
      tool_count: 1,
      tool_schema: 'search',
      usage_present: true,
      cache_present: true,
      cache_read_tokens: 51,
      cache_write_tokens: 2,
      changed: true,
      changed_fields: ['status'],
    },
  ],
}
const reply = (data: unknown) => ({ data: { success: true, data } })
const request = vi.fn<typeof fetch>()

beforeEach(() => {
  vi.mocked(getFreshAuthHeaders).mockResolvedValue({
    'Content-Type': 'application/json',
    Authorization: 'Bearer session',
  })
  vi.stubGlobal('fetch', request)
  vi.spyOn(api, 'get').mockImplementation(async (path) => {
    if (path === '/api/replays') return reply({ items: [snapshot] })
    if (path === '/api/replays/snap1') return reply(snapshot)
    if (path === '/api/replays/runs/run1') return reply(run)
    return reply({ trial: { desc: '', ratio: 1 } })
  })
  vi.spyOn(api, 'post').mockResolvedValue(reply(run))
  vi.spyOn(api, 'delete').mockResolvedValue(
    reply({ ...run, status: 'cancelled' })
  )
})

afterEach(() => {
  cleanup()
  request.mockReset()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function show() {
  const client = new QueryClient({
    defaultOptions: { queries: { gcTime: 0, retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <ReplayWorkbench snapshotId='snap1' />
    </QueryClientProvider>
  )
}

it('shows metadata-only attempts without converted or outbound bodies and prevents replay', async () => {
  const metadata = {
    ...snapshot,
    metadata_only: true,
    input: undefined,
    attempts: [
      { channel_id: 4, model: 'target', protocol: 'claude', status: 503 },
    ],
  }
  vi.mocked(api.get).mockImplementation(async (path) =>
    reply(path === '/api/replays' ? { items: [] } : metadata)
  )
  show()
  expect(await screen.findByText('Metadata only')).toBeVisible()
  await userEvent.click(screen.getByRole('tab', { name: 'Shadow replay' }))
  expect(screen.getByRole('checkbox', { name: /^snap1 / })).toHaveAttribute(
    'aria-disabled',
    'true'
  )
  expect(screen.getByRole('button', { name: 'Compare offline' })).toBeDisabled()
})

it('retains an imported snapshot and selection order when refresh replaces recent snapshots', async () => {
  const user = userEvent.setup()
  const imported = { ...snapshot, session: 'same' }
  const second = { ...imported, id: 'snap2' }
  const third = { ...imported, id: 'snap3' }
  let items = [second, third]
  vi.mocked(api.get).mockImplementation(async (path) => {
    if (path === '/api/replays') return reply({ items })
    if (path === '/api/replays/snap1') return reply(imported)
    if (path === '/api/replays/runs/run1') return reply(run)
    return reply({})
  })
  show()
  await screen.findByLabelText('Sanitized request')
  await user.click(screen.getByRole('tab', { name: 'Shadow replay' }))
  const choice = (id: string) =>
    screen.getByRole('checkbox', { name: (name) => name.startsWith(id) })
  expect(choice('snap1')).toBeChecked()
  await user.click(choice('snap3'))
  await user.click(choice('snap2'))
  items = [{ ...imported, id: 'snap4' }, second, imported]
  await user.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByRole('checkbox', { name: /^snap4 / })
  expect(choice('snap1')).toBeChecked()
  expect(choice('snap3')).toBeChecked()
  expect(choice('snap2')).toBeChecked()
  expect(screen.getByRole('switch')).not.toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Compare offline' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledWith(
      '/api/replays/runs',
      { mode: 'offline', snapshot_ids: ['snap1', 'snap3', 'snap2'] },
      expect.any(Object)
    )
  )
})

it('imports sanitized JSON without persisting or sending it and honors an explicit group and channel', async () => {
  const storage = vi.spyOn(Storage.prototype, 'setItem')
  show()
  const editor = await screen.findByRole('textbox', {
    name: 'Sanitized request',
  })
  expect(editor).toHaveValue(
    JSON.stringify({ ...snapshot.input, model: 'chosen-model' }, null, 2)
  )
  expect(screen.getByText('+ "actual"')).toBeVisible()
  expect(request).not.toHaveBeenCalled()
  expect(api.post).not.toHaveBeenCalled()
  await screen.findByRole('option', { name: 'trial' })
  fireEvent.change(screen.getByLabelText('Group'), {
    target: { value: 'trial' },
  })
  fireEvent.change(screen.getByLabelText('Channel ID (optional)'), {
    target: { value: '23' },
  })
  fireEvent.input(editor, { target: { value: '{"model":"changed"}' } })
  request.mockResolvedValue(new Response('{"ok":true}'))
  fireEvent.click(screen.getByRole('button', { name: 'Send request' }))
  await screen.findByLabelText('HTTP 200')
  expect(request).toHaveBeenCalledExactlyOnceWith(
    '/pg/messages',
    expect.objectContaining({
      body: '{"model":"changed"}',
      headers: {
        'Content-Type': 'application/json',
        Authorization: 'Bearer session',
        'X-Playground-Group': 'trial',
        'X-Playground-Channel': '23',
      },
    })
  )
  expect(storage).not.toHaveBeenCalled()
})

it('requires confirmation for live runs, reads the report and stops the selected run', async () => {
  const user = userEvent.setup()
  show()
  await screen.findByRole('textbox', { name: 'Sanitized request' })
  await user.click(screen.getByRole('tab', { name: 'Shadow replay' }))
  fireEvent.change(screen.getByLabelText('Channel IDs (comma separated)'), {
    target: { value: '2, 4' },
  })
  fireEvent.change(screen.getByLabelText('Maximum quota'), {
    target: { value: '40' },
  })
  await user.click(screen.getByRole('button', { name: 'Start live replay' }))
  expect(api.post).not.toHaveBeenCalled()
  await user.click(await screen.findByRole('button', { name: 'Confirm' }))
  await screen.findByRole('button', { name: 'Stop' })
  expect(screen.getByText('503 → 200')).toBeVisible()
  expect(screen.getByText('123ms')).toBeVisible()
  expect(screen.getByText('Tool calls')).toBeVisible()
  expect(screen.queryByText('Tool definitions')).toBeNull()
  expect(screen.getByText('51 / 2')).toBeVisible()
  expect(screen.queryByText('Previous version')).toBeNull()
  expect(screen.queryByText('TTFT by channel (excluding warmup)')).toBeNull()
  expect(api.post).toHaveBeenCalledExactlyOnceWith(
    '/api/replays/runs',
    {
      mode: 'live',
      channel_ids: [2, 4],
      snapshot_ids: ['snap1'],
      max_quota: 40,
      warmup: false,
    },
    expect.any(Object)
  )
  expect(api.get).toHaveBeenCalledWith(
    '/api/replays/runs/run1',
    expect.any(Object)
  )
  await user.click(screen.getByRole('button', { name: 'Stop' }))
  expect(api.delete).toHaveBeenCalledWith(
    '/api/replays/runs/run1',
    expect.any(Object)
  )
  await waitFor(() => expect(screen.getByText('Cancelled')).toBeVisible())
})

it('sends only snapshot IDs in offline mode', async () => {
  show()
  await screen.findByRole('textbox', { name: 'Sanitized request' })
  await userEvent.click(screen.getByRole('tab', { name: 'Shadow replay' }))
  fireEvent.click(screen.getByRole('button', { name: 'Compare offline' }))
  await waitFor(() =>
    expect(api.post).toHaveBeenCalledExactlyOnceWith(
      '/api/replays/runs',
      { mode: 'offline', snapshot_ids: ['snap1'] },
      expect.any(Object)
    )
  )
  expect(request).not.toHaveBeenCalled()
})

it('preserves a manual draft across Shadow tab changes without sending anything', async () => {
  const user = userEvent.setup()
  show()
  const editor = await screen.findByLabelText('Sanitized request')
  const body = '{"model":"edited"}'
  fireEvent.input(editor, { target: { value: body } })
  await user.click(screen.getByRole('tab', { name: 'Shadow replay' }))
  expect(editor).not.toBeVisible()
  await user.click(screen.getByRole('tab', { name: 'Manual' }))
  expect(screen.getByLabelText('Sanitized request')).toHaveValue(body)
  expect(request).not.toHaveBeenCalled()
  expect(api.post).not.toHaveBeenCalled()
})

async function viewReport(report: unknown) {
  show()
  await screen.findByRole('textbox', { name: 'Sanitized request' })
  await userEvent.click(screen.getByRole('tab', { name: 'Shadow replay' }))
  vi.mocked(api.get).mockResolvedValueOnce(reply(report))
  fireEvent.change(screen.getByLabelText('Run ID'), {
    target: { value: run.id },
  })
  await userEvent.click(screen.getByRole('button', { name: 'View report' }))
  await screen.findByText('Completed')
}

it('describes channel and version failures without exposing internal codes', async () => {
  await viewReport({
    ...run,
    status: 'completed',
    results: [
      {
        ...run.results[0],
        error: 'unsupported_channel',
        version: {
          status: 0,
          tool_schema: '',
          tool_count: 0,
          error: 'baseline_unavailable',
        },
      },
    ],
  })
  expect(screen.getByText('Unsupported channel')).toBeVisible()
  expect(screen.getByText('Baseline unavailable')).toBeVisible()
  expect(screen.queryByText('unsupported_channel')).toBeNull()
  expect(screen.queryByText('baseline_unavailable')).toBeNull()
})

it('shows reported TTFT distributions, including zero and missing times, alongside the individual results', async () => {
  await viewReport({
    ...run,
    status: 'completed',
    baseline_channel_id: 9,
    channels: [
      {
        channel_id: 9,
        samples: 3,
        ttft_count: 3,
        ttft_min_ms: 10,
        ttft_max_ms: 120,
        ttft_p50_ms: 10,
        ttft_p95_ms: 120,
        ttft_p50_delta_ms: null,
        ttft_p95_delta_ms: null,
      },
      {
        channel_id: 2,
        samples: 3,
        ttft_count: 2,
        ttft_min_ms: 0,
        ttft_max_ms: 123,
        ttft_p50_ms: 0,
        ttft_p95_ms: 123,
        ttft_p50_delta_ms: -10,
        ttft_p95_delta_ms: 3,
        changed_fields: ['terminal', 'ttft_ms'],
      },
      {
        channel_id: 4,
        samples: 3,
        ttft_count: 0,
        ttft_min_ms: null,
        ttft_max_ms: null,
        ttft_p50_ms: null,
        ttft_p95_ms: null,
        ttft_p50_delta_ms: null,
        ttft_p95_delta_ms: null,
      },
    ],
    results: [{ ...run.results[0], ttft_delta_ms: -17 }],
  })
  expect(screen.getByText('Baseline channel #9')).toBeVisible()
  const table = within(
    screen.getByRole('table', { name: 'TTFT by channel (excluding warmup)' })
  )
  expect(table.getByText('2 / 3')).toBeVisible()
  expect(table.getByText('0ms / 123ms')).toBeVisible()
  expect(table.getByText('Δ -10ms')).toBeVisible()
  expect(table.getByText('Δ +3ms')).toBeVisible()
  expect(table.getByText('terminal, ttft_ms')).toBeVisible()
  expect(table.getByText('— / —')).toBeVisible()
  expect(screen.getByText('-17ms')).toBeVisible()
  expect(screen.getByText('503 → 200')).toBeVisible()
})

it('keeps the current stream visible without a previous version or any events', async () => {
  await viewReport({
    ...run,
    mode: 'offline',
    status: 'completed',
    results: [
      {
        ...run.results[0],
        stream: { events: null, terminal: 'missing', tool_call: false },
      },
    ],
  })
  expect(screen.queryByText('Previous version')).toBeNull()
  await userEvent.click(screen.getByText('Synthetic stream'))
  expect(screen.getByText('Missing terminal event')).toBeVisible()
  expect(screen.getByText('Stream events')).toBeVisible()
})

it('distinguishes the previous binary and the current synthetic stream from captured results', async () => {
  await viewReport({
    ...run,
    mode: 'offline',
    status: 'completed',
    results: [
      {
        ...run.results[0],
        projected_quota: 7,
        stream: {
          events: ['delta.tool_calls', 'finish_reason'],
          terminal: 'tool_calls',
          tool_call: true,
          usage: {
            input_tokens: 12,
            output_tokens: 5,
            cache_read_tokens: 0,
            reasoning_tokens: 3,
          },
        },
        version: {
          status: 200,
          tool_schema: 'previous-tools',
          tool_count: 2,
          projected_quota: 10,
          quota_delta: -3,
          changed: true,
          changed_fields: ['messages'],
          differences: ['request', 'stream.events'],
          diagnostics: ['tool_loss'],
          stream: { events: ['delta'], terminal: 'missing', tool_call: false },
        },
      },
    ],
  })
  expect(screen.getByText('Previous version')).toBeVisible()
  expect(screen.getAllByText('Tool definitions')).toHaveLength(2)
  expect(screen.getByText('request, stream.events')).toBeVisible()
  expect(screen.getByText('messages')).toBeVisible()
  expect(screen.getByText('-3')).toBeVisible()
  expect(screen.getByText('previous-tools')).toBeVisible()
  expect(screen.getByText('tool_loss')).toBeVisible()
  await userEvent.click(screen.getByText('Current version · Synthetic stream'))
  expect(screen.getByText('delta.tool_calls → finish_reason')).toBeVisible()
  expect(screen.getByText('12 / 5 / 0 / 3')).toBeVisible()
  await userEvent.click(screen.getByText('Synthetic stream'))
  expect(screen.getByText('Missing terminal event')).toBeVisible()
})
