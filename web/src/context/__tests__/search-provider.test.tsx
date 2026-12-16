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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'

import { CommandMenu } from '@/components/command-menu'
import { SearchProvider, useSearch } from '@/context/search-provider'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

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

const SHORTCUTS = [
  ['Meta', '{Meta>}k{/Meta}'],
  ['Control', '{Control>}k{/Control}'],
] as const

/**
 * The dashboard's own panel, mounted the way the signed-in layout mounts it, so
 * the keypresses meet the real command input rather than a stand-in.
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
 * mounted together.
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

async function renderProviderWith(children: React.ReactNode) {
  render(<SearchProvider>{children}</SearchProvider>)
}

describe('SearchProvider shortcut', () => {
  it.each(SHORTCUTS)(
    'opens with %s+K and closes with it again from its own field',
    async (_name, shortcut) => {
      const user = userEvent.setup()
      await renderDashboardSearch()

      await user.keyboard(shortcut)
      expect(await screen.findByRole('combobox')).toHaveFocus()

      // The second keypress lands inside the panel, whose command input
      // cancels Ctrl+K itself; the panel must still treat that as its own.
      await user.keyboard(shortcut)
      await waitFor(() =>
        expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
      )
    }
  )

  it.each(SHORTCUTS)(
    'stays closed when %s+K was already answered by another panel',
    async (_name, shortcut) => {
      const user = userEvent.setup()
      await renderProviderWith(
        <>
          <ClaimShortcut />
          <DashboardPanelState />
        </>
      )
      const state = screen.getByLabelText('Dashboard search')
      expect(state).toHaveTextContent('closed')

      await user.keyboard(shortcut)

      // One keypress must not open two panels: the panel that answered first
      // keeps it.
      expect(state).toHaveTextContent('closed')
    }
  )

  it('does not answer Ctrl+K twice when its own panel is closed', async () => {
    const user = userEvent.setup()
    await renderProviderWith(<DashboardPanelState />)
    const state = screen.getByLabelText('Dashboard search')

    await user.keyboard('{Control>}k{/Control}')
    expect(state).toHaveTextContent('open')

    await user.keyboard('{Control>}k{/Control}')
    expect(state).toHaveTextContent('closed')
  })
})
