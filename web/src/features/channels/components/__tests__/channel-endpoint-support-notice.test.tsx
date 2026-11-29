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
import { render, screen } from '@testing-library/react'
import { describe, expect, test, vi } from 'vitest'

import { ChannelEndpointSupportNotice } from '../channel-endpoint-support-notice'

const getChannelEndpointSupport = vi.hoisted(() => vi.fn())

vi.mock('../../api', () => ({ getChannelEndpointSupport }))

function renderNotice(channelId: number | null = 7) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <ChannelEndpointSupportNotice channelId={channelId} enabled />
    </QueryClientProvider>
  )
}

describe('Channel endpoint support notice', () => {
  test('shows a badge per protocol the server reports', async () => {
    getChannelEndpointSupport.mockResolvedValue({
      channel_id: 7,
      channel_type: 1,
      chat: true,
      responses: true,
      claude: false,
      gemini: true,
    })

    renderNotice()

    expect(await screen.findByText('Chat')).toBeVisible()
    expect(screen.getByText('Responses')).toBeVisible()
    expect(screen.getByText('Gemini')).toBeVisible()
    expect(screen.queryByText('Claude')).toBeNull()
  })

  test('reports a channel with no native text endpoint', async () => {
    getChannelEndpointSupport.mockResolvedValue({
      channel_id: 7,
      channel_type: 41,
      chat: false,
      responses: false,
      claude: false,
      gemini: false,
    })

    renderNotice()

    expect(await screen.findByText('No native text endpoint.')).toBeVisible()
  })

  test('reports an unavailable table instead of throwing', async () => {
    getChannelEndpointSupport.mockRejectedValue(new Error('boom'))

    renderNotice()

    expect(
      await screen.findByText('Endpoint support is unavailable.')
    ).toBeVisible()
  })

  test('reads nothing without a saved channel', () => {
    renderNotice(null)

    expect(getChannelEndpointSupport).not.toHaveBeenCalled()
  })
})
