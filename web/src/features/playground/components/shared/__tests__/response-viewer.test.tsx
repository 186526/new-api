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
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'

import { ResponseViewer } from '../response-viewer'

describe('ResponseViewer', () => {
  it('shows the empty state before any request has run', () => {
    render(<ResponseViewer />)

    expect(
      screen.getByRole('heading', { name: 'Response' })
    ).toBeInTheDocument()
    expect(screen.getByText('No response yet.')).toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: 'cURL' })).toBeInTheDocument()
  })

  it('shows the status badge and the duration of the answered request', () => {
    render(
      <ResponseViewer
        response={{ status: 200, ok: true, durationMs: 412 }}
        body='{"results":[]}'
      />
    )

    expect(screen.getByLabelText('HTTP 200')).toHaveTextContent('200')
    expect(screen.getByText('412ms')).toBeInTheDocument()
    expect(screen.queryByText('Request failed')).toBeNull()
  })

  it('shows the answered model in the status header', () => {
    const { container } = render(
      <ResponseViewer
        response={{ status: 200, ok: true }}
        body='{"model":"jev-stable"}'
        model='jev-stable'
      />
    )

    const header = container.querySelector('header')
    expect(header).not.toBeNull()
    expect(within(header as HTMLElement).getByText('jev-stable')).toBeVisible()
    expect(header?.className).toContain('flex-wrap')
    expect(
      screen.getByRole('heading', { name: 'Response' })
    ).toBeInTheDocument()
  })

  it('renders no model text until a model is passed', () => {
    render(<ResponseViewer response={{ status: 200, ok: true }} body='{}' />)

    expect(screen.queryByText('jev-stable')).toBeNull()
  })

  it('marks a failed request and totals the token usage', () => {
    render(
      <ResponseViewer
        response={{
          status: 422,
          ok: false,
          inputTokens: 11,
          outputTokens: 2,
        }}
        body='{"detail":[]}'
      />
    )

    expect(screen.getByLabelText('HTTP 422')).toBeInTheDocument()
    expect(screen.getByText('Request failed')).toBeInTheDocument()
    expect(screen.getByText('Token usage: 13')).toBeInTheDocument()
  })

  it('renders the workbench formatted view until another tab is chosen', async () => {
    const user = userEvent.setup()
    render(
      <ResponseViewer
        response={{ status: 200, ok: true }}
        body='{"answers":{}}'
        formatted={<p>decision card</p>}
        curl='curl /v1/tools/search'
      />
    )

    expect(screen.getByText('decision card')).toBeVisible()
    expect(screen.queryByText('curl /v1/tools/search')).toBeNull()

    await user.click(screen.getByRole('tab', { name: 'Raw' }))

    expect(screen.getByRole('tab', { name: 'Raw' })).toHaveAttribute(
      'aria-selected',
      'true'
    )
    expect(screen.queryByText('decision card')).toBeNull()
  })

  it('pretty-prints a JSON raw body and leaves other text untouched', async () => {
    const user = userEvent.setup()
    render(
      <ResponseViewer
        response={{ status: 200, ok: true }}
        body='{"results":[1]}'
      />
    )

    await user.click(screen.getByRole('tab', { name: 'Raw' }))

    const block = document.querySelector('[data-format="json"]')
    expect(block).toHaveAttribute('data-format', 'json')
    expect(block?.textContent).toBe('{\n  "results": [\n    1\n  ]\n}')
  })

  it('marks a non-JSON body as plain text', async () => {
    const user = userEvent.setup()
    render(
      <ResponseViewer
        response={{ status: 200, ok: true }}
        body='# Example page'
      />
    )

    await user.click(screen.getByRole('tab', { name: 'Raw' }))

    const block = screen.getByText('# Example page')
    expect(block.closest('pre')).toHaveAttribute('data-format', 'text')
  })

  it('keeps the raw block in its own bounded scroll area', async () => {
    const user = userEvent.setup()
    render(
      <ResponseViewer
        response={{ status: 200, ok: true }}
        body={JSON.stringify({
          items: Array.from({ length: 200 }, (_, i) => i),
        })}
      />
    )

    await user.click(screen.getByRole('tab', { name: 'Raw' }))

    const block = document.querySelector('[data-format="json"]')
    expect(block).not.toBeNull()
    expect(block?.className).toContain('overflow-auto')
    expect(block?.className).toContain('max-h-[60vh]')
  })

  it('offers the curl command with its own copy control', async () => {
    const user = userEvent.setup()
    render(
      <ResponseViewer
        response={{ status: 200, ok: true }}
        body='{}'
        curl='curl /v1/tools/search'
      />
    )

    await user.click(screen.getByRole('tab', { name: 'cURL' }))

    expect(screen.getByText('curl /v1/tools/search')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy cURL' })
    ).toBeInTheDocument()
  })

  it('explains that there is nothing to export without a curl command', async () => {
    const user = userEvent.setup()
    render(<ResponseViewer response={{ status: 200, ok: true }} body='{}' />)

    await user.click(screen.getByRole('tab', { name: 'cURL' }))

    expect(screen.getByText('Nothing to export yet.')).toBeInTheDocument()
  })
})
