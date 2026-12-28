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
  within,
} from '@testing-library/react'
import { useForm, FormProvider } from 'react-hook-form'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { GatewayOperations } from '../gateway-operations'
import { gatewayPolicy } from '../gateway-policy'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

const rule = {
  version: 'canary-a',
  model: 'sample',
  mode: 'canary',
  channel_id: 7,
  percent: 10,
  user_id: 42,
  token_id: 71,
  group: 'trial',
}
const draft = { experiments: [rule], replay_capture: false, sample_percent: 0 }
const sample = {
  requests: 5,
  successes: 3,
  latency_ms: 750,
  output_tokens: 15,
  quota: 5000,
  input_tokens: 80,
  cache_read_tokens: 40,
}
const report = {
  ...rule,
  available: true,
  baseline: sample,
  candidate: {
    requests: 0,
    successes: 0,
    latency_ms: 0,
    output_tokens: 0,
    quota: 0,
    input_tokens: 0,
    cache_read_tokens: 0,
  },
}

function Viewer(props: { raw: string }) {
  const form = useForm({
    defaultValues: { gateway_policy: { rules: props.raw } },
  })
  return (
    <FormProvider {...form}>
      <GatewayOperations />
      <output data-testid='draft'>{form.watch('gateway_policy.rules')}</output>
    </FormProvider>
  )
}

function openPanel(name: string, raw = JSON.stringify(draft)) {
  const client = new QueryClient({
    defaultOptions: { queries: { gcTime: 0, retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <Viewer raw={raw} />
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByText(name))
}

it('edits the draft only, preserving omitted fields and the previous saved share', async () => {
  const read = vi
    .spyOn(api, 'get')
    .mockResolvedValue({ data: { success: true, data: [report] } })
  openPanel('Traffic experiments')
  const table = within(await screen.findByRole('table'))
  expect(table.getByText('60%')).toBeVisible()
  expect(table.getByText('150ms')).toBeVisible()
  expect(table.getByText('50%')).toBeVisible()
  expect(read).toHaveBeenCalledTimes(1)
  expect(read).toHaveBeenCalledWith('/api/option/traffic_experiments', {
    signal: expect.any(AbortSignal),
  })
  const input = screen.getByRole('spinbutton')
  function rules() {
    return JSON.parse(screen.getByTestId('draft').textContent ?? '')
  }
  fireEvent.change(input, { target: { value: '100' } })
  expect(rules()).toEqual({
    ...draft,
    experiments: [{ ...rule, percent: 100 }],
  })
  fireEvent.change(input, { target: { value: '101' } })
  expect(rules().experiments[0].percent).toBe(100)
  fireEvent.click(screen.getByRole('button', { name: 'Pause' }))
  expect(rules().experiments[0].percent).toBe(0)
  fireEvent.click(screen.getByRole('button', { name: 'Revert' }))
  expect(rules()).toEqual(draft)
})

it('leaves malformed draft and unavailable statistics alone', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: [{ ...report, available: false }] },
  })
  openPanel('Traffic experiments', '{')
  expect(await screen.findByText('Unavailable')).toBeVisible()
  expect(screen.queryByRole('spinbutton')).toBeNull()
  expect(screen.queryByRole('table')).toBeNull()
  expect(screen.getByTestId('draft')).toHaveTextContent('{')
})

it('requires confirmation before clearing the exact cache and refreshes totals', async () => {
  const current = {
    hits: 2,
    misses: 8,
    count: 5,
    saved_quota: 5000,
    bytes: 500,
    max_bytes: 10000,
  }
  const read = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: true, data: current } })
    .mockResolvedValue({
      data: {
        success: true,
        data: { ...current, hits: 0, misses: 0, count: 0, bytes: 0 },
      },
    })
  const clear = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true } })
  openPanel('Exact response cache')
  expect(await screen.findByText('20%')).toBeVisible()
  fireEvent.click(screen.getByRole('button', { name: 'Clear cache' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(clear).not.toHaveBeenCalled()
  fireEvent.click(dialog.getByRole('button', { name: 'Confirm' }))
  expect(await screen.findByText('—')).toBeVisible()
  expect(clear).toHaveBeenCalledWith(
    '/api/option/exact_cache',
    expect.objectContaining({ timeout: expect.any(Number) })
  )
  expect(read).toHaveBeenCalledTimes(2)
})

it('surfaces API errors and allows a retry for rolling budgets', async () => {
  const data = {
    review_count: 0,
    review_quota: 0,
    windows: [
      {
        rule: { group: 'trial', window: '1h', quota: 100 },
        spent: 10,
        pending: 20,
        remaining: 70,
      },
    ],
    notifications: [
      {
        event_id: 'event-a',
        threshold: 80,
        status: 'sent',
        created_at: 1700000000,
      },
    ],
  }
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValue({ data: { success: true, data } })
  openPanel('Rolling budgets')
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText(/trial/)).toBeVisible()
  expect(screen.getByText('80%')).toBeVisible()
  expect(screen.getByText('Delivered')).toBeVisible()
})

it('shows an empty state when there are no configured experiments', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: [] } })
  openPanel('Traffic experiments')
  expect(await screen.findByText('No Data')).toBeVisible()
  expect(screen.queryByRole('spinbutton')).toBeNull()
})

it('limits the number of experiments', () => {
  const experiments = Array.from({ length: 129 }, (_, index) => ({
    ...rule,
    version: String(index),
  }))
  expect(gatewayPolicy.safeParse({ experiments }).success).toBe(false)
  expect(
    gatewayPolicy.safeParse({ experiments: experiments.slice(1) }).success
  ).toBe(true)
})
