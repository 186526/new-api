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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { ApiDocs } from '..'
import { renderQuickStart } from './quick-start-fixture'

type DocsRenderOptions = { hash?: string }

function renderDocs(options: DocsRenderOptions = {}) {
  const queryClient = new QueryClient()
  queryClient.setQueryData(['status'], {
    server_address: 'https://gateway.example.com',
  })
  queryClient.setQueryData(['notice'], { success: true, data: '' })
  const root = createRootRoute()
  const docs = createRoute({
    getParentRoute: () => root,
    path: '/docs',
    component: ApiDocs,
  })
  const router = createRouter({
    routeTree: root.addChildren([docs]),
    history: createMemoryHistory({
      initialEntries: [options.hash ? `/docs#${options.hash}` : '/docs'],
    }),
  })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return { router }
}

function protocolAnchors(directory: HTMLElement) {
  return within(directory)
    .getAllByRole('link')
    .map((link) => new URL((link as HTMLAnchorElement).href).hash)
    .filter((anchor) => anchor !== '')
}

it('keeps the protocol directory in document order and targets the existing section anchors', async () => {
  const user = userEvent.setup()
  renderDocs({ hash: 'gemini' })

  const main = await screen.findByRole('main')
  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  expect(directory).toHaveClass('lg:sticky')
  expect(directory.parentElement).toHaveClass(
    'grid-cols-1',
    'lg:grid-cols-[13rem_minmax(0,1fr)]'
  )
  expect(protocolAnchors(directory)).toEqual([
    '#openai-chat',
    '#openai-responses',
    '#anthropic',
    '#gemini',
    '#systemone',
    '#moonshot-service',
    '#deepseek-tools',
    '#files-batches',
    '#mcp',
  ])
  const gemini = within(directory).getByRole('link', { name: /gemini/i })
  const target = within(main).getByRole('region', { name: /gemini/i })
  expect(gemini).toHaveAttribute('aria-current', 'location')
  expect(target).toHaveAttribute('id', 'gemini')
  expect(target).toHaveClass('scroll-mt-24')
  expect(
    directory.compareDocumentPosition(target) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  await user.click(gemini)
  expect(target).toHaveFocus()
  expect(screen.getByRole('contentinfo')).toBeInTheDocument()

  const mcpLink = within(directory).getByRole('link', { name: 'MCP Server' })
  const mcpSection = within(main).getByRole('region', { name: 'MCP Server' })
  await user.click(mcpLink)
  expect(mcpSection).toHaveFocus()
  expect(
    within(mcpSection).queryByText('Example model')
  ).not.toBeInTheDocument()
})

it('gives the sidebar the column width its search trigger needs', async () => {
  renderDocs()

  const main = await screen.findByRole('main')
  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  // A 12rem column leaves the trigger's label 93px, and "Search the docs" needs
  // 101px, so the label ellipsized at every width from lg up. 13rem leaves
  // 109px, which the label fills without truncating in English and zh-TW.
  expect(directory.parentElement).toHaveClass(
    'lg:grid-cols-[13rem_minmax(0,1fr)]'
  )
  const trigger = within(directory).getByRole('button', {
    name: 'Search the docs',
  })
  // Shrinking is what lets the label absorb the leftover space: without it the
  // Button base class's `shrink-0` keeps the intrinsic width and the grid
  // column overflows instead of the label fitting.
  expect(trigger).toHaveClass('w-full', 'min-w-0', 'shrink')
  expect(within(trigger).getByText('Search the docs')).toHaveClass(
    'min-w-0',
    'flex-1',
    'truncate'
  )
})

it('nests each protocol under its group and each endpoint under its protocol', async () => {
  renderDocs()

  const main = await screen.findByRole('main')
  const level = (heading: HTMLElement) =>
    Number(heading.tagName.replace('H', ''))
  const sampleProtocol = new Map([
    ['Model protocols', 'OpenAI Chat Completions'],
    ['Gateway and search tools', 'System One'],
    ['Protocol services', 'MCP Server'],
  ])

  const groups = within(main)
    .getAllByRole('heading')
    .filter((heading) => heading.id.endsWith('-group-heading'))
  expect(groups.map((heading) => heading.textContent)).toEqual([
    'Model protocols',
    'Gateway and search tools',
    'Protocol services',
  ])

  for (const group of groups) {
    const protocolName = sampleProtocol.get(group.textContent ?? '')
    if (!protocolName) throw new Error(`no sample protocol for ${group.id}`)
    const protocol = within(main).getByRole('heading', { name: protocolName })
    expect(level(protocol)).toBeGreaterThan(level(group))
  }

  const chat = within(main).getByRole('region', {
    name: 'OpenAI Chat Completions',
  })
  const chatHeading = within(chat).getByRole('heading', {
    name: 'OpenAI Chat Completions',
  })
  const endpoint = within(chat).getByRole('heading', {
    name: 'POST /v1/chat/completions',
  })
  expect(level(endpoint)).toBeGreaterThan(level(chatHeading))

  const moonshot = within(main).getByRole('region', {
    name: 'Moonshot Service',
  })
  const clientConfig = within(moonshot).getByRole('heading', {
    name: 'Kimi Code',
  })
  expect(level(clientConfig)).toBeGreaterThan(
    level(within(moonshot).getByRole('heading', { name: 'Moonshot Service' }))
  )

  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  expect(protocolAnchors(directory)).toHaveLength(9)
  expect(
    within(directory).getByText('Gateway and search tools')
  ).toBeInTheDocument()
})

it('keeps only the protocols of the group the reader filters to', async () => {
  const user = userEvent.setup()
  renderDocs()

  const main = await screen.findByRole('main')
  await user.click(screen.getByRole('button', { name: /Tool endpoints/ }))

  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  expect(protocolAnchors(directory)).toEqual([
    '#systemone',
    '#moonshot-service',
    '#deepseek-tools',
  ])
  expect(
    within(main).queryByRole('region', { name: /Anthropic Messages/ })
  ).not.toBeInTheDocument()
  expect(within(main).queryByRole('heading', { name: 'Model protocols' })).toBe(
    null
  )
})

it('keeps the filter when the reader clicks a protocol the filter shows', async () => {
  const user = userEvent.setup()
  const { router } = renderDocs()

  const main = await screen.findByRole('main')
  await user.click(screen.getByRole('button', { name: /^Model protocols/ }))

  await act(() => router.navigate({ to: '/docs', hash: 'anthropic' }))

  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  expect(protocolAnchors(directory)).toHaveLength(4)
  expect(
    screen.getByRole('button', { name: /^Model protocols/ })
  ).toHaveAttribute('aria-pressed', 'true')
  expect(screen.getByRole('button', { name: /All protocols/ })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
})

it('resets the filter and scrolls to a protocol named by the URL anchor', async () => {
  const scrollIntoView = vi
    .spyOn(HTMLElement.prototype, 'scrollIntoView')
    .mockImplementation(() => undefined)
  const user = userEvent.setup()
  const { router } = renderDocs()

  const main = await screen.findByRole('main')
  await user.click(screen.getByRole('button', { name: /Tool endpoints/ }))
  expect(
    within(main).queryByRole('region', { name: 'MCP Server' })
  ).not.toBeInTheDocument()

  await act(() => router.navigate({ to: '/docs', hash: 'mcp' }))

  const mcp = await within(main).findByRole('region', { name: 'MCP Server' })
  await waitFor(() => expect(scrollIntoView.mock.contexts).toContain(mcp))
  expect(screen.getByRole('button', { name: /All protocols/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
})

it('resets the filter when the anchor names a protocol the filter hides', async () => {
  const scrollIntoView = vi
    .spyOn(HTMLElement.prototype, 'scrollIntoView')
    .mockImplementation(() => undefined)
  const user = userEvent.setup()
  const { router } = renderDocs()

  const main = await screen.findByRole('main')
  await user.click(screen.getByRole('button', { name: /^Protocol services/ }))
  expect(
    within(main).queryByRole('region', { name: 'OpenAI Chat Completions' })
  ).not.toBeInTheDocument()

  await act(() => router.navigate({ to: '/docs', hash: 'openai-chat' }))

  const chat = await within(main).findByRole('region', {
    name: 'OpenAI Chat Completions',
  })
  await waitFor(() => expect(scrollIntoView.mock.contexts).toContain(chat))
  expect(screen.getByRole('button', { name: /All protocols/ })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
})

it('copies the whole first request even when a long gateway address needs horizontal scrolling', async () => {
  const user = userEvent.setup()
  const gateway = `https://gateway.example.com/${'long-segment-'.repeat(12)}gateway`
  await renderQuickStart({ baseUrl: gateway })

  const example = screen.getByRole('region', { name: 'cURL' })
  expect(example).toHaveAttribute('tabindex', '0')
  expect(example).toHaveClass('overflow-x-auto')
  expect(example).toHaveTextContent('/v1/chat/completions')

  await user.click(screen.getByRole('button', { name: 'Copy cURL request' }))

  await waitFor(async () =>
    expect(await navigator.clipboard.readText()).toBe(example.textContent ?? '')
  )
})

it('copies the connection check from the fallback block, not the quick start', async () => {
  const user = userEvent.setup()
  const gateway = 'https://gateway.example.com'
  await renderQuickStart({ baseUrl: gateway })

  const check = screen.getByRole('region', { name: 'Check the connection' })
  expect(check).toHaveTextContent(`curl ${gateway}/v1/models`)
  await user.click(
    screen.getByRole('button', { name: 'Copy connection check' })
  )

  const request = `curl ${gateway}/v1/models \\\n  -H "Authorization: Bearer $NEW_API_KEY"`
  await waitFor(async () =>
    expect(await navigator.clipboard.readText()).toBe(request)
  )
})

it('copies just the gateway address when the base URL copy control is activated', async () => {
  const user = userEvent.setup()
  const gateway = 'https://gateway.example.com'
  await renderQuickStart({ baseUrl: gateway })

  await user.tab()
  expect(screen.getByRole('button', { name: 'Copy base URL' })).toHaveFocus()
  await user.keyboard('{Enter}')

  await waitFor(async () =>
    expect(await navigator.clipboard.readText()).toBe(gateway)
  )
})

it('shows the Hook guide below the protocols and scrolls to it from the directory', async () => {
  const scrollIntoView = vi
    .spyOn(HTMLElement.prototype, 'scrollIntoView')
    .mockImplementation(() => undefined)
  const user = userEvent.setup()
  renderDocs()

  const main = await screen.findByRole('main')
  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  await user.click(
    within(directory).getByRole('button', { name: 'Hook script guide' })
  )

  const guide = await within(main).findByRole('heading', {
    level: 2,
    name: 'Gateway Hook guide',
  })
  await waitFor(() =>
    expect(scrollIntoView.mock.contexts).toContain(guide.closest('header'))
  )
  expect(
    within(main).getByRole('heading', { name: 'Where a script runs' })
  ).toBeInTheDocument()
})

it('shows the Replay guide above the Hook guide and opens it from the directory', async () => {
  const scrollIntoView = vi
    .spyOn(HTMLElement.prototype, 'scrollIntoView')
    .mockImplementation(() => undefined)
  const user = userEvent.setup()
  renderDocs()

  const main = await screen.findByRole('main')
  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  await user.click(
    within(directory).getByRole('button', { name: 'Replay guide' })
  )

  const replay = await within(main).findByRole('heading', {
    level: 2,
    name: 'Replay guide',
  })
  await waitFor(() =>
    expect(scrollIntoView.mock.contexts).toContain(replay.closest('header'))
  )
  const hooks = within(main).getByRole('heading', {
    level: 2,
    name: 'Gateway Hook guide',
  })
  expect(
    replay.compareDocumentPosition(hooks) & Node.DOCUMENT_POSITION_FOLLOWING
  ).toBeTruthy()
  expect(
    within(main).getByRole('heading', { name: 'Turn on snapshots' })
  ).toBeInTheDocument()
  expect(
    within(main).getByText(/sample_percent defaults to 1%/)
  ).toBeInTheDocument()
  expect(
    within(main).getByText(/pause capture while keeping history/)
  ).toBeInTheDocument()
  expect(
    within(main).getByText(/replay store is full or unavailable/)
  ).toBeInTheDocument()
})

it('hides the Hook guide while the reader filters to model protocols', async () => {
  const user = userEvent.setup()
  renderDocs()

  const main = await screen.findByRole('main')
  await user.click(screen.getByRole('button', { name: /^Model protocols/ }))

  const directory = within(main).getByRole('navigation', {
    name: 'Protocol navigation',
  })
  expect(
    within(directory).queryByRole('button', { name: 'Hook script guide' })
  ).not.toBeInTheDocument()
  expect(
    within(directory).queryByRole('button', { name: 'Replay guide' })
  ).not.toBeInTheDocument()
  expect(
    within(main).queryByRole('heading', { level: 2, name: 'Replay guide' })
  ).not.toBeInTheDocument()
  expect(
    within(main).queryByRole('heading', {
      level: 2,
      name: 'Gateway Hook guide',
    })
  ).not.toBeInTheDocument()
})

it('links all seven topics and documents each MCP capability', async () => {
  renderDocs({ hash: 'mcp' })
  const main = await screen.findByRole('main')
  const nav = within(main).getByRole('navigation', { name: 'API Reference' })
  expect(protocolAnchors(nav)).toEqual([
    '#quick-start',
    '#clients',
    '#model-group-heading',
    '#tools-group-heading',
    '#mcp',
    '#replay',
    '#hooks',
  ])
  for (const tool of ['web_search', 'web_fetch', 'safeguard_classifier']) {
    const details = within(main)
      .getByText(tool, { selector: 'summary' })
      .closest('details')
    expect(details).toHaveTextContent('tools/call')
    expect(details).toHaveTextContent('tools-')
  }
})
