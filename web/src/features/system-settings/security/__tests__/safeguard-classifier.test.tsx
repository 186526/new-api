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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { safeguardClassifierDefaults } from '../safeguard-classifier-defaults'
import { SafeguardClassifierSection } from '../safeguard-classifier-section'

type Defaults = ReturnType<typeof safeguardClassifierDefaults>

function jsonResponse(response: unknown) {
  return { data: response }
}

function renderSection(overrides: Partial<Defaults> = {}) {
  const defaults = { ...safeguardClassifierDefaults(), ...overrides }
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })

  function Fixture() {
    const [actions, setActions] = useState<HTMLDivElement | null>(null)
    return (
      <SettingsPageProvider actionsContainer={actions}>
        <div ref={setActions} />
        <SafeguardClassifierSection defaultValues={defaults} />
      </SettingsPageProvider>
    )
  }

  render(
    <QueryClientProvider client={queryClient}>
      <Fixture />
    </QueryClientProvider>
  )
  return userEvent.setup()
}

function mockCatalog() {
  vi.spyOn(api, 'get').mockImplementation(async (url: string) => {
    if (url === '/api/models/') {
      return jsonResponse({
        success: true,
        data: {
          total: 2,
          page: 1,
          page_size: 100,
          items: [
            {
              id: 1,
              model_name: 'decision-model',
              supported_endpoints: ['systemone'],
            },
            {
              id: 2,
              model_name: 'chat-model',
              supported_endpoints: ['openai'],
            },
          ],
        },
      })
    }
    if (url === '/api/group/') {
      return jsonResponse({ success: true, data: ['default', 'vip'] })
    }
    return jsonResponse({ success: true, data: [] })
  })
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('safeguard classifier settings', () => {
  it('filters the model list by backend', async () => {
    mockCatalog()
    const user = renderSection({
      'safeguard_setting.backend': 'systemone',
      'safeguard_setting.model': 'decision-model',
    })

    const modelSelect = await screen.findByRole('combobox', {
      name: 'Judge model',
    })
    await waitFor(() =>
      expect(within(modelSelect).getAllByRole('option')).toHaveLength(2)
    )
    expect(
      within(modelSelect).getByRole('option', { name: 'decision-model' })
    ).toBeInTheDocument()

    await user.click(screen.getByRole('radio', { name: 'LLM' }))

    await waitFor(() =>
      expect(within(modelSelect).getAllByRole('option')).toHaveLength(3)
    )
    expect(
      within(modelSelect).getByRole('option', { name: 'chat-model' })
    ).toBeInTheDocument()
    expect(screen.getByLabelText('Custom policy prompt')).toBeVisible()
  })

  it('blocks a save when the LLM backend has no model', async () => {
    mockCatalog()
    const put = vi.spyOn(api, 'put')
    const user = renderSection({
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.model': '',
      'safeguard_setting.group': 'default',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    expect(
      await screen.findByText('Enter a model for the LLM backend.')
    ).toBeVisible()
    expect(put).not.toHaveBeenCalled()
  })

  it('saves the whole policy once', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.model': 'chat-model',
      'safeguard_setting.group': 'vip',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [path, body] = put.mock.calls[0]
    expect(path).toBe('/api/option/batch')
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toHaveLength(14)
    expect(saved).toEqual(
      expect.arrayContaining([
        { key: 'safeguard_setting.backend', value: 'llm' },
        { key: 'safeguard_setting.model', value: 'chat-model' },
        { key: 'safeguard_setting.group', value: 'vip' },
        { key: 'safeguard_setting.flagged_action', value: 'annotate' },
        { key: 'safeguard_setting.transcript_chars', value: 24000 },
      ])
    )
  })
})
