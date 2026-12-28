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
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import type { Channel } from '../../types'
import { fixture, mockWideScreen } from './channel-configuration-fixture'
import { ConfigurationHarness } from './channel-configuration-harness'

test('quick options and detailed settings share changes across tabs and save the same configuration', async () => {
  fixture.channel.setting = JSON.stringify({
    pass_through_body_enabled: true,
    responses_websocket_enabled: true,
  })
  fixture.channel.settings = JSON.stringify({
    upstream_model_update_check_enabled: true,
    upstream_model_update_auto_sync_enabled: true,
  })
  fixture.channel.auto_ban = 0
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const quick = within(screen.getByRole('group', { name: 'Quick options' }))
  for (const name of [
    'Pass Through Body',
    'Detect model updates',
    'Responses WebSocket',
  ]) {
    const toggle = quick.getByRole('switch', { name })
    expect(toggle).toBeChecked()
    toggle.focus()
    await user.keyboard(' ')
    expect(toggle).not.toBeChecked()
  }
  await user.click(quick.getByRole('switch', { name: 'Auto-disable channel' }))

  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  expect(
    screen.getByRole('switch', { name: 'Enable Responses WebSocket' })
  ).not.toBeChecked()
  const passthrough = screen.getByRole('switch', { name: 'Pass Through Body' })
  expect(passthrough).not.toBeChecked()
  await user.click(passthrough)
  expect(passthrough).not.toBeChecked()
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(passthrough).toBeChecked()
  expect(screen.getByRole('switch', { name: 'Force Format' })).toBeVisible()
  expect(
    screen.getByRole('switch', { name: 'Allow service_tier passthrough' })
  ).toBeVisible()

  await user.click(screen.getByRole('tab', { name: /Other Settings/ }))
  const modelCheck = screen.getByRole('switch', {
    name: 'Upstream Model Update Check',
  })
  expect(modelCheck).not.toBeChecked()
  expect(
    screen.getByRole('switch', { name: 'Auto Sync Upstream Models' })
  ).toHaveAttribute('aria-disabled', 'true')
  await user.click(modelCheck)
  expect(
    screen.getByRole('switch', { name: 'Auto Sync Upstream Models' })
  ).toBeChecked()

  await user.click(screen.getByRole('tab', { name: /Routing & Mapping/ }))
  expect(screen.getByRole('switch', { name: 'Auto Ban' })).toBeChecked()
  await user.click(screen.getByRole('switch', { name: 'Auto Ban' }))
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  expect(quick.getByRole('switch', { name: 'Pass Through Body' })).toBeChecked()
  expect(
    quick.getByRole('switch', { name: 'Detect model updates' })
  ).toBeChecked()
  expect(
    quick.getByRole('switch', { name: 'Auto-disable channel' })
  ).not.toBeChecked()
  expect(
    quick.getByRole('switch', { name: 'Responses WebSocket' })
  ).not.toBeChecked()
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as {
    auto_ban: number
    setting: string
    settings: string
  }
  expect(payload.auto_ban).toBe(0)
  expect(JSON.parse(payload.setting)).toMatchObject({
    pass_through_body_enabled: true,
    responses_websocket_enabled: false,
  })
  expect(JSON.parse(payload.settings)).toMatchObject({
    upstream_model_update_check_enabled: true,
    upstream_model_update_auto_sync_enabled: true,
  })
})

test.each(['stacked', 'inline'])(
  'advanced custom body passthrough saves and reloads from %s quick options and can be disabled in detailed settings',
  async (layout) => {
    if (layout === 'inline') mockWideScreen()
    const settings = {
      advanced_custom: {
        advanced_routes: [
          {
            incoming_path: '/v1/chat/completions',
            upstream_path: '/v1/chat/completions',
            converter: 'none',
          },
        ],
      },
    }
    fixture.channel = {
      ...fixture.channel,
      type: 58,
      settings: JSON.stringify(settings),
      header_override: '{"*":true}',
    }
    const put = vi
      .spyOn(api, 'put')
      .mockImplementation(async (_url, payload) => {
        fixture.channel = {
          ...fixture.channel,
          ...(payload as Partial<Channel>),
        }
        return { data: { success: true } }
      })
    const user = userEvent.setup()
    render(<ConfigurationHarness currentRow={fixture.channel} />)
    await screen.findByDisplayValue('Existing channel')
    const quick = within(screen.getByRole('group', { name: 'Quick options' }))
    const toggle = quick.getByRole('switch', { name: 'Pass Through Body' })
    expect(toggle).not.toBeChecked()
    expect(
      quick.getByRole('switch', { name: 'Pass Through Request Headers' })
    ).toBeChecked()
    await user.click(toggle)
    const warning = await screen.findByRole('alertdialog', {
      name: 'Enable request body passthrough?',
    })
    expect(warning).toHaveTextContent(
      'Channel-level body passthrough applies to all routes. Requests to routes that require format conversion will fail. To enable passthrough for selected routes only, use the route-level switches instead.'
    )
    await user.click(within(warning).getByRole('button', { name: 'Cancel' }))
    await waitFor(() =>
      expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    )
    expect(toggle).not.toBeChecked()
    await user.click(toggle)
    await user.click(
      await screen.findByRole('button', { name: 'Enable passthrough' })
    )
    expect(toggle).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
    expect(JSON.parse(fixture.channel.setting ?? '{}')).toMatchObject({
      pass_through_body_enabled: true,
    })
    expect(
      JSON.parse(fixture.channel.settings ?? '{}').advanced_custom
    ).toEqual(settings.advanced_custom)
    expect(JSON.parse(fixture.channel.header_override ?? '{}')).toEqual({
      '*': true,
    })

    await waitFor(() =>
      expect(
        screen.queryByRole('button', { name: 'Update Channel' })
      ).not.toBeInTheDocument()
    )
    await user.click(screen.getByRole('button', { name: 'Open channel' }))
    await screen.findByDisplayValue('Existing channel')
    expect(
      within(screen.getByRole('group', { name: 'Quick options' })).getByRole(
        'switch',
        { name: 'Pass Through Body' }
      )
    ).toBeChecked()
    await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
    const detailed = within(
      screen.getByRole('group', { name: 'Request processing' })
    ).getByRole('switch', { name: 'Pass Through Body' })
    expect(detailed).toBeChecked()
    await user.click(detailed)
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Update Channel' }))
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2))
    expect(JSON.parse(fixture.channel.setting ?? '{}')).toMatchObject({
      pass_through_body_enabled: false,
    })
    expect(
      JSON.parse(fixture.channel.settings ?? '{}').advanced_custom
    ).toEqual(settings.advanced_custom)
  }
)

test('quick options show only applicable shortcuts when the provider changes', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness />)
  await user.click(screen.getByRole('option', { name: 'OpenAI Built-in #1' }))
  let quick = within(screen.getByRole('group', { name: 'Quick options' }))
  expect(quick.getAllByRole('switch')).toHaveLength(6)
  expect(
    quick.queryByRole('switch', { name: 'Force Format' })
  ).not.toBeInTheDocument()
  expect(
    quick.queryByRole('switch', { name: 'Thinking to Content' })
  ).not.toBeInTheDocument()
  await user.click(quick.getByRole('switch', { name: 'Pass Through Body' }))
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(
    screen.getByRole('tab', { name: /Connection & Models/ })
  ).toHaveAccessibleName(/Incomplete/)

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /^DeepSeek / }))
  quick = within(screen.getByRole('group', { name: 'Quick options' }))
  expect(quick.getAllByRole('switch')).toHaveLength(5)
  expect(
    quick.queryByRole('switch', { name: 'Responses WebSocket' })
  ).not.toBeInTheDocument()
  expect(quick.getByRole('switch', { name: 'Pass Through Body' })).toBeChecked()

  await user.click(screen.getByRole('button', { name: 'Change provider' }))
  await user.click(screen.getByRole('option', { name: /Video A/ }))
  quick = within(screen.getByRole('group', { name: 'Quick options' }))
  expect(quick.getAllByRole('switch')).toHaveLength(1)
  expect(
    quick.getByRole('switch', { name: 'Auto-disable channel' })
  ).toBeChecked()
})

test('on wide screens the quick options move into the header as a compact toggle strip and leave the form', async () => {
  mockWideScreen()
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const quick = screen.getByRole('group', { name: 'Quick options' })
  expect(quick.closest('[data-slot="sheet-header"]')).not.toBeNull()
  expect(within(quick).getAllByRole('switch')).toHaveLength(6)
  // Second header row: status badge and description on the left, toggles right.
  const statusRow = quick.parentElement
  if (!statusRow) throw new Error('status row missing')
  expect(within(statusRow).getByText('Enabled')).toBeVisible()
  expect(
    within(statusRow).queryByRole('heading', { name: /Edit Channel/ })
  ).not.toBeInTheDocument()
  expect(
    screen.queryByText(
      'Preserve upstream-specific fields when API formats match; bypasses model redirect, parameter override and format conversion'
    )
  ).not.toBeInTheDocument()
  expect(screen.queryByText('Quick actions')).toBeVisible()

  const passthrough = within(quick).getByRole('switch', {
    name: 'Pass Through Body',
  })
  expect(passthrough).toHaveAttribute('data-size', 'sm')
  expect(passthrough).not.toBeChecked()
  await user.click(passthrough)
  expect(passthrough).not.toBeChecked()
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(passthrough).toBeChecked()

  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const all = screen.getAllByRole('switch', { name: 'Pass Through Body' })
  expect(all).toHaveLength(2)
  for (const toggle of all) expect(toggle).toBeChecked()
})

test('header passthrough quick option confirms before writing the wildcard rule and clears it without asking', async () => {
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  const quick = within(screen.getByRole('group', { name: 'Quick options' }))
  const headers = quick.getByRole('switch', {
    name: 'Pass Through Request Headers',
  })
  expect(headers).not.toBeChecked()

  await user.click(headers)
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Enable request header passthrough?',
  })
  expect(dialog).toHaveTextContent(
    'Entries configured in Request Header Override still take priority'
  )
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(headers).not.toBeChecked()

  await user.click(headers)
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  expect(headers).toBeChecked()

  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const editor = screen.getByLabelText(
    'Request Header Override'
  ) as HTMLTextAreaElement
  expect(JSON.parse(editor.value)).toEqual({ '*': true })

  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  await user.click(
    quick.getByRole('switch', { name: 'Pass Through Request Headers' })
  )
  expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  expect(
    quick.getByRole('switch', { name: 'Pass Through Request Headers' })
  ).not.toBeChecked()

  await user.click(
    quick.getByRole('switch', { name: 'Pass Through Request Headers' })
  )
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  await user.click(screen.getByRole('button', { name: 'Update Channel' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const payload = put.mock.calls[0]?.[1] as { header_override: string }
  expect(JSON.parse(payload.header_override)).toEqual({ '*': true })
})

test('the header override passthrough template button confirms before filling the wildcard rule', async () => {
  const user = userEvent.setup()
  render(<ConfigurationHarness currentRow={fixture.channel} />)
  await screen.findByDisplayValue('Existing channel')
  await user.click(screen.getByRole('tab', { name: /Request & Response/ }))
  const editor = screen.getByLabelText(
    'Request Header Override'
  ) as HTMLTextAreaElement
  expect(editor.value).toBe('')

  await user.click(screen.getByRole('button', { name: 'Passthrough Template' }))
  const dialog = await screen.findByRole('alertdialog', {
    name: 'Enable request header passthrough?',
  })
  await user.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(editor.value).toBe('')

  await user.click(screen.getByRole('button', { name: 'Passthrough Template' }))
  await user.click(
    await screen.findByRole('button', { name: 'Enable passthrough' })
  )
  await waitFor(() => expect(JSON.parse(editor.value)).toEqual({ '*': true }))
  await user.click(screen.getByRole('tab', { name: /Connection & Models/ }))
  expect(
    within(screen.getByRole('group', { name: 'Quick options' })).getByRole(
      'switch',
      { name: 'Pass Through Request Headers' }
    )
  ).toBeChecked()
})
