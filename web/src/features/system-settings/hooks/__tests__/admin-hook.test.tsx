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
import {
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TFunction } from 'i18next'
import { useState, type ReactNode } from 'react'
import { afterEach, expect, it, vi } from 'vitest'

import { useSidebarData } from '@/hooks/use-sidebar-data'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { ModelHookSettingsCard } from '../../models/model-hook-settings-card'
import { MODEL_HOOK_DEFAULTS } from '../../models/model-hook-settings-defaults'
import { modelSettingsRegistry } from '../../models/section-registry'
import { AdminHookScriptsSection } from '../components/admin-hook-scripts-section'
import { hookSettingsRegistry } from '../section-registry'

const { apiPut } = vi.hoisted(() => ({ apiPut: vi.fn() }))

vi.mock('@/lib/api', () => ({
  api: { get: vi.fn(), put: apiPut },
}))

const stored = {
  fields: [
    {
      key: 'chat',
      path: '/v1/chat/completions',
      mode: 'exact',
      binding: 'request',
      script: 'function requestHook(input) { return { action: "pass" } }',
    },
  ],
  size: 1,
}

function client() {
  return new QueryClient({
    defaultOptions: { mutations: { retry: false } },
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

function renderHookScripts(hookjs: string) {
  render(
    <QueryClientProvider client={client()}>
      <PageActions>
        <AdminHookScriptsSection defaultValues={{ 'global.hookjs': hookjs }} />
      </PageActions>
    </QueryClientProvider>
  )
}

function calls() {
  return ((key: string) => key) as TFunction
}

afterEach(() => {
  cleanup()
  apiPut.mockReset()
})

it('adds a template rule and saves once with hookjs as the only body member', async () => {
  const user = userEvent.setup()
  apiPut.mockResolvedValue({ data: { success: true } })
  renderHookScripts(JSON.stringify(stored))

  await user.click(await screen.findByRole('button', { name: 'response' }))
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  const [url, body] = apiPut.mock.calls[0] as [
    string,
    { hookjs: typeof stored },
  ]
  expect(url).toBe('/api/option/hookjs')
  expect(Object.keys(body)).toEqual(['hookjs'])
  expect(body.hookjs.fields[0]).toMatchObject({
    key: 'chat',
    path: '/v1/chat/completions',
    mode: 'exact',
    binding: 'request',
  })
  expect(body.hookjs.fields[0].script).toContain('response.on()')
})

it('turns an empty setting into one editable rule', async () => {
  const user = userEvent.setup()
  apiPut.mockResolvedValue({ data: { success: true } })
  renderHookScripts('')

  await user.click(screen.getByRole('button', { name: 'Add rule' }))
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  const [, body] = apiPut.mock.calls[0] as [
    string,
    { hookjs: { fields: Array<{ key: string }> } },
  ]
  expect(body.hookjs.fields).toHaveLength(1)
  expect(body.hookjs.fields[0].key).toBe('')
})

it('opens User Hook settings from the root Admin menu', () => {
  const { navGroups } = renderHook(() => useSidebarData()).result.current
  const adminItems = navGroups.find((group) => group.id === 'admin')?.items
  expect(
    adminItems?.find((item) => item.title === 'Gateway Hook')
  ).toMatchObject({ url: '/system-settings/hooks/user-hooks' })
  expect(
    adminItems?.find((item) => item.title === 'System Settings')?.activeUrls
  ).toEqual(['/system-settings'])
})

it('shows Hook scripts in the System Settings sidebar and removes the old model section', () => {
  expect(hookSettingsRegistry.getSectionNavItems(calls())).toEqual([
    { title: 'User Hook', url: '/system-settings/hooks/user-hooks' },
    { title: 'Hook scripts', url: '/system-settings/hooks/scripts' },
  ])
  expect(modelSettingsRegistry.sectionIds).toContain('model-hook-settings')
  expect(modelSettingsRegistry.sectionIds).not.toContain('hooks')
  expect(modelSettingsRegistry.sectionIds).not.toContain('gateway-hooks')
})

it('saves the four request handling options in one batch', async () => {
  const user = userEvent.setup()
  apiPut.mockResolvedValue({ data: { success: true } })
  render(
    <QueryClientProvider client={client()}>
      <PageActions>
        <ModelHookSettingsCard defaultValues={MODEL_HOOK_DEFAULTS} />
      </PageActions>
    </QueryClientProvider>
  )

  await user.click(
    screen.getByRole('switch', { name: 'Stream repeat detection' })
  )
  await user.click(screen.getByRole('button', { name: 'Save Changes' }))

  await waitFor(() => expect(apiPut).toHaveBeenCalledTimes(1))
  const [url, body] = apiPut.mock.calls[0] as [
    string,
    { options: Array<{ key: string; value: unknown }> },
  ]
  expect(url).toBe('/api/option/batch')
  expect(body.options.map((option) => option.key)).toEqual([
    'global.effort_tail_model_ids',
    'global.text_tool_call_recovery',
    'general_setting.stream_repeat_detection',
    'websearch_setting.local_fetch_user_agent',
  ])
  expect(
    body.options.find(
      (option) => option.key === 'general_setting.stream_repeat_detection'
    )?.value
  ).toBe(true)
})
