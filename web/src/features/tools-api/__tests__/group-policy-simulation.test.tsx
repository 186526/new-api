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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import { ToolsCache } from '../components/ToolsCache'
import { ToolsDiagnostics } from '../components/ToolsDiagnostics'
import { renderToolsApi, mockOptions } from './group-policy-editor-fixture'

test('simulation sends only a dry run and offers the selected contract in Playground', async () => {
  mockOptions('{}')
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        status: 200,
        group: 'premium',
        billing_model: 'tools-search',
        pricing_status: 'expression',
        candidates: [
          { provider: 'codex', native: false, origin: 'channel_upstream' },
        ],
        steps: [],
      },
    },
  })
  renderToolsApi()
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Simulate tool route' })
  )
  const dialog = within(screen.getByRole('dialog'))
  await user.selectOptions(
    dialog.getByRole('combobox', { name: 'Group' }),
    'premium'
  )
  await user.click(dialog.getByRole('button', { name: 'Run simulation' }))
  expect(await dialog.findByText('codex — Channel upstream')).toBeVisible()
  const href =
    dialog
      .getByRole('link', { name: 'Open Playground' })
      .getAttribute('href') ?? ''
  expect(new URL(href, 'http://localhost').searchParams.get('endpoint')).toBe(
    'moonshot/search'
  )
  expect(post).toHaveBeenCalledExactlyOnceWith('/api/tools-api/simulate', {
    group: 'premium',
    contract: 'moonshot/search',
  })
})

test('simulation announces when routing uses the built-in fallback without a channel', async () => {
  mockOptions('{}')
  vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        status: 200,
        group: 'default',
        source: 'builtin_fallback',
        billing_model: 'tools-search',
        pricing_status: 'expression',
        candidates: [
          { provider: 'exa', native: false, origin: 'global_credential' },
        ],
        steps: [{ group: 'default', reason: 'builtin_fallback' }],
      },
    },
  })
  renderToolsApi()
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Simulate tool route' })
  )
  const dialog = within(screen.getByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Run simulation' }))

  expect(
    await dialog.findByText('Route uses built-in fallback without a channel')
  ).toHaveAttribute('role', 'status')
})

test('switching languages translates a completed simulation without submitting it again', async () => {
  mockOptions('{}')
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    resources: { en, zhCN: zh },
    fallbackLng: false,
  })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: {
        status: 503,
        source: 'group_only',
        billing_model: 'tools-search',
        pricing_status: 'missing',
        candidates: [
          { provider: 'codex', native: false, origin: 'channel_upstream' },
        ],
        steps: [
          { group: 'default', reason: 'no_executable_provider' },
          { group: 'premium', reason: 'future_reason' },
        ],
      },
    },
  })
  renderToolsApi(i18n)
  const user = userEvent.setup()
  await user.click(
    await screen.findByRole('button', { name: 'Simulate tool route' })
  )
  const dialog = within(screen.getByRole('dialog'))
  await user.click(dialog.getByRole('button', { name: 'Run simulation' }))

  expect(await dialog.findByText('codex — Channel upstream')).toBeVisible()
  expect(dialog.getByRole('status')).toHaveTextContent(
    'No available route (503)'
  )
  await act(async () => {
    await i18n.changeLanguage('zhCN')
  })
  expect(dialog.getByRole('status')).toHaveTextContent('无可用路由 (503)')
  expect(dialog.getByText('仅限分组指定供应商')).toBeVisible()
  expect(dialog.getByText('未配置价格')).toBeVisible()
  expect(dialog.getByText('codex — 渠道上游')).toBeVisible()
  expect(dialog.getByText('default: 无可用供应商')).toBeVisible()
  expect(dialog.getByText('premium: 未知')).toBeVisible()
  expect(post).toHaveBeenCalledTimes(1)
})

test('cache invalidation sends an exact target only after confirmation', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        scopes: [
          {
            scope: 'forward',
            backend: 'redis',
            coverage: 'shared_redis',
            exact_invalidations: 0,
          },
          {
            scope: 'redirect',
            backend: 'memory',
            coverage: 'local_instance',
            exact_invalidations: 0,
          },
        ],
      },
    },
  })
  const remove = vi
    .spyOn(api, 'delete')
    .mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ToolsCache />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  expect(await screen.findByText(/Shared across instances/)).toBeVisible()
  expect(screen.getByText(/This instance only/)).toBeVisible()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Clear by' }),
    'query'
  )
  await user.type(
    screen.getByRole('textbox', { name: 'Exact query' }),
    'example'
  )
  await user.click(screen.getByRole('button', { name: 'Clear cache' }))
  expect(remove).not.toHaveBeenCalled()
  await user.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Clear cache',
    })
  )
  await waitFor(() =>
    expect(remove).toHaveBeenCalledExactlyOnceWith(
      '/api/option/websearch_cache',
      { data: { scope: 'forward', query: 'example' } }
    )
  )
})

test('provider readiness displays the returned mapping and credential states', async () => {
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        providers: [
          {
            provider: 'codex',
            contracts: ['alpha/search'],
            native_contracts: ['alpha/search'],
            available_channels: 0,
            missing_mapping_channels: 1,
            global_credential_configured: false,
            local_fallback: false,
          },
          {
            provider: 'exa',
            contracts: ['tools/search'],
            native_contracts: [],
            available_channels: 0,
            missing_mapping_channels: 0,
            global_credential_configured: true,
            local_fallback: false,
          },
        ],
      },
    },
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ToolsDiagnostics />
    </QueryClientProvider>
  )
  const user = userEvent.setup()
  expect(await screen.findByText(/Missing mappings:/)).toBeVisible()
  expect(screen.getByText('Global key configured')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Provider details' }))
  expect(await screen.findByText('Search · Native')).toBeVisible()
})
