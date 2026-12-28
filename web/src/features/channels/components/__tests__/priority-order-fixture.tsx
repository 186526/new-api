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
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, expect, vi } from 'vitest'

import { api, type ApiRequestConfig } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { CHANNEL_PRIORITY_GUIDE_KEYS } from '../../constants'
import type {
  PriorityMove,
  PriorityOrder,
} from '../../lib/channel-priority-order'
import type { Channel } from '../../types'
import { ChannelsPrimaryButtons } from '../channels-primary-buttons'
import { ChannelsProvider } from '../channels-provider'
import { ChannelsTable } from '../channels-table'

const initial: PriorityOrder = {
  revision: 'initial',
  items: [
    { id: 1, priority: 100 },
    { id: 2, priority: 80 },
    { id: 3, priority: 0 },
  ],
  changes: [],
}
const applied: PriorityOrder = {
  revision: 'applied',
  items: [
    { id: 1, priority: 100 },
    { id: 2, priority: 80 },
    { id: 3, priority: 90 },
  ],
  changes: [{ id: 3, previous: 0, priority: 90 }],
}
let current: PriorityOrder
export let requests: PriorityMove[]
export const priorityServer = { failSave: false }
const pointerMethods = [
  'setPointerCapture',
  'releasePointerCapture',
  'hasPointerCapture',
] as const
const originalPointerMethods = pointerMethods.map(
  (name) =>
    [
      name,
      Object.getOwnPropertyDescriptor(HTMLElement.prototype, name),
    ] as const
)
afterEach(() => {
  vi.unstubAllGlobals()
  for (const [name, descriptor] of originalPointerMethods) {
    if (descriptor) {
      Object.defineProperty(HTMLElement.prototype, name, descriptor)
    } else Reflect.deleteProperty(HTMLElement.prototype, name)
  }
  localStorage.clear()
})

function channel(item: { id: number; priority: number | null }): Channel {
  return {
    id: item.id,
    priority: item.priority,
    name: `Channel ${item.id}`,
    type: 1,
    status: 1,
    group: 'default',
    models: 'test-model',
    weight: 10,
    balance: 0,
    response_time: 0,
    test_time: 0,
    channel_info: {},
  } as Channel
}

async function priorityResponse(url: string, config?: ApiRequestConfig) {
  if (url === '/api/channel/priority/order') {
    return { data: { success: true, data: current } }
  }
  if (url === '/api/channel' || url === '/api/channel/search') {
    const field = config?.params?.sort_by ?? 'priority'
    const desc = config?.params?.sort_order !== 'asc'
    const items = current.items
      .map(channel)
      .sort(
        (left, right) =>
          ((Number(left[field as keyof Channel]) || 0) -
            (Number(right[field as keyof Channel]) || 0)) *
            (desc ? -1 : 1) || right.id - left.id
      )
    return {
      data: {
        success: true,
        data: { items, total: 3, type_counts: { 1: 3 } },
      },
    }
  }
  if (url === '/api/group/') {
    return { data: { success: true, data: ['default'] } }
  }
  return { data: { success: true, data: [] } }
}

async function moveResponse(url: string, body?: unknown) {
  if (url !== '/api/channel/priority/reorder') {
    return { data: { success: true } }
  }
  const move = body as PriorityMove
  requests.push(move)
  if (priorityServer.failSave && !move.preview) {
    return {
      data: {
        success: false,
        message: 'Channel priorities changed. Refresh and try again.',
      },
    }
  }
  const joined: PriorityOrder = {
    revision: 'joined',
    items: [
      { id: 1, priority: 100 },
      { id: 2, priority: 80 },
      { id: 3, priority: 80 },
    ],
    changes: [{ id: 3, previous: 0, priority: 80 }],
  }
  let result = applied
  if (move.restore) result = initial
  else if (move.position === 'same') result = joined
  if (!move.preview) current = result
  return { data: { success: true, data: result } }
}

beforeEach(() => {
  current = initial
  requests = []
  priorityServer.failSave = false
  localStorage.clear()
  for (const key of Object.values(CHANNEL_PRIORITY_GUIDE_KEYS)) {
    localStorage.setItem(key, 'seen')
  }
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'test',
    display_name: 'Test',
    role: 100,
    group: 'default',
  })
  vi.spyOn(api, 'get').mockImplementation(priorityResponse)
  vi.spyOn(api, 'post').mockImplementation(moveResponse)
})

export async function mount(view: 'table' | 'card' = 'card', enabled = true) {
  localStorage.setItem('channels:view-mode', view)
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const channels = createRoute({
    getParentRoute: () => authenticated,
    path: '/channels/',
    validateSearch: (search) => ({ page: 1, pageSize: 10, ...search }),
    component: () => (
      <ChannelsProvider>
        <header>
          <ChannelsPrimaryButtons />
        </header>
        <ChannelsTable />
      </ChannelsProvider>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren([channels])]),
    history: createMemoryHistory({ initialEntries: ['/channels/'] }),
  })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('button', { name: 'Drag mode' })
  if (enabled) {
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Drag mode' })).toBeEnabled()
    )
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'Drag mode' }))
    await screen.findByRole('button', { name: 'Reorder channel 3' })
  }
  return { client, router }
}

export function orderInView() {
  return [...document.querySelectorAll<HTMLElement>('[data-sortable-id]')].map(
    (element) => element.dataset.sortableId
  )
}
