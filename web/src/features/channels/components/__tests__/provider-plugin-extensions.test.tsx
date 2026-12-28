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
import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { expect, test, vi } from 'vitest'

import type { TaskPluginOption } from '../../api'
import { ChannelProviderPicker } from '../drawers/channel-provider-picker'

const migratedProviders = [
  { type: 36, label: 'SunoAPI', key: 'sunoapi' },
  { type: 50, label: 'Kling', key: 'kling' },
  { type: 51, label: 'Jimeng', key: 'jimeng' },
  { type: 52, label: 'Vidu', key: 'vidu' },
  { type: 54, label: 'Doubao', key: 'doubao' },
  { type: 55, label: 'Sora', key: 'sora' },
]
const migratedPlugins = migratedProviders.map((provider) => ({
  key: provider.key,
  name: `${provider.label} Tasks`,
  icon: 'text',
  models: ['video-model'],
}))

const extensionPlugin: TaskPluginOption = {
  key: 'sora',
  name: 'Sora Video',
  icon: 'text',
  description: { en: 'Video generation', zh: '视频生成' },
  channelTypes: [1, 55],
  models: ['sora-2'],
}

test('plugin extensions keep built-in and independent plugin choices distinct in every category', async () => {
  const select = vi.fn()
  const user = userEvent.setup()
  render(
    <ChannelProviderPicker
      isCreating
      currentProvider={{ kind: 'builtin', type: 1 }}
      plugins={[extensionPlugin]}
      canBindPlugin
      loading={false}
      failed={false}
      disabled={false}
      onRetry={vi.fn()}
      onSelect={select}
    />
  )
  const builtin = screen.getByRole('option', { name: 'OpenAI Built-in #1' })
  expect(builtin).toHaveClass('min-h-24', 'md:min-h-32')
  expect(builtin).toHaveAttribute('aria-current', 'true')
  const extension = within(builtin).getByLabelText('Plugin extensions')
  expect(extension).toHaveTextContent('Sora Video')
  expect(extension).toHaveClass('text-muted-foreground', 'min-w-0')
  expect(within(extension).getByText('Sora Video')).toHaveClass('truncate')
  expect(extension).toHaveAttribute('title', 'Sora Video · Video generation')
  expect(
    within(builtin).queryByText('Supports plugin extensions')
  ).not.toBeInTheDocument()
  expect(builtin).not.toHaveTextContent('Video generation')
  expect(builtin).toHaveAccessibleDescription(/Sora Video.*Video generation/)
  expect(
    screen.getByRole('option', { name: 'Sora Video Plugin sora' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'Sora Built-in #55' })
  ).not.toBeInTheDocument()
  await user.click(builtin)
  expect(select).toHaveBeenLastCalledWith({ kind: 'builtin', type: 1 })
  await user.click(screen.getByRole('tab', { name: 'Built-in' }))
  expect(
    screen.getByRole('option', { name: 'OpenAI Built-in #1' })
  ).toBeVisible()
  expect(
    screen.queryByRole('option', { name: 'Sora Video Plugin sora' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: 'Plugins' }))
  expect(
    screen.queryByRole('option', { name: 'OpenAI Built-in #1' })
  ).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('option', { name: 'Sora Video Plugin sora' })
  )
  expect(select).toHaveBeenLastCalledWith({ kind: 'plugin', key: 'sora' })
})

test.each(['Sora Video', 'sora'])(
  'searching extension %s finds both its built-in provider and independent plugin',
  async (searchText) => {
    const user = userEvent.setup()
    render(
      <ChannelProviderPicker
        isCreating
        plugins={[extensionPlugin]}
        canBindPlugin
        loading={false}
        failed={false}
        disabled={false}
        onRetry={vi.fn()}
        onSelect={vi.fn()}
      />
    )
    await user.type(screen.getByRole('combobox'), searchText)
    expect(screen.getAllByRole('option')).toHaveLength(2)
    expect(
      screen.getByRole('option', { name: 'OpenAI Built-in #1' })
    ).toBeVisible()
    expect(
      screen.getByRole('option', { name: 'Sora Video Plugin sora' })
    ).toBeVisible()
  }
)

test.each([
  { name: 'loading', loading: true, failed: false, canBindPlugin: true },
  { name: 'failed', loading: false, failed: true, canBindPlugin: true },
  { name: 'unpermitted', loading: false, failed: false, canBindPlugin: false },
  {
    name: 'missing metadata',
    loading: false,
    failed: false,
    canBindPlugin: true,
  },
])(
  'built-in providers omit extension claims when metadata is $name',
  (state) => {
    render(
      <ChannelProviderPicker
        isCreating
        plugins={[
          {
            ...extensionPlugin,
            channelTypes:
              state.name === 'missing metadata'
                ? undefined
                : extensionPlugin.channelTypes,
          },
        ]}
        canBindPlugin={state.canBindPlugin}
        loading={state.loading}
        failed={state.failed}
        disabled={false}
        onRetry={vi.fn()}
        onSelect={vi.fn()}
      />
    )
    expect(
      screen.getByRole('option', { name: 'OpenAI Built-in #1' })
    ).toBeVisible()
    expect(screen.queryByLabelText('Plugin extensions')).not.toBeInTheDocument()
  }
)

test('extension associations follow declared types and exclude legacy task-only types', () => {
  render(
    <ChannelProviderPicker
      plugins={[
        { ...extensionPlugin, name: 'OpenAI', channelTypes: [24, 55, 61, 999] },
      ]}
      canBindPlugin
      loading={false}
      failed={false}
      disabled={false}
      onRetry={vi.fn()}
      onSelect={vi.fn()}
    />
  )
  const gemini = screen.getByRole('option', { name: 'Gemini Built-in #24' })
  expect(within(gemini).getByLabelText('Plugin extensions')).toBeVisible()
  for (const name of [
    'OpenAI Built-in #1',
    'Sora Built-in #55',
    'OpenAI Plugin sora',
  ]) {
    expect(
      within(screen.getByRole('option', { name })).queryByLabelText(
        'Plugin extensions'
      )
    ).not.toBeInTheDocument()
  }
})

test('creation replaces migrated built-ins with their plugins in both all and built-in categories', async () => {
  const user = userEvent.setup()
  render(
    <ChannelProviderPicker
      isCreating
      plugins={migratedPlugins}
      canBindPlugin
      loading={false}
      failed={false}
      disabled={false}
      onRetry={vi.fn()}
      onSelect={vi.fn()}
    />
  )
  for (const provider of migratedProviders) {
    expect(
      screen.getByRole('option', {
        name: `${provider.label} Tasks Plugin ${provider.key}`,
      })
    ).toBeVisible()
    expect(
      screen.queryByRole('option', {
        name: `${provider.label} Built-in #${provider.type}`,
      })
    ).not.toBeInTheDocument()
  }
  await user.click(screen.getByRole('tab', { name: 'Built-in' }))
  for (const provider of migratedProviders) {
    expect(
      screen.queryByRole('option', {
        name: `${provider.label} Built-in #${provider.type}`,
      })
    ).not.toBeInTheDocument()
  }
})

test.each([
  { label: 'loading', loading: true, failed: false, canBindPlugin: true },
  { label: 'failed', loading: false, failed: true, canBindPlugin: true },
  { label: 'unpermitted', loading: false, failed: false, canBindPlugin: false },
  { label: 'unavailable', loading: false, failed: false, canBindPlugin: true },
])(
  'creation preserves legacy choices when plugins are $label',
  async (state) => {
    const select = vi.fn()
    const user = userEvent.setup()
    render(
      <ChannelProviderPicker
        isCreating
        plugins={state.label === 'unavailable' ? [] : migratedPlugins}
        canBindPlugin={state.canBindPlugin}
        loading={state.loading}
        failed={state.failed}
        disabled={false}
        onRetry={vi.fn()}
        onSelect={select}
      />
    )
    for (const provider of migratedProviders) {
      expect(
        screen.getByRole('option', {
          name: `${provider.label} Built-in #${provider.type}`,
        })
      ).toBeVisible()
    }
    await user.click(screen.getByRole('option', { name: 'Sora Built-in #55' }))
    expect(select).toHaveBeenCalledWith({ kind: 'builtin', type: 55 })
  }
)

test('creation retains complementary built-ins and does not replace a legacy type with an unrelated same-name plugin', () => {
  render(
    <ChannelProviderPicker
      isCreating
      plugins={[
        ...migratedPlugins.filter((plugin) => plugin.key !== 'kling'),
        { key: 'unrelated-kling', name: 'Kling', models: [] },
        ...['google', 'vertex-ai', 'alibaba', 'hailuo'].map((key) => ({
          key,
          name: key,
          models: [],
        })),
      ]}
      canBindPlugin
      loading={false}
      failed={false}
      disabled={false}
      onRetry={vi.fn()}
      onSelect={vi.fn()}
    />
  )
  for (const name of [
    'OpenAI Built-in #1',
    'Gemini Built-in #24',
    'Vertex AI Built-in #41',
    'Ali Built-in #17',
    'MiniMax Built-in #35',
    'VolcEngine Built-in #45',
    'Kling Built-in #50',
    'Kling Plugin unrelated-kling',
  ]) {
    expect(screen.getByRole('option', { name })).toBeVisible()
  }
})

test('creation searches legacy names and translated names through the replacement plugin', async () => {
  const language = createInstance()
  await language.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: {
      en: { translation: {} },
      zh: { translation: { Doubao: '豆包' } },
    },
  })
  const select = vi.fn()
  const user = userEvent.setup()
  render(
    <I18nextProvider i18n={language}>
      <ChannelProviderPicker
        isCreating
        plugins={[
          { key: 'doubao', name: 'Ark Video', models: ['video-model'] },
        ]}
        canBindPlugin
        loading={false}
        failed={false}
        disabled={false}
        onRetry={vi.fn()}
        onSelect={select}
      />
    </I18nextProvider>
  )
  const search = screen.getByRole('combobox')
  await user.type(search, 'Doubao')
  expect(
    screen.getByRole('option', { name: 'Ark Video Plugin doubao' })
  ).toBeVisible()
  await act(() => language.changeLanguage('zh'))
  await user.clear(search)
  await user.type(search, '豆包')
  await user.click(screen.getByRole('tab', { name: 'Plugins' }))
  expect(
    screen.getByRole('option', { name: 'Ark Video Plugin doubao' })
  ).toBeVisible()
  await user.click(search)
  await user.keyboard('{ArrowDown}{Enter}')
  expect(select).toHaveBeenCalledWith({ kind: 'plugin', key: 'doubao' })
})

test.each(migratedProviders)(
  'creation searches legacy type $type through its plugin without offering a custom type',
  async (provider) => {
    const select = vi.fn()
    const user = userEvent.setup()
    render(
      <ChannelProviderPicker
        isCreating
        plugins={migratedPlugins}
        canBindPlugin
        loading={false}
        failed={false}
        disabled={false}
        onRetry={vi.fn()}
        onSelect={select}
      />
    )
    const search = screen.getByRole('combobox')
    await user.type(search, String(provider.type))
    expect(
      screen.getByRole('option', {
        name: `${provider.label} Tasks Plugin ${provider.key}`,
      })
    ).toBeVisible()
    expect(
      screen.queryByRole('option', {
        name: `${provider.label} Built-in #${provider.type}`,
      })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('tab', { name: 'Custom' }))
    expect(screen.queryByRole('option')).not.toBeInTheDocument()
    await user.click(screen.getByRole('tab', { name: 'Plugins' }))
    expect(screen.getAllByRole('option')).toHaveLength(1)
    await user.click(search)
    await user.keyboard('{ArrowDown}{Enter}')
    expect(select).toHaveBeenCalledWith({ kind: 'plugin', key: provider.key })
  }
)
