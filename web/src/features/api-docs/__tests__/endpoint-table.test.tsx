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
import { render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { EndpointTable } from '../components/endpoint-table'
import { API_PROTOCOLS } from '../constants'

/**
 * Points `window.matchMedia` at one viewport width. `useMediaQuery` reads the
 * media query it is given, so the width only has to answer "does a
 * max-width:Npx query match".
 */
function setViewportWidth(width: number) {
  const matchMedia = vi.fn().mockImplementation((query: string) => {
    const max = /max-width:\s*(\d+)px/.exec(query)
    const min = /min-width:\s*(\d+)px/.exec(query)
    let matches = true
    if (max) matches = width <= Number(max[1])
    if (min) matches = matches && width >= Number(min[1])
    return {
      matches,
      media: query,
      onchange: null,
      addListener: () => undefined,
      removeListener: () => undefined,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      dispatchEvent: () => false,
    } satisfies MediaQueryList
  })
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    writable: true,
    value: matchMedia,
  })
}

// test-setup.ts installs matchMedia as a non-writable property, so each case
// puts that descriptor back instead of assigning over it.
const originalMatchMedia = Object.getOwnPropertyDescriptor(window, 'matchMedia')

afterEach(() => {
  if (originalMatchMedia) {
    Object.defineProperty(window, 'matchMedia', originalMatchMedia)
  }
})

function rowsOf(protocolId: string) {
  const protocol = API_PROTOCOLS.find((entry) => entry.id === protocolId)
  if (!protocol) throw new Error(`missing protocol ${protocolId}`)
  return protocol.endpoints.map((endpoint) => ({
    ...endpoint,
    path: endpoint.path.replace('{model}', 'gpt-6-luna'),
    description: endpoint.id,
  }))
}

describe('EndpointTable', () => {
  it('renders the five matrix columns when the viewport fits them', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable rows={rowsOf('openai-chat')} labelledBy='chat-heading' />
    )

    const table = screen.getByRole('table')
    expect(table).toHaveAttribute('aria-labelledby', 'chat-heading')
    expect(
      within(table)
        .getAllByRole('columnheader')
        .map((header) => header.textContent)
    ).toEqual([
      'Method and path',
      'Description',
      'Streaming',
      'Authentication',
      'Request shape',
    ])
  })

  it('keeps the method and path in one row header, not two cells', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable rows={rowsOf('openai-chat')} labelledBy='chat-heading' />
    )

    const row = screen.getByRole('rowheader', {
      name: /POST\s+\/v1\/chat\/completions/,
    })
    expect(within(row).getByText('POST')).toBeInTheDocument()
    expect(within(row).getByText('/v1/chat/completions')).toBeInTheDocument()
    expect(
      screen.queryByRole('cell', { name: 'POST' }),
      'the method is no longer a column of its own'
    ).not.toBeInTheDocument()
  })

  it('marks only the endpoints that answer an event stream as streaming', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable rows={rowsOf('openai-chat')} labelledBy='chat-heading' />
    )

    const chat = screen.getByRole('row', { name: /\/v1\/chat\/completions/ })
    expect(
      within(chat).getByText('Streams when the request sets stream: true')
    ).toBeInTheDocument()

    const models = screen.getByRole('row', { name: /\/v1\/models/ })
    expect(
      within(models).getByText('One response body, no stream')
    ).toBeInTheDocument()
    expect(
      within(models).queryByText('Streams when the request sets stream: true')
    ).not.toBeInTheDocument()
  })

  it('does not mark Gemini :generateContent as streaming', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable rows={rowsOf('gemini')} labelledBy='gemini-heading' />
    )

    const row = screen.getByRole('row', { name: /:generateContent/ })
    expect(within(row).getByText('No')).toBeInTheDocument()
    expect(
      within(row).getByText('One response body, no stream')
    ).toBeInTheDocument()
  })

  /**
   * jsdom computes no layout: every element reports a zero width, so this file
   * cannot measure the overflow itself. What it pins is the overflow strategy,
   * because that is what the fixed 160px streaming column depends on. Measured
   * in headless Chrome against the project's own Tailwind bundle, the SSE
   * sentence needs 191-361px of one unbroken line, so without these classes it
   * spills out of the cell in all seven languages.
   */
  it('lets the streaming cell wrap instead of forcing one unbroken line', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable rows={rowsOf('openai-chat')} labelledBy='chat-heading' />
    )

    const row = screen.getByRole('row', { name: /\/v1\/chat\/completions/ })
    const cells = within(row).getAllByRole('cell')
    const streamCell = cells[1]
    expect(
      streamCell,
      'the base TableCell sets whitespace-nowrap; the fixed-width streaming column has to opt out'
    ).toHaveClass('whitespace-normal')
    expect(streamCell).toHaveClass('wrap-anywhere')
    expect(streamCell).not.toHaveClass('whitespace-nowrap')

    const description = within(streamCell).getByText(
      'Streams when the request sets stream: true'
    )
    expect(description).toHaveClass('min-w-0')
  })

  it('does not claim a JSON body for an endpoint that answers Markdown', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable
        rows={rowsOf('moonshot-service')}
        labelledBy='moonshot-heading'
      />
    )

    const fetch = screen.getByRole('row', {
      name: /\/moonshot\.service\/v1\/fetch/,
    })
    // The fetch endpoint answers text/markdown, so the streaming column must
    // not describe the media type at all.
    expect(
      within(fetch).getByText('One response body, no stream')
    ).toBeInTheDocument()
    expect(within(fetch).queryByText(/JSON/)).not.toBeInTheDocument()
  })

  it('spells the minimal request fields in monospace identifiers', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable
        rows={rowsOf('anthropic')}
        labelledBy='anthropic-heading'
      />
    )

    const shape = screen.getByText('model · max_tokens · messages[] · stream')
    expect(shape.tagName).toBe('CODE')
    // The Table component sets `[&_:is(th,td)_*]:[font-family:inherit]` on its
    // own <table>, which outranks `.font-mono`. Only the important variant
    // escapes it, so this is the class that decides what the browser renders.
    expect(shape).toHaveClass('font-mono!')
  })

  it('says which path accepts any key, and which keeps the protocol default', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable rows={rowsOf('openai-chat')} labelledBy='chat-heading' />
    )

    const models = screen.getByRole('row', { name: /\/v1\/models/ })
    expect(
      within(models).getByText(
        'Any key; the request headers pick which model family answers'
      )
    ).toBeInTheDocument()

    const chat = screen.getByRole('row', { name: /\/v1\/chat\/completions/ })
    expect(within(chat).getByText('Same as this protocol')).toBeInTheDocument()
  })

  it('reports an endpoint without a body instead of an empty request shape', () => {
    setViewportWidth(1280)
    render(
      <EndpointTable
        rows={rowsOf('systemone')}
        labelledBy='systemone-heading'
      />
    )

    const models = screen.getByRole('row', { name: /\/systemone\/v1\/models/ })
    expect(within(models).getByText('No request body')).toBeInTheDocument()
  })

  it('stacks one card per endpoint when the viewport is too narrow for five columns', () => {
    setViewportWidth(480)
    const { container } = render(
      <EndpointTable rows={rowsOf('openai-chat')} labelledBy='chat-heading' />
    )

    expect(screen.queryByRole('table')).not.toBeInTheDocument()
    const list = screen.getByRole('list')
    expect(list).toHaveAttribute('aria-labelledby', 'chat-heading')
    expect(within(list).getAllByRole('listitem')).toHaveLength(
      rowsOf('openai-chat').length
    )

    const card = within(list).getAllByRole('listitem')[0]
    const labels = within(card)
      .getAllByRole('term')
      .map((term) => term.textContent)
    expect(labels).toEqual(['Streaming', 'Authentication', 'Request shape'])
    expect(container.querySelector('table')).toBeNull()
  })

  it('lets a long path scroll inside its own cell instead of widening the table', () => {
    setViewportWidth(1280)
    const model = `gemini-${'long-'.repeat(20)}model`
    render(
      <EndpointTable
        rows={[
          {
            id: 'generate-content',
            method: 'POST',
            path: `/v1beta/models/${model}:generateContent`,
            stream: 'none',
            requestShape: ['contents[]'],
            description: 'Generate text with a Gemini model.',
          },
        ]}
        labelledBy='gemini-heading'
      />
    )

    const path = screen.getByText(`/v1beta/models/${model}:generateContent`)
    expect(path.parentElement).toHaveClass('overflow-x-auto')
    expect(path).toHaveClass('whitespace-nowrap')
  })
})
