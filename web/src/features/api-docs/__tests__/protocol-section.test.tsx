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
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'

import { ProtocolSection } from '../components/protocol-section'
import { API_PROTOCOLS } from '../constants'

function protocol(id: string) {
  const match = API_PROTOCOLS.find((entry) => entry.id === id)
  if (!match) throw new Error(`missing protocol ${id}`)
  return match
}

describe('ProtocolSection', () => {
  it('shows the MCP endpoint without an example model when the model is empty', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model=''
        protocol={protocol('mcp')}
        supportedEndpoint={{
          'deepseek-tools-search': { path: '/v1/tools/search' },
        }}
      />
    )

    const table = screen.getByRole('table', { name: 'MCP Server' })
    const row = within(table).getByRole('rowheader', { name: /POST\s+\/mcp/ })
    expect(within(row).getByText('POST')).toBeInTheDocument()
    expect(within(row).getByText('/mcp')).toBeInTheDocument()
    expect(
      within(table).queryByRole('cell', { name: 'POST' }),
      'the method lives in the row header, not in a column of its own'
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Example model')).not.toBeInTheDocument()
  })

  it('lists every endpoint of the Moonshot Service group with its method and path', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='tools-search'
        protocol={protocol('moonshot-service')}
        supportedEndpoint={{}}
      />
    )

    expect(screen.getByText('/moonshot.service/v1/search')).toBeInTheDocument()
    expect(screen.getByText('/moonshot.service/v1/fetch')).toBeInTheDocument()
  })

  it('explains that the fetch answer is markdown rather than JSON', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='tools-search'
        protocol={protocol('moonshot-service')}
        supportedEndpoint={{}}
      />
    )

    expect(
      screen.getAllByText(/text\/markdown, not JSON/).length
    ).toBeGreaterThan(0)
  })

  it('puts the chosen model into the Gemini path and the Anthropic body', () => {
    const gemini = render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='gemini-3.8-flash'
        protocol={protocol('gemini')}
        supportedEndpoint={{}}
      />
    )

    expect(
      screen.getByText('/v1beta/models/gemini-3.8-flash:generateContent')
    ).toBeInTheDocument()
    gemini.unmount()

    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='claude-sonnet-5-5'
        protocol={protocol('anthropic')}
        supportedEndpoint={{}}
      />
    )

    expect(screen.getByText('claude-sonnet-5-5')).toBeInTheDocument()
  })

  it('switches an endpoint example from curl to Python', async () => {
    const user = userEvent.setup()
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='gpt-6-luna'
        protocol={protocol('openai-chat')}
        supportedEndpoint={{}}
      />
    )

    const [firstPython] = screen.getAllByRole('tab', { name: 'Python' })
    firstPython.focus()
    await user.keyboard('{Enter}')

    expect(firstPython).toHaveAttribute('aria-selected', 'true')
    expect(screen.getByRole('tabpanel', { name: 'Python' })).toHaveTextContent(
      'from openai import OpenAI'
    )
  })

  it('keeps a long endpoint path in one line that scrolls inside its row header', () => {
    const model = `gemini-${'long-'.repeat(16)}model`
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model={model}
        protocol={protocol('gemini')}
        supportedEndpoint={{}}
      />
    )

    expect(screen.getByRole('table', { name: /gemini/i })).toHaveClass(
      'table-fixed'
    )
    const row = screen.getByRole('rowheader', {
      name: new RegExp(`POST\\s+/v1beta/models/${model}:generateContent`),
    })
    expect(row).toHaveClass('whitespace-normal', 'wrap-anywhere')
    const path = within(row).getByText(
      `/v1beta/models/${model}:generateContent`
    )
    expect(path).toHaveClass('whitespace-nowrap')
    expect(path.parentElement).toHaveClass('overflow-x-auto')
  })

  it('prefers the path the backend reports over the documented one', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='claude-sonnet-5-5'
        protocol={protocol('anthropic')}
        supportedEndpoint={{ anthropic: { path: '/v1/messages-v2' } }}
      />
    )

    expect(screen.getByText('/v1/messages-v2')).toBeInTheDocument()
  })
})
