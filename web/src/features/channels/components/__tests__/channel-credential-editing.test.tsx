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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { CHANNEL_TYPE_ANTIGRAVITY, CHANNEL_TYPE_MISTRAL } from '../../constants'
import { fixture, originalAuth } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('an operator without sensitive write permission can discover saved models and update routing', async () => {
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 10,
        username: 'operator',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: {
            channel: { read: true, write: true, operate: true },
          },
        },
      },
    },
  })
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(screen.getByRole('button', { name: 'Change provider' })).toBeDisabled()
  expect(screen.getByLabelText('API Key *')).toBeDisabled()
  const quick = within(screen.getByRole('group', { name: 'Quick options' }))
  for (const name of [
    'Pass Through Body',
    'Detect model updates',
    'Responses WebSocket',
  ]) {
    const toggle = quick.getByRole('switch', { name })
    expect(toggle).toHaveAttribute('aria-disabled', 'true')
    await user.click(toggle)
    expect(toggle).not.toBeChecked()
  }
  expect(
    quick.getByRole('switch', { name: 'Auto-disable channel' })
  ).not.toHaveAttribute('aria-disabled', 'true')
  await user.click(screen.getByRole('button', { name: 'Fetch from Upstream' }))
  expect(
    await screen.findByRole('checkbox', { name: 'upstream-model' })
  ).toBeVisible()
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const thinking = screen.getByRole('switch', { name: 'Thinking to Content' })
  expect(thinking).toHaveAttribute('aria-disabled', 'true')
  await user.click(thinking)
  expect(thinking).not.toBeChecked()
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  expect(screen.getByLabelText('Proxy Address')).toBeDisabled()
  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  fireEvent.change(screen.getByLabelText('Priority'), {
    target: { value: '8' },
  })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).toMatchObject({ id: 42, priority: 8 })
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('setting')
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
})

test.each([
  ['random', 'Random', 'polling', 'Polling'],
  ['polling', 'Polling', 'random', 'Random'],
] as const)(
  'multi-key editing switches from %s without replacing keys',
  async (initialMode, initialLabel, nextMode, nextLabel) => {
    fixture.channel.channel_info = {
      ...fixture.channel.channel_info,
      is_multi_key: true,
      multi_key_size: 2,
      multi_key_mode: initialMode,
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await screen.findByDisplayValue('Existing channel')
    const strategy = screen.getByRole('combobox', {
      name: 'Multi-Key Strategy',
    })
    expect(strategy).toHaveTextContent(initialLabel)
    await user.click(strategy)
    await user.click(screen.getByRole('option', { name: nextLabel }))
    expect(strategy).toHaveTextContent(nextLabel)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      id: 42,
      multi_key_mode: nextMode,
    })
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key')
    expect(put.mock.calls[0]?.[1]).not.toHaveProperty('key_mode')
  }
)

test('single-key editing omits the multi-key strategy control and update field', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  expect(
    screen.queryByRole('combobox', { name: 'Multi-Key Strategy' })
  ).not.toBeInTheDocument()
  await userEvent.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  expect(put.mock.calls[0]?.[1]).not.toHaveProperty('multi_key_mode')
})

test.each(['append', 'replace'])(
  'multi-key editing submits the selected %s mode with new keys',
  async (mode) => {
    fixture.channel = {
      ...fixture.channel,
      channel_info: {
        ...fixture.channel.channel_info,
        is_multi_key: true,
        multi_key_size: 2,
      },
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await screen.findByDisplayValue('Existing channel')
    if (mode === 'replace') {
      await user.click(
        screen.getByRole('combobox', { name: 'Key Update Mode' })
      )
      await user.click(
        screen.getByRole('option', { name: 'Replace all existing keys' })
      )
    }
    fireEvent.change(screen.getByLabelText('API Key *'), {
      target: { value: 'next-key' },
    })
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    expect(put.mock.calls[0]?.[1]).toMatchObject({
      key: 'next-key',
      key_mode: mode,
    })
  }
)

test.each([
  {
    saved: undefined,
    shown: 'InvokeModel (legacy)',
    next: 'Mantle (Messages API)',
    value: 'mantle',
  },
  {
    saved: 'mantle',
    shown: 'Mantle (Messages API)',
    next: 'InvokeModel (legacy)',
    value: 'invoke_model',
  },
])(
  'AWS API defaults or restores $shown and saves the selected interface',
  async ({ saved, shown, next, value }) => {
    fixture.channel = {
      ...fixture.channel,
      type: 33,
      base_url: '',
      models: 'claude-opus-4-7',
      settings: JSON.stringify({
        aws_key_type: 'api_key',
        aws_api_type: saved,
      }),
    }
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    const selector = await screen.findByRole('combobox', { name: 'AWS API' })
    await waitFor(() => expect(selector).toHaveTextContent(shown))
    await user.click(selector)
    await user.click(screen.getByRole('option', { name: next }))
    expect(selector).toHaveTextContent(next)
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalled())
    const payload = put.mock.calls[0]?.[1] as { settings: string }
    expect(JSON.parse(payload.settings)).toMatchObject({
      aws_key_type: 'api_key',
      aws_api_type: value,
    })
  }
)

test('AWS interface selection is disabled without sensitive channel write permission', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: 33,
    settings: '{"aws_api_type":"mantle"}',
  }
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: {
        id: 10,
        username: 'operator',
        role: ROLE.ADMIN,
        permissions: {
          admin_permissions: { channel: { read: true, write: true } },
        },
      },
    },
  })
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  expect(
    await screen.findByRole('combobox', { name: 'AWS API' })
  ).toBeDisabled()
})

test('a saved client impersonation level shows only on Antigravity channels and saves the chosen level', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: CHANNEL_TYPE_ANTIGRAVITY,
    setting: '{"antigravity_client_impersonation":2}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const otherTab = screen.getByRole('tab', { name: /Other Settings/ })
  expect(otherTab).toHaveAccessibleName(/Configured/)
  await user.click(otherTab)
  expect(
    screen.getByRole('combobox', { name: 'Client impersonation' })
  ).toHaveTextContent('System instruction')
  await user.click(
    screen.getByRole('combobox', { name: 'Client impersonation' })
  )
  await user.click(screen.getByRole('option', { name: 'Full client context' }))
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).toMatchObject({
    antigravity_client_impersonation: 3,
  })
})

test('a channel of another type hides the client impersonation field', async () => {
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await userEvent
    .setup()
    .click(screen.getByRole('tab', { name: /Other Settings/ }))
  expect(
    screen.queryByRole('combobox', { name: 'Client impersonation' })
  ).not.toBeInTheDocument()
})

test('a saved monthly plan amount shows only on Mistral channels and saves the entered amount', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: CHANNEL_TYPE_MISTRAL,
    setting: '{"mistral_monthly_limit_usd":150}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const otherTab = screen.getByRole('tab', { name: /Other Settings/ })
  expect(otherTab).toHaveAccessibleName(/Configured/)
  await user.click(otherTab)
  const amount = screen.getByLabelText('Monthly plan amount (USD)')
  expect(amount).toHaveValue(150)
  fireEvent.change(amount, { target: { value: '255' } })
  expect(amount).toHaveValue(255)
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).toMatchObject({
    mistral_monthly_limit_usd: 255,
  })
})

test('clearing the monthly plan amount drops it from the channel setting', async () => {
  fixture.channel = {
    ...fixture.channel,
    type: CHANNEL_TYPE_MISTRAL,
    setting: '{"mistral_monthly_limit_usd":150}',
  }
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  fireEvent.change(screen.getByLabelText('Monthly plan amount (USD)'), {
    target: { value: '' },
  })
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { setting: string }
  expect(JSON.parse(payload.setting)).not.toHaveProperty(
    'mistral_monthly_limit_usd'
  )
})

test('a channel of another type hides the monthly plan amount field', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  expect(
    screen.queryByLabelText('Monthly plan amount (USD)')
  ).not.toBeInTheDocument()
})

test('a new Mistral channel shows an empty plan-amount box with the placeholder', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(await screen.findByRole('option', { name: /^Mistral / }))
  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  const amount = screen.getByLabelText('Monthly plan amount (USD)')
  expect(amount).toHaveValue(null)
  expect(amount).toHaveAttribute('placeholder', 'Read from the plan')
})
