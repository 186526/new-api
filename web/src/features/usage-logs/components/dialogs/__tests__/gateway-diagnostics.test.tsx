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
  createRouter,
  RouterContextProvider,
} from '@tanstack/react-router'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'

import { GatewayDiagnostics } from '../gateway-diagnostics'

const other = {
  admin_info: {
    decision: {
      provider: 'typesafe',
      model: 'jev-latest',
      protocol: 'systemone',
      attempts: [{ diagnostics: [{ code: 'decision_messages_flattened' }] }],
    },
    replay_id: 'snap1',
    virtual_model: {
      name: 'coding-auto',
      model: 'coding-small',
      reason: 'simple',
      removed_pairs: 4,
    },
    cache_break: {
      input: { kind: 'tools_changed', path: '/tools/0', shared_blocks: 2 },
      output: { kind: 'unchanged', shared_blocks: 3 },
      cache_read_tokens: 0,
      key_changed: false,
      model_changed: false,
      channel_changed: true,
      protocol_changed: false,
    },
  },
}
afterEach(cleanup)
it('keeps cache and replay diagnostics private even when a user log has admin metadata', () => {
  const { container } = render(
    <GatewayDiagnostics isAdmin={false} other={other} />
  )
  expect(container).toBeEmptyDOMElement()
})
it('links the admin to the snapshot by ID only and displays cache differences', () => {
  const router = createRouter({
    routeTree: createRootRoute(),
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  render(
    <RouterContextProvider router={router}>
      <GatewayDiagnostics isAdmin other={other} />
    </RouterContextProvider>
  )
  expect(screen.getByText(/decision_messages_flattened/)).toHaveTextContent(
    'jev-latest'
  )
  expect(screen.getByText('/tools/0')).toBeVisible()
  expect(screen.getByText('0')).toBeVisible()
  expect(screen.getByText('snap1')).toBeVisible()
  expect(screen.getByText('coding-auto')).toBeVisible()
  expect(screen.getByText('coding-small')).toBeVisible()
  expect(screen.getByText('Simple task')).toBeVisible()
  expect(screen.getByText('4')).toBeVisible()
  const link = screen.getByRole('link', { name: 'Import to Playground' })
  expect(link.getAttribute('href')).toBe(
    '/playground?mode=replay&replay_id=snap1'
  )
})
