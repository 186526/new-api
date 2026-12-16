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
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it } from 'vitest'

import { fallbackModelOf } from '../constants'
import { renderQuickStart } from './quick-start-fixture'

const GATEWAY = 'https://gateway.example.com'

it('puts the key, the client choice and one message in that order', async () => {
  await renderQuickStart({ baseUrl: GATEWAY })

  const headings = screen
    .getAllByRole('heading')
    .map((heading) => heading.textContent ?? '')
  const credentials = headings.findIndex((text) =>
    text.includes('Set the API key')
  )
  const entry = headings.findIndex((text) =>
    text.includes('Choose the client you already use')
  )
  const message = headings.findIndex((text) =>
    text.includes('Send one message')
  )

  expect(credentials).toBeGreaterThanOrEqual(0)
  expect(entry).toBeGreaterThan(credentials)
  expect(message).toBeGreaterThan(entry)
})

it('sends the conversation through the protocol of the chosen client', async () => {
  const user = userEvent.setup()
  await renderQuickStart({ baseUrl: GATEWAY })

  const chat = screen.getByRole('tabpanel')
  expect(chat).toHaveTextContent('/v1/chat/completions')

  await user.click(screen.getByRole('tab', { name: 'Claude Code' }))

  const claude = screen.getByRole('tabpanel')
  expect(claude).toHaveTextContent(`export ANTHROPIC_BASE_URL="${GATEWAY}"`)
  expect(claude).not.toHaveTextContent('/v1/chat/completions')
})

it('keeps the expected response collapsed until the reader asks for it', async () => {
  const user = userEvent.setup()
  await renderQuickStart({ baseUrl: GATEWAY })

  const trigger = screen.getByRole('button', {
    name: 'Show the expected response',
  })
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(screen.queryByText(/glad to meet you/i)).not.toBeInTheDocument()

  await user.click(trigger)

  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(screen.getByText(/"content": "Hi, glad to meet you."/)).toBeVisible()
})

it('leaves the model list as the check to run when a step fails', async () => {
  await renderQuickStart({ baseUrl: GATEWAY })

  const troubleshoot = screen.getByRole('region', {
    name: 'Check the connection',
  })
  expect(troubleshoot).toHaveTextContent(`curl ${GATEWAY}/v1/models`)
  expect(troubleshoot).toHaveTextContent('Authorization: Bearer $NEW_API_KEY')

  for (const name of [
    'Set the API key',
    'Choose the client you already use',
    'Send one message',
  ]) {
    expect(screen.getByRole('region', { name })).not.toHaveTextContent(
      '/v1/models'
    )
  }
})

it('names the model of the protocol each tab sends to', async () => {
  const user = userEvent.setup()
  await renderQuickStart({ baseUrl: GATEWAY })

  expect(screen.getByRole('tabpanel')).toHaveTextContent(
    fallbackModelOf('openai-chat')
  )

  await user.click(screen.getByRole('tab', { name: 'Gemini SDK' }))

  expect(screen.getByRole('tabpanel')).toHaveTextContent(
    fallbackModelOf('gemini')
  )
})

it('copies exactly the request the step shows', async () => {
  const user = userEvent.setup()
  await renderQuickStart({ baseUrl: GATEWAY })

  const shown = within(screen.getByRole('tabpanel')).getByRole(
    'code'
  ).textContent
  await user.click(screen.getByRole('button', { name: 'Copy cURL request' }))

  await expect(navigator.clipboard.readText()).resolves.toBe(shown)
})

it('lets the entry tabs list grow past the bar height the base style fixes', async () => {
  await renderQuickStart({ baseUrl: GATEWAY })

  const list = screen.getByRole('tablist', { name: 'Client entry points' })
  // `tabs.tsx` sets `group-data-horizontal/tabs:h-8` in the same specificity
  // band as a bare `h-auto`, so only this variant utility beside it wins.
  expect(list).toHaveClass('group-data-horizontal/tabs:h-auto')
})

it('opens the key page through the router instead of reloading the shell', async () => {
  const user = userEvent.setup()
  const { router } = await renderQuickStart({ baseUrl: GATEWAY })

  const link = screen.getByRole('link', { name: 'Create a key' })
  expect(link).toHaveAttribute('href', '/keys')

  await user.click(link)

  await waitFor(() => expect(router.state.location.pathname).toBe('/keys'))
})
