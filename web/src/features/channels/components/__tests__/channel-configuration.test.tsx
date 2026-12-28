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
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { createAppQueryClient } from '@/lib/query-client'

import { CHANNEL_TYPE_SGLANG, CHANNEL_TYPE_VLLM } from '../../constants'
import { fixture, deferredResponse } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('changing built-in providers updates server-provided URL placeholders without replacing the draft address', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^DeepSeek / }))
  const address = screen.getByRole('textbox', { name: 'Base URL' })
  await waitFor(() =>
    expect(address).toHaveAttribute(
      'placeholder',
      'https://deepseek.server.example'
    )
  )
  expect(address).toHaveValue('')
  await user.type(address, 'https://custom.example')

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^Gemini / }))
  const geminiAddress = screen.getByRole('textbox', { name: 'Base URL' })
  expect(geminiAddress).toHaveAttribute(
    'placeholder',
    'https://gemini.server.example'
  )
  expect(geminiAddress).toHaveValue('https://custom.example')
  await user.clear(geminiAddress)
  expect(geminiAddress).toHaveValue('')

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^New API / }))
  expect(screen.getByRole('textbox', { name: 'Base URL' })).toHaveAttribute(
    'placeholder',
    'Leave empty to use default'
  )
})

test.each([
  {
    type: 43,
    label: /^Base URL$/,
    url: 'https://deepseek.server.example',
    savedUrl: '',
  },
  {
    type: 22,
    label: /^Private Deployment URL$/,
    url: 'https://fastgpt.server.example/api/openapi',
    savedUrl: '',
  },
  {
    type: 45,
    label: /^API Base URL/,
    url: 'https://volcengine.server.example',
    savedUrl: 'https://custom.example',
  },
  {
    type: CHANNEL_TYPE_VLLM,
    label: /^Base URL/,
    url: 'vLLM server address, without /v1',
    savedUrl: 'http://localhost:8000',
  },
  {
    type: CHANNEL_TYPE_SGLANG,
    label: /^Base URL/,
    url: 'SGLang server address, without /v1',
    savedUrl: 'http://localhost:30000',
  },
])(
  'editing type $type keeps the URL placeholder out of the saved address',
  async ({ type, label, url, savedUrl }) => {
    fixture.channel.type = type
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await screen.findByDisplayValue('Existing channel')
    if (type === 45) {
      const addressLabel = screen.getByText('API Base URL')
      for (let click = 0; click < 10; click++) {
        fireEvent.click(addressLabel)
      }
    }
    const address = screen.getByRole('textbox', { name: label })
    await waitFor(() => expect(address).toHaveAttribute('placeholder', url))
    expect(address).toHaveValue('https://saved.example')
    await user.clear(address)
    expect(address).toHaveValue('')
    if (savedUrl) await user.type(address, savedUrl)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({ id: 42, base_url: savedUrl })
  }
)

test('an unavailable default URL endpoint keeps the fallback placeholder and allows saving a custom address', async () => {
  const onInternalServerError = vi.fn()
  fixture.client = createAppQueryClient(onInternalServerError)
  const originalGet = vi.mocked(api.get).getMockImplementation()
  vi.mocked(api.get).mockImplementation(async (url, config) => {
    if (url === '/api/channel/default_base_urls') {
      throw Object.assign(new Error('Endpoint unavailable'), {
        response: { status: 500 },
      })
    }
    return originalGet?.(url, config)
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const address = screen.getByRole('textbox', { name: 'Base URL' })
  expect(address).toHaveAttribute('placeholder', 'Leave empty to use default')
  expect(address).toHaveValue('https://saved.example')
  await user.clear(address)
  await user.type(address, 'https://custom.example')
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({
    id: 42,
    base_url: 'https://custom.example',
  })
  expect(api.get).toHaveBeenCalledWith('/api/channel/default_base_urls')
  expect(onInternalServerError).not.toHaveBeenCalled()
})

test('model mapping help opens on click, stays open after pointer exit, and closes without dismissing the channel', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  const trigger = screen.getByRole('button', {
    name: 'How model mapping works',
  })
  expect(trigger).toHaveAttribute('type', 'button')
  expect(trigger).toHaveClass('size-4')
  expect(trigger).toHaveAttribute('aria-expanded', 'false')

  await user.click(trigger)
  const help = await screen.findByRole('dialog', { name: 'Request flow' })
  expect(trigger).toHaveAttribute('aria-expanded', 'true')
  expect(within(help).getByText('client-model')).toBeVisible()
  expect(within(help).getByText('upstream-model')).toBeVisible()
  await user.unhover(trigger)
  expect(help).toBeVisible()

  await user.keyboard('{Escape}')
  await waitFor(() => expect(help).not.toBeInTheDocument())
  expect(trigger).toHaveFocus()
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
  expect(screen.getByRole('dialog', { name: 'Edit Channel' })).toBeVisible()
})

test('model mapping help supports keyboard activation and wraps long model names within the viewport', async () => {
  fixture.channel.model_mapping =
    '{"customer-production-reasoning-model-alias":"provider/region/deployment/production-reasoning-model-version"}'
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  const trigger = screen.getByRole('button', {
    name: 'How model mapping works',
  })
  trigger.focus()
  await user.keyboard('{Enter}')
  const help = await screen.findByRole('dialog', { name: 'Request flow' })
  expect(help).toHaveClass(
    'flex-col',
    'w-96',
    'max-w-[calc(100vw-2rem)]',
    'text-sm'
  )
  expect(
    within(help).getByText('customer-production-reasoning-model-alias')
  ).toHaveClass('wrap-anywhere')
  expect(
    within(help).getByText(
      'provider/region/deployment/production-reasoning-model-version'
    )
  ).toHaveClass('wrap-anywhere')

  await user.keyboard('{Escape}')
  await waitFor(() => expect(help).not.toBeInTheDocument())
  await user.keyboard(' ')
  expect(
    await screen.findByRole('dialog', { name: 'Request flow' })
  ).toBeVisible()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'Request flow' })
    ).not.toBeInTheDocument()
  )
  expect(trigger).toHaveAttribute('aria-expanded', 'false')
})

test('an invalid setting in another category is revealed and focused on submission', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'secret' },
  })
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  fireEvent.change(screen.getByLabelText('Proxy Address'), {
    target: { value: 'invalid-proxy' },
  })
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() =>
    expect(screen.getByLabelText('Proxy Address')).toHaveFocus()
  )
  expect(screen.getByRole('tab', { name: /Other Settings/ })).toHaveAttribute(
    'aria-selected',
    'true'
  )
  expect(screen.getByLabelText('Proxy Address')).toHaveAttribute(
    'aria-invalid',
    'true'
  )
})

test.each([
  ['batch', 'Batch Add (one key per line)'],
  ['multi_to_single', 'Multi-Key Mode (multiple keys, one channel)'],
])('plugin creation preserves the %s request contract', async (mode, label) => {
  const post = vi
    .spyOn(api, 'post')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  await user.click(screen.getByRole('combobox', { name: 'Add Mode' }))
  await user.click(screen.getByRole('option', { name: label }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'first-key\nsecond-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/channel',
      expect.objectContaining({
        mode,
        channel: expect.objectContaining({
          key: 'first-key\nsecond-key',
          type: 61,
        }),
      }),
      expect.anything()
    )
  )
})

test('a failed creation keeps its draft and prevents duplicate submission while pending', async () => {
  const reply = deferredResponse<{
    data: { success: boolean; message: string }
  }>()
  const post = vi.spyOn(api, 'post').mockReturnValue(reply.promise)
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /Video A/ }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'keep-secret' },
  })
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  expect(screen.getByRole('button', { name: 'Create Channel' })).toBeDisabled()
  await user.click(screen.getByRole('button', { name: 'Create Channel' }))
  expect(post).toHaveBeenCalledTimes(1)
  await act(async () => {
    reply.resolve({
      data: { success: false, message: 'Upstream configuration rejected' },
    })
    await reply.promise
  })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Create Channel' })).toBeEnabled()
  )
  expect(screen.getByLabelText('API Key *')).toHaveValue('keep-secret')
  expect(screen.getByLabelText('Name *')).toHaveValue('Video A')
})

test('model discovery discards a response for old credentials and retains manually selected models', async () => {
  const oldReply = deferredResponse<{
    data: { success: boolean; data: string[] }
  }>()
  vi.spyOn(api, 'post')
    .mockReturnValueOnce(oldReply.promise)
    .mockResolvedValueOnce({
      data: { success: true, data: ['current-upstream-model'] },
    })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'first-key' },
  })
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'custom-model,'
  )
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(await screen.findByText('Fetching models...')).toBeVisible()
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'next-key' },
  })
  await act(async () => {
    oldReply.resolve({ data: { success: true, data: ['old-upstream-model'] } })
    await oldReply.promise
  })
  expect(screen.queryByText('old-upstream-model')).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Fetch Models' }))
  await user.click(
    await screen.findByRole('checkbox', { name: 'current-upstream-model' })
  )
  expect(
    screen.getByRole('button', { name: 'current-upstream-model' })
  ).toBeVisible()
  expect(screen.getByText('custom-model')).toBeVisible()
})

test('model discovery reports failures inline and allows an empty result to fall back to manual models', async () => {
  vi.spyOn(api, 'post')
    .mockResolvedValueOnce({
      data: { success: false, message: 'Upstream rejected the key' },
    })
    .mockResolvedValueOnce({ data: { success: true, data: [] } })
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: /^OpenAI / }))
  fireEvent.change(screen.getByLabelText('API Key *'), {
    target: { value: 'test-key' },
  })
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(await screen.findByText('Upstream rejected the key')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(
    await screen.findByText('No models returned by the upstream')
  ).toBeVisible()
  await user.type(
    screen.getByRole('combobox', { name: 'Select models or add custom ones' }),
    'custom-model,'
  )
  await user.keyboard('{Escape}')
  expect(screen.getByRole('button', { name: 'custom-model' })).toBeVisible()
})
