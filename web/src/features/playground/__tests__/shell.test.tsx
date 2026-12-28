import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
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
// @vitest-environment jsdom
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { playgroundSearchSchema } from '../lib/search-schema'

// The shell's contract is that every panel stays mounted across a mode switch.
// The panels themselves have their own suites, so each one here counts its
// mounts and touches no network.
const mounts = { tools: 0, systemone: 0 }

vi.mock('@/features/playground/components/replay/replay-workbench', () => ({
  ReplayWorkbench: ({ snapshotId }: { snapshotId?: string }) => (
    <p>replay panel {snapshotId}</p>
  ),
}))

vi.mock('@/features/playground/components/chat/playground-chat', () => ({
  PlaygroundChat: () => <p>chat panel</p>,
}))
vi.mock('@/features/playground/components/playground-tools', () => ({
  PlaygroundTools: (props: { group: string; endpoint: string }) => {
    useEffect(() => {
      mounts.tools += 1
      return () => {
        mounts.tools -= 1
      }
    }, [])
    return (
      <p>
        tools panel {props.group} {props.endpoint}
      </p>
    )
  },
}))
vi.mock('@/features/playground/components/playground-systemone', () => ({
  PlaygroundSystemOne: (props: { group?: string }) => {
    useEffect(() => {
      mounts.systemone += 1
      return () => {
        mounts.systemone -= 1
      }
    }, [])
    return <p>systemone panel {props.group}</p>
  },
}))
vi.mock('@/features/playground/hooks', () => ({
  usePlaygroundState: () => ({
    config: { group: 'trial', model: 'example-model' },
    parameterEnabled: {},
    messages: [],
    isLoadingMessages: false,
    models: [],
    groups: [],
    updateMessages: vi.fn(),
    setModels: vi.fn(),
    setGroups: vi.fn(),
    updateConfig: vi.fn(),
    updateParameterEnabled: vi.fn(),
    clearMessages: vi.fn(),
  }),
  useChatHandler: () => ({
    sendChat: vi.fn(),
    stopGeneration: vi.fn(),
    isGenerating: false,
  }),
  usePlaygroundConversation: () => ({
    editingMessageKey: undefined,
    handleSendMessage: vi.fn(),
    handleRegenerateMessage: vi.fn(),
    handleEditMessage: vi.fn(),
    handleEditOpenChange: vi.fn(),
    applyEdit: vi.fn(),
    handleDeleteMessage: vi.fn(),
  }),
  usePlaygroundOptions: () => ({ isLoadingModels: false }),
}))

const { Playground } = await import('..')

function renderShell(search = '') {
  const root = createRootRoute()
  // `getRouteApi('/_authenticated/playground/')` inside the shell resolves by
  // route id, so the harness mirrors the file tree: a `_authenticated` layout,
  // a `playground` route, and the index route the id ends with a slash for.
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const playground = createRoute({
    getParentRoute: () => authenticated,
    path: 'playground',
  })
  const playgroundIndex = createRoute({
    getParentRoute: () => playground,
    path: '/',
    validateSearch: playgroundSearchSchema,
    component: () => <Playground />,
  })
  const router = createRouter({
    routeTree: root.addChildren([
      authenticated.addChildren([playground.addChildren([playgroundIndex])]),
    ]),
    history: createMemoryHistory({
      initialEntries: [search ? `/playground?${search}` : '/playground'],
    }),
  })
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}

beforeEach(() => {
  mounts.tools = 0
  mounts.systemone = 0
  useAuthStore.setState({
    auth: {
      ...useAuthStore.getState().auth,
      user: { id: 7, username: 'tester', role: 1 },
    },
  })
})

describe('Playground shell', () => {
  it('keeps an imported snapshot mounted for admins when switching modes', async () => {
    useAuthStore.setState({
      auth: {
        ...useAuthStore.getState().auth,
        user: { id: 9, username: 'tester', role: 10 },
      },
    })
    const user = userEvent.setup()
    renderShell('mode=replay&replay_id=abc')
    const replay = await screen.findByText('replay panel abc')
    expect(replay).toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Tools' }))
    expect(replay).toBeInTheDocument()
    expect(replay).not.toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Replay' }))
    expect(replay).toBeVisible()
  })
  it('keeps replay links out of the workbench for ordinary users', async () => {
    renderShell('mode=replay&replay_id=abc')
    expect(await screen.findByText('chat panel')).toBeVisible()
    expect(screen.queryByRole('tab', { name: 'Replay' })).toBeNull()
  })
  it('keeps tabs scrollable and groups chat actions in the input', async () => {
    renderShell()
    expect(await screen.findByRole('tablist')).toHaveClass(
      'no-scrollbar',
      'overflow-x-auto'
    )
    for (const name of ['Model fingerprint', 'Temporary hook']) {
      const action = screen.getByRole('button', { name })
      expect(action.closest('form')).toBeTruthy()
      expect(action.querySelector('svg')).toBeTruthy()
      expect(action).toHaveAttribute('type', 'button')
    }
  })
  it('renders the three mode triggers', async () => {
    renderShell()

    expect(await screen.findByRole('tab', { name: 'Chat' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'Tools' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: 'System One' })).toBeInTheDocument()
  })

  it('mounts the Tools and System One panels once while the chat tab is shown', async () => {
    renderShell()

    const toolsPanel = await screen.findByText(/tools panel/)
    expect(toolsPanel).not.toBeVisible()
    expect(screen.getByText(/systemone panel/)).not.toBeVisible()
    expect(mounts.tools).toBe(1)
    expect(mounts.systemone).toBe(1)
  })

  it('keeps the panels mounted across a switch away and back', async () => {
    const user = userEvent.setup()
    renderShell()

    await user.click(await screen.findByRole('tab', { name: 'Tools' }))
    expect(screen.getByText(/tools panel/)).toBeVisible()

    await user.click(screen.getByRole('tab', { name: 'System One' }))
    expect(screen.getByText(/systemone panel/)).toBeVisible()

    await user.click(screen.getByRole('tab', { name: 'Chat' }))
    expect(screen.getByText(/tools panel/)).not.toBeVisible()

    await user.click(screen.getByRole('tab', { name: 'Tools' }))
    expect(screen.getByText(/tools panel/)).toBeVisible()
    expect(mounts.tools).toBe(1)
    expect(mounts.systemone).toBe(1)
  })

  it('passes the group and endpoint from the URL to the Tools panel', async () => {
    renderShell('mode=tools&group=trial&endpoint=%2Fv1%2Ftools%2Fsearch')

    expect(
      await screen.findByText('tools panel trial tools/search')
    ).toBeInTheDocument()
  })

  it('opens the panel a deep link names', async () => {
    renderShell('mode=systemone&group=trial')

    expect(await screen.findByText('systemone panel trial')).toBeVisible()
  })
})
