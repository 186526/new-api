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
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import { fixture } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('enabling catalogue search by keyboard adds only tools-search when the channel is saved', async () => {
  fixture.channel.type = 43
  fixture.channel.models = 'custom-model,tools-fetch'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')

  const toggle = screen.getByRole('switch', {
    name: 'Enable search middleware',
  })
  expect(toggle).not.toBeChecked()
  toggle.focus()
  await user.keyboard(' ')
  expect(toggle).toBeChecked()
  expect(put).not.toHaveBeenCalled()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/',
      expect.objectContaining({
        models: 'custom-model,tools-fetch,tools-search',
      }),
      expect.anything()
    )
  )
})

test('disabling search keeps its reusable mapping, fetch and unrelated mappings without a prompt to re-add search', async () => {
  fixture.channel.type = 57
  fixture.channel.models = 'tools-search,tools-fetch,custom-model'
  fixture.channel.model_mapping =
    '{"tools-search":"search-upstream","tools-fetch":"fetch-upstream","custom-model":"other-upstream"}'
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')

  const toggle = screen.getByRole('switch', {
    name: 'Enable search middleware',
  })
  expect(toggle).toBeChecked()
  await user.click(toggle)
  expect(toggle).not.toBeChecked()
  expect(
    screen.queryByRole('button', { name: 'Map search model' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(
    screen.queryByRole('button', { name: 'Add missing models' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() =>
    expect(put).toHaveBeenCalledWith(
      '/api/channel/',
      expect.objectContaining({
        models: 'tools-fetch,custom-model',
        model_mapping: fixture.channel.model_mapping,
      }),
      expect.anything()
    )
  )
})

test('saving another edit preserves channel tools when the capability endpoint fails', async () => {
  fixture.channel.type = 43
  fixture.channel.models = 'custom-model,tools-search,tools-fetch'
  fixture.channel.setting = JSON.stringify({
    websearch_provider: 'deepseek',
    websearch_cache_ttl_seconds: -1,
    websearch_fetch_cache_ttl_seconds: 0,
  })
  const get = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/tool_capabilities') {
      return { data: { success: false, message: 'Unavailable' } }
    }
    return get?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  const name = await screen.findByDisplayValue('Existing channel')
  expect(
    await screen.findByText('Channel tool capabilities are unavailable.')
  ).toBeVisible()
  await user.type(name, ' edited')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(api.get).toHaveBeenCalledWith(
    '/api/channel/tool_capabilities',
    expect.anything()
  )
  const payload = put.mock.calls[0]?.[1] as {
    name: string
    models: string
    setting: string
  }
  expect(payload.name).toBe('Existing channel edited')
  expect(payload.models).toBe(fixture.channel.models)
  expect(JSON.parse(payload.setting)).toMatchObject(
    JSON.parse(fixture.channel.setting)
  )
})

test('Codex search requires an inline upstream mapping before saving', async () => {
  fixture.channel.type = 57
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')

  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  await user.click(screen.getByRole('tab', { name: 'JSON' }))
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(
    screen.getByRole('switch', { name: 'Enable search middleware' })
  )
  const upstream = screen.getByRole('textbox', {
    name: 'Codex upstream search model',
  })
  expect(upstream).toHaveValue('')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() =>
    expect(upstream).toHaveAccessibleDescription(
      /Enter a valid upstream model for Codex search/
    )
  )
  expect(upstream).toHaveAttribute('aria-invalid', 'true')
  expect(put).not.toHaveBeenCalled()
  await user.type(upstream, 'operator-selected-model')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as {
    models: string
    model_mapping: string
  }
  expect(payload.models).toBe('custom-model,tools-search')
  expect(JSON.parse(payload.model_mapping)).toEqual({
    'tools-search': 'operator-selected-model',
  })
})

test('ordinary presets, clearing and pasted models do not change tool capabilities', async () => {
  fixture.channel.type = 43
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/models') {
      return {
        data: {
          success: true,
          data: [
            { id: 'tools-search' },
            { id: 'tools-fetch' },
            { id: 'preset-model' },
          ],
        },
      }
    }
    return originalGet?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')

  const toggle = screen.getByRole('switch', {
    name: 'Enable search middleware',
  })
  const preset = screen.getByRole('button', { name: 'Fill Related Models' })
  await waitFor(() => expect(preset).toBeEnabled())
  await user.click(preset)
  expect(toggle).not.toBeChecked()
  const fetchToggle = screen.getByRole('switch', { name: 'Enable web fetch' })
  expect(fetchToggle).not.toBeChecked()
  await user.click(toggle)
  await user.click(preset)
  expect(toggle).toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Clear All' }))
  expect(toggle).toBeChecked()
  const modelInput = screen.getByRole('combobox', {
    name: 'Select models or add custom ones',
  })
  await user.click(modelInput)
  await user.paste('tools-search,tools-fetch,manual-model')
  await user.keyboard('{Escape}')
  expect(toggle).toBeChecked()
  expect(fetchToggle).not.toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))

  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    models: 'manual-model,tools-search',
  })
})
