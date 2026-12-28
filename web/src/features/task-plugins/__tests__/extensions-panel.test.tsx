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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import ExtensionsPanel from '../components/extensions-panel'

const client = new QueryClient({
  defaultOptions: { queries: { retry: false } },
})
function setup(kind = 'request') {
  const plugin = { kind, key: 'demo', sha256: 'f'.repeat(64) }
  const data = {
    releases: [
      { ...plugin, id: 2, version: '2.0' },
      { ...plugin, id: 1, version: '1.0' },
    ],
    bindings: [
      {
        id: 88,
        release_id: 2,
        enabled: true,
        name: 'example',
        model: 'model1',
        channel_id: 6,
      },
    ],
    nodes: [
      { node_name: 'a', revision: 'v1' },
      { node_name: 'b', revision: 'v2' },
      { node_name: 'c', revision: '' },
    ],
    revision: 'v1',
  }
  vi.spyOn(api, 'get').mockResolvedValue({ data: { success: true, data } })
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true, data: { result: 'preview' } } })
  render(
    <QueryClientProvider client={client}>
      <ExtensionsPanel />
    </QueryClientProvider>
  )
  return { user: userEvent.setup(), post }
}
afterEach(() => {
  client.clear()
  vi.restoreAllMocks()
})

test('compares reported node revisions and preserves unknown state', async () => {
  setup()
  expect(await screen.findByText('Version mismatch')).toBeVisible()
  expect(screen.getByText('In sync')).toBeVisible()
  expect(screen.getByText('Unknown')).toBeVisible()
})

test('rolls back an instance and disables it without overwriting stored configuration', async () => {
  const { user, post } = setup()
  await user.click(await screen.findByRole('button', { name: 'Edit' }))
  await user.click(screen.getByRole('combobox', { name: 'Select version' }))
  await user.click(screen.getByRole('option', { name: '1.0' }))
  await user.click(screen.getByRole('switch', { name: 'Enabled' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(post).not.toHaveBeenCalled()
  await user.click(await screen.findByRole('button', { name: 'Confirm' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/plugin/task/extensions/bind',
      {
        id: 88,
        release_id: 1,
        name: 'example',
        channel_id: 6,
        enabled: false,
        model: 'model1',
        confirmed: true,
      },
      expect.objectContaining({ timeout: 30000 })
    )
  )
  expect(post.mock.calls[0][1]).not.toHaveProperty('config')
})

test('tests a sample without enabling an unbound request extension', async () => {
  const { user, post } = setup()
  await user.click(
    (await screen.findAllByRole('button', { name: 'Add instance' }))[0]
  )
  expect(screen.getByRole('switch', { name: 'Enabled' })).not.toBeChecked()
  await user.click(screen.getByRole('combobox', { name: 'Stage' }))
  await user.click(screen.getByRole('option', { name: 'reply' }))
  await user.click(screen.getByRole('button', { name: 'Run test' }))
  expect(await screen.findByText(/preview/)).toBeVisible()
  expect(post).toHaveBeenCalledWith(
    '/api/plugin/task/extensions/test',
    { release_id: 2, config: {}, body: {}, stage: 'reply' },
    expect.objectContaining({ timeout: 30000 })
  )
})

test('previews provider JSON without enabling a channel or selecting a stage', async () => {
  const { user, post } = setup('provider')
  await user.click(
    (await screen.findAllByRole('button', { name: 'Add instance' }))[0]
  )
  expect(screen.queryByRole('combobox', { name: 'Stage' })).toBeNull()
  const sample = screen.getByLabelText('Sample request')
  await user.clear(sample)
  await user.paste('{"model":"demo"}')
  await user.click(screen.getByRole('button', { name: 'Run test' }))
  expect(await screen.findByText(/preview/)).toBeVisible()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/plugin/task/extensions/test',
    expect.objectContaining({ release_id: 2, body: { model: 'demo' } }),
    expect.objectContaining({ timeout: 30000 })
  )
})

test('requires channel binding for an enabled provider and rejects non-object configuration', async () => {
  const { user, post } = setup('provider')
  await user.click(
    (await screen.findAllByRole('button', { name: 'Add instance' }))[0]
  )
  await user.type(screen.getByLabelText('Name'), 'unique')
  await user.click(screen.getByRole('switch', { name: 'Enabled' }))
  await user.click(screen.getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('Invalid channel ID')).toBeVisible()
  const config = screen.getByLabelText('Configuration')
  await user.clear(config)
  await user.type(config, 'null')
  await user.click(screen.getByRole('button', { name: 'Run test' }))
  expect(await screen.findByText('Enter a JSON object')).toBeVisible()
  expect(post).not.toHaveBeenCalled()
})
