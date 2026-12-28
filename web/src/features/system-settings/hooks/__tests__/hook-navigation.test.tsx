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
import { act, cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { Route as HookSection } from '@/routes/_authenticated/system-settings/hooks/$section'
import { Route as HookIndex } from '@/routes/_authenticated/system-settings/hooks/index'

import { HookSettings } from '..'

type SectionGuard = (context: { params: { section: string } }) => void

async function renderHooks(path: string) {
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data: [] } })
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const routes = [
    createRoute({
      getParentRoute: () => authenticated,
      path: '/system-settings/hooks/',
      beforeLoad: HookIndex.options.beforeLoad as () => void,
    }),
    createRoute({
      getParentRoute: () => authenticated,
      path: '/system-settings/hooks/$section',
      beforeLoad: HookSection.options.beforeLoad as SectionGuard,
      component: HookSettings,
    }),
  ]
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren(routes)]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  render(
    <QueryClientProvider client={new QueryClient()}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await act(() => router.load())
  return router
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it.each(['/system-settings/hooks', '/system-settings/hooks/unknown'])(
  'opens User Hook settings from %s',
  async (path) => {
    const router = await renderHooks(path)
    expect(router.state.location.pathname).toBe(
      '/system-settings/hooks/user-hooks'
    )
    expect(
      await screen.findByRole('switch', { name: 'Enable User Hook' })
    ).toBeVisible()
  }
)

it('keeps the scripts bookmark and links both settings pages without a sidebar', async () => {
  const user = userEvent.setup()
  await renderHooks('/system-settings/hooks/scripts')
  expect(await screen.findByRole('button', { name: 'Add rule' })).toBeVisible()
  await user.click(screen.getByRole('link', { name: 'User Hook' }))
  expect(
    await screen.findByRole('switch', { name: 'Enable User Hook' })
  ).toBeVisible()
  await user.click(screen.getByRole('link', { name: 'Hook scripts' }))
  expect(await screen.findByRole('button', { name: 'Add rule' })).toBeVisible()
})
