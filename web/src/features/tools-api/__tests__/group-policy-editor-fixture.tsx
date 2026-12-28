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
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render } from '@testing-library/react'
import type { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { beforeEach, vi } from 'vitest'

import { api } from '@/lib/api'

import { ToolsApiContent } from '..'

export const policiesPath = '/api/tools-api/group-policies'
export const version = 'fixture-version'
export const toolsSearch = '/v1/tools/search'
export const toolsFetch = '/v1/tools/fetch'

export function renderToolsApi(i18n?: ReturnType<typeof createInstance>) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  const router = createRouter({
    routeTree: createRootRoute({ component: ToolsApiContent }),
    history: createMemoryHistory(),
  })
  const app = (
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  render(i18n ? <I18nextProvider i18n={i18n}>{app}</I18nextProvider> : app)
}

export function mockOptions(policies: string, groups = ['default', 'premium']) {
  return vi.spyOn(api, 'get').mockImplementation(async (path) => {
    if (path === '/api/group/') return { data: { success: true, data: groups } }
    if (path === policiesPath) {
      return {
        data: { success: true, data: { version, value: policies } },
      }
    }
    throw new Error(`Unexpected GET ${path}`)
  })
}

beforeEach(() => {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
})
