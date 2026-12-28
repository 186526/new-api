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
  createRouter,
  createRootRoute,
  createMemoryHistory,
  RouterContextProvider,
} from '@tanstack/react-router'
import { render, cleanup } from '@testing-library/react'
import i18next from 'i18next'
import { useState } from 'react'
import { afterEach, beforeEach, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { RoutingPolicySection } from '../routing-section'

export const options = {
  RetryTimes: '2',
  'channel_affinity_setting.enabled': 'true',
  'channel_affinity_setting.session_mode': '',
  'channel_affinity_setting.switch_on_success': 'false',
  'channel_affinity_setting.keep_on_channel_disabled': 'false',
  'channel_affinity_setting.max_entries': '100000',
  'channel_affinity_setting.default_ttl_seconds': '3600',
  'channel_affinity_setting.rules': JSON.stringify([
    {
      name: 'Session rule',
      model_regex: ['.*'],
      path_regex: [],
      key_sources: [{ type: 'request_header', key: 'X-Session' }],
      ttl_seconds: 0,
      session_mode: 'prefer',
      skip_retry_on_failure: false,
      include_using_group: false,
      include_rule_name: true,
      include_model_name: false,
      param_override_template: { temperature: 0 },
      future_field: { retained: true },
    },
  ]),
  AutomaticRetryStatusCodes: '429,500-503',
}
export let policy: { options: Record<string, string> }
export let client: QueryClient
beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  policy = { options: { ...options } }
  vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data:
        url === '/api/option/request_policy'
          ? {
              options: policy.options,
            }
          : {
              enabled: true,
              total: 2,
              unknown: 0,
              by_rule_name: { 'Session rule': 2 },
              cache_capacity: 100000,
              cache_algo: 'lru',
            },
    },
  }))
  vi.spyOn(api, 'patch').mockImplementation(async (_url, request) => {
    policy.options = {
      ...policy.options,
      ...(request as { options: Record<string, string> }).options,
    }
    return {
      data: {
        success: true,
        data: { options: policy.options },
      },
    }
  })
})
afterEach(async () => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  await i18next.changeLanguage('en')
})

export function show() {
  function Workspace() {
    const [container, setContainer] = useState<HTMLDivElement | null>(null)
    return (
      <>
        <div ref={setContainer} />
        <SettingsPageProvider actionsContainer={container}>
          <RoutingPolicySection />
        </SettingsPageProvider>
      </>
    )
  }
  const router = createRouter({
    routeTree: createRootRoute(),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <QueryClientProvider client={client}>
      <RouterContextProvider router={router}>
        <Workspace />
      </RouterContextProvider>
    </QueryClientProvider>
  )
}
