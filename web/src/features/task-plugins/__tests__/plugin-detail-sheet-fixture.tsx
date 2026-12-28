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
import { afterEach } from 'vitest'

import { PluginDetailSheet } from '../components/plugin-detail-sheet'
import type {
  TaskPluginDetail,
  TaskPluginListItem,
  TaskPluginMeta,
} from '../types'

const queryClients: QueryClient[] = []

function makeItem(): TaskPluginListItem {
  return {
    meta: {
      apiVersion: 1,
      key: 'kling',
      name: 'Kling',
      version: '1.2.3',
      author: { name: 'acme' },
      models: ['kling-v1'],
      fetchMode: 'per_task',
    },
    source: 'factory',
    enabled: true,
    active: true,
    source_hash: '',
    remark: '',
    runtime_status: 'registered',
    channel_count: 0,
    in_flight_count: 0,
  }
}

export function renderSheet(metaOverrides: Partial<TaskPluginMeta>) {
  const item = makeItem()
  const detail: TaskPluginDetail = {
    meta: { ...item.meta, ...metaOverrides },
    source: '',
    layer: 'factory',
  }
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: Number.POSITIVE_INFINITY },
    },
  })
  queryClient.setQueryData(['task-plugin', item.meta.key], detail)
  queryClient.setQueryData(['task-plugin-versions', item.meta.key], [])
  queryClients.push(queryClient)
  const view = render(
    <QueryClientProvider client={queryClient}>
      <PluginDetailSheet plugin={item} onOpenChange={() => undefined} />
    </QueryClientProvider>
  )
  return { ...view, queryClient, item, detail }
}

/**
 * The endpoint row that renders `path`, i.e. the list item holding both the
 * method badge and the path. Annotations such as the supported request forms
 * belong to a specific endpoint, so ownership is asserted through this row
 * rather than through document-wide presence.
 */
export function endpointRow(path: string): HTMLElement {
  const row = screen.getByText(path).closest('li')
  if (!row) throw new Error(`no endpoint row for ${path}`)
  return row
}

afterEach(() => {
  for (const queryClient of queryClients) queryClient.clear()
  queryClients.length = 0
})
