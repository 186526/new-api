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
import { QueryClient } from '@tanstack/react-query'
import { cleanup } from '@testing-library/react'
import { afterEach, beforeEach, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { TaskPluginOption } from '../../api'
import { channelSchema, type Channel } from '../../types'

export const originalAuth = useAuthStore.getState().auth
export let fixture: {
  channel: Channel
  pluginOptions: TaskPluginOption[]
  client: QueryClient
}
export const plugins: TaskPluginOption[] = [
  {
    key: 'video-a',
    name: 'Video A',
    icon: 'text:VA',
    baseUrl: 'https://a.example',
    models: ['video-a-1'],
    upstreams: ['vendor', 'new_api'],
  },
  {
    key: 'video-b',
    name: 'Video B',
    icon: 'text:VB',
    baseUrl: 'https://b.example',
    models: ['video-b-1'],
    upstreams: ['vendor', 'new_api'],
  },
  {
    // Vendor-only: bindable to a Task Plugin channel, never to a New API one.
    key: 'no-address',
    name: 'No Address',
    icon: 'text:NA',
    models: ['video-c-1'],
  },
]

export const soraPlugin: TaskPluginOption = {
  key: 'sora',
  name: 'Sora',
  icon: 'text',
  baseUrl: 'https://video.example',
  models: ['sora-2'],
}

export function deferredResponse<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((finish) => {
    resolve = finish
  })
  return { promise, resolve }
}

function toolCapabilities() {
  const operation = (supported: boolean, mapping: string[] = []) => ({
    supported,
    native_contracts: [],
    mapping_required_contracts: mapping,
  })
  return {
    data: {
      success: true,
      data: {
        channel_types: {
          43: {
            provider: 'deepseek',
            search: operation(true),
            fetch: operation(true),
          },
          57: {
            provider: 'codex',
            search: operation(true, ['tools/search']),
            fetch: operation(false),
          },
        },
        fallbacks: [
          {
            provider: 'local',
            search: operation(false),
            fetch: operation(true),
          },
        ],
      },
    },
  }
}

async function configurationResponse(url: string) {
  if (url === '/api/channel/tool_capabilities') {
    return toolCapabilities()
  }
  if (url === '/api/channel/42') {
    return { data: { success: true, data: fixture.channel } }
  }
  if (url === '/api/channel/fetch_models/42') {
    return { data: { success: true, data: ['upstream-model'] } }
  }
  if (url === '/api/task_plugin_options') {
    return { data: { success: true, data: fixture.pluginOptions } }
  }
  if (url === '/api/channel/models') {
    return { data: { success: true, data: [{ id: 'custom-model' }] } }
  }
  if (url === '/api/channel/default_base_urls') {
    return {
      data: {
        success: true,
        data: {
          22: 'https://fastgpt.server.example/api/openapi',
          24: 'https://gemini.server.example',
          43: 'https://deepseek.server.example',
          45: 'https://volcengine.server.example',
        },
      },
    }
  }
  if (url === '/api/group/') {
    return { data: { success: true, data: ['default', 'premium'] } }
  }
  if (url === '/api/prefill_group') {
    return { data: { success: true, data: [] } }
  }
  throw new Error(`Unexpected GET ${url}`)
}

beforeEach(() => {
  const channel = channelSchema.parse({
    id: 42,
    name: 'Existing channel',
    type: 1,
    key: '',
    status: 1,
    created_time: 1,
    test_time: 0,
    response_time: 0,
    balance_updated_time: 0,
    models: 'custom-model',
    group: 'default',
    base_url: 'https://saved.example',
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })

  fixture = { channel, client, pluginOptions: plugins }
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(configurationResponse)
})

afterEach(() => {
  cleanup()
  fixture.client.clear()
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
  window.localStorage.clear()
  Object.defineProperty(window, 'innerWidth', {
    configurable: true,
    writable: true,
    value: 1024,
  })
})

// Editing opens the sheet on the left, so the sheet spans x = 0..900 and the
// free space for the floating panel is on its right.
export function mockWideScreen() {
  Object.defineProperty(window, 'innerWidth', {
    configurable: true,
    writable: true,
    value: 1920,
  })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    x: 0,
    y: 0,
    left: 0,
    top: 0,
    right: 900,
    bottom: 900,
    width: 900,
    height: 900,
    toJSON: () => ({}),
  } as DOMRect)
}
