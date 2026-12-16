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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render } from '@testing-library/react'

import { QuickStart } from '../components/quick-start'

type QuickStartFixtureProps = {
  baseUrl: string
  modelsByProtocol?: Record<string, string>
}

/**
 * The quick start on `/docs` beside a `/keys` route, so its key link resolves
 * as the in-app link the page renders instead of a full page load.
 */
export async function renderQuickStart(props: QuickStartFixtureProps) {
  const root = createRootRoute()
  const docs = createRoute({
    getParentRoute: () => root,
    path: '/docs',
    component: () => <QuickStart {...props} />,
  })
  const keys = createRoute({
    getParentRoute: () => root,
    path: '/keys',
    component: () => <p>Keys page</p>,
  })
  const router = createRouter({
    routeTree: root.addChildren([docs, keys]),
    history: createMemoryHistory({ initialEntries: ['/docs'] }),
  })
  await router.load()
  render(<RouterProvider router={router} />)
  return { router }
}
