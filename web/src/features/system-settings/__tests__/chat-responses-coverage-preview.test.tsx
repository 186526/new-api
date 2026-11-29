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
import { render, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, test, vi } from 'vitest'

import { ChatResponsesCoveragePreview } from '../models/chat-responses-coverage-preview'

const countChatResponsesCoverage = vi.hoisted(() => vi.fn())

vi.mock('@/features/channels/api', () => ({ countChatResponsesCoverage }))

function renderPreview(policyText: string) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <ChatResponsesCoveragePreview policyText={policyText} />
    </QueryClientProvider>
  )
}

function rowValue(label: string) {
  const term = screen.getByText(label)
  const row = term.parentElement
  if (!row) throw new Error(`no row for ${label}`)
  return within(row).getAllByRole('definition')[0].textContent
}

const coverage = {
  total_channels: 12,
  upgrade_channels: 5,
  policy_only_channels: 2,
  skipped_channels: 5,
}

describe('Chat to Responses coverage preview', () => {
  test('sends the draft policy once it parses', async () => {
    countChatResponsesCoverage.mockResolvedValue(coverage)

    renderPreview('{"enabled":true,"all_channels":true}')

    await waitFor(() =>
      expect(countChatResponsesCoverage).toHaveBeenCalledWith(
        { enabled: true, all_channels: true },
        expect.any(AbortSignal)
      )
    )
    expect(
      await screen.findByText(/Upgrade coverage across 12 enabled channels/)
    ).toBeVisible()
  })

  test('shows the three partitions apart', async () => {
    countChatResponsesCoverage.mockResolvedValue(coverage)

    renderPreview('{"enabled":true}')

    expect(await screen.findByText('Channels that will upgrade')).toBeVisible()
    expect(
      screen.getByText(
        'Matched, but the channel type is outside the upgrade list'
      )
    ).toBeVisible()
    expect(
      screen.getByText(
        'Channels the policy does not enable, or whose models match no pattern'
      )
    ).toBeVisible()
    expect(rowValue('Channels that will upgrade')).toBe('5')
    expect(
      rowValue(
        'Matched, but the channel type is outside the upgrade list'
      )
    ).toBe('2')
    expect(
      rowValue(
        'Channels the policy does not enable, or whose models match no pattern'
      )
    ).toBe('5')
  })

  test('does not ask the server while the draft is invalid JSON', async () => {
    countChatResponsesCoverage.mockClear()
    countChatResponsesCoverage.mockResolvedValue(coverage)

    renderPreview('{"enabled":')

    await new Promise((resolve) => setTimeout(resolve, 700))
    expect(countChatResponsesCoverage).not.toHaveBeenCalled()
  })

  test('reports a failed count instead of showing stale numbers', async () => {
    countChatResponsesCoverage.mockRejectedValue(new Error('boom'))

    renderPreview('{"enabled":true}')

    expect(await screen.findByText('Failed to count channels.')).toBeVisible()
  })
})
