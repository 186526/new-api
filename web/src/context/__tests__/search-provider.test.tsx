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
import {
  getCoreRowModel,
  useReactTable,
  type ColumnFiltersState,
} from '@tanstack/react-table'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect, useState } from 'react'
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'

import { CommandMenu } from '@/components/command-menu'
import { DataTableFacetedFilter } from '@/components/data-table/toolbar/faceted-filter'
import { SearchProvider, useSearch } from '@/context/search-provider'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

const SHORTCUTS = [
  ['Meta', '{Meta>}k{/Meta}'],
  ['Control', '{Control>}k{/Control}'],
] as const

type User = ReturnType<typeof userEvent.setup>
type Shortcut = (typeof SHORTCUTS)[number][1]

// jsdom lacks the Web Animations API the panel's scroll area waits on.
const getAnimationsDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'getAnimations'
)

beforeAll(() => {
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
})

afterAll(() => {
  if (getAnimationsDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'getAnimations',
      getAnimationsDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
  }
})

afterEach(() => {
  useAuthStore.setState(useAuthStore.getInitialState(), true)
  window.localStorage.clear()
})

function DashboardPanelState() {
  const { open } = useSearch()
  return (
    <output aria-label='Dashboard search'>{open ? 'open' : 'closed'}</output>
  )
}

/**
 * Answers Cmd/Ctrl+K before the provider does. A child's effect runs before its
 * parent's, which is the order the docs palette registers in when the two are
 * mounted together. It claims the key from outside any field, so the claim is
 * not confused with a command input's own cancel.
 */
function ClaimShortcut() {
  useEffect(() => {
    const claim = (event: KeyboardEvent) => {
      if (event.key === 'k' && (event.metaKey || event.ctrlKey)) {
        event.preventDefault()
      }
    }
    document.addEventListener('keydown', claim)
    return () => document.removeEventListener('keydown', claim)
  }, [])
  return null
}

/**
 * The dashboard's own panel, mounted the way the signed-in layout mounts it, so
 * keypresses meet the real command input and the real command root.
 */
async function renderDashboardSearch() {
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'alice', role: ROLE.ADMIN })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], { SidebarModulesAdmin: '' })
  const router = createRouter({
    routeTree: createRootRoute({
      component: () => (
        <SearchProvider>
          <CommandMenu />
        </SearchProvider>
      ),
    }),
    history: createMemoryHistory({ initialEntries: ['/dashboard/overview'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

function commandList(scope: ParentNode = document) {
  const list = scope.querySelector('[cmdk-list]')
  if (!(list instanceof HTMLElement)) {
    throw new Error('the command widget is not on screen')
  }
  return list
}

/**
 * The frame the panel's command widget sits in. Clicking the panel off its
 * widget puts focus on this frame rather than inside the widget, so a keypress
 * here never reaches the command root.
 */
function commandFrame() {
  const frame = document.querySelector('[data-slot="dialog-content"]')
  if (!(frame instanceof HTMLElement)) {
    throw new Error('the panel frame is not on screen')
  }
  return frame
}

async function closeDashboardSearch() {
  await waitFor(() =>
    expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
  )
}

const rows = [{ status: 'enabled' }]

/** A table toolbar's column filter: a command widget inside a popover. */
function FacetedFilterFixture() {
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const table = useReactTable({
    data: rows,
    columns: [{ accessorKey: 'status' }],
    getCoreRowModel: getCoreRowModel(),
    state: { columnFilters },
    onColumnFiltersChange: setColumnFilters,
  })
  return (
    <SearchProvider>
      <DataTableFacetedFilter
        column={table.getColumn('status')}
        title='Status'
        options={[{ value: 'enabled', label: 'Enabled' }]}
      />
      <DashboardPanelState />
    </SearchProvider>
  )
}

/**
 * The states the shortcut has to answer from. Each one arranges the page and
 * leaves the keypress to the table; what the keypress must leave on screen is
 * the assertion.
 */
const STATES: Array<{
  name: string
  arrange: (user: User, shortcut: Shortcut) => Promise<void>
  assert: () => Promise<void>
}> = [
  {
    name: 'opens from anywhere on the page while its panel is closed',
    arrange: async () => {
      await renderDashboardSearch()
    },
    assert: async () => {
      expect(await screen.findByRole('combobox')).toBeInTheDocument()
    },
  },
  {
    name: 'closes from its own input while the panel is open',
    arrange: async (user, shortcut) => {
      await renderDashboardSearch()
      await user.keyboard(shortcut)
      expect(await screen.findByRole('combobox')).toHaveFocus()
    },
    assert: closeDashboardSearch,
  },
  {
    name: 'closes from the list it focuses when the panel is clicked off its input',
    arrange: async (user, shortcut) => {
      await renderDashboardSearch()
      await user.keyboard(shortcut)
      await screen.findByRole('combobox')

      // Clicking the list rather than an item moves focus out of the input and
      // onto the list, which is the state the shortcut used to be refused in.
      const list = commandList()
      await user.click(list)
      expect(list).toHaveFocus()
    },
    assert: closeDashboardSearch,
  },
  {
    name: 'closes from the frame around its command widget while the panel is open',
    arrange: async (user, shortcut) => {
      await renderDashboardSearch()
      await user.keyboard(shortcut)
      await screen.findByRole('combobox')

      // The frame holds focus whenever the panel is clicked off its widget, and
      // it sits outside the command root, so the keypress never reaches cmdk:
      // the panel has to answer it from outside its own widget.
      await user.click(commandFrame())
      expect(commandFrame()).toHaveFocus()
    },
    assert: closeDashboardSearch,
  },
  {
    name: 'opens the dashboard search from a table filter that keeps its popover',
    arrange: async (user) => {
      render(<FacetedFilterFixture />)
      await user.click(screen.getByRole('button', { name: 'Status' }))
      const popover = await screen.findByRole('dialog')

      // Choosing an option leaves the popover up with the option list focused,
      // which is the state the shortcut gave no answer at all in.
      await user.click(within(popover).getByRole('option'))
      expect(popover).toBeInTheDocument()
      expect(commandList(popover)).toHaveFocus()
      expect(screen.getByLabelText('Dashboard search')).toHaveTextContent(
        'closed'
      )
    },
    assert: async () => {
      await waitFor(() =>
        expect(screen.getByLabelText('Dashboard search')).toHaveTextContent(
          'open'
        )
      )
    },
  },
]

const CASES = STATES.flatMap((state) =>
  SHORTCUTS.map(([modifier, shortcut]) => ({
    label: `${state.name} on ${modifier}+K`,
    state,
    shortcut,
  }))
)

describe('SearchProvider shortcut', () => {
  it.each(CASES)('$label', async ({ state, shortcut }) => {
    const user = userEvent.setup()
    await state.arrange(user, shortcut)

    await user.keyboard(shortcut)

    await state.assert()
  })

  it.each(SHORTCUTS)(
    'stays closed on %s+K that another panel already answered',
    async (_name, shortcut) => {
      const user = userEvent.setup()
      render(
        <SearchProvider>
          <ClaimShortcut />
          <DashboardPanelState />
        </SearchProvider>
      )
      const state = screen.getByLabelText('Dashboard search')

      await user.keyboard(shortcut)

      // One keypress must not open two panels: whoever answered first keeps it.
      expect(state).toHaveTextContent('closed')
    }
  )

  it('opens from anywhere while its panel is closed under Caps Lock', async () => {
    const user = userEvent.setup()
    await renderDashboardSearch()

    // Caps Lock reports the letter as typed, and the panel must answer the
    // shortcut whichever case it arrives in.
    await user.keyboard('{Control>}K{/Control}')

    expect(await screen.findByRole('combobox')).toBeInTheDocument()
  })
})
