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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TFunction } from 'i18next'
import { useState, type ReactNode } from 'react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { UserHookSettingsCard } from '../components/user-hook-settings-card'
import { hookSettingsRegistry } from '../section-registry'
import {
  USER_HOOK_SETTINGS_DEFAULTS,
  type UserHookSettingsDefaults,
} from '../user-hook-settings-defaults'

const { apiGet, apiPut } = vi.hoisted(() => ({
  apiGet: vi.fn(),
  apiPut: vi.fn(),
}))

vi.mock('@/lib/api', () => ({
  api: { get: apiGet, put: apiPut },
}))

function client() {
  return new QueryClient({
    defaultOptions: {
      mutations: { retry: false },
      queries: { retry: false },
    },
  })
}

function PageActions(props: { children: ReactNode }) {
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <SettingsPageProvider actionsContainer={actions}>
      <div ref={setActions} />
      {props.children}
    </SettingsPageProvider>
  )
}

function renderCard(defaultValues: UserHookSettingsDefaults) {
  render(
    <QueryClientProvider client={client()}>
      <PageActions>
        <UserHookSettingsCard defaultValues={defaultValues} />
      </PageActions>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  apiGet.mockResolvedValue({
    data: { success: true, data: ['default', 'vip'] },
  })
  apiPut.mockResolvedValue({ data: { success: true, message: '' } })
})

afterEach(() => {
  cleanup()
  apiGet.mockReset()
  apiPut.mockReset()
})

it('retries the full policy after a failed save without losing either change', async () => {
  const user = userEvent.setup()
  apiPut.mockResolvedValueOnce({ data: { success: false, message: 'failed' } })
  renderCard(USER_HOOK_SETTINGS_DEFAULTS)

  const enabled = await screen.findByRole('switch', {
    name: 'Enable User Hook',
  })
  await user.click(enabled)
  await user.click(screen.getByRole('combobox', { name: 'Allowed groups' }))
  await user.paste('vip')
  await user.click(await screen.findByRole('option', { name: /vip/ }))
  const save = screen.getByRole('button', { name: 'Save Changes' })
  await user.click(save)

  const policy = {
    options: [
      { key: 'user_hook.enabled', value: true },
      { key: 'user_hook.allowed_groups', value: '["vip"]' },
    ],
  }
  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  expect(apiPut).toHaveBeenCalledWith('/api/option/batch', policy)
  expect(enabled).toBeChecked()
  await waitFor(() => expect(save).toBeEnabled())
  await user.click(save)
  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(2))
  expect(apiPut).toHaveBeenLastCalledWith('/api/option/batch', policy)
})

it('turns user Hook on with only the changed option', async () => {
  const user = userEvent.setup()
  renderCard(USER_HOOK_SETTINGS_DEFAULTS)

  await user.click(
    await screen.findByRole('switch', { name: 'Enable User Hook' })
  )
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  expect(apiPut.mock.calls[0]).toEqual([
    '/api/option/batch',
    { options: [{ key: 'user_hook.enabled', value: true }] },
  ])
})

it('saves the timeout without the other options', async () => {
  const user = userEvent.setup()
  renderCard(USER_HOOK_SETTINGS_DEFAULTS)

  const timeout = await screen.findByRole('textbox', {
    name: 'Hook timeout (ms)',
  })
  await user.clear(timeout)
  await user.type(timeout, '200')
  expect(timeout).toHaveValue('200')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  expect(apiPut.mock.calls[0]).toEqual([
    '/api/option/batch',
    { options: [{ key: 'user_hook.timeout_ms', value: 200 }] },
  ])
})

it('saves the selected groups as one option', async () => {
  const user = userEvent.setup()
  renderCard(USER_HOOK_SETTINGS_DEFAULTS)

  await user.click(
    await screen.findByRole('combobox', { name: 'Allowed groups' })
  )
  await user.paste('vip')
  await user.click(await screen.findByRole('option', { name: /vip/ }))
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  expect(apiPut.mock.calls[0]).toEqual([
    '/api/option/batch',
    { options: [{ key: 'user_hook.allowed_groups', value: '["vip"]' }] },
  ])
})

it('grants decision calls separately and defaults to off', async () => {
  const user = userEvent.setup()
  renderCard({ ...USER_HOOK_SETTINGS_DEFAULTS, 'user_hook.enabled': true })
  const toggle = await screen.findByRole('switch', {
    name: 'Allow decision calls',
  })
  expect(toggle).not.toBeChecked()
  await user.click(toggle)
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))
  await waitFor(() =>
    expect(apiPut).toHaveBeenCalledWith('/api/option/batch', {
      options: [{ key: 'user_hook.allow_decide', value: true }],
    })
  )
})
it('keeps permissions when the policy is switched off', async () => {
  const user = userEvent.setup()
  renderCard({
    ...USER_HOOK_SETTINGS_DEFAULTS,
    'user_hook.enabled': true,
    'user_hook.allow_search': true,
  })

  const enabled = await screen.findByRole('switch', {
    name: 'Enable User Hook',
  })
  await user.click(enabled)
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  expect(apiPut.mock.calls[0]).toEqual([
    '/api/option/batch',
    { options: [{ key: 'user_hook.enabled', value: false }] },
  ])
})

it('rejects an out-of-range script limit without a request', async () => {
  const user = userEvent.setup()
  renderCard(USER_HOOK_SETTINGS_DEFAULTS)

  const input = screen.getByRole('textbox', { name: 'Scripts per user' })
  await user.clear(input)
  await user.type(input, '101')
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  expect(await screen.findByText('Must be at most 100')).toBeVisible()
  expect(apiPut).not.toHaveBeenCalled()
})

it('shows User Hook and Hook scripts as separate sections', () => {
  const translate = ((key: string) => key) as TFunction
  expect(hookSettingsRegistry.getSectionNavItems(translate)).toEqual([
    { title: 'User Hook', url: '/system-settings/hooks/user-hooks' },
    { title: 'Hook scripts', url: '/system-settings/hooks/scripts' },
  ])
})
