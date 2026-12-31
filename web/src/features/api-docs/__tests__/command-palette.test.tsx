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
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'

import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'

import { ApiDocs } from '..'
import { DocsCommandPalette } from '../components/docs-command-palette'
import { DocsNav } from '../components/docs-nav'
import { API_PROTOCOL_GROUPS } from '../constants'

type DocsRenderOptions = {
  hash?: string
  /** The paths `/api/pricing` reports, keyed by endpoint type. */
  supportedEndpoint?: Record<string, { path?: string }>
}

/**
 * The whole docs page on `/docs`, so the panel runs against the page that owns
 * the protocol filter and the scroll.
 */
function renderDocsPage(options: DocsRenderOptions = {}) {
  const queryClient = new QueryClient()
  queryClient.setQueryData(['status'], {
    server_address: 'https://gateway.example.com',
  })
  queryClient.setQueryData(['notice'], { success: true, data: '' })
  if (options.supportedEndpoint) {
    queryClient.setQueryData(['pricing'], {
      data: [],
      vendors: [],
      group_ratio: {},
      usable_group: {},
      supported_endpoint: options.supportedEndpoint,
    })
  }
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

/** Opens the palette from the keyboard and types into it. */
async function searchDocs(query: string) {
  const user = userEvent.setup()
  await user.keyboard('{Meta>}k{/Meta}')
  await user.type(await screen.findByRole('combobox'), query)
  return { user }
}

/** The results of one group, so a hit is never confused with a cross-reference. */
function optionsIn(group: string) {
  return within(screen.getByRole('group', { name: group })).getAllByRole(
    'option'
  )
}

describe('DocsCommandPalette', () => {
  it('opens with Cmd+K and closes with it again', async () => {
    const user = userEvent.setup()
    renderDocsPage()
    await screen.findByRole('main')

    expect(screen.queryByRole('combobox')).not.toBeInTheDocument()

    await user.keyboard('{Meta>}k{/Meta}')
    expect(await screen.findByRole('combobox')).toBeInTheDocument()

    await user.keyboard('{Meta>}k{/Meta}')
    await waitFor(() =>
      expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
    )
  })

  it('answers Ctrl+K as well, so the shortcut works off macOS', async () => {
    const user = userEvent.setup()
    renderDocsPage()
    await screen.findByRole('main')

    await user.keyboard('{Control>}k{/Control}')

    expect(await screen.findByRole('combobox')).toBeInTheDocument()
  })

  it('finds a protocol by the name a reader arrives with', async () => {
    renderDocsPage()
    await screen.findByRole('main')

    await searchDocs('anthropic')

    expect(optionsIn('Protocols').map((option) => option.textContent)).toEqual([
      expect.stringContaining('Anthropic Messages'),
    ])
  })

  it('finds an endpoint by the path a client calls', async () => {
    renderDocsPage()
    await screen.findByRole('main')

    await searchDocs('/v1/responses/compact')

    const [match] = optionsIn('Endpoints')
    expect(match).toHaveTextContent('/v1/responses/compact')
    expect(match).toHaveTextContent('Compact a conversation')
  })

  it('finds an endpoint by the path this deployment serves', async () => {
    renderDocsPage({
      supportedEndpoint: { 'openai-response-compact': { path: '/v1/compact' } },
    })
    await screen.findByRole('main')

    await searchDocs('/v1/compact')

    const [match] = optionsIn('Endpoints')
    expect(match).toHaveTextContent('/v1/compact')
    expect(match).toHaveTextContent('Compact a conversation')
  })

  it('finds the protocol that answers a client by the client name', async () => {
    renderDocsPage()
    await screen.findByRole('main')

    await searchDocs('claude code')

    const protocols = optionsIn('Protocols').map(
      (option) => option.textContent ?? ''
    )
    const clients = optionsIn('Clients').map(
      (option) => option.textContent ?? ''
    )
    // Anthropic must outrank the other protocols for this query, and the client
    // row that names Claude Code must be among the client hits.
    expect(protocols[0]).toContain('Anthropic Messages')
    expect(clients.join('\n')).toContain('Claude Code and Anthropic SDK')
  })

  it.each([
    ['replay', 'Replay guide'],
    ['snapshot', 'Replay guide'],
    ['shadow', 'Replay guide'],
    ['hook', 'Hook script guide'],
    ['TypeScript', 'Hook script guide'],
    ['ctx.tools.decide', 'Decisions'],
  ])('finds the guide named by %s', async (query, label) => {
    renderDocsPage()
    await screen.findByRole('main')

    await searchDocs(query)

    expect(optionsIn('Guides').map((option) => option.textContent)).toEqual([
      expect.stringContaining(label),
    ])
  })

  it.each([
    ['user-hooks', 'Hook script guide'],
    ['typescript', 'Hook script guide'],
    ['hook_script_key', 'Hook script guide'],
    ['streamFrame', 'Hook script guide'],
  ])('finds the Hook script guide by %s', async (query, label) => {
    renderDocsPage()
    await screen.findByRole('main')

    await searchDocs(query)

    expect(optionsIn('Guides').map((option) => option.textContent)).toEqual([
      expect.stringContaining(label),
    ])
  })

  it('opens the Hook guide from a lifecycle search', async () => {
    const { router } = renderDocsPage()
    await screen.findByRole('main')

    const { user } = await searchDocs('imageCompression')
    const [guide] = optionsIn('Guides')
    expect(guide).toHaveTextContent('Hook script guide')
    await user.click(guide)
    await waitFor(() =>
      expect(router.state.location.hash).toBe('hooks-imageCompression')
    )
    expect(document.querySelector('#hooks-imageCompression')).toHaveAttribute(
      'open'
    )
  })

  it('opens the Replay guide in the URL hash and scrolls to it', async () => {
    const scrollIntoView = vi
      .spyOn(HTMLElement.prototype, 'scrollIntoView')
      .mockImplementation(() => undefined)
    const { router } = renderDocsPage()
    const main = await screen.findByRole('main')

    const { user } = await searchDocs('snapshot')
    await user.click(
      optionsIn('Guides').find((option) =>
        option.textContent?.includes('Replay guide')
      ) ?? optionsIn('Guides')[0]
    )

    await waitFor(() => expect(router.state.location.hash).toBe('replay'))
    const replay = await within(main).findByRole('heading', {
      level: 2,
      name: 'Replay guide',
    })
    await waitFor(() =>
      expect(scrollIntoView.mock.contexts).toContain(replay.closest('header'))
    )
  })

  it('reports when nothing in the docs matches the query', async () => {
    renderDocsPage()
    await screen.findByRole('main')

    await searchDocs('zzznotadocumentedthing')

    expect(
      screen.getByText(/No protocol, endpoint or client matches/)
    ).toBeInTheDocument()
    expect(screen.queryAllByRole('option')).toHaveLength(0)
  })

  it('puts the chosen protocol in the URL hash, scrolls to it, rings it and closes', async () => {
    const scrollIntoView = vi
      .spyOn(HTMLElement.prototype, 'scrollIntoView')
      .mockImplementation(() => undefined)
    const { router } = renderDocsPage()
    const main = await screen.findByRole('main')
    const section = await within(main).findByRole('region', {
      name: 'Anthropic Messages',
    })

    const { user } = await searchDocs('anthropic')
    await user.click(optionsIn('Protocols')[0])

    await waitFor(() => expect(router.state.location.hash).toBe('anthropic'))
    await waitFor(() => expect(scrollIntoView.mock.contexts).toContain(section))
    await waitFor(() =>
      expect(section).toHaveAttribute('data-highlighted', 'true')
    )
    await waitFor(() =>
      expect(screen.queryByRole('combobox')).not.toBeInTheDocument()
    )
    await waitFor(
      () => expect(section).not.toHaveAttribute('data-highlighted'),
      { timeout: 4000 }
    )
  })

  it('opens a protocol the filter hides, resetting the filter first', async () => {
    const scrollIntoView = vi
      .spyOn(HTMLElement.prototype, 'scrollIntoView')
      .mockImplementation(() => undefined)
    const user = userEvent.setup()
    renderDocsPage({ hash: 'mcp' })

    const main = await screen.findByRole('main')
    await user.click(screen.getByRole('button', { name: /Model protocols/ }))
    expect(
      within(main).queryByRole('region', { name: 'MCP Server' })
    ).not.toBeInTheDocument()

    const { user: paletteUser } = await searchDocs('mcp')
    await paletteUser.click(optionsIn('Protocols')[0])

    const mcp = await within(main).findByRole('region', { name: 'MCP Server' })
    await waitFor(() => expect(scrollIntoView.mock.contexts).toContain(mcp))
    expect(
      screen.getByRole('button', { name: /All protocols/ })
    ).toHaveAttribute('aria-pressed', 'true')
  })

  it('finds a protocol the filter is not showing', async () => {
    renderDocsPage()
    await screen.findByRole('main')

    await searchDocs('mcp')

    const protocols = optionsIn('Protocols').map(
      (option) => option.textContent ?? ''
    )
    expect(protocols[0]).toContain('MCP Server')
  })
})

describe('DocsCommandPalette shortcut ownership', () => {
  /**
   * The panel beside a text field, with the panel's open/close requests recorded
   * so a keypress can be attributed without waiting on the dialog to mount.
   */
  function renderPalette() {
    const requests: boolean[] = []
    function Harness() {
      const [open, setOpen] = useState(false)
      return (
        <>
          <input aria-label='Paste a key' />
          <DocsCommandPalette
            open={open}
            onOpenChange={(next) => {
              requests.push(next)
              setOpen(next)
            }}
            onOpenSection={() => undefined}
          />
        </>
      )
    }
    render(<Harness />)
    return { requests }
  }

  function pressK(target: EventTarget, modifier: KeyboardEventInit) {
    const keydown = new KeyboardEvent('keydown', {
      key: 'k',
      bubbles: true,
      cancelable: true,
      ...modifier,
    })
    target.dispatchEvent(keydown)
    return keydown
  }

  it.each([
    ['Meta', { metaKey: true }],
    ['Control', { ctrlKey: true }],
  ])(
    'leaves Cmd/Ctrl+K to a focused text field instead of opening the panel',
    (_name, modifier) => {
      const { requests } = renderPalette()
      const field = screen.getByRole('textbox', { name: 'Paste a key' })
      field.focus()

      const keydown = pressK(field, modifier)

      // The field keeps the keypress: the browser still runs it, and the panel
      // neither opens nor intercepts it.
      expect(keydown.defaultPrevented).toBe(false)
      expect(requests).toEqual([])
    }
  )

  it('stays closed when an earlier handler already answered the shortcut', () => {
    // Registered before the palette mounts, which is the order of a handler the
    // page attached first, such as the dashboard's own search.
    const claimShortcut = (event: KeyboardEvent) => event.preventDefault()
    document.addEventListener('keydown', claimShortcut)
    const { requests } = renderPalette()

    const keydown = pressK(document.body, { ctrlKey: true })

    document.removeEventListener('keydown', claimShortcut)
    expect(keydown.defaultPrevented).toBe(true)
    expect(requests).toEqual([])
  })

  it('does not open on top of a dialog that is already up', () => {
    const requests: boolean[] = []
    render(
      <>
        <Dialog open onOpenChange={() => undefined}>
          <DialogContent>
            <DialogTitle>Sign in to continue</DialogTitle>
          </DialogContent>
        </Dialog>
        <DocsCommandPalette
          open={false}
          onOpenChange={(next) => requests.push(next)}
          onOpenSection={() => undefined}
        />
      </>
    )

    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })

    // The dialog above owns the page, so the shortcut must not put a second one
    // over it.
    expect(requests).toEqual([])
    expect(
      screen.getByRole('dialog', { name: 'Sign in to continue' })
    ).toBeInTheDocument()
  })

  it('still closes from its own field, where the shortcut lands in an input', async () => {
    // The text-field guard must not keep Cmd+K from closing the panel it opened.
    const user = userEvent.setup()
    const { requests } = renderPalette()
    await user.keyboard('{Meta>}k{/Meta}')
    expect(await screen.findByRole('combobox')).toHaveFocus()

    await user.keyboard('{Control>}k{/Control}')

    expect(requests).toEqual([true, false])
  })

  it('answers the shortcut typed under Caps Lock, like the dashboard panels do', async () => {
    const user = userEvent.setup()
    const { requests } = renderPalette()

    // Caps Lock reports the letter as typed; the three shortcut handlers agree
    // on the case, so opening also answers the key it opened with.
    await user.keyboard('{Control>}K{/Control}')
    expect(requests).toEqual([true])
    await screen.findByRole('combobox')

    await user.keyboard('{Control>}K{/Control}')
    expect(requests).toEqual([true, false])
  })

  it('closes while the frame around its command widget holds focus', async () => {
    const user = userEvent.setup()
    const { requests } = renderPalette()
    await user.keyboard('{Meta>}k{/Meta}')
    await screen.findByRole('combobox')

    // Clicking the frame moves focus out of the command root, where cmdk's own
    // key handler no longer sees the keypress; only a document listener can.
    const frame = screen
      .getByRole('dialog')
      .closest('[data-slot="dialog-content"]')
    expect(frame).toBeInstanceOf(HTMLElement)
    await user.click(frame as HTMLElement)
    expect(frame).toHaveFocus()

    await user.keyboard('{Control>}k{/Control}')

    expect(requests).toEqual([true, false])
  })
})

describe('DocsNav search trigger', () => {
  it('opens the palette from the button above the protocol links', async () => {
    const user = userEvent.setup()
    const root = createRootRoute()
    const docs = createRoute({
      getParentRoute: () => root,
      path: '/docs',
      component: () => (
        <DocsNav groups={API_PROTOCOL_GROUPS} onOpenSection={() => undefined} />
      ),
    })
    const router = createRouter({
      routeTree: root.addChildren([docs]),
      history: createMemoryHistory({ initialEntries: ['/docs'] }),
    })
    await router.load()
    render(<RouterProvider router={router} />)

    const nav = screen.getByRole('navigation', { name: 'Protocol navigation' })
    expect(
      within(nav)
        .getAllByRole('link')
        .filter(
          (link) => new URL(link.getAttribute('href') ?? '', 'https://x').hash
        )
    ).toHaveLength(9)

    await user.click(
      within(nav).getByRole('button', { name: 'Search the docs' })
    )

    expect(await screen.findByRole('combobox')).toBeInTheDocument()
  })
})
