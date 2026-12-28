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
} from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ParamLearningDialog } from '../dialogs/param-learning-dialog'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function show(canClear: boolean) {
  const client = new QueryClient()
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: [{ model: 'demo', parameter: 'temperature', ttl_seconds: 89 }],
      },
    })
    .mockResolvedValue({ data: { success: true, data: [] } })
  render(
    <QueryClientProvider client={client}>
      <ParamLearningDialog
        channel={{ id: 11, name: 'testing', models: 'demo,other' }}
        canClear={canClear}
        close={() => {}}
      />
    </QueryClientProvider>
  )
  return get
}

it('shows the TTL and prevents a read-only viewer from clearing parameters', async () => {
  const get = show(false)
  expect(await screen.findByText('temperature')).toBeVisible()
  expect(screen.getByText(/89/)).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Clear' })).toBeNull()
  fireEvent.change(screen.getByRole('combobox'), { target: { value: 'other' } })
  await screen.findByText('No learned parameters')
  expect(get).toHaveBeenLastCalledWith(
    '/api/channel/11/param-learning',
    expect.objectContaining({ params: { model: 'other' } })
  )
})

it('clears only the selected model after confirmation', async () => {
  show(true)
  const remove = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true, data: 1 } })
  fireEvent.click(await screen.findByRole('button', { name: 'Clear' }))
  expect(remove).not.toHaveBeenCalled()
  fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(remove).toHaveBeenCalledWith(
      '/api/channel/11/param-learning',
      expect.objectContaining({ params: { model: 'demo' } })
    )
  )
  expect(await screen.findByText('No learned parameters')).toBeVisible()
})
