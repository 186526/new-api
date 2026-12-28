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
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ModelDetailsPerformance } from '../components/model-details-performance'

vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))
vi.mock('@visactor/vchart', () => ({
  ThemeManager: { setCurrentTheme: vi.fn() },
}))

afterEach(() => {
  vi.restoreAllMocks()
})

function renderDetails() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
  render(
    <QueryClientProvider client={client}>
      <ModelDetailsPerformance
        model={{
          id: 1,
          model_name: 'sample',
          quota_type: 0,
          model_ratio: 1,
          completion_ratio: 1,
          enable_groups: ['alpha'],
        }}
      />
    </QueryClientProvider>
  )
}

it('distinguishes a pending request, failure and an empty retry', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'get')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({
      data: { success: true, data: { groups: [], summary: null, series: [] } },
    })
  renderDetails()
  expect(screen.getByText('Loading...')).toBeVisible()
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByText(
      'Performance data is not yet available for this model.'
    )
  ).toBeVisible()
})

it('shows a reported zero success rate even when hourly samples are missing', async () => {
  const summary = { avg_tps: 0, avg_latency_ms: 0, success_rate: 0 }
  vi.spyOn(api, 'get').mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        summary,
        groups: [{ ...summary, group: 'alpha', avg_ttft_ms: 0, series: [] }],
        series: [],
      },
    },
  })
  renderDetails()
  expect(await screen.findAllByText('0.00%')).toHaveLength(2)
  expect(screen.queryByText(/incidents/i)).not.toBeInTheDocument()
})
