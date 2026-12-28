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
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import PromptCachePanel from '../prompt-cache-panel'

const get = vi.hoisted(() => vi.fn())
vi.mock('@/lib/api', () => ({ api: { get } }))

const hour = {
  hour_start: 1760000400,
  requests: 2,
  input_tokens: 10,
  read_tokens: 5,
  write_tokens: 6,
  write_5m: 1,
  write_1h: 2,
  write_12h: 3,
  read_quota: 0,
  write_quota: 500000,
  saved_quota: -500000,
  hit_rate: 0.5,
}

function login(id: number, role: number) {
  useAuthStore.getState().auth.setUser({ id, role, username: 'viewer' })
}

function mount() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <PromptCachePanel />
    </QueryClientProvider>
  )
}

afterEach(() => {
  get.mockReset()
  useAuthStore.getState().auth.reset()
})

it('computes the hit rate from summed tokens, preserves unknown costs and real zeroes', async () => {
  login(8, ROLE.USER)
  get.mockResolvedValue({
    data: {
      success: true,
      data: [
        hour,
        {
          ...hour,
          hour_start: hour.hour_start + 3600,
          input_tokens: 90,
          read_tokens: 0,
          hit_rate: 0,
          saved_quota: null,
        },
      ],
    },
  })
  mount()
  const rows = await screen.findAllByRole('row')
  expect(rows).toHaveLength(4)
  const total = within(rows[1])
  expect(total.getByText('5%')).toBeVisible()
  expect(total.getByText('Cannot calculate')).toBeVisible()
  expect(total.getByText(/^\$0(\.0+)?$/)).toBeVisible()
  expect(within(rows[2]).getByText('0%')).toBeVisible()
  expect(screen.queryByLabelText('User ID')).toBeNull()
  expect(get).toHaveBeenCalledWith(
    '/api/data/prompt-cache',
    expect.objectContaining({
      params: expect.objectContaining({ user_id: 8 }),
      signal: expect.any(AbortSignal),
      disableDuplicate: true,
    })
  )
})

it('filters all dimensions and discards privileged rows when the viewer changes', async () => {
  login(1, ROLE.ADMIN)
  get.mockResolvedValue({ data: { success: true, data: [hour] } })
  mount()
  await screen.findByText('Total')
  for (const [label, value] of Object.entries({
    'User ID': '11',
    'Channel ID': '12',
    'Token ID': '13',
    Model: 'demo',
    Group: 'beta',
    'Time range': '7',
  })) {
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
  }
  fireEvent.click(screen.getByRole('button', { name: 'Apply' }))
  await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
  const params = get.mock.calls[1][1].params
  expect(params).toMatchObject({
    user_id: 11,
    channel_id: 12,
    token_id: 13,
    model: 'demo',
    group: 'beta',
  })
  expect(params.end_timestamp - params.start_timestamp).toBe(604800)
  get.mockResolvedValue({ data: { success: true, data: [] } })
  act(() => login(2, ROLE.USER))
  expect(screen.queryByText('Total')).toBeNull()
  expect(await screen.findByText('No Data')).toBeVisible()
  expect(get.mock.calls[2][1].params.user_id).toBe(2)
  expect(screen.getByLabelText('Model')).toHaveValue('')
})

it('distinguishes failed requests from empty results and rejects a zero user filter', async () => {
  login(1, ROLE.ADMIN)
  get
    .mockResolvedValueOnce({ data: { success: false } })
    .mockResolvedValue({ data: { success: true, data: [] } })
  mount()
  fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
  await screen.findByText('No Data')
  fireEvent.change(screen.getByLabelText('User ID'), { target: { value: '0' } })
  fireEvent.click(screen.getByRole('button', { name: 'Apply' }))
  expect(await screen.findByText('Invalid ID')).toBeVisible()
  expect(get).toHaveBeenCalledTimes(2)
})

it('shows full-range totals on each page and distinguishes empty input from a miss', async () => {
  login(8, ROLE.USER)
  const rows = Array.from({ length: 25 }, (_, index) => ({
    ...hour,
    hour_start: hour.hour_start + index * 3600,
    input_tokens: 0,
    read_tokens: 0,
    hit_rate: null,
  }))
  get.mockResolvedValue({ data: { success: true, data: rows } })
  mount()
  fireEvent.click(await screen.findByRole('button', { name: 'Next' }))
  expect(screen.getAllByRole('row')).toHaveLength(3)
  const total = within(screen.getAllByRole('row')[1])
  expect(total.getByText('Cannot calculate')).toBeVisible()
  expect(total.getAllByText('50').length).toBeGreaterThan(0)
  expect(get).toHaveBeenCalledTimes(1)
})

it('cancels the in-flight query when the panel closes', () => {
  login(8, ROLE.USER)
  get.mockImplementation(() => new Promise(() => {}))
  const view = mount()
  expect(screen.getByText('Loading...')).toBeVisible()
  const signal = get.mock.calls[0][1].signal
  expect(signal.aborted).toBe(false)
  view.unmount()
  expect(signal.aborted).toBe(true)
})
