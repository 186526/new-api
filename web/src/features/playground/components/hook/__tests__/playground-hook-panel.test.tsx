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
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { PlaygroundHookPanel } from '../playground-hook-panel'

vi.mock('@/lib/api', () => ({
  api: { post: vi.fn() },
}))

afterEach(() => {
  cleanup()
  vi.mocked(api.post).mockReset()
})

function renderPanel() {
  render(
    <PlaygroundHookPanel
      open
      onOpenChange={() => undefined}
      requestBody='{"model":"gpt-test","messages":[]}'
      model='gpt-test'
      group='default'
    />
  )
}

it('runs a request script against the draft body', async () => {
  const user = userEvent.setup()
  vi.mocked(api.post).mockResolvedValue({
    data: {
      success: true,
      data: {
        result: { action: 'rewrite', model: 'gpt-mini' },
        duration_ms: 4,
      },
    },
  })
  renderPanel()

  await user.click(screen.getByRole('button', { name: 'Run' }))

  expect(api.post).toHaveBeenCalledWith('/pg/hookjs/test', {
    mode: 'request',
    script: expect.stringContaining('function requestHook'),
    body: { model: 'gpt-test', messages: [] },
    model: 'gpt-test',
    group: 'default',
  })
  const result = await screen.findByRole('region', { name: 'Result' })
  expect(result).toHaveTextContent('rewrite')
  expect(result).toHaveTextContent('gpt-mini')
  await user.click(screen.getByRole('button', { name: 'Mask a ticket number' }))
  expect(
    screen.queryByRole('region', { name: 'Result' })
  ).not.toBeInTheDocument()
})

it('lists the label of each redaction hit', async () => {
  const user = userEvent.setup()
  vi.mocked(api.post).mockResolvedValue({
    data: {
      success: true,
      data: {
        result: [
          { id: 0, start: 4, end: 9, label: 'ticket', restorable: true },
        ],
        duration_ms: 2,
      },
    },
  })
  renderPanel()

  await user.click(screen.getByRole('combobox', { name: 'Mode' }))
  await user.click(screen.getByRole('option', { name: 'Redaction' }))
  await user.click(screen.getByRole('button', { name: 'Run' }))

  expect(api.post).toHaveBeenCalledWith(
    '/pg/hookjs/test',
    expect.objectContaining({
      mode: 'redact',
      body: { texts: [expect.any(String)] },
    })
  )
  const result = await screen.findByRole('region', { name: 'Result' })
  expect(result).toHaveTextContent('ticket [4, 9)')
})

it('shows a compile error with its line', async () => {
  const user = userEvent.setup()
  vi.mocked(api.post).mockRejectedValue({
    response: {
      data: { success: false, message: 'Unexpected token', line: 3 },
    },
  })
  renderPanel()

  await user.click(screen.getByRole('button', { name: 'Run' }))

  const alert = await screen.findByRole('alert')
  expect(alert).toHaveTextContent('Unexpected token')
  expect(alert).toHaveTextContent('3')
})
