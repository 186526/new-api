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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { channelSchema } from '../../types'
import { ChannelsProvider, useChannels } from '../channels-provider'
import { ChannelTestDialog } from '../dialogs/channel-test-dialog'

function ChannelTestHarness() {
  const { open, setOpen, setCurrentRow } = useChannels()
  function openTests() {
    setCurrentRow(
      channelSchema.parse({
        id: 42,
        name: 'Existing channel',
        type: 1,
        key: '',
        status: 1,
        created_time: 1,
        test_time: 0,
        response_time: 0,
        balance_updated_time: 0,
        models: 'alpha,beta',
        group: 'default',
        base_url: 'https://channel.example',
      })
    )
    setOpen('test-channel')
  }
  return (
    <>
      <button type='button' onClick={openTests}>
        Open tests
      </button>
      <ChannelTestDialog
        open={open === 'test-channel'}
        onOpenChange={() => setOpen(null)}
      />
    </>
  )
}

function openDialog() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  render(
    <QueryClientProvider client={client}>
      <ChannelsProvider>
        <ChannelTestHarness />
      </ChannelsProvider>
    </QueryClientProvider>
  )
  fireEvent.click(screen.getByRole('button', { name: 'Open tests' }))
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  localStorage.removeItem('channels-id-sort')
})

it('tests only the matching model and keeps the result when the filter is cleared', async () => {
  const request = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { response_time: 132 } },
  })
  openDialog()
  const search = await screen.findByPlaceholderText('Filter models...')
  fireEvent.change(search, { target: { value: 'BETA' } })
  fireEvent.click(screen.getByRole('switch', { name: 'Stream Mode' }))
  fireEvent.click(screen.getByRole('button', { name: /matching models/ }))
  await screen.findByText('Success')
  expect(request).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/test/42',
    expect.objectContaining({ params: { model: 'beta', stream: true } })
  )
  fireEvent.change(search, { target: { value: '' } })
  const row = (name: string) =>
    screen.getByRole('row', { name: new RegExp(name) })
  expect(within(row('alpha')).getByText('Not tested')).toBeVisible()
  expect(within(row('beta')).getByText('Success')).toBeVisible()
})

it('opens failure details for a single tested model without rerunning the test', async () => {
  const request = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: false,
      message: 'Upstream unavailable\nAdditional details',
    },
  })
  openDialog()
  const row = await screen.findByRole('row', { name: /alpha/ })
  fireEvent.click(within(row).getByRole('button', { name: 'Test Connection' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Details' }))
  const details = await screen.findByRole('dialog', { name: 'Details' })
  expect(within(details).getByText(/Additional details/)).toBeVisible()
  expect(request).toHaveBeenCalledExactlyOnceWith(
    '/api/channel/test/42',
    expect.objectContaining({ params: { model: 'alpha' } })
  )
})
