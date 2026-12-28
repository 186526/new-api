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

import { SettingsPageProvider } from '../../components/settings-page-context'
import { GatewayCacheSection } from '../gateway-cache-section'

const actions = document.createElement('div')
afterEach(() => {
  actions.remove()
  cleanup()
  vi.restoreAllMocks()
})
const version = 'batch_settlement_setting.pricing_version'
const usd = 'batch_settlement_setting.fallback_usd'
const legacy = 'batch_settlement_setting.precharge_per_request'

function gateway(precharge: number, supportsUsd = true) {
  document.body.appendChild(actions)
  const client = new QueryClient()
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: [
        ...(supportsUsd
          ? [
              { key: version, value: '0' },
              { key: usd, value: '0.002' },
            ]
          : []),
        { key: legacy, value: String(precharge) },
      ],
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <GatewayCacheSection
          defaultValues={{
            'cache_setting.auto_inject': true,
            'cache_setting.inject_tools': true,
            'cache_setting.inject_system': true,
            'cache_setting.inject_turn': true,
            'cache_setting.minimum_tokens': 1,
            'cache_setting.max_breakpoints': 4,
            'gemini_cache_setting.enabled': false,
            'gemini_cache_setting.ttl_seconds': 3600,
            'gemini_cache_setting.renew_interval_minutes': 5,
            'gemini_cache_setting.minimum_tokens': 0,
            'batch_settlement_setting.batch_settle_enabled': true,
            'batch_settlement_setting.poll_interval_seconds': 60,
            'batch_settlement_setting.max_track_seconds': 86400,
            [legacy]: precharge,
          }}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  return put
}

it('keeps explicit legacy zero and edits in quota units', async () => {
  const put = gateway(0)
  const input = await screen.findByLabelText('Legacy precharge (quota units)')
  expect(input).toHaveValue(0)
  fireEvent.change(input, { target: { value: '20' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/option/batch', {
      options: [{ key: legacy, value: 20 }],
    })
  )
})

it('switches existing pricing only on request and submits both USD options together', async () => {
  const put = gateway(2000)
  fireEvent.click(
    await screen.findByRole('switch', { name: 'Switch to USD pricing' })
  )
  expect(screen.getByLabelText('Fallback USD per request')).toHaveValue(0.002)
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/option/batch', {
      options: [
        { key: version, value: 2 },
        { key: usd, value: 0.002 },
      ],
    })
  )
})

it('shows the new fallback without converting an empty field to zero', async () => {
  gateway(-1)
  const input = await screen.findByLabelText('Fallback USD per request')
  expect(input).toHaveValue(0.002)
  fireEvent.change(input, { target: { value: '' } })
  expect(input).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
})

it('allows legacy changes when the backend has no USD options', async () => {
  const put = gateway(100, false)
  const input = await screen.findByLabelText('Legacy precharge (quota units)')
  expect(
    screen.queryByRole('switch', { name: 'Switch to USD pricing' })
  ).toBeNull()
  fireEvent.change(input, { target: { value: '99' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(put).toHaveBeenCalledWith('/api/option/batch', {
      options: [{ key: legacy, value: 99 }],
    })
  )
})
