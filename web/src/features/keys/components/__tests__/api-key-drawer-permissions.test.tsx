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
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import type { ApiKey } from '../../types'
import {
  installApiFixtures,
  renderKeyDrawer,
  getControlByLabel,
  findButton,
  changeInput,
} from './api-key-drawer-fixture'

describe('API keys mutate drawer safeguard classifier switch', () => {
  test('starts on and sends false after it is turned off', async () => {
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderKeyDrawer()

    changeInput(getControlByLabel('Name'), 'safeguard-classifier')
    await waitFor(() => expect(findButton('Save changes', true)).toBeEnabled())
    fireEvent.click(findButton('Advanced Settings', true))
    const classifierSwitch = await screen.findByRole('switch', {
      name: 'Safety classifier',
    })
    expect(classifierSwitch).toBeChecked()
    fireEvent.click(classifierSwitch)
    expect(classifierSwitch).not.toBeChecked()

    changeInput(getControlByLabel('Name'), 'no-safeguard')
    fireEvent.click(findButton('Save changes', true))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]?.safeguard_classifier).toBe(false)
  })
})

describe('API key tool permissions', () => {
  test('writes the tools-safeguard limit while the classifier is on', async () => {
    const user = userEvent.setup()
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderKeyDrawer()

    changeInput(getControlByLabel('Name'), 'classifier-tool')
    await user.click(findButton('Advanced Settings', true))
    const safeguard = within(
      screen.getByRole('group', { name: 'Tool permissions' })
    ).getByRole('checkbox', { name: 'Safety classifier' })
    await user.click(safeguard)
    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]).toMatchObject({
      safeguard_classifier: true,
      model_limits: 'tools-safeguard',
      model_limits_enabled: true,
    })
  })

  test('starts with the safety classifier limit and removes it when off', async () => {
    const user = userEvent.setup()
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderKeyDrawer()

    changeInput(getControlByLabel('Name'), 'safeguard-tool')
    await user.click(findButton('Advanced Settings', true))
    const classifierSwitch = await screen.findByRole('switch', {
      name: 'Safety classifier',
    })
    expect(classifierSwitch).toBeChecked()

    await user.click(classifierSwitch)
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]).toMatchObject({ safeguard_classifier: false })
    expect(createdPayloads[0]?.model_limits).not.toContain('tools-safeguard')
  })

  test('creates a key with tool permissions when no models are available', async () => {
    const user = userEvent.setup()
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderKeyDrawer()

    changeInput(getControlByLabel('Name'), 'tools-only')
    await user.click(findButton('Advanced Settings', true))
    const permissions = within(
      screen.getByRole('group', { name: 'Tool permissions' })
    )
    const search = permissions.getByRole('checkbox', { name: 'Web search' })
    const fetch = permissions.getByRole('checkbox', {
      name: 'Fetch web pages',
    })
    const status = permissions.getByRole('status')
    expect(screen.getAllByRole('switch')).toHaveLength(5)
    const safeguard = permissions.getByRole('checkbox', {
      name: 'Safety classifier',
    })
    expect(safeguard).not.toBeChecked()
    expect(search).not.toBeChecked()
    expect(fetch).not.toBeChecked()
    expect(status).toHaveTextContent('No limits:')

    await user.click(permissions.getByText('Web search', { exact: true }))
    await user.click(safeguard)
    fetch.focus()
    expect(fetch).toHaveFocus()
    await user.keyboard(' ')
    expect(search).toBeChecked()
    expect(fetch).toBeChecked()
    expect(status).toHaveTextContent('only the selected models and tools')
    expect(createdPayloads).toHaveLength(0)

    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]).toMatchObject({
      model_limits_enabled: true,
      model_limits: 'tools-search,tools-safeguard,tools-fetch',
    })
  })

  const savedKey: ApiKey = {
    id: 3,
    name: 'restricted-key',
    key: '',
    status: 1,
    remain_quota: 0,
    used_quota: 0,
    unlimited_quota: true,
    expired_time: -1,
    created_time: 1,
    accessed_time: 0,
    group: 'default',
    auto_groups: [],
    cross_group_retry: false,
    model_limits_enabled: true,
    model_limits: 'tools-search,retired-model',
    allow_ips: '',
    allow_user_quota_query: true,
    safeguard_classifier: false,
    hook_user_script_id: 4,
    hook_user_script_enabled: true,
  }

  test('keeps a saved model absent from the catalog when editing models and tools', async () => {
    const user = userEvent.setup()
    installApiFixtures([], {
      currentRow: savedKey,
      models: ['current-model', 'tools-search', 'tools-fetch'],
    })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const close = vi.fn()
    await renderKeyDrawer(close, savedKey)

    await user.click(screen.getByRole('button', { name: /^Advanced Settings/ }))
    const search = screen.getByRole('checkbox', { name: 'Web search' })
    const fetch = screen.getByRole('checkbox', {
      name: 'Fetch web pages',
    })
    expect(search).toBeChecked()
    expect(fetch).not.toBeChecked()
    expect(screen.getByText('retired-model')).toBeVisible()

    await user.click(screen.getByRole('combobox', { name: 'Select models' }))
    const model = await screen.findByRole('option', { name: 'current-model' })
    expect(
      screen.queryByRole('option', { name: /^tools-/ })
    ).not.toBeInTheDocument()
    await user.click(model)
    expect(search).toBeChecked()
    await user.click(search)
    await user.click(fetch)
    expect(put).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    await waitFor(() => expect(close).toHaveBeenCalledWith(false))
    expect(put).toHaveBeenCalledExactlyOnceWith(
      '/api/token/',
      expect.objectContaining({
        id: savedKey.id,
        model_limits_enabled: true,
        model_limits: 'retired-model,current-model,tools-fetch',
      })
    )
  })

  test('initialises the gateway Hook from the API key detail', async () => {
    const user = userEvent.setup()
    installApiFixtures([], { currentRow: savedKey })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const close = vi.fn()
    await renderKeyDrawer(close, savedKey)

    expect(
      await screen.findByRole('button', { name: 'Manage scripts' })
    ).toBeVisible()
    expect(
      screen.getByRole('combobox', { name: 'keys.role.gatewayHook' })
    ).toHaveTextContent('Policy guard')
    expect(
      screen.getByRole('switch', { name: 'keys.role.gatewayHookSwitch' })
    ).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(close).toHaveBeenCalledWith(false))
    expect(put).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({
        id: savedKey.id,
        hook_user_script_id: 4,
        hook_user_script_enabled: true,
      })
    )
  })

  test('clears limits when removing the last saved model absent from the catalog', async () => {
    const user = userEvent.setup()
    const currentRow = { ...savedKey, model_limits: 'retired-model' }
    installApiFixtures([], { currentRow })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const close = vi.fn()
    await renderKeyDrawer(close, currentRow)

    await user.click(screen.getByRole('button', { name: /^Advanced Settings/ }))
    expect(screen.getByText('retired-model')).toBeVisible()
    await user.click(screen.getByRole('combobox', { name: 'Select models' }))
    await user.keyboard('{Backspace}{Escape}')
    expect(screen.queryByText('retired-model')).not.toBeInTheDocument()
    const permissions = screen.getByRole('group', { name: 'Tool permissions' })
    expect(within(permissions).getByRole('status')).toHaveTextContent(
      'No limits:'
    )
    expect(put).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    await waitFor(() => expect(close).toHaveBeenCalledWith(false))
    expect(put).toHaveBeenCalledExactlyOnceWith(
      '/api/token/',
      expect.objectContaining({
        id: currentRow.id,
        model_limits_enabled: false,
        model_limits: '',
      })
    )
  })
})

describe('API key gateway Hook', () => {
  test('sends the selected gateway script and its switch state', async () => {
    const user = userEvent.setup()
    const createdPayloads: Array<Record<string, unknown>> = []
    installApiFixtures(createdPayloads)
    await renderKeyDrawer()

    changeInput(getControlByLabel('Name'), 'gateway-hook')
    expect(
      await screen.findByRole('button', { name: 'Manage scripts' })
    ).toHaveAttribute(
      'href',
      new URL('/user-hooks', window.location.origin).href
    )
    const gatewayHook = await screen.findByRole('combobox', {
      name: 'keys.role.gatewayHook',
    })
    expect(gatewayHook).toHaveTextContent('None')
    await user.click(gatewayHook)
    await user.click(
      await screen.findByRole('option', { name: 'Policy guard' })
    )
    await user.click(
      screen.getByRole('switch', { name: 'keys.role.gatewayHookSwitch' })
    )
    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    await waitFor(() => expect(createdPayloads).toHaveLength(1))
    expect(createdPayloads[0]).toMatchObject({
      hook_user_script_id: 4,
      hook_user_script_enabled: true,
    })
  })

  test('clears the saved script when editing an existing key turns the script switch off', async () => {
    const user = userEvent.setup()
    const boundKey: ApiKey = {
      id: 7,
      name: 'bound-key',
      key: '',
      status: 1,
      remain_quota: 0,
      used_quota: 0,
      unlimited_quota: true,
      expired_time: -1,
      created_time: 1,
      accessed_time: 0,
      group: 'default',
      auto_groups: [],
      cross_group_retry: false,
      model_limits_enabled: false,
      model_limits: '',
      allow_ips: '',
      allow_user_quota_query: true,
      safeguard_classifier: false,
      hook_user_script_id: 4,
      hook_user_script_enabled: true,
    }
    installApiFixtures([], { currentRow: boundKey })
    const put = vi
      .spyOn(api, 'put')
      .mockResolvedValue({ data: { success: true } })
    const close = vi.fn()
    await renderKeyDrawer(close, boundKey)

    await user.click(
      await screen.findByRole('switch', {
        name: 'keys.role.gatewayHookSwitch',
      })
    )
    await user.click(screen.getByRole('button', { name: 'Save changes' }))

    await waitFor(() => expect(close).toHaveBeenCalledWith(false))
    expect(put).toHaveBeenCalledWith(
      '/api/token/',
      expect.objectContaining({
        id: boundKey.id,
        hook_user_script_id: 0,
        hook_user_script_enabled: false,
      })
    )
  })
})
