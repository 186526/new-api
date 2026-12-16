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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'

import { ProtocolSection } from '../components/protocol-section'
import { SystemOneBodyExample } from '../components/systemone-body-example'
import { API_PROTOCOLS } from '../constants'
import { buildEndpointSample } from '../lib/samples'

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

describe('ProtocolSection four blocks', () => {
  it('copies the full address of the protocol anchor from the heading', async () => {
    const user = userEvent.setup()
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='claude-sonnet-5-5'
        protocol={protocol('anthropic')}
        supportedEndpoint={{}}
      />
    )

    await user.click(
      screen.getByRole('button', { name: 'Copy the link to this protocol' })
    )

    await waitFor(async () =>
      expect(await navigator.clipboard.readText()).toBe(
        `${window.location.origin}/docs#anthropic`
      )
    )
  })

  it('names the family a protocol belongs to beside its heading', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='tools-search'
        protocol={protocol('moonshot-service')}
        supportedEndpoint={{}}
      />
    )

    expect(screen.getByText('Only this gateway serves it')).toBeInTheDocument()
    expect(screen.getByText('One response body')).toBeInTheDocument()
  })

  it('marks a streaming protocol and says when to pick it', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='gpt-6-luna'
        protocol={protocol('openai-chat')}
        supportedEndpoint={{}}
      />
    )

    expect(screen.getByText('Streams tokens')).toBeInTheDocument()
    expect(
      screen.getByText(/Your client speaks chat completions/)
    ).toBeInTheDocument()
  })

  it('keeps the connection facts and the clients that speak the protocol together', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='claude-sonnet-5-5'
        protocol={protocol('anthropic')}
        supportedEndpoint={{}}
      />
    )

    const facts = screen.getByText('Base URL').closest('dl')
    if (!facts) throw new Error('the metadata strip is missing')
    expect(within(facts).getByText('https://gateway.example.com')).toBeVisible()
    expect(within(facts).getByText(/x-api-key/)).toBeInTheDocument()
    expect(
      within(facts).getByText('Compatible clients')
    ).toBeInTheDocument()
    expect(
      within(facts).getByText(/Claude Code and Anthropic SDK/)
    ).toBeInTheDocument()
  })

  it('tells a documented model name apart from one this site offers', () => {
    const fallback = render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='claude-sonnet-5-5'
        protocol={protocol('anthropic')}
        supportedEndpoint={{}}
      />
    )

    expect(screen.getByText('Documented name')).toBeInTheDocument()
    expect(screen.queryByText('Offered by this site')).not.toBeInTheDocument()
    fallback.unmount()

    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='claude-opus-5-1'
        protocol={protocol('anthropic')}
        supportedEndpoint={{}}
      />
    )

    expect(screen.getByText('Offered by this site')).toBeInTheDocument()
    expect(screen.queryByText('Documented name')).not.toBeInTheDocument()
  })

  it('opens the expected 200 answer of the protocol first endpoint', async () => {
    const user = userEvent.setup()
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='gpt-6-luna'
        protocol={protocol('openai-chat')}
        supportedEndpoint={{}}
      />
    )

    expect(
      screen.queryByRole('region', { name: 'Example response' })
    ).not.toBeInTheDocument()

    await user.click(
      screen.getByRole('button', { name: 'Show the expected response' })
    )

    const preview = await screen.findByRole('region', {
      name: 'Example response',
    })
    const caption = preview.parentElement?.querySelector('figcaption')
    expect(caption).toHaveTextContent('POST /v1/chat/completions')
    expect(caption).toHaveTextContent('200 OK')
    expect(preview).toHaveTextContent('chat.completion')
    expect(preview).toHaveTextContent('Hi, glad to meet you.')
  })

  it('answers with the raw Responses body, which carries no top-level output_text', async () => {
    const user = userEvent.setup()
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='gpt-6-luna'
        protocol={protocol('openai-responses')}
        supportedEndpoint={{}}
      />
    )

    await user.click(
      screen.getByRole('button', { name: 'Show the expected response' })
    )

    const preview = await screen.findByRole('region', {
      name: 'Example response',
    })
    const body = JSON.parse(preview.textContent ?? '')
    // `output_text` is an SDK convenience property; an HTTP client reading the
    // body gets undefined, so the preview must not promise it.
    expect(body).not.toHaveProperty('output_text')
    expect(body.output[0].content[0]).toEqual({
      type: 'output_text',
      text: 'Hi, glad to meet you.',
    })
    expect(body.usage.total_tokens).toBe(16)
  })

  it('answers each System One question with an object that names its own type', async () => {
    const user = userEvent.setup()
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='jev-latest'
        protocol={protocol('systemone')}
        supportedEndpoint={{}}
      />
    )

    await user.click(
      screen.getByRole('button', { name: 'Show the expected response' })
    )

    const preview = await screen.findByRole('region', {
      name: 'Example response',
    })
    const body = JSON.parse(preview.textContent ?? '')
    expect(body.model).toBe('jev-latest')
    // A scalar answer reads as a string to a client that then indexes it.
    expect(body.answers.verdict).toMatchObject({
      type: 'choice',
      choice: 'lossy',
    })
    // The question is named after what it asks, so the answer's own
    // `confidence` field is not shadowed by a question of the same name.
    expect(body.answers.quality).toMatchObject({ type: 'score', score: 2 })
    expect(body.answers.quality.confidence).toBe(0.74)
    expect(body.answers).not.toHaveProperty('confidence')
    expect(body.usage).toEqual({ input_tokens: 274, output_tokens: 20 })
  })

  it('names the same questions in the System One request body and its answer', async () => {
    const user = userEvent.setup()
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='jev-latest'
        protocol={protocol('systemone')}
        supportedEndpoint={{}}
      >
        <SystemOneBodyExample />
      </ProtocolSection>
    )

    const request = JSON.parse(
      screen.getByRole('region', { name: 'Request body' }).textContent ?? ''
    )

    await user.click(
      screen.getByRole('button', { name: 'Show the expected response' })
    )

    const preview = await screen.findByRole('region', {
      name: 'Example response',
    })
    const answer = JSON.parse(preview.textContent ?? '')
    // Answers are keyed by question name, so one page showing a request and a
    // response only adds up when both name the same set.
    expect(Object.keys(answer.answers).sort()).toEqual(
      Object.keys(request.questions).sort()
    )
  })

  it('writes the same question name into the runnable System One example', () => {
    const python = buildEndpointSample('systemone-decide', 'python', {
      baseUrl: 'https://gateway.example.com',
      apiKeyEnv: 'NEW_API_KEY',
      model: 'jev-latest',
      path: '/systemone/v1/systemone',
    })

    expect(python).toContain('"quality"')
    expect(python).not.toContain('"confidence"')
  })

  it('points the Responses reader at the output array rather than output_text', () => {
    render(
      <ProtocolSection
        baseUrl='https://gateway.example.com'
        model='gpt-6-luna'
        protocol={protocol('openai-responses')}
        supportedEndpoint={{}}
      />
    )

    const reachForIt = screen.getByText(/Reach for it/).closest('p')
    if (!reachForIt) throw new Error('the when-to-use line is missing')
    expect(reachForIt).toHaveTextContent(
      /reads the answer from the output array/
    )
    expect(reachForIt).not.toHaveTextContent('output_text')
  })
})
