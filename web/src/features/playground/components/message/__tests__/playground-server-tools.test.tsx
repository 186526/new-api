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
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { beforeAll, describe, expect, test } from 'vitest'

import type { ServerToolCall } from '../../../types'
import { PlaygroundServerTools } from '../playground-server-tools'

const searchCall: ServerToolCall = {
  tool: 'web_search',
  query: 'weather tomorrow',
  status: 'ok',
  results_count: 2,
  results: [
    { title: 'Forecast', url: 'https://weather.example/' },
    { title: 'Climate', url: 'https://climate.example/' },
  ],
}

describe('PlaygroundServerTools', () => {
  beforeAll(() => {
    i18next.addResourceBundle('en', 'translation', {
      Failed: 'Failed',
      Skipped: 'Skipped',
      'No results': 'No results',
      'Searched {{count}} pages_one': 'Searched {{count}} page',
      'Searched {{count}} pages_other': 'Searched {{count}} pages',
      'Read {{count}} pages_one': 'Read {{count}} page',
      'Read {{count}} pages_other': 'Read {{count}} pages',
    })
  })

  test('shows the result count on the search trigger', () => {
    render(<PlaygroundServerTools calls={[searchCall]} />)

    expect(
      screen.getByRole('button', { name: 'Searched 2 pages' })
    ).toBeInTheDocument()
  })

  test('reveals the search results after expanding the card', async () => {
    const user = userEvent.setup()
    render(<PlaygroundServerTools calls={[searchCall]} />)

    await user.click(screen.getByRole('button', { name: 'Searched 2 pages' }))

    expect(screen.getByText('weather tomorrow')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Forecast' })).toHaveAttribute(
      'href',
      'https://weather.example/'
    )
    expect(screen.getByRole('link', { name: 'Climate' })).toHaveAttribute(
      'href',
      'https://climate.example/'
    )
  })

  test('shows the failure reason on a failed call', async () => {
    const user = userEvent.setup()
    render(
      <PlaygroundServerTools
        calls={[
          {
            tool: 'web_fetch',
            url: 'https://broken.example/',
            status: 'failed',
            error: 'Upstream timeout',
          },
        ]}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Failed' }))

    expect(screen.getByText('https://broken.example/')).toBeInTheDocument()
    expect(screen.getByText('Upstream timeout')).toBeInTheDocument()
  })

  test('marks a skipped call without a link', () => {
    render(
      <PlaygroundServerTools
        calls={[
          {
            tool: 'web_search',
            query: 'weather',
            status: 'skipped',
          },
        ]}
      />
    )

    expect(screen.getByRole('button', { name: 'Skipped' })).toBeInTheDocument()
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })

  test('reports an empty search result', async () => {
    const user = userEvent.setup()
    render(
      <PlaygroundServerTools
        calls={[
          {
            tool: 'web_search',
            query: 'weather',
            status: 'ok',
            results_count: 0,
            results: [],
          },
        ]}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Searched 0 pages' }))

    expect(screen.getByText('No results')).toBeInTheDocument()
  })

  test('renders a fetched page as a link to the requested address', async () => {
    const user = userEvent.setup()
    render(
      <PlaygroundServerTools
        calls={[
          {
            tool: 'web_fetch',
            url: 'https://example.test/page',
            status: 'ok',
            results_count: 1,
            results: [{ title: '', url: 'https://example.test/page' }],
          },
        ]}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Read 1 page' }))

    expect(
      screen.getByRole('link', { name: 'https://example.test/page' })
    ).toHaveAttribute('href', 'https://example.test/page')
  })

  test('shows a search result without an address as text, not a link', async () => {
    const user = userEvent.setup()
    render(
      <PlaygroundServerTools
        calls={[
          {
            tool: 'web_search',
            query: 'weather',
            status: 'ok',
            results_count: 1,
            results: [{ title: 'Weather report', url: '' }],
          },
        ]}
      />
    )

    await user.click(screen.getByRole('button', { name: 'Searched 1 page' }))

    expect(screen.getByText('Weather report')).toBeInTheDocument()
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })

  test('renders nothing when there is no call', () => {
    const { container } = render(<PlaygroundServerTools calls={[]} />)

    expect(container).toBeEmptyDOMElement()
  })
})
