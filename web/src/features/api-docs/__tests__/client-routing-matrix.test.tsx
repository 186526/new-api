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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { ClientRoutingMatrix } from '../components/client-routing-matrix'
import { CLIENT_ROUTES, clientRouteAnchor } from '../constants'

/** The matrix beside one empty section per protocol, standing in for the page. */
function renderMatrix() {
  const root = createRootRoute()
  const docs = createRoute({
    getParentRoute: () => root,
    path: '/docs',
    component: () => (
      <>
        <ClientRoutingMatrix />
        {CLIENT_ROUTES.map((route) => (
          <section
            key={route.id}
            id={clientRouteAnchor(route)}
            tabIndex={-1}
            aria-label={`Section ${route.id}`}
          />
        ))}
      </>
    ),
  })
  const router = createRouter({
    routeTree: root.addChildren([docs]),
    history: createMemoryHistory({ initialEntries: ['/docs'] }),
  })
  render(<RouterProvider router={router} />)
}

it('lists one row per client and names the header each one sends', async () => {
  renderMatrix()

  const table = await screen.findByRole('table')
  const rows = within(table).getAllByRole('row').slice(1)
  expect(rows).toHaveLength(CLIENT_ROUTES.length)

  const headers = rows.map(
    (row) => within(row).getAllByRole('cell')[3].textContent
  )
  expect(headers).toEqual(
    expect.arrayContaining([
      'Authorization: Bearer',
      'x-api-key',
      'x-goog-api-key',
    ])
  )
})

it('scrolls to the protocol section of the row the reader clicks', async () => {
  const scrollIntoView = vi
    .spyOn(HTMLElement.prototype, 'scrollIntoView')
    .mockImplementation(() => undefined)
  const user = userEvent.setup()
  renderMatrix()

  const link = await screen.findByRole('link', { name: 'IDE and agent tools' })
  const mcp = CLIENT_ROUTES.find((route) => route.id === 'mcp')
  if (!mcp) throw new Error('no MCP route')
  await user.click(link)

  const target = document.querySelector(`#${clientRouteAnchor(mcp)}`)
  expect(scrollIntoView.mock.contexts).toContain(target)
  expect(scrollIntoView).toHaveBeenCalledWith(
    expect.objectContaining({ block: 'start' })
  )
})

it('points each row at the hash of the protocol it speaks', async () => {
  renderMatrix()

  const table = await screen.findByRole('table')
  const links = within(table).getAllByRole('link') as HTMLAnchorElement[]
  expect(links.map((link) => new URL(link.href).hash)).toEqual(
    CLIENT_ROUTES.map((route) => `#${clientRouteAnchor(route)}`)
  )
})

it('keeps the protocol and header cells in the monospace face the table would strip', async () => {
  renderMatrix()

  const table = await screen.findByRole('table')
  const row = within(table).getAllByRole('row')[1]
  const cells = within(row).getAllByRole('cell')
  // `table.tsx` forces every child of a cell to inherit the cell's font family
  // through a `[&_:is(th,td)_*]` rule, so only an `!important` utility wins.
  expect(cells[1].querySelector('span')).toHaveClass('font-mono!', 'text-xs!')
  expect(cells[3].querySelector('code')).toHaveClass('font-mono!', 'text-xs!')
})
