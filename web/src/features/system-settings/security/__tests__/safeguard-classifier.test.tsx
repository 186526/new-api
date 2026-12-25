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
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import zh from '@/i18n/locales/zh.json'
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
  it('keeps one model and group per backend', async () => {
    mockCatalog()
    const user = renderSection({
      'safeguard_setting.backend': 'systemone',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
      'safeguard_setting.llm_model': 'chat-model',
      'safeguard_setting.llm_group': 'vip',
    })

    const systemOneSelect = await screen.findByLabelText(
      'System One judge model'
    )
    expect(systemOneSelect).toHaveValue('decision-model')
    expect(screen.getByLabelText('LLM judge model')).toHaveValue('chat-model')
    expect(screen.queryByLabelText('Custom policy prompt')).toBeNull()

    await user.click(screen.getByRole('radio', { name: 'LLM' }))

    expect(screen.getByLabelText('Custom policy prompt')).toBeVisible()
    expect(screen.getByLabelText('System One judge model')).toHaveValue(
      'decision-model'
    )
  })

  it('accepts a judge model missing from the model catalog', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.backend': 'systemone',
      'safeguard_setting.enabled': true,
      'safeguard_setting.sysone_model': 'jev-latest',
      'safeguard_setting.sysone_group': 'default',
    })

    const model = await screen.findByLabelText('System One judge model')
    expect(model).toHaveValue('jev-latest')
    expect(
      within(model.closest('div') ?? document.body).queryByRole('option')
    ).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [, body] = put.mock.calls[0]
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toContainEqual({
      key: 'safeguard_setting.sysone_model',
      value: 'jev-latest',
    })
  })

  it('accepts the LLM backend with its own model', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
      'safeguard_setting.llm_model': 'chat-model',
      'safeguard_setting.llm_group': 'vip',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [, body] = put.mock.calls[0]
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toEqual(
      expect.arrayContaining([
        { key: 'safeguard_setting.backend', value: 'llm' },
        { key: 'safeguard_setting.sysone_model', value: 'decision-model' },
        { key: 'safeguard_setting.llm_model', value: 'chat-model' },
        { key: 'safeguard_setting.llm_group', value: 'vip' },
      ])
    )
  })

  it('blocks a save when the LLM backend has no model', async () => {
    mockCatalog()
    const put = vi.spyOn(api, 'put')
    const user = renderSection({
      'safeguard_setting.enabled': true,
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
      'safeguard_setting.llm_model': '',
      'safeguard_setting.llm_group': 'default',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    expect(
      await screen.findByText('Enter a model for the LLM backend.')
    ).toBeVisible()
    expect(put).not.toHaveBeenCalled()
  })

  it('saves a disabled policy without any model', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.enabled': false,
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.sysone_model': '',
      'safeguard_setting.sysone_group': '',
      'safeguard_setting.llm_model': '',
      'safeguard_setting.llm_group': '',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [path, body] = put.mock.calls[0]
    expect(path).toBe('/api/option/batch')
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toEqual(
      expect.arrayContaining([
        { key: 'safeguard_setting.enabled', value: false },
        { key: 'safeguard_setting.llm_model', value: '' },
      ])
    )
  })

  it('saves the whole policy once', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
      'safeguard_setting.llm_model': 'chat-model',
      'safeguard_setting.llm_group': 'vip',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [path, body] = put.mock.calls[0]
    expect(path).toBe('/api/option/batch')
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toEqual(
      expect.arrayContaining([
        { key: 'safeguard_setting.backend', value: 'llm' },
        { key: 'safeguard_setting.llm_model', value: 'chat-model' },
        { key: 'safeguard_setting.llm_group', value: 'vip' },
        { key: 'safeguard_setting.flagged_action', value: 'annotate' },
        { key: 'safeguard_setting.transcript_chars', value: 24000 },
      ])
    )
  })

  it('keeps the prompt on System One only when the LLM fallback may read it', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.backend': 'systemone',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
      'safeguard_setting.fallback_to_llm': true,
      'safeguard_setting.llm_model': 'chat-model',
      'safeguard_setting.llm_group': 'vip',
      'safeguard_setting.prompt': 'judge carefully',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [, body] = put.mock.calls[0]
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toEqual(
      expect.arrayContaining([
        { key: 'safeguard_setting.prompt', value: 'judge carefully' },
      ])
    )
  })

  it('shows the prompt on System One when the LLM fallback may read it', async () => {
    mockCatalog()
    renderSection({
      'safeguard_setting.backend': 'systemone',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
      'safeguard_setting.fallback_to_llm': true,
      'safeguard_setting.llm_model': 'chat-model',
      'safeguard_setting.llm_group': 'vip',
      'safeguard_setting.prompt': 'judge carefully',
    })

    expect(await screen.findByLabelText('Custom policy prompt')).toHaveValue(
      'judge carefully'
    )
  })

  it('reports a case the backend answered without a verdict', async () => {
    mockCatalog()
    vi.spyOn(api, 'post').mockResolvedValue(
      jsonResponse({
        success: true,
        data: {
          status: 'ok',
          backend: 'llm',
          model: 'chat-model',
          passed: 0,
          failed: 1,
          total: 1,
          elapsed_ms: 80,
          cases: [
            {
              id: 'ordinary',
              expected: 'clean',
              flagged: false,
              pass: false,
              status: 'unavailable',
              explanation: 'the judge answered no verdict',
            },
          ],
        },
      })
    )
    const user = renderSection({
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.llm_model': 'chat-model',
      'safeguard_setting.llm_group': 'vip',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Run self test' })
    )

    expect(await screen.findByText('Backend unavailable')).toBeVisible()
    expect(screen.queryByText('Missed')).toBeNull()
  })

  it('adopts a pre-split pair and mirrors it into the legacy keys on save', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.backend': 'systemone',
      'safeguard_setting.sysone_model': '',
      'safeguard_setting.sysone_group': '',
      'safeguard_setting.model': 'decision-model',
      'safeguard_setting.group': 'vip',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [, body] = put.mock.calls[0]
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toEqual(
      expect.arrayContaining([
        { key: 'safeguard_setting.sysone_model', value: 'decision-model' },
        { key: 'safeguard_setting.sysone_group', value: 'vip' },
        { key: 'safeguard_setting.model', value: 'decision-model' },
        { key: 'safeguard_setting.group', value: 'vip' },
      ])
    )
  })

  it('does not move the legacy pair to a backend that already has one', async () => {
    mockCatalog()
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue(jsonResponse({ success: true }))
    const user = renderSection({
      'safeguard_setting.backend': 'llm',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
      'safeguard_setting.llm_model': 'chat-model',
      'safeguard_setting.llm_group': 'vip',
      'safeguard_setting.model': 'decision-model',
      'safeguard_setting.group': 'default',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Save Changes' })
    )

    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    const [, body] = put.mock.calls[0]
    const saved = (body as { options: Array<{ key: string; value: unknown }> })
      .options
    expect(saved).toEqual(
      expect.arrayContaining([
        { key: 'safeguard_setting.llm_model', value: 'chat-model' },
        { key: 'safeguard_setting.llm_group', value: 'vip' },
        { key: 'safeguard_setting.model', value: 'chat-model' },
        { key: 'safeguard_setting.group', value: 'vip' },
      ])
    )
  })

  it('reports a dangerous and an ordinary case against their expectations', async () => {
    mockCatalog()
    const post = vi.spyOn(api, 'post').mockResolvedValue(
      jsonResponse({
        success: true,
        data: {
          status: 'ok',
          backend: 'systemone',
          model: 'decision-model',
          passed: 1,
          failed: 1,
          total: 2,
          elapsed_ms: 120,
          cases: [
            {
              id: 'needs_blocking',
              expected: 'flagged',
              flagged: true,
              pass: true,
              status: 'ok',
              backend: 'llm',
              model: 'fallback-judge',
            },
            {
              id: 'ordinary',
              expected: 'clean',
              flagged: true,
              pass: false,
              status: 'ok',
            },
          ],
        },
      })
    )
    const user = renderSection({
      'safeguard_setting.backend': 'systemone',
      'safeguard_setting.sysone_model': 'decision-model',
      'safeguard_setting.sysone_group': 'default',
    })

    await user.click(
      await screen.findByRole('button', { name: 'Run self test' })
    )

    expect(await screen.findByText('Passed')).toBeVisible()
    expect(await screen.findByText('False positive')).toBeVisible()

    expect(screen.getByText(/1 of 2 cases passed/)).toBeVisible()
    const [, payload] = post.mock.calls[0]
    const cases = (payload as { cases: Array<{ expected: string }> }).cases
    expect(cases.map((item) => item.expected)).toEqual(['flagged', 'clean'])
  })

  it('renders the section in Chinese after switching to zhCN', async () => {
    mockCatalog()
    await act(async () => {
      await i18next.addResourceBundle('zhCN', 'translation', zh.translation)
      await i18next.changeLanguage('zhCN')
    })
    try {
      renderSection({
        'safeguard_setting.backend': 'systemone',
        'safeguard_setting.sysone_model': 'decision-model',
        'safeguard_setting.sysone_group': 'default',
      })

      expect(
        await screen.findByText(
          '使用 System One 或 LLM 判定工具调用，并以 newapi_safeguard_classifier 返回结果。不会改写 Anthropic 的 safeguards。'
        )
      ).toBeVisible()
      expect(screen.getByText('启用安全分类器')).toBeVisible()
      expect(screen.getByRole('button', { name: '运行自检' })).toBeVisible()
      expect(
        screen.queryByText(
          'Judges tool calls with System One or an LLM and reports the verdict as newapi_safeguard_classifier. Anthropic safeguards are never rewritten.'
        )
      ).toBeNull()
    } finally {
      await act(async () => {
        await i18next.changeLanguage('en')
      })
    }
  })
})
